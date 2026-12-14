// Shared line renderer for interactive file history and the guided tour.
function projectVersion(win,path,frame) {
  const {enabled,animate}=orbitMotion;
    const lines=frame.Lines||[],removed=new Set(frame.Removed||[]),added=new Set(frame.Added||[]);
    const old=[...win.querySelectorAll(".edition-line")];
    const box=win.getBoundingClientRect();
    const visible=new Map();
    for(const el of old){
      if(el.offsetTop>win.scrollTop+win.clientHeight)break;
      if(el.offsetTop+el.offsetHeight>=win.scrollTop)visible.set(el,el.getBoundingClientRect().top-box.top);
    }
    const content=document.createDocumentFragment(),rows=[],anchors=[];
    const animateRows=enabled() && added.size<400;
    let prior=0;
    for(const [i,line] of lines.entries()){
      const el=document.createElement("div"),code=document.createElement("code");
      el.className="edition-line";el.dataset.line=i+1;
      code.textContent=line;el.append(code);
      content.append(el);rows.push(el);
      if(added.has(i+1))el.classList.add(animateRows?"born":"born-static");
      else{
        while(removed.has(prior+1))prior++;
        if(visible.has(old[prior]))anchors.push([el,visible.get(old[prior])]);
        prior++;
      }
    }
    highlightCode(rows.map(row=>row.firstChild),path);
    win.replaceChildren(content);
    // Anchor on the largest continuous edit rather than an isolated import.
    let first=0,run=0,best=0,previous=-1;
    for(const line of (added.size?added:removed)){
      run=previous===line-1?run+1:1;
      if(run>best){first=line-run+1;best=run;}
      previous=line;
    }
    if(first&&rows.length){
      const target=rows[Math.min(first-1,rows.length-1)];
      if(target.offsetTop<win.scrollTop||target.offsetTop>win.scrollTop+win.clientHeight*.72||!old.length)
        win.scrollTop=target.offsetTop-win.clientHeight*(best>12?.14:.28);
    }else if(!old.length)win.scrollTop=0;
    if(!rows.length)win.textContent=frame.Notice||"此版本中没有可显示的行。";
    // Preserve matching lines, moving only their changed positions. Outgoing
    // code is non-interactive and is removed after the short depth fade.
    for(const [el,top] of anchors){
      const distance=top-(el.offsetTop-win.scrollTop);
      if(Math.abs(distance)>1)animate(el,[{transform:"translateY("+distance+"px)"},{transform:"none"}],600);
    }
    for(const [el,top] of visible){
      if(!removed.has(Number(el.dataset.line))||!enabled())continue;
      el.className="retired";el.setAttribute("aria-hidden","true");el.style.top=top+win.scrollTop+"px";
      win.append(el);
      animate(el,[{opacity:.85,transform:"none"},{opacity:0,transform:"perspective(500px) translateZ(-120px) translateX(40px)"}],440);
      setTimeout(()=>el.remove(),440);
    }
    return {rows,added,removed};
}

