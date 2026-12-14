// Only decorate text nodes. Copying always uses the original Git payload.
const source = document.getElementById("repo-source");
const rows = Array.from(source.querySelectorAll(".source-text"));
function buildOutline() {
  const panel = document.querySelector(".symbols");
  const list = panel.querySelector("ul");
  const definitions = [];
  const definition = /^\s*(?:(?:export|default|async|pub|public|static|private)\s+)*(?:func(?:\s*\([^)]*\))?|def|function|fn|class|type|struct|interface)\s+([\p{L}_$][\p{L}\p{N}_$]*)/u;
  for (const [index, row] of rows.entries()) {
    const match = definition.exec(row.textContent);
    if (!match || !row.querySelector(".syntax-keyword")) continue;
    const item = document.createElement("li");
    const link = document.createElement("a");
    const number = document.createElement("small");
    const name = document.createElement("span");
    link.href = "#L" + (index + 1);
    number.textContent = index + 1;
    name.textContent = match[1];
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

// Match exact tokens in the displayed file. No lookup outside the snapshot.
function linkTokens() {
  const selector=".syntax-function,.syntax-type,.syntax-object";
  const words=new Map();
  for (const token of source.querySelectorAll(selector)) {
    if (!words.has(token.textContent)) words.set(token.textContent,[]);
    words.get(token.textContent).push(token);
  }
  const {svg,animate}=orbitMotion;
  const layer=svg("svg",{class:"symbol-arcs","aria-hidden":"true"},source.parentElement);
  const nav=document.createElement("div");
  nav.className="symbol-nav";
  nav.hidden=true;
  const name=document.createElement("strong");
  const count=document.createElement("span");
  nav.append(name,count);
  source.parentElement.before(nav);
  let hits=[],active=0,frame=0;
  function draw(){
    frame=0;
    layer.replaceChildren();
    if(hits.length<2)return;
    const bounds=source.getBoundingClientRect();
    const w=source.clientWidth,h=source.clientHeight;
    const scale=bounds.width/source.offsetWidth;
    if(!w||!h||!scale)return;
    layer.setAttribute("width",w);layer.setAttribute("height",h);
    const point=el=>{
      const rect=el.getBoundingClientRect();
      return [Math.min(w-20,(rect.right-bounds.left)/scale+4),((rect.top+rect.bottom)/2-bounds.top)/scale];
    };
    const [x,y]=point(hits[active]);
    const start=Math.max(1,Math.min(h-1,y));
    let drawn=0,lo=0,hi=hits.length;
    // Tokens are in document order. Avoid measuring thousands of offscreen hits.
    while(lo<hi){
      const mid=(lo+hi)>>1;
      if(point(hits[mid])[1]<0)lo=mid+1;
      else hi=mid;
    }
    for(let i=lo;i<hits.length;i++){
      if(i===active)continue;
      const [x2,y2]=point(hits[i]);
      if(y2>h)break;
      if(x2<0)continue;
      const bend=Math.min(w-10,Math.max(x,x2)+Math.min(240,60+Math.abs(start-y2)*.7));
      svg("path",{d:"M"+x+" "+start+" C"+bend+" "+start+" "+bend+" "+y2+" "+x2+" "+y2,pathLength:"1"},layer);
      svg("circle",{cx:x2,cy:y2,r:2.6},layer);
      if(++drawn>=12)break;
    }
  }
  function schedule(){if(!frame&&hits.length>1)frame=requestAnimationFrame(draw);}
  function focus(index,jump){
    hits[active]?.classList.remove("token-origin");
    active=(index+hits.length)%hits.length;
    const token=hits[active];
    if(!token)return;
    token.classList.add("token-origin");
    name.textContent=token.textContent;
    count.textContent="同名位置 "+(active+1)+" / "+hits.length;
    if(jump)token.scrollIntoView({block:"center",inline:"nearest",behavior:orbitMotion.enabled()?"smooth":"instant"});
    animate(token,[{opacity:.46},{opacity:1}],420);
    schedule();
  }
  function clear(){
    hits.forEach(node=>node.classList.remove("token-hit","token-origin"));
    hits=[];active=0;nav.hidden=true;layer.replaceChildren();
  }
  for(const [label,symbol,handler] of [["上一处同名位置","↑",()=>focus(active-1,true)],["下一处同名位置","↓",()=>focus(active+1,true)],["关闭关联","×",clear]]){
    const button=document.createElement("button");button.type="button";button.title=label;
    button.setAttribute("aria-label",label);button.textContent=symbol;button.onclick=handler;
    nav.append(button);
  }
  source.addEventListener("click", event=>{
    if(!window.getSelection().isCollapsed)return;
    const token=event.target.closest(selector);
    clear();
    if(!token)return;
    hits=words.get(token.textContent);
    hits.forEach(node=>node.classList.add("token-hit"));
    nav.hidden=hits.length<2;
    focus(hits.indexOf(token),false);
    if(hits.length>1)animate(layer,[{opacity:0},{opacity:1}],420);
  });
  source.addEventListener("scroll",schedule,{passive:true});
  new ResizeObserver(schedule).observe(source);
  document.addEventListener("orbit:focus",()=>{schedule();setTimeout(schedule,415);});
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
buildOutline();
linkTokens();
initializeMap();
initializeLineLinks(source);
const wrapButton = document.getElementById("wrap-code");
wrapButton.addEventListener("click", () => {
  const wrapped = source.classList.toggle("wrap");
  wrapButton.setAttribute("aria-pressed", String(wrapped));
});
if (matchMedia("(max-width: 760px)").matches) {
  document.querySelector(".tree-section").open = false;
  document.querySelector(".symbols").open = false;
}
