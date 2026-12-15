(()=>{
  const button=document.getElementById("open-calls");
  if(!button||!orbitWorkspace)return;
  const {meta}=orbitWorkspace,{animate,enabled}=orbitMotion;
  const here=new URL(source.dataset.permalink,location.origin);
  const file=here.searchParams.get("path");
  const dialog=editor.querySelector(".call-dialog"),peek=editor.querySelector(".call-peek");
  const panel=dialog.querySelector(".call-panel"),world=dialog.querySelector(".call-world");
  const route=editor.querySelector(".call-return");
  const select=(el,q)=>el.querySelector(q);
  const el=(kind,text)=>{const n=document.createElement(kind);n.textContent=text;return n;};
  const local=(line)=>here.pathname+here.search+"#L"+line;
  const hoverTargets=new WeakMap();
  const textEncoder=new TextEncoder();
  // Go supplies physical byte columns. Match the actual token, even on lines
  // with repeated names, Unicode, comments or a shadowed identifier.
  function tokens(row){
    const result=new Map();
    let column=1;
    for(const child of row.childNodes){
      if(child.nodeType===1)result.set(column,child);
      column+=textEncoder.encode(child.textContent).length;
    }
    return result;
  }
  // For other supported highlighters, limit suggestions to unique declarations
  // and unqualified same-file calls. Mark all such edges as tentative.
  function inferred(){
    const fns=blocks.slice(0,128).map((b,i)=>{
      const end=(blocks[i+1]?.Start||rows.length+1)-1;
      return {...b,End:end,File:file,URL:local(b.Start),Calls:[],
        Preview:rows.slice(b.Start-1,Math.min(end,b.Start+10)).map(r=>r.textContent)};
    });
    const byName=new Map();
    fns.forEach((fn,id)=>byName.set(fn.Name,byName.has(fn.Name)?-1:id));
    for(const fn of fns){
      for(let i=fn.Start;i<fn.End;i++){
        if(!rows[i].querySelector(".syntax-function"))continue;
        for(const [Column,node] of tokens(rows[i])){
          const To=byName.get(node.textContent);
          if(To>=0&&node.matches(".syntax-function")&&!node.previousSibling?.textContent.endsWith("."))
            fn.Calls.push({To,Line:i+1,Column,Candidate:true});
        }
      }
    }
    return fns;
  }
  const functions=(symbols?symbols.Functions||[]:inferred()).map((fn,id)=>({...fn,id}));
  let focusLine=Number(location.hash.match(/^#L(\d+)/)?.[1]||0);
  document.addEventListener("orbit:lines",e=>focusLine=e.detail.low);
  const edgeMap=new Map(),lineTokens=new Map();
  for(const fn of functions){
    for(const call of fn.Calls||[]){
      const target=functions[call.To],key=fn.id+"-"+target.id;
      if(!edgeMap.has(key))edgeMap.set(key,{from:fn.id,to:target.id,candidate:call.Candidate,lines:[]});
      edgeMap.get(key).lines.push(call.Line);
      if(fn.File!==file||!rows[call.Line-1])continue;
      if(!lineTokens.has(call.Line))lineTokens.set(call.Line,tokens(rows[call.Line-1]));
      const token=lineTokens.get(call.Line).get(call.Column);
      if(token?.textContent!==target.Name)continue;
      hoverTargets.set(token,{target,call});
      token.classList.add("call-token");
      token.removeAttribute("title");
      token.tabIndex=0;token.setAttribute("role","button");
      token.setAttribute("aria-label","预览 "+target.Name+" · L"+call.Line);
    }
  }
  const edges=[...edgeMap.values()];
  const outgoing=id=>edges.filter(e=>e.from===id);
  const incoming=id=>edges.filter(e=>e.to===id);
  const localFunctions=functions.filter(f=>f.File===file);
  const ranked=[...localFunctions].sort((a,b)=>outgoing(b.id).length-outgoing(a.id).length||incoming(b.id).length-incoming(a.id).length);
  function sample(host,fn){
    const box=select(host,".call-sample"),lines=[];
    box.replaceChildren();
    for(const [i,value] of (fn.Preview||[]).entries()){
      const row=el("div",""),code=el("span",value);
      row.append(el("small",fn.Start+i),code);lines.push(code);box.append(row);
    }
    if(lines.length<fn.End-fn.Start+1)box.append(el("small","…"));
    highlightCode(lines,fn.File);
    box.scrollTop=box.scrollLeft=0;
  }
  // Use the function's callers on one side and its callees on the other.
  // Bound each neighborhood. Cycles are still drawn but never revisited.
  function neighborhood(start){
    const tier=new Map([[start,0]]),queue=[start];
    for(const id of queue){
      for(const e of [...outgoing(id),...incoming(id)]){
        const next=e.from===id?e.to:e.from;
        if(tier.has(next)||queue.length>=15)continue;
        tier.set(next,tier.get(id)+(e.from===id?1:-1));queue.push(next);
      }
    }
    if(queue.length===1){
      for(const fn of localFunctions.slice(0,8))if(!tier.has(fn.id))tier.set(fn.id,tier.size%3-1);
    }
    const levels=[...new Set(tier.values())].sort((a,b)=>a-b);
    const nodes=[];
    levels.forEach((level,i)=>{
      const members=[...tier].filter(([,t])=>t===level);
      members.forEach(([id],j)=>{
        const x=levels.length===1?0:(i/(levels.length-1)-.5)*.73;
        const y=members.length===1?(levels.length===1?0:Math.cos(i*2.4)*.105):(j/(members.length-1)-.5)*.47;
        nodes.push({...functions[id],x,y,z:.125*Math.sin(i*2.97+j*1.4+.1)});
      });
    });
    return {nodes,links:edges.filter(e=>tier.has(e.from)&&tier.has(e.to))};
  }

  let space,current,visible,origin;
  function inspect(id,refit=false){
    const fn=functions[id];
    const edge=edges.find(e=>e.from===current&&e.to===id);
    if(edge&&functions[edge.from].File===file)origin=edge.lines[0];
    current=id;
    if(refit||!visible.nodes.some(n=>n.id===id)){
      visible=neighborhood(id);
      space.show(visible.nodes,visible.links,id);
      select(world,".call-legend span").textContent=visible.nodes.length+" 个函数 · "+visible.links.length+" 条关系"+(symbols?.Partial?" · 局部索引":"");
    }else space.focus(id);
    select(panel,"h3").textContent=fn.Name+"()";
    select(panel,".call-location").textContent=fn.File+"  ·  "+lineLabel(fn.Start,fn.End);
    const visit=select(panel,".call-visit");
    visit.href=fn.URL;visit.dataset.origin=origin;
    sample(panel,fn);
    const list=select(panel,".call-neighbors");
    list.replaceChildren();
    for(const [title,related,field] of [["调用方",incoming(id),"from"],["调用了",outgoing(id),"to"]]){
      if(!related.length)continue;
      list.append(el("h4",title+"  ·  "+related.length));
      for(const rel of related){
        const next=functions[rel[field]];
        const item=el("button","");
        item.type="button";
        const desc=rel.lines.map(n=>"L"+n).join(" / ");
        const detail=el("small",(rel.candidate?"候选 · ":"")+desc);
        item.style.setProperty("--node",space.color(next.id)||"#b7a0ff");
        item.title=functions[rel.from].File+" · "+desc;
        item.append(el("strong",next.Name),detail);
        item.onclick=()=>inspect(next.id);
        list.append(item);
      }
    }
    if(!list.children.length)list.append(el("p","当前索引没有可定位的直接调用。"));
    panel.scrollTop=0;
    animate(select(panel,".call-focus"),[{opacity:.55,transform:"translateX(8px)"},{opacity:1,transform:"none"}],280);
  }
  function open(fn,line){
    if(!fn||dialog.open)return;
    closePeek();
    origin=line||focusLine||localFunctions[0]?.Start||1;
    current=null;
    dialog.showModal();
    space??=createCallSpace(world,inspect);
    inspect(fn.id,true);
    animate(dialog,[{opacity:0,transform:"perspective(1200px) translateZ(-98px)"},{opacity:1,transform:"none"}],380);
  }
  function defaultFocus(){
    return localFunctions.find(fn=>focusLine>=fn.Start&&focusLine<=fn.End)||ranked[0];
  }
  button.hidden=!localFunctions.length;
  button.onclick=()=>open(defaultFocus());
  select(dialog,".call-close").onclick=()=>dialog.close();
  dialog.addEventListener("close",()=>space?.hide());
  dialog.addEventListener("click",e=>{
    if(e.target!==dialog)return;
    const r=dialog.getBoundingClientRect();
    if(e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom)dialog.close();
  });

  let timer,anchor;
  function closePeek(){
    clearTimeout(timer);peek.hidden=true;anchor=null;
  }
  function delayClose(){
    clearTimeout(timer);
    timer=setTimeout(closePeek,220);
  }
  function preview(token){
    clearTimeout(timer);
    const match=hoverTargets.get(token);
    if(!match||document.querySelector("dialog[open]")||!getSelection().isCollapsed)return;
    anchor=token;
    const {call,target}=match,r=token.getBoundingClientRect();
    select(peek,"strong").textContent=target.Name+"()";
    select(peek,"header span").textContent=(call.Candidate?"候选 · ":"")+target.File+" · L"+target.Start;
    const link=select(peek,"a");
    link.href=target.URL;link.dataset.origin=call.Line;
    select(peek,"footer button").onclick=()=>open(target,call.Line);
    sample(peek,target);
    peek.hidden=false;
    const left=Math.max(10,Math.min(r.left-24,innerWidth-peek.offsetWidth-10));
    const top=r.bottom+10+peek.offsetHeight<innerHeight?r.bottom+9:Math.max(10,r.top-peek.offsetHeight-9);
    peek.style.left=left+"px";peek.style.top=top+"px";
    animate(peek,[{opacity:.15,transform:"translateY(6px) scale(.98)"},{opacity:1,transform:"none"}],210);
  }
  source.addEventListener("pointerover",e=>{
    if(e.pointerType!=="mouse"||!hoverTargets.has(e.target)||e.buttons)return;
    clearTimeout(timer);
    timer=setTimeout(()=>preview(e.target),320);
  });
  source.addEventListener("pointerout",e=>{if(hoverTargets.has(e.target))delayClose();});
  source.addEventListener("click",e=>{
    if(e.pointerType==="touch"&&hoverTargets.has(e.target))preview(e.target);else closePeek();
  });
  source.addEventListener("keydown",e=>{
    if(!hoverTargets.has(e.target)||!["Enter"," "].includes(e.key))return;
    e.preventDefault();preview(e.target);select(peek,"a").focus({preventScroll:true});
  });
  peek.onpointerenter=()=>clearTimeout(timer);
  peek.onpointerleave=delayClose;
  select(peek,"header button").onclick=closePeek;
  document.addEventListener("pointerdown",e=>{if(!peek.contains(e.target)&&e.target!==anchor)closePeek();});
  document.addEventListener("keydown",e=>{
    if(e.key==="Escape"&&!peek.hidden){
      e.stopPropagation();anchor?.focus({preventScroll:true});closePeek();
    }
  },true);
  document.addEventListener("focusin",e=>{if(!peek.contains(e.target)&&e.target!==anchor)closePeek();});
  window.addEventListener("resize",closePeek);
  document.addEventListener("scroll",e=>{if(!peek.contains(e.target))closePeek();},true);
  document.addEventListener("orbit:focus",closePeek);

  // The browser still navigates to normal pinned URLs. Only the return address
  // and camera origin cross the navigation. No excerpts are stored.
  const transfer="orbit.call";
  function sameSnapshot(url){
    return url.origin===location.origin&&url.pathname===location.pathname&&
      url.searchParams.get("rev")===meta.oid&&url.searchParams.has("path")&&
      !url.searchParams.has("view")&&/^#L[1-9]\d*$/.test(url.hash);
  }
  function warp(x,y,enter){
    if(!enabled())return;
    const layer=el("div","");layer.className="call-warp";
    layer.style.setProperty("--x",x*100+"%");layer.style.setProperty("--y",y*100+"%");
    document.body.append(layer);
    const track=[{opacity:0,transform:"scale(.2)"},{opacity:.98},{opacity:0,transform:"scale(2.7)"}];
    animate(layer,enter?track.reverse():track,enter?490:300);
    setTimeout(()=>layer.remove(),550);
  }
  let departing=false;
  editor.addEventListener("click",e=>{
    const a=e.target.closest(".call-visit,.call-peek a,.symbol-nav a,.call-return a");
    if(!a||e.defaultPrevented||e.button!==0||e.metaKey||e.ctrlKey||e.shiftKey||e.altKey)return;
    const target=new URL(a.href);
    if(!sameSnapshot(target))return;
    e.preventDefault();
    if(departing)return;
    const rect=a.getBoundingClientRect(),x=(rect.left+rect.width/2)/innerWidth,y=(rect.top+rect.height/2)/innerHeight;
    if(dialog.open)dialog.close();
    closePeek();
    if(target.searchParams.get("path")===file){
      const line=Number(target.hash.slice(2));
      relations.clear();jumpTo(line);
      relations.at(line,functions.find(f=>f.File===file&&f.Start===line)?.Name);
      return;
    }
    const back=route.contains(a),line=Number(a.dataset.origin)||focusLine||1;
    const from=local(line);
    if(!back)history.replaceState(history.state,"","#L"+line);
    try{sessionStorage.setItem(transfer,JSON.stringify({user:meta.user,version:meta.generation,
      from:back?null:from,to:target.href,stamp:Date.now()}));}catch{}
    departing=true;
    const leave=()=>location.assign(target.href);
    if(!enabled()){leave();return;}
    warp(x,y,false);
    animate(editor,[{opacity:1},{opacity:.25,transform:"perspective(950px) translateZ(110px)"}],245);
    setTimeout(leave,190);
  });
  window.addEventListener("pageshow",()=>departing=false);
  function arrive(){
    let trip;
    try{trip=JSON.parse(sessionStorage.getItem(transfer));sessionStorage.removeItem(transfer);}catch{}
    if(!trip||trip.to!==location.href||trip.user!==meta.user||trip.version!==meta.generation||Date.now()-trip.stamp>12000)return;
    if(trip.from){
      const from=new URL(trip.from,location.origin);
      if(!sameSnapshot(from))return;
      const link=select(route,"a");
      link.href=from.href;
      select(link,"span").textContent="返回 "+from.searchParams.get("path")+" · "+from.hash.slice(1);
      route.hidden=false;
      select(route,"button").onclick=()=>route.hidden=true;
    }
    requestAnimationFrame(()=>{
      const row=document.getElementById(location.hash.slice(1));
      if(!row)return;
      const r=row.getBoundingClientRect();
      warp(.4,Math.max(0,Math.min(1,r.top/innerHeight)),true);
      animate(row,[{boxShadow:"inset 0 0 44px #97f3fb95"},{boxShadow:"none"}],900);
    });
  }
  arrive();
  function followHash(){
    if(location.hash==="#calls"&&localFunctions.length)open(defaultFocus());
    else if(dialog.open)dialog.close();
  }
  window.addEventListener("hashchange",followHash);
  followHash();
})();
