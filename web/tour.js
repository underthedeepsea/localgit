// One clock owns the tour. Seeking, switching chapters and backgrounding the
// tab never leave the previous chapter running or a stale branch check pending.
(()=>{
  const {meta,url,data}=orbitWorkspace;
  const {enabled,animate,cascade,svg}=orbitMotion;
  const root=document.querySelector(".tour");
  const one=s=>root.querySelector(s);
  const shots=[...root.querySelectorAll("[data-shot]")];
  const nav=one(".tour-dock nav"),queue=one(".tour-actions select");
  const [prev,play,next]=one(".transport").querySelectorAll("button");
  const start=one(".start-tour"),speed=one(".tour-speed"),glass=one(".prism");
  const sculpt=orbitPrism(glass);
  const payload=selector=>one(selector)?JSON.parse(one(selector).textContent):null;
  const latest=payload("#tour-new"),earlier=payload("#tour-old");
  const rates=[1,1.5,2,.5];
  let scene=-1,elapsed=0,rate=Math.max(0,rates.indexOf(Number(new URL(location.href).searchParams.get("speed")))),running=false,finished=false,last=0,frame=0,check;
  speed.textContent=rates[rate]+"×";
  one("[data-shot=intro]").classList.toggle("long-name",one("h1").textContent.length>10);
  const controls=shots.map((shot,index)=>{
    const button=document.createElement("button");
    button.type="button";button.textContent=shot.getAttribute("aria-label");
    button.onclick=()=>go(index,false);
    button.append(document.createElement("i"));
    nav.append(button);
    return button;
  });

  function center(box,row,smooth=false){
    if(!row)return;
    const here=row.getBoundingClientRect(),screen=box.getBoundingClientRect();
    box.scrollTo({top:box.scrollTop+here.top-screen.top-(screen.height-here.height)/2,
      behavior:smooth&&enabled()?"smooth":"instant"});
  }
  function linkSource(panel){
    const box=panel.querySelector(".travel-window");
    const {rows}=projectVersion(box,meta.travel,{Lines:latest.Lines});
    const tokens=new Map();
    for(const node of box.querySelectorAll(".syntax-function,.syntax-object,.syntax-type")){
      if(!tokens.has(node.textContent))tokens.set(node.textContent,[]);
      tokens.get(node.textContent).push(node);
    }
    const candidates=[...tokens.values()].filter(h=>h.length>1&&h.length<=50);
    candidates.sort((a,b)=>Number(b[0].matches(".syntax-function"))-Number(a[0].matches(".syntax-function"))||b.length-a.length);
    const caption=panel.querySelector(".token-summary");
    const arcs=svg("svg",{class:"tour-arcs","aria-hidden":"true"},box);
    function highlight(nodes){
      for(const node of box.querySelectorAll(".token-hit"))node.classList.remove("token-hit");
      arcs.replaceChildren();
      if(!nodes)return;
      caption.textContent=nodes[0].textContent+" · "+nodes.length+" 处同名位置";
      for(const n of nodes)n.classList.add("token-hit");
      const head=nodes[0];
      const x=head.offsetLeft+head.offsetWidth+10,y=head.offsetTop+head.offsetHeight/2;
      for(const token of nodes.slice(1,10)){
        const x2=token.offsetLeft+token.offsetWidth+10,y2=token.offsetTop+token.offsetHeight/2;
        const bend=Math.min(box.clientWidth-12,Math.max(x,x2)+120);
        if(bend<=Math.max(x,x2))continue;
        svg("path",{d:"M"+x+" "+y+" C"+bend+" "+y+" "+bend+" "+y2+" "+x2+" "+y2,pathLength:1},arcs);
      }
    }
    arcs.setAttribute("width",box.clientWidth);
    arcs.setAttribute("height",box.scrollHeight);
    const focus=candidates[0];
    center(box,focus?.[0]||rows[(latest.Added?.[0]||1)-1]);
    highlight(focus);
    box.onclick=event=>{
      const token=event.target.closest("code span");
      if(token&&tokens.has(token.textContent))highlight(tokens.get(token.textContent));
    };
    cascade(rows.filter(row=>row.offsetTop+row.offsetHeight>box.scrollTop&&row.offsetTop<box.scrollTop+box.clientHeight));
  }

  let edition=-1;
  function version(n){
    if(edition===n)return;
    edition=n;
    const host=one("[data-shot=time]");
    const buttons=host.querySelectorAll("[data-step]");
    buttons.forEach((b,i)=>b.setAttribute("aria-pressed",String(i===n)));
    host.querySelector(".tour-subject").textContent=buttons[n].dataset.label;
    const win=host.querySelector(".travel-window");
    const result=projectVersion(win,meta.travel,n?latest:earlier);
    if(!n&&latest.Removed?.length)center(win,result.rows[latest.Removed[0]-1]);
    sculpt(n ? .76 : .15,false,.95);
  }
  for(const b of root.querySelectorAll("[data-step]")){
    b.onclick=()=>{setPlaying(false);elapsed=Number(b.dataset.step)?3900:0;render();};
  }

  // For long patches sample a neighbourhood of a real addition. The linked
  // commit still has the entire patch plus its normal player and copy tools.
  const diff=one("[data-shot=diff]");
  let focusRows=[],selected;
  if(diff){
    const changes=[...diff.querySelectorAll("tr.diff-added,tr.diff-removed")];
    const codes=diff.querySelectorAll(".diff-text code");
    highlightCode(codes,meta.travel);
    let best=-1,weight=-1;
    for(const [i,row] of changes.entries()){
      const code=row.querySelector("code").textContent;
      const score=(row.matches(".diff-added")?2:0)+(/\w+\.\w+\(\)/.test(code)?6:0)+
        (/\w+\(/.test(code)?2:0)+(code.trim().length>4?1:0);
      if(score>weight){weight=score;best=i;}
    }
    const target=Math.min(changes.length-1,Math.max(Math.min(10,changes.length-1),best));
    focusRows=changes.slice(Math.max(0,target-15),target+1);
  }
  function focusDiff(t){
    const row=focusRows[Math.min(focusRows.length-1,Math.floor(t*1.26*focusRows.length))];
    if(!row||row===selected)return;
    const moving=!!selected;
    selected?.classList.remove("spot");
    selected=row;row.classList.add("spot");
    center(diff.querySelector(".diff-scroll"),row,moving);
    sculpt(.32+t*.57,row.classList.contains("diff-removed"));
  }

  const status=one(".live-state");
  async function checkTip(){
    if(!meta.branch){status.textContent="固定快照 · "+meta.oid.slice(0,8);return;}
    const job=check=new AbortController();
    status.textContent="正在核对分支…";
    try{
      const tip=await data("tip",{branch:meta.branch,from:meta.oid},job.signal);
      if(job!==check)return;
      if(tip.OID===meta.oid){
        status.textContent=meta.branch+" · 已与当前分支核对一致";
      }else{
        const link=document.createElement("a");
        link.href=url({branch:meta.branch});
        link.textContent="浏览最新提交 "+tip.OID.slice(0,8)+" ↗";
        status.replaceChildren(link);
        document.dispatchEvent(new Event("orbit:push"));
      }
    }catch{
      if(job===check)status.textContent="无法核对当前分支，仅显示历史快照";
    }
  }

  const duration=()=>Number(shots[scene].dataset.duration);
  function render(){
    const p=Math.min(1,elapsed/duration());
    controls[scene].style.setProperty("--played",p);
    switch(root.dataset.scene){
      case "files":{
        const items=root.querySelectorAll(".tour-files a");
        const active=Math.min(items.length-1,Math.floor(p*items.length));
        items.forEach((item,i)=>item.classList.toggle("lit",i===active));
        sculpt(.15+p*.5);break;
      }
      case "time":version(p>=.39?1:0);break;
      case "diff":focusDiff(p);break;
      case "graph":
        one(".lineage").dispatchEvent(new CustomEvent("orbit:camera",{detail:p}));
        break;
    }
  }
  function decorate(){
    play.dataset.running=String(running);
    play.setAttribute("aria-label",running?"暂停巡览":finished?"重新播放":"播放巡览");
    start.hidden=running;
    prev.disabled=scene===0;
    next.disabled=scene===shots.length-1&&!queue?.value;
    root.classList.toggle("tour-playing",running);
  }
  function setPlaying(value){
    cancelAnimationFrame(frame);
    running=value&&!document.hidden;
    last=performance.now();decorate();
    if(running)frame=requestAnimationFrame(tick);
  }
  function finish(){
    setPlaying(false);
    if(queue?.value){
      const destination=new URL(queue.value,location.origin);
      if(rate!==0)destination.searchParams.set("speed",rates[rate]);
      destination.hash="play";
      location.assign(destination.href);
      return;
    }
    finished=true;decorate();
  }
  function tick(now){
    if(!running)return;
    if(now-last>=30){
      elapsed+=(now-last)*rates[rate];last=now;
      render();
      if(elapsed>=duration()){
        if(scene===shots.length-1)finish();
        else go(scene+1,true);
        return;
      }
    }
    frame=requestAnimationFrame(tick);
  }
  function go(i,auto){
    if(i<0||i>=shots.length)return;
    check?.abort();check=null;
    const before=glass.getBoundingClientRect();
    const shot=shots[i],id=shot.dataset.shot;
    const manual=!auto&&i>0;
    if(!auto && scene>=0)history.replaceState(null,"",location.pathname+location.search+(i?"#"+id:""));
    scene=i;elapsed=manual?Number(shot.dataset.duration)*.8:0;finished=false;
    root.dataset.scene=id;
    shots.forEach((s,j)=>{
      s.hidden=i!==j;
      controls[j].style.setProperty("--played",j<i?1:0);
      if(j===i)controls[j].setAttribute("aria-current","step");
      else controls[j].removeAttribute("aria-current");
    });
    for(const effect of glass.getAnimations())effect.cancel();
    const after=glass.getBoundingClientRect();
    if(before.width&&after.width){
      const dx=before.left-after.left,dy=before.top-after.top;
      animate(glass,[{transform:"translate("+dx+"px,"+dy+"px) scale("+before.width/after.width+")"},
        {transform:"none"}],920);
    }
    sculpt(.17+i*.1,false,.75);
    selected?.classList.remove("spot");selected=null;edition=-1;
    if(id==="source")linkSource(shot);
    if(id==="time")shot.querySelector(".travel-window").replaceChildren();
    if(id==="sync"){
      checkTip();cascade(shot.querySelectorAll(".tour-changes div"));sculpt(.9,false,1.3);
    }
    render();
    animate(shot.querySelector(".shot-copy"),[{opacity:0,transform:"translateY(17px)"},{opacity:1,transform:"none"}],630);
    animate(shot.querySelector(".stage-surface"),[{opacity:0,transform:"perspective(1200px) translateZ(-130px) rotateY(-4deg)"},{opacity:1,transform:"none"}],700);
    setPlaying(auto);
  }
  function toggle(){
    if(finished){go(0,true);return;}
    if(!running&&elapsed===duration()*.8){go(scene,true);return;}
    setPlaying(!running);
  }
  play.onclick=toggle;
  start.onclick=()=>{go(0,true);play.focus({preventScroll:true});};
  prev.onclick=()=>go(scene-1,false);
  next.onclick=()=>{if(scene===shots.length-1)finish();else go(scene+1,false);};
  speed.onclick=()=>{rate=(rate+1)%rates.length;speed.textContent=rates[rate]+"×";};
  if(queue)queue.onchange=decorate;
  for(const surface of root.querySelectorAll(".stage-surface")){
    for(const type of ["pointerdown","wheel","focusin"])surface.addEventListener(type,()=>setPlaying(false),{passive:true});
  }
  const full=one(".tour-full");
  full.hidden=!document.fullscreenEnabled;
  full.onclick=async()=>{
    try{
      if(document.fullscreenElement)await document.exitFullscreen();
      else await root.requestFullscreen();
    }catch{full.hidden=true;}
  };
  document.addEventListener("fullscreenchange",()=>{
    full.title=document.fullscreenElement?"退出全屏":"全屏";
    full.setAttribute("aria-label",full.title);
  });
  document.addEventListener("keydown",e=>{
    if(e.defaultPrevented||e.altKey||e.metaKey||e.ctrlKey||e.target.closest("select"))return;
    if(e.key==="Escape"&&!document.fullscreenElement){location.assign(one(".tour-close").href);return;}
    if(e.code==="Space"&&!e.target.closest("button,a")){e.preventDefault();toggle();}
    if(e.key==="ArrowLeft"||e.key==="ArrowRight"){
      e.preventDefault();go(scene+(e.key==="ArrowLeft"?-1:1),false);
    }
  });
  document.addEventListener("visibilitychange",()=>{if(document.hidden)setPlaying(false);});
  document.addEventListener("orbit:motion",()=>{if(!enabled())setPlaying(false);});
  window.addEventListener("pagehide",()=>{setPlaying(false);check?.abort();});
  one(".tour-dock").hidden=false;
  function openFragment(){
    const initial=shots.findIndex(s=>"#"+s.dataset.shot===location.hash);
    go(Math.max(0,initial),location.hash==="#play"&&enabled());
  }
  window.addEventListener("hashchange",openFragment);
  openFragment();
})();
