// Only decorate text nodes. Copying always uses the original Git payload.
const source = document.getElementById("repo-source");
const rows = Array.from(source.querySelectorAll(".source-text"));
const symbols = JSON.parse(document.getElementById("source-symbols")?.textContent || "null");
function sourceBlocks() {
  if(symbols)return symbols.Blocks || [];
  const blocks=[];
  const pattern=/^\s*(?:(?:export|default|async|pub|public|static|private)\s+)*(?:func(?:\s*\([^)]*\))?|def|function|fn|class|type|struct|interface)\s+([\p{L}_$][\p{L}\p{N}_$]*)/u;
  for(const [i,row] of rows.entries()){
    const match=pattern.exec(row.textContent);
    if(match&&row.querySelector(".syntax-keyword"))blocks.push({Name:match[1], Start:i+1, End:i+1});
  }
  return blocks;
}
function buildOutline(blocks) {
  const panel = document.querySelector(".symbols");
  const list = panel.querySelector("ul");
  const definitions = [];
  for(const {Name,Start,End} of blocks) {
    const index=Start-1, row=rows[index];
    const item = document.createElement("li");
    const link = document.createElement("a");
    const number = document.createElement("small");
    const name = document.createElement("span");
    link.href = "#L" + (index + 1);
    number.textContent = index + 1;
    name.textContent = Name;
    link.title = Name+" · "+lineLabel(Start,End);
    link.append(name, number);
    item.append(link);
    list.append(item);
    definitions.push({link, index, row:row.parentElement});
  }
  panel.hidden = !list.childElementCount;
  if (!definitions.length) return;
  let current, pending = false;
  function mark(line) {
    const center = source.getBoundingClientRect().top + source.clientHeight / 2;
    let lo=0, hi=definitions.length;
    while (lo<hi) {
      const mid=(lo+hi)>>1;
      const entry=definitions[mid];
      if (line ? entry.index<line : entry.row.getBoundingClientRect().top<=center) lo=mid+1;
      else hi=mid;
    }
    const active=definitions[lo-1]?.link;
    if (current===active) return;
    current?.classList.remove("sighted");
    current=active;
    current?.classList.add("sighted");
  }
  source.addEventListener("scroll", () => {
    if (pending) return;
    pending=true;
    requestAnimationFrame(()=>{ pending=false; mark(); });
  }, {passive:true});
  document.addEventListener("orbit:lines", event=>mark(event.detail.low));
  panel.addEventListener("click", event=>{
    if (event.target.closest("a")) requestAnimationFrame(()=>requestAnimationFrame(()=>orbitMotion.reveal(source.parentElement)));
  });
  mark();
}

function lineLabel(first,last){
  return "L"+first+(first===last?"":"–"+last);
}

