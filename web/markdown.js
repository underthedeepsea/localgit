// Enhance server-rendered, escaped markup. No raw Markdown or repo HTML is
// evaluated in the browser, including in the unsaved release preview.
(()=>{
  const one=s=>document.querySelector(s);
  const aliases={javascript:"js",typescript:"ts",shell:"sh",python:"py",ruby:"rb",rust:"rs",golang:"go","c++":"cpp"};
  function enhance(host){
    for(const code of host.querySelectorAll(".md-code pre code")){
      const button=code.closest("figure").querySelector(".md-copy");
      button.hidden=false;
      button.onclick=()=>copyValue(button,code.textContent);
      const lang=code.dataset.lang.toLowerCase();
      if(!lang||code.textContent.length>65000)continue;
      const lines=code.textContent.split("\n");
      const spans=lines.map(text=>{const span=document.createElement("span");span.textContent=text;return span;});
      highlightCode(spans,"sample."+(Object.hasOwn(aliases,lang)?aliases[lang]:lang));
      const fragment=document.createDocumentFragment();
      spans.forEach((span,index)=>{if(index)fragment.append("\n");fragment.append(span);});
      code.replaceChildren(fragment);
    }
    for(const heading of host.querySelectorAll(".md-body :is(h3,h4,h5,h6)[id]")){
      const link=document.createElement("a");
      link.className="heading-anchor";
      link.href="#"+encodeURIComponent(heading.id);
      heading.setAttribute("aria-label",heading.textContent);
      link.setAttribute("aria-label","章节链接");
      heading.append(link);
    }
  }
  enhance(document);

  const outline=document.querySelectorAll(".md-toc");
  for(const toc of outline){
    toc.addEventListener("click",event=>{if(event.target.closest("a"))toc.open=false;});
    toc.addEventListener("toggle",()=>{
      if(toc.open&&toc.querySelector("nav").getBoundingClientRect().bottom>innerHeight)
        toc.closest(".md-toolbar,.release-top").scrollIntoView({block:"start"});
    });
  }
  document.addEventListener("click",event=>{
    for(const toc of outline)if(!toc.contains(event.target))toc.open=false;
  });
  const expand=one(".md-expand");
  function setReading(open){
    one(".directory-layout").classList.toggle("reading",open);
    expand.setAttribute("aria-pressed",String(open));
    expand.title=open?"恢复双栏":"展开阅读";
    expand.setAttribute("aria-label",expand.title);
    expand.closest(".readme-pane").scrollIntoView({block:"start"});
  }
  if(expand){
    expand.hidden=false;
    expand.onclick=()=>setReading(expand.getAttribute("aria-pressed")!=="true");
  }
  document.addEventListener("keydown",event=>{
    if(event.key!=="Escape"||document.querySelector("dialog[open]"))return;
    const open=one(".md-toc[open]");
    if(open){open.open=false;open.querySelector("summary").focus();return;}
    if(expand?.getAttribute("aria-pressed")==="true")setReading(false);
  });

  const mode=one("#markdown-toggle");
  if(mode){
    const preview=one("#file-preview");
    mode.hidden=false;
    function setMode(asDocument){
      if(asDocument && editor.classList.contains("fullscreen"))setFocusMode(false);
      preview.hidden=!asDocument;
      editor.classList.toggle("reading-file",asDocument);
      mode.textContent=asDocument?"查看源码":"预览 Markdown";
      mode.setAttribute("aria-pressed",String(asDocument));
    }
    function follow(){
      const name=location.hash.slice(1);
      setMode(name!=="source"&&!/^L\d+(-L\d+)?$/.test(name));
      if(name.startsWith("readme-heading-")||name.startsWith("readme-code-")){
        try{document.getElementById(decodeURIComponent(name))?.scrollIntoView();}catch{}
      }
    }
    mode.onclick=()=>{
      history.replaceState(null,"",location.pathname+location.search+(preview.hidden?"":"#source"));
      setMode(preview.hidden);
    };
    window.addEventListener("hashchange",follow);
    follow();
  }

  const form=one(".release-compose form");
  if(!form)return;
  const field=one("#release-notes"),panel=one("#release-preview");
  const edit=one("[data-edit]"),preview=one("[data-preview]");
  const tag=one("#release-tag");
  let job;
  one(".md-switch").hidden=false;
  function tab(active){
    job?.abort();job=null;
    edit.setAttribute("aria-pressed",String(!active));
    preview.setAttribute("aria-pressed",String(active));
    field.hidden=active;panel.hidden=!active;
  }
  edit.onclick=()=>{tab(false);field.focus();};
  async function show(){
    tab(true);
    if(!field.value.trim()){panel.textContent="填写发布说明后可以预览。";return;}
    panel.textContent="正在生成预览…";
    const request=job=new AbortController();
    try{
      const body=new URLSearchParams(new FormData(form));
      const response=await fetch(form.dataset.previewUrl,{method:"POST",body,signal:request.signal,redirect:"error"});
      const content=await response.text();
      if(request!==job)return;
      if(!response.ok||response.headers.get("X-Orbit-Preview")!=="markdown"){
        panel.textContent=response.status===400&&content.length<150?content:"无法生成预览。请检查登录状态和仓库权限。";
        return;
      }
      const doc=new DOMParser().parseFromString(content,"text/html");
      const article=doc.body.querySelector(".md-body");
      if(!article)throw new Error("missing preview");
      panel.replaceChildren(article);enhance(panel);
    }catch{
      if(job===request)panel.textContent="预览暂时不可用，请切回编辑后重试。";
    }
  }
  preview.onclick=show;
  tag.onchange=()=>{if(!panel.hidden)show();};
  one("#release-title").onchange=()=>{if(!panel.hidden)show();};
})();