(()=>{
  const modal=document.querySelector(".journey");
  if(!modal)return;
  const {meta,url,data}=orbitWorkspace,{enabled,animate}=orbitMotion;
  const one=s=>modal.querySelector(s);
  const path=meta.travel, win=one(".travel-window"), note=one(".travel-note");
  const back=one(".earlier"),forward=one(".later"),play=one(".run-reel"),slider=one("input");
  const openButton=document.querySelector(".journey-open");
  let timeline=[],current=-1,desired=-1,sculpt,playing=false,timer,job,limited=false;
  function sync(){
    const n=timeline.length;
    back.disabled=desired<=0;
    forward.disabled=desired<0||desired>=n-1;
    play.disabled=slider.disabled=n<2;
    play.dataset.running=String(playing);
    play.setAttribute("aria-label",playing?"暂停版本":"播放版本");
    one(".travel-state").textContent=playing?"版本演变中":limited?"最近 40 个版本":n===1?"只有一个版本":"文件版本";
    one(".travel-counter").textContent=n?(desired+1)+" / "+n:"";
    slider.value=String(Math.max(0,desired));
    slider.setAttribute("aria-valuetext",timeline[desired]?.Subject||"");
    one(".travel-bar").style.setProperty("--at",(n<2?0:100*desired/(n-1))+"%");
  }
  function pause(){playing=false;clearTimeout(timer);sync();}
  function project(frame,index){
    const entry=timeline[index];
    const {rows:lines,added,removed}=projectVersion(win,path,frame);
    const delta=one(".travel-delta");
    delta.replaceChildren();
    if(current>=0 && !frame.Unavailable){
      for(const n of ["+"+added.size,"−"+removed.size]){
        const b=document.createElement("b");b.textContent=n;delta.append(b);
      }
      delta.title="与刚才显示的版本比较";
    }
    one(".review-revision code").textContent=entry.Short;
    one(".edition-link").textContent=entry.Short+" ↗";
    one(".edition-link").href=url({view:"commit",rev:entry.OID,branch:meta.branch});
    one("time").textContent=entry.Date.slice(0,10);
    one(".edition-subject").textContent=entry.Subject;
    one(".edition-by").textContent=entry.Author;
    const link=one(".travel-source");
    link.href=url({path,rev:entry.OID,branch:meta.branch});
    link.hidden=!lines.length;
    sculpt(index/Math.max(1,timeline.length-1),removed.size>added.size,Math.min(1.3,(removed.size+added.size)/18));
    current=index;note.textContent="";sync();
  }
  function fail(error){
    if(error.name==="AbortError")return;
    pause();
    note.textContent="版本读取失败，请关闭后重新打开。";
  }
  async function seek(index,automatic=false){
    if(index<0||index>=timeline.length)return;
    if(!automatic)pause();
    clearTimeout(timer);job?.abort();desired=index;sync();
    if(index!==current){
      const token=job=new AbortController();
      note.textContent="正在加载版本…";
      try{
        const frame=await data("frame",{path,rev:timeline[index].OID,from:timeline[current]?.OID},token.signal);
        if(token!==job||!modal.open)return;
        project(frame,index);
      }catch(err){if(token===job)fail(err);return;}
    }else note.textContent="";
    if(!playing)return;
    if(index===timeline.length-1){pause();return;}
    timer=setTimeout(()=>seek(index+1,true),2200);
  }
  async function open(){
    if(modal.open)return;
    modal.showModal();
    if(!sculpt)sculpt=orbitPrism(one(".prism"));
    current=desired=-1;timeline=[];limited=false;sync();
    one(".travel-source").hidden=true;
    for(const field of modal.querySelectorAll(".edition-link,.edition-subject,.edition-by,time,.travel-delta,.travel-bar div,.review-revision code"))field.replaceChildren();
    win.replaceChildren();note.textContent="正在读取文件历史…";
    const token=job=new AbortController();
    try{
      const result=await data("journey",{rev:meta.oid,path},token.signal);
      if(token!==job||!modal.open)return;
      if(!result?.length){note.textContent="此路径没有可显示的版本。";return;}
      limited=result.length>40;
      timeline=result.slice(0,40).reverse();slider.max=timeline.length-1;
      one(".travel-bar div").replaceChildren(...timeline.map(()=>document.createElement("i")));
      playing=enabled()&&timeline.length>1&&!document.hidden;
      await seek(playing?0:timeline.length-1,true);
    }catch(err){if(token===job)fail(err);}
  }
  openButton.hidden=false;openButton.onclick=open;
  back.onclick=()=>seek(desired-1);forward.onclick=()=>seek(desired+1);
  slider.oninput=()=>seek(slider.valueAsNumber);
  play.onclick=()=>{if(playing)pause();else{playing=true;seek(current===timeline.length-1?0:Math.max(0,current),true);}};
  modal.addEventListener("keydown",e=>{
    if(e.target===slider||e.ctrlKey||e.altKey||e.metaKey)return;
    if(e.key==="ArrowLeft"||e.key==="ArrowRight"){
      e.preventDefault();seek(desired+(e.key==="ArrowRight"?1:-1));
    }
  });
  for(const event of ["wheel","touchstart"])win.addEventListener(event,pause,{passive:true});
  document.addEventListener("visibilitychange",()=>{if(document.hidden)pause();});
  document.addEventListener("orbit:motion",()=>{if(!enabled())pause();});
  one(".end-review").onclick=()=>modal.close();
  modal.addEventListener("close",()=>{
    pause();job?.abort();job=null;
    if(location.hash==="#journey")history.replaceState(null,"",location.pathname+location.search);
  });
  window.addEventListener("hashchange",()=>{if(location.hash==="#journey")open();else if(modal.open)modal.close();});
  if(location.hash==="#journey")open();
})();