function initializeJump(blocks){
  const button=document.querySelector("#jump-code");
  const dialog=document.querySelector(".jump-dialog");
  const input=dialog.querySelector("input");
  const results=dialog.querySelector(".jump-results");
  const counter=dialog.querySelector("footer span");
  let selected;
  function choose(i){
    const options=results.children;
    if(!options.length)return;
    options[selected]?.classList.remove("current");
    selected=(i+options.length)%options.length;
    const option=options[selected];
    option.classList.add("current");
    option.scrollIntoView({block:"nearest"});
    input.setAttribute("aria-activedescendant",option.id);
  }
  function search(){
    const q=input.value.trim().toLowerCase();
    const line=/^[:#]?l?(\d+)(?:\s*[-:]\s*l?(\d+))?$/.exec(q);
    let matches=blocks.filter(item=>item.Name.toLowerCase().includes(q));
    if(line){
      const Start=Number(line[1]),End=Number(line[2]||line[1]);
      matches=Start>=1&&End>=Start&&End<=rows.length?[{Start,End,Name:rows[Start-1].textContent.trim()||"空行"}]:[];
    }
    results.replaceChildren();
    input.removeAttribute("aria-activedescendant");
    counter.textContent=rows.length+" 行 · "+blocks.length+" 个声明";
    if(!matches.length){
      results.textContent=line?"请输入 1 至 "+rows.length+" 之间的有效行号。":q?"未找到声明，可改用行号跳转。":"输入行号或行号范围跳转。";
      return;
    }
    for(const {Name,Start,End} of matches.slice(0,80)){
      const option=document.createElement("button");
      option.id="jump-option-"+results.childElementCount;
      const label=document.createElement("strong");
      label.textContent=Name;
      const range=document.createElement("small");
      range.textContent=lineLabel(Start,End);
      option.append(label,range);
      option.onclick=()=>{
        dialog.close();
        relations.clear();
        jumpTo(Start,End);
        if(!line)relations.at(Start,Name);
      };
      results.append(option);
    }
    if(matches.length>80)counter.textContent="显示前 80 项，请继续输入";
    choose(0);
  }
  function open(){
    dialog.showModal();input.value="";input.focus();search();
    orbitMotion.animate(dialog,[{transform:"translateY(14px) scale(.97)",opacity:.2},{transform:"none",opacity:1}],260);
  }
  button.hidden=false;
  button.onclick=open;
  dialog.querySelector("button").onclick=()=>dialog.close();
  dialog.onclick=e=>{
    if(e.target!==dialog)return;
    const r=dialog.getBoundingClientRect();
    if(e.clientY<r.top||e.clientY>r.bottom||e.clientX<r.left||e.clientX>r.right)dialog.close();
  };
  input.oninput=search;
  input.onkeydown=e=>{
    if(e.isComposing)return;
    if(e.key==="Enter")results.children[selected]?.click();
    if(e.key==="ArrowUp"||e.key==="ArrowDown"){
      e.preventDefault();choose(selected+(e.key==="ArrowDown"?1:-1));
    }
  };
  document.addEventListener("keydown",e=>{
    if(e.key!=="g"||e.ctrlKey||e.metaKey||e.altKey||e.isComposing||e.repeat||document.querySelector("dialog[open]")||
      e.target.closest("input,select,textarea,[contenteditable]")||!button.getClientRects().length)return;
    e.preventDefault();open();
  });
}

// Draw one continuous rail through the gutter, with branches in the space
// under each token. The rail continues to the edge for offscreen references.
function createRail(){
  const {svg}=orbitMotion;
  const layer=svg("svg",{class:"symbol-arcs","aria-hidden":"true"},source.parentElement);
  const defs=svg("defs",{},layer);
  const gradient=svg("linearGradient",{id:"route-spectrum",x1:0,y1:0,x2:0,y2:1,gradientUnits:"userSpaceOnUse"},defs);
  for(const [offset,color] of [["0%","#9e95ff"],["52%","#93caff"],["100%","#69ead9"]])
    svg("stop",{offset,"stop-color":color},gradient);
  const ink=svg("g",{},layer);
  return function draw(hits,active){
    ink.replaceChildren();
    const w=source.clientWidth,h=source.clientHeight;
    if(hits.length<2||!w||!h)return;
    layer.setAttribute("width",w);layer.setAttribute("height",h);
    const bounds=source.getBoundingClientRect();
    const scale=bounds.width/source.offsetWidth;
    if(!scale)return;
    const rail=source.querySelector(".line-number").offsetWidth+7;
    const point=i=>{
      const r=hits[i].getBoundingClientRect();
      return {x:Math.max(rail+5,Math.min(w-4,(r.left-bounds.left)/scale+2)),y:(r.bottom-bounds.top)/scale+2};
    };
    let lo=0,hi=hits.length;
    while(lo<hi){
      const mid=(lo+hi)>>1;
      if(point(mid).y<0)lo=mid+1;else hi=mid;
    }
    const top=lo>0?0:point(0).y;
    const bottom=Math.min(h,point(hits.length-1).y);
    if(top>h||bottom<0)return;
    gradient.setAttribute("y1",top);gradient.setAttribute("y2",bottom+1);
    const paths=[];
    const dots=[];
    const turn=Math.min(14,(bottom-top)/2);
    if(bottom-top>1)paths.push("M"+rail+" "+(top+(top?turn:0))+" V"+(bottom-(bottom<h?turn:0)));
    for(let i=lo;i<hits.length&&i<lo+64;i++){
      const {x,y}=point(i);
      if(y>h)break;
      const dy=y===top?turn:y===bottom?-turn:0;
      const end=rail+Math.min(18,x-rail);
      paths.push("M"+x+" "+y+" H"+end+" Q"+rail+" "+y+" "+rail+" "+(y+dy));
      dots.push({x,y,origin:i===active});
    }
    if(!paths.length)return;
    const d=paths.join(" ");
    for(const role of ["aura","trace","pulse"])svg("path",{class:role,d,pathLength:1,stroke:"url(#route-spectrum)"},ink);
    for(const {x,y,origin} of dots){
      if(origin)svg("circle",{cx:x,cy:y,r:5,class:"port"},ink);
      svg("circle",{cx:x,cy:y,r:origin?2.6:2,class:"pin"},ink);
    }
  };
}

function linkTokens(blocks){
  const selector=".syntax-function,.syntax-type,.syntax-object";
  const words=new Map(),definitions=new Map();
  for(const block of blocks)definitions.set(block.Name,definitions.has(block.Name)?null:block.Start);
  function key(token){
    const dot=token.previousSibling;
    const parent=dot?.previousSibling;
    return (dot?.textContent==="."&&parent?.classList?.contains("syntax-object")?parent.textContent+".":"")+token.textContent;
  }
  for(const token of source.querySelectorAll(selector)){
    const id=key(token);
    if(!words.has(id))words.set(id,[]);
    words.get(id).push(token);
  }
  const targets=symbols?.Targets||{};
  for(const [id,nodes] of words){
    if(nodes.length>1||Object.hasOwn(targets,id)){
      for(const token of nodes){
        token.classList.add("linked-token");
        token.title="查看关联 · "+id;
      }
    }
  }
  const draw=createRail();
  const nav=document.createElement("div");
  nav.className="symbol-nav";
  nav.hidden=true;
  const name=document.createElement("strong"),count=document.createElement("span");
  count.setAttribute("aria-live","polite");
  const go=document.createElement("button"),external=document.createElement("a");
  go.type="button";
  nav.append(name,count,go,external);
  source.parentElement.before(nav);
  let hits=[],active=0,frame=0,definition=-1,from=-1;
  const line=token=>Number(token.closest(".source-line").id.slice(1));
  function schedule(){
    if(!frame&&hits.length)frame=requestAnimationFrame(()=>{frame=0;draw(hits,active);});
  }
  function focus(index,jump){
    if(!hits.length)return;
    hits[active]?.classList.remove("token-origin");
    active=(index+hits.length)%hits.length;
    const token=hits[active];
    token.classList.add("token-origin");
    const here=line(token);
    const atDefinition=active===definition;
    count.textContent=(atDefinition?"定义 · ":hits.length>1?"同名 "+(active+1)+"/"+hits.length+" · ":"")+"L"+here;
    go.hidden=definition<0;
    go.textContent=atDefinition?(from>=0?"返回 L"+line(hits[from]):"查看引用"):"跳到定义";
    if(jump)jumpTo(here);
    schedule();
    orbitMotion.animate(token,[{opacity:.46},{opacity:1}],360);
  }
  function clear(){
    hits.forEach(node=>node.classList.remove("token-hit","token-origin"));
    hits=[];active=0;definition=from=-1;nav.hidden=true;
    draw([],0);
  }
  go.onclick=()=>{
    if(active===definition){focus(from>=0?from:active+1,true);from=-1;}
    else {from=active;focus(definition,true);}
  };
  const arrows=[];
  for(const [label,symbol,handler] of [["上一处同名位置","↑",()=>focus(active-1,true)],["下一处同名位置","↓",()=>focus(active+1,true)],["关闭关联","×",clear]]){
    const button=document.createElement("button");button.type="button";button.title=label;
    button.setAttribute("aria-label",label);button.textContent=symbol;button.onclick=handler;
    if(symbol!=="×")arrows.push(button);
    nav.append(button);
  }
  function show(token){
    clear();
    if(!token)return;
    const id=key(token);
    const target=Object.hasOwn(targets,id)?targets[id]:null;
    const nodes=words.get(id);
    if(!nodes||nodes.length<2&&!target)return;
    hits=nodes;
    name.textContent=id;
    if(definitions.get(id))definition=hits.findIndex(hit=>line(hit)===definitions.get(id));
    for(const node of hits)node.classList.add("token-hit");
    external.hidden=!target;
    if(target){
      external.href=target.URL;
      external.textContent=(target.Candidate?"候选定义":"跳到定义")+" · "+target.File+":"+target.Start;
      external.title=external.textContent;
      external.dataset.origin=line(token);
      external.onclick=()=>{external.dataset.origin=line(hits[active]);};
    }
    for(const button of arrows)button.hidden=hits.length<2;
    nav.hidden=false;
    focus(hits.indexOf(token),false);
    orbitMotion.animate(nav,[{opacity:0},{opacity:1}],250);
  }
  source.addEventListener("click",event=>{
    if(event.shiftKey||!window.getSelection().isCollapsed)return;
    show(event.target.closest(".linked-token"));
  });
  source.addEventListener("scroll",schedule,{passive:true});
  new ResizeObserver(schedule).observe(source);
  new ResizeObserver(schedule).observe(source.querySelector("code"));
  document.addEventListener("orbit:focus",()=>{schedule();setTimeout(schedule,415);});
  window.addEventListener("hashchange",clear);
  return {clear,at:(number,name)=>show([...rows[number-1].querySelectorAll(selector)].find(t=>t.textContent===name))};
}

// A compact overview of the actual file, with a movable viewport.
function initializeMap() {
  const canvas = document.querySelector(".minimap");
  if (rows.length < 30) return;
  const ctx = canvas.getContext("2d");
  if (!ctx) return;
  canvas.hidden = false;
  const lines = rows.map(row => {
    const text = row.textContent.replaceAll("\t", "    ");
    return { indent: text.length - text.trimStart().length, length: text.trim().length,
      kind: row.querySelector("span")?.className };
  });
  const colors = { "syntax-keyword": "#ae9afc", "syntax-string": "#9ece9e",
    "syntax-comment": "#63738d", "syntax-object": "#80c4f5" };
  let scale;
  let selected = null;
  function draw() {
    const width = canvas.clientWidth;
    const height = canvas.clientHeight;
    if (!width || !height) return;
    const ratio = window.devicePixelRatio || 1;
    canvas.width = Math.round(width * ratio);
    canvas.height = Math.round(height * ratio);
    ctx.scale(ratio, ratio);
    scale = Math.min(4, Math.max(1, height - 24) / lines.length);
    const y = 12 + scale * lines.length * source.scrollTop / source.scrollHeight;
    const size = scale * lines.length * source.clientHeight / source.scrollHeight;
    if(selected?.low) {
      ctx.fillStyle="#45fae55c";
      ctx.fillRect(0,12+(selected.low-1)*scale,width,Math.max(2,(selected.high-selected.low+1)*scale));
    }
    ctx.fillStyle = "#afc6ed19";
    ctx.fillRect(0, y, width, size);
    ctx.fillStyle = "#54e7d0a3";
    ctx.fillRect(width - 2, y, 2, size);
    const step = Math.max(1, Math.ceil(1 / scale));
    for (let index = 0; index < lines.length; index += step) {
      const line = lines[index];
      ctx.fillStyle = colors[line.kind] || "#637c94";
      ctx.fillRect(5 + line.indent * .95, 12 + index * scale, line.length * .95, Math.max(.9, scale * .5));
    }
  }
  function jump(event) {
    if (!scale) return;
    const fraction = (event.clientY - canvas.getBoundingClientRect().top - 12) / (scale * lines.length);
    source.scrollTop = fraction * source.scrollHeight - source.clientHeight / 2;
  }
  canvas.addEventListener("pointerdown", event => {
    canvas.setPointerCapture(event.pointerId);
    jump(event);
  });
  canvas.addEventListener("pointermove", event => {
    if (canvas.hasPointerCapture(event.pointerId)) jump(event);
  });
  let pending = false;
  source.addEventListener("scroll", () => {
    if (pending) return;
    pending = true;
    requestAnimationFrame(() => {
      pending = false;
      draw();
    });
  }, {passive:true});
  document.addEventListener("orbit:lines",event=>{selected=event.detail;draw();});
  new ResizeObserver(draw).observe(source);
  new ResizeObserver(draw).observe(source.querySelector("code"));
  draw();
}

highlightCode(rows, source.dataset.file);
const blocks=sourceBlocks();
buildOutline(blocks);
const jumpTo=initializeLineLinks(source);
const relations=linkTokens(blocks);
initializeJump(blocks);
initializeMap();
const wrapButton = document.getElementById("wrap-code");
wrapButton.addEventListener("click", () => {
  const wrapped = source.classList.toggle("wrap");
  wrapButton.setAttribute("aria-pressed", String(wrapped));
});
if (matchMedia("(max-width: 760px)").matches) {
  document.querySelector(".tree-section").open = false;
  document.querySelector(".symbols").open = false;
}
