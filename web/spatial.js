const orbitWorkspace=(()=>{
  const main=document.querySelector(".repo-workspace");
  if(!main)return;
  const meta=main.dataset;
  const {enabled,animate}=orbitMotion;
  function url(values){
    const u=new URL(location.pathname,location.origin);
    for(const [k,v] of Object.entries(values))if(v)u.searchParams.set(k,v);
    return u;
  }
  async function data(view,values,signal){
    const response=await fetch(url({view,user:meta.user,version:meta.generation,...values}),
      {signal,credentials:"same-origin",cache:"no-store",redirect:"error"});
    if(!response.ok)throw Object.assign(new Error("无法读取仓库"),{status:response.status});
    return response.json();
  }
  // The tour has its own live status and never reloads a scene mid-playback.
  if(main.classList.contains("tour"))return {meta,url,data};
  // Use the actual clicked file's bounds, including when the source page
  // scrolls. Only transfer geometry to the exact next URL in this tab.
  const transit="orbit.origin";
  document.addEventListener("click",event=>{
    const link=event.target.closest(".star-nodes a,.directory-layout .file-list a,.tree-list a,.graph-node");
    if(!link||!enabled()||event.button!==0||event.ctrlKey||event.metaKey||event.shiftKey||event.altKey)return;
    const r=link.getBoundingClientRect();
    try{sessionStorage.setItem(transit,JSON.stringify({to:link.href,x:r.left+r.width/2,y:r.top+r.height/2,stamp:Date.now()}));}catch{}
  });
  try{
    const last=JSON.parse(sessionStorage.getItem(transit));
    sessionStorage.removeItem(transit);
    if(last?.to===location.href && Date.now()-last.stamp<4000){
      const target=main.querySelector(".editor,.directory-layout,.commit-detail");
      if(target){
        const box=target.getBoundingClientRect();
        const origin=(last.x-box.left)+"px "+(last.y-box.top)+"px";
        animate(target,[{transformOrigin:origin,opacity:.15,transform:"perspective(1500px) scale(.45) translateZ(-160px)"},{transformOrigin:origin,opacity:1,transform:"none"}],600);
      }
    }
  }catch{}
  for(const button of document.querySelectorAll(".journey-open,.clone-menu > summary,.run-reel,.play-patch,.end-review")){
    button.addEventListener("pointermove",event=>{
      if(!enabled() || event.pointerType!=="mouse")return;
      const r=button.getBoundingClientRect();
      button.style.translate=((event.clientX-r.left)/r.width-.5)*8+"px "+((event.clientY-r.top)/r.height-.5)*7+"px";
    });
    const reset=()=>{button.style.translate="";};
    button.addEventListener("pointerleave",reset);
    document.addEventListener("orbit:motion",reset);
  }
  document.addEventListener("pointermove",e=>{
    if(!enabled()||e.pointerType!=="mouse")return;
    const x=e.clientX/innerWidth-.5,y=e.clientY/innerHeight-.5;
    const image=document.querySelector("body > .space");
    if(!image || document.querySelector("dialog[open]"))return;
    image.style.setProperty("--px",x*16+"px");
    image.style.setProperty("--py",y*10+"px");
  },{passive:true});

  // Never silently advance a permalink, file or paginated snapshot.
  const fixed=new URL(location.href).searchParams.has("path")||meta.fixed==="true"||new URL(location.href).searchParams.has("page")||
    !!main.querySelector(".editor,.commit-detail,.repo-find input[name=q][value]:not([value=''])");
  const note=main.querySelector(".update-note");
  const flashKey="orbit.push."+meta.user+":"+meta.generation+":"+location.pathname;
  const branch=meta.branch||"";
  let previous=meta.watch||"",refs=meta.refs||"",pending,stopped=false;
  function busy(){
    return document.hidden||document.querySelector("dialog[open],details.branch-menu[open],details.clone-menu[open],details.archive-menu[open],.fullscreen")||
      document.querySelector(".repo-find input[type=search]")?.value||document.activeElement.matches("input,textarea,select")||
      !getSelection().isCollapsed;
  }
  function showChange(state){
    const short=state.OID.slice(0,8);
    note.textContent="分支已更新 · "+short;
    note.hidden=false;
    const changed=new Set((state.Changed||[]).map(path=>path.split("/")[0]));
    for(const link of main.querySelectorAll(".directory-layout .file-list a,.star-nodes a")){
      if(changed.has(link.querySelector(".entry-name").textContent))link.classList.add("just-pushed");
    }
    main.querySelector(".snapshot-strip,.history-row")?.classList.add("just-pushed");
    for(const node of main.querySelectorAll(".graph-node")){
      if(node.dataset.id===state.OID)node.classList.add("fresh");
    }
    document.dispatchEvent(new Event("orbit:push"));
    setTimeout(()=>{note.hidden=true;main.querySelectorAll(".just-pushed").forEach(el=>el.classList.remove("just-pushed"));},5400);
  }
  async function check(){
    if(pending||stopped||document.hidden)return;
    pending=new AbortController();
    try{
      const change=await data("tip",{branch,from:previous},pending.signal);
      if(change.OID===previous && (!refs||refs===change.Refs))return;
      if(!change.OID&&!previous)return;
      if(fixed||busy()||!change.OID){
        const link=document.createElement("a");
        link.href=url({branch:change.OID?branch:""});
        link.textContent=change.OID?"查看最新快照 ↗":"查看仓库 ↗";
        note.replaceChildren("分支已更新  ",link);note.hidden=false;
        if(fixed||!change.OID)stopped=true;
        return;
      }
      stopped=true;
      // Leave only revision IDs across navigation. Recheck access and query
      // the changed paths on the destination before decorating any entry.
      try{sessionStorage.setItem(flashKey,JSON.stringify({from:previous,to:change.OID,branch,stamp:Date.now()}));}catch{}
      location.reload();
    }catch(error){
      if([403,404,409].includes(error.status))stopped=true;
    }finally{pending=null;}
  }
  try{
    const latest=JSON.parse(sessionStorage.getItem(flashKey));
    sessionStorage.removeItem(flashKey);
    if(latest&&latest.to===meta.oid&&(!latest.branch||latest.branch===branch)&&Date.now()-latest.stamp<15000){
      data("tip",{branch,from:latest.from}).then(tip=>{if(tip.OID===meta.oid)showChange(tip);}).catch(()=>{});
    }
  }catch{}
  if(!meta.oid||branch&&meta.watch){
    let timer;
    function schedule(){
      clearInterval(timer);
      if(!document.hidden&&!stopped)timer=setInterval(check,2700);
    }
    document.addEventListener("visibilitychange",()=>{schedule();if(!document.hidden)check();});
    window.addEventListener("pagehide",()=>{clearInterval(timer);pending?.abort();});
    window.addEventListener("pageshow",schedule);
    schedule();
  }
  return {meta,url,data};
})();
