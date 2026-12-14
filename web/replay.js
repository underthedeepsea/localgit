// A replay is built from the rendered patch, not reconstructed file contents.
// Keep the original diff and all comment, navigation and copy targets intact.
(() => {
  const dialog=document.querySelector(".review-player:not(.journey)");
  if (!dialog) return;
  const {animate,enabled}=orbitMotion;
  const one=selector=>dialog.querySelector(selector);
  const panels=[...document.querySelectorAll(".diff-panel")];
  const files=[],steps=[],hunks=[];
  let added=0,removed=0;
  for (const panel of panels) {
    const table=panel.querySelector(".diff-lines");
    if (!table) continue;
    const name=panel.dataset.path;
    const file={name,panel,table,first:steps.length,plus:0,minus:0,blocks:[]};
    for (const body of table.tBodies) {
      const rows=[...body.rows].filter(row=>row.querySelector(".diff-text > code"));
      const code=row=>row.querySelector(".diff-text > code");
      const changes=rows.filter(row=>row.matches(".diff-added,.diff-removed"));
      if (!changes.length) continue;
      const heading=body.querySelector(".hunk-line code").textContent.split("@@").slice(2).join("@@").trim();
      const hunk={first:steps.length,index:hunks.length,heading,size:changes.length};
      hunks.push(hunk);
      file.blocks.push(hunk);
      for(const row of changes) {
        const plus=row.classList.contains("diff-added");
        if(plus){file.plus++;added++;}else{file.minus++;removed++;}
        const line=row.querySelector(plus?".new-number":".old-number").textContent;
        steps.push({file,hunk,plus,line,length:code(row).textContent.length});
      }
      // Reset multi-line lexer state at each gap. Highlight removed lines
      // separately so they cannot start comments in the new revision.
      highlightCode(rows.filter(row=>!row.classList.contains("diff-removed")).map(code),name);
      highlightCode(rows.filter(row=>row.classList.contains("diff-removed")).map(code),name);
    }
    if(steps.length>file.first) files.push(file);
  }
  if (!steps.length) return;

  const count=steps.length;
  for(const total of document.querySelectorAll(".change-total")) {
    const number=document.createElement("strong");
    number.textContent=count;
    const inc=document.createElement("b"),dec=document.createElement("b");
    inc.textContent="+"+added;
    dec.textContent="−"+removed;
    total.append(number,"行变更",inc,dec);
  }
  let sculpt;
  const partial=files.length!==document.querySelectorAll(".changed-files li").length ||
    document.querySelector(".diff-overview-note,.changed-panel .preview-notice");
  for(const label of document.querySelectorAll(".pulse-caption")){
    label.textContent=(partial?"仅已展开的文本 · ":"")+files.length+" 个文件 · "+hunks.length+" 个差异块";
  }
  const card=document.querySelector(".pulse-card");
  card.hidden=false;
  const view=one(".review-viewport");
  const play=one(".run-reel");
  const speed=one(".speed");
  const range=one("input[type=range]");
  const strip=one(".filmstrip canvas");
  const blocks=one(".block-nav");
  const next=one(".next-hunk"),prev=one(".prev-hunk");
  range.max=String(count-1);
  const rates=[1,2,4,.5];
  let position=0, rate=0, timer=0, playing=false, currentFile=null, activeRow=null, rows=[];
  let currentBlock=null;
  const stepName=step=>(step.plus?"新增":"删除")+" · "+(step.plus?"新版":"旧版")+" L"+step.line;
  function plot() {
    const ctx=strip.getContext("2d");
    if (!ctx || !strip.clientWidth) return;
    const dpr=Math.min(2,devicePixelRatio||1),w=strip.clientWidth,h=strip.clientHeight;
    strip.width=Math.round(w*dpr);
    strip.height=Math.round(h*dpr);
    ctx.scale(dpr,dpr);
    // Align the ends of the waveform with the thumb centre, including for
    // a patch that contains just one row.
    const spacing=(w-6)/Math.max(count-1,1);
    const bar=Math.min(6,Math.max(1,spacing*.58));
    ctx.lineCap="round";
    ctx.lineWidth=bar;
    steps.forEach((s,i)=>{
      const x=3+i*spacing;
      const height=1+Math.min(1,s.length/64)*(h/2-6);
      ctx.strokeStyle=s.plus?"#92dfc5":"#ff899e";
      ctx.beginPath();
      ctx.moveTo(x,h/2);
      ctx.lineTo(x,h/2+(s.plus?-height:height));
      ctx.stroke();
    });
  }
  const label=one(".scrub-label");
  range.addEventListener("pointermove",event=>{
    const box=range.getBoundingClientRect();
    const fraction=Math.max(0,Math.min(1,(event.clientX-box.left-3)/(box.width-6)));
    const step=steps[Math.round(fraction*(count-1))];
    label.textContent=step.file.name+"  "+(step.plus?"+":"−")+" L"+step.line;
    label.hidden=false;
    const half=label.offsetWidth/2;
    label.style.left=Math.max(half,Math.min(box.width-half,fraction*box.width))+"px";
  });
  range.addEventListener("pointerleave",()=>{label.hidden=true;});
  new ResizeObserver(plot).observe(strip);
  function updateTransport() {
    play.dataset.running=String(playing);
    const action=playing?"暂停":position===count-1?"重新播放":"播放";
    play.title=action+" (空格)";
    play.setAttribute("aria-label",action);
    const step=steps[position];
    const state=playing?"播放中":position===count-1?"回放结束":"已暂停";
    one(".review-state").textContent=state+"  ·  第 "+(step.hunk.index+1)+" / "+hunks.length+" 块";
    one(".review-counter").textContent=(position+1)+" / "+count+" 行";
    range.value=String(position);
    range.setAttribute("aria-valuetext",step.file.name+" "+stepName(step));
    const progress=position/Math.max(count-1,1);
    strip.style.setProperty("--played",progress*100+"%");
    sculpt?.(progress,!step.plus);
    next.disabled=step.hunk.index===hunks.length-1;
    prev.disabled=position===0;
  }
  function pause() {
    clearTimeout(timer);playing=false;
    updateTransport();
  }
  function advance() {
    clearTimeout(timer);
    if(!playing)return;
    if(position===count-1){pause();return;}
    const step=steps[position];
    const delay=190+Math.min(155,step.length*3)+(step.hunk.first===position?560:0);
    timer=setTimeout(()=>{show(position+1);advance();},delay/rates[rate]);
  }
  function toggle() {
    if(playing){pause();return;}
    if(position===count-1)show(0);
    playing=true;updateTransport();advance();
  }
  // Move the table by the distance just scrolled. Each new step continues
  // from its on-screen position, even when a 4× step interrupts the last.
  function centerLine(switched) {
    const table=view.firstElementChild;
    const before=table.getBoundingClientRect().top;
    for(const animation of table.getAnimations())animation.cancel();
    const offset=activeRow.offsetTop+table.offsetTop;
    view.scrollTop=offset-(view.clientHeight-activeRow.offsetHeight)/2;
    const dy=before-table.getBoundingClientRect().top;
    const distance=Math.min(view.clientHeight*.42,Math.abs(dy));
    if(switched) {
      animate(table,[{opacity:.22,transform:"translate3d(0,24px,0)"},{opacity:1,transform:"none"}],440);
    } else if(distance>1) {
      animate(table,[{transform:"translate3d(0,"+Math.sign(dy)*distance+"px,0)"},{transform:"none"}],
        playing?Math.max(105,300/rates[rate]):340);
    }
  }
  new ResizeObserver(()=>{if(dialog.open && activeRow)centerLine(false);}).observe(view);
  view.addEventListener("wheel",()=>{if(playing)pause();},{passive:true});
  view.addEventListener("touchstart",()=>{if(playing)pause();},{passive:true});
  view.addEventListener("click",event=>{
    const row=event.target.closest("tr.diff-added,tr.diff-removed");
    if(row && window.getSelection().isCollapsed) jump(currentFile.first+rows.indexOf(row));
  });
  function renderBlocks(file) {
    const list=one(".block-index");
    list.replaceChildren();
    for(const block of file.blocks) {
      const step=steps[block.first];
      const button=document.createElement("button");
      button.type="button";
      const label=document.createElement("span");
      const line=(step.plus?"L":"旧 L")+step.line;
      label.textContent=block.heading || block.size+" 行变更";
      const number=document.createElement("code");
      number.textContent=line;
      button.title=line+" · "+label.textContent;
      button.append(number,label);
      button.onclick=()=>{blocks.open=false;jump(block.first);blocks.querySelector("summary").focus();};
      block.button=button;
      list.append(button);
    }
  }
  function show(i) {
    position=Math.max(0,Math.min(i,count-1));
    const step=steps[position], file=step.file;
    const switched=file!==currentFile;
    if(switched) {
      currentFile=file;
      const table=file.table.cloneNode(true);
      for(const n of table.querySelectorAll(".inline-review,.review-line")) n.remove();
      rows=[...table.querySelectorAll("tr.diff-added,tr.diff-removed")];
      view.replaceChildren(table);
      view.scrollLeft=0;
      one(".project-file strong").textContent=file.name;
      one(".review-index [aria-current]")?.removeAttribute("aria-current");
      file.button.setAttribute("aria-current","true");
      renderBlocks(file);
      file.button.scrollIntoView({block:"nearest",inline:"nearest"});
      blocks.open=false;
    }
    if (currentBlock!==step.hunk) {
      currentBlock?.button.removeAttribute("aria-current");
      currentBlock=step.hunk;
      currentBlock.button.setAttribute("aria-current","true");
    }
    activeRow?.classList.remove("active-change");
    activeRow=rows[position-file.first];
    activeRow.classList.add("active-change");
    dialog.dataset.change=step.plus?"add":"remove";
    one(".review-position").textContent=stepName(step);
    centerLine(switched);
    updateTransport();
  }
  function jump(i) {pause();show(i);}
  function shiftHunk(direction) {
    const n=steps[position].hunk.index+direction;
    if(n>=0&&n<hunks.length)jump(hunks[n].first);
    else if(n<0)jump(0);
  }
  function open(i,autoplay=true) {
    pause();
    currentFile=currentBlock=null;
    if(!dialog.open)dialog.showModal();
    if(!sculpt)sculpt=orbitPrism(one(".prism"));
    show(i);plot();play.focus({preventScroll:true});
    if(autoplay&&enabled()&&position<count-1&&!document.hidden)toggle();
  }
  blocks.addEventListener("toggle",()=>{if(blocks.open)pause();});
  dialog.addEventListener("click",e=>{if(!blocks.contains(e.target))blocks.open=false;});
  dialog.addEventListener("cancel",e=>{
    if(blocks.open){e.preventDefault();blocks.open=false;blocks.querySelector("summary").focus();}
  });
  range.addEventListener("input",()=>jump(range.valueAsNumber));
  play.onclick=toggle;
  speed.onclick=()=>{
    rate=(rate+1)%rates.length;speed.textContent=rates[rate]+"×";advance();
  };
  prev.onclick=()=>shiftHunk(-1);
  next.onclick=()=>shiftHunk(1);
  one(".end-review").onclick=()=>dialog.close();
  dialog.addEventListener("close",()=>{
    if(dialog.open)return;
    if(location.hash.startsWith("#replay") && currentFile) {
      history.replaceState(null,"","#"+currentFile.panel.id);
      targetFile();
      currentFile.panel.scrollIntoView({block:"start"});
    }
    label.hidden=true;blocks.open=false;
    pause();view.replaceChildren();currentFile=currentBlock=activeRow=null;rows=[];
  });
  dialog.addEventListener("keydown",e=>{
    if(e.target===range||e.altKey||e.ctrlKey||e.metaKey)return;
    if(e.key==="ArrowRight"||e.key==="ArrowLeft"){
      e.preventDefault();shiftHunk(e.key==="ArrowRight"?1:-1);
    }else if(e.code==="Space"&&!e.target.closest("button")){e.preventDefault();toggle();}
  });
  document.addEventListener("visibilitychange",()=>{if(document.hidden&&playing)pause();});
  document.addEventListener("orbit:motion",()=>{if(!enabled()&&playing)pause();});
  document.querySelector(".play-patch").onclick=()=>open(0);
  const changes=[...document.querySelectorAll(".changed-files a")];
  for(const file of files){
    const button=document.createElement("button");
    button.type="button";
    const title=document.createElement("span");
    title.textContent=file.name;
    const metrics=document.createElement("span");
    metrics.className="patch-delta";
    const inc=document.createElement("b"),dec=document.createElement("b");
    inc.textContent="+"+file.plus;dec.textContent="−"+file.minus;
    metrics.append(inc,dec);
    const icon=file.panel.querySelector("h3 > .go-icon,h3 > .file-icon");
    if(icon)button.append(icon.cloneNode(true));
    button.append(title,metrics);button.title=file.name;
    file.button=button;
    button.onclick=()=>jump(file.first);
    one(".review-index").append(button);
    const run=file.panel.querySelector(".file-play");
    run.hidden=false;run.onclick=()=>open(file.first);
    const link=changes.find(el=>el.hash==="#"+file.panel.id);
    if (link) {
      const numbers=metrics.cloneNode(true);
      numbers.setAttribute("aria-hidden","true");
      link.append(numbers);
    }
  }
  function targetFile(){
    if(location.hash==="#replay"){open(0);return;}
    const match=/^#replay-([1-9]\d*)-([LD])([1-9]\d*)$/.exec(location.hash);
    if(match) {
      const index=steps.findIndex(s=>s.file.panel.id==="file-"+match[1] &&
        s.plus===(match[2]==="L") && s.line===match[3]);
      if(index!==-1){open(index,false);return;}
    }
    if(dialog.open)dialog.close();
    for (const link of changes) link.classList.toggle("viewing",link.hash===location.hash);
    const active=files.find(f=>"#"+f.panel.id===location.hash);
    if(active) orbitMotion.cascade(active.table.querySelectorAll(".diff-added,.diff-removed"));
  }
  window.addEventListener("hashchange",targetFile);
  targetFile();
  const observer=new IntersectionObserver(entries=>{
    for(const entry of entries)if(entry.isIntersecting){
      observer.unobserve(entry.target);
      const delta=entry.target.querySelectorAll(".diff-added,.diff-removed");
      orbitMotion.cascade(delta);
      entry.target.classList.add("in-range");
    }
  });
  files.forEach(file=>observer.observe(file.panel));
})();
