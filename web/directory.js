// The regular tree is the source of truth. Its links already pin the branch,
// revision and path, including in the middle of a nested directory.
(() => {
  const map=document.getElementById("star-map");
  if(!map)return;
  const canvas=map.querySelector("canvas");
  const ctx=canvas.getContext("2d");
  if(!ctx)return;
  const toggle=document.querySelector(".star-toggle");
  const nodes=map.querySelector(".star-nodes");
  const pages=map.querySelector(".star-pages");
  const [previous,next]=pages.querySelectorAll("button");
  const links=[...map.nextElementSibling.querySelectorAll("li>a")];
  const path=document.querySelector(".workspace > .path-nav [aria-current]") || document.querySelector(".repo-name h1");
  map.querySelector(".star-path").textContent=path.textContent;
  const size=6, total=Math.ceil(links.length/size);
  let page=0, active=-1, ports=[], width=0, height=0;
  const cyan="#9ff3e0", blue="#b9baff";
  const sculpt=orbitPrism(map.querySelector(".prism"));
  function select(i) {
    if(active!==i)links[active]?.classList.remove("nearby");
    active=i;
    if(i>=0)links[i].classList.add("nearby");
    for(const port of ports) port.node.classList.toggle("nearby",port.i===i);
    sculpt((i+1)/(links.length+1));
    draw();
  }
  function group(n) {
    page=n;
    pages.hidden=total<=1;
    previous.disabled=!n;
    next.disabled=n+1===total;
    pages.querySelector("span").textContent=(n+1)+" / "+total;
    ports=[];
    nodes.replaceChildren();
    const entries=links.slice(n*size,(n+1)*size);
    entries.forEach((link,j)=>{
      const i=page*size+j;
      const node=document.createElement("a");
      node.href=link.href;
      const name=link.querySelector(".entry-name");
      node.title=name.textContent;
      node.setAttribute("aria-label","星图 · "+name.textContent+" · "+link.querySelector(".entry-type").textContent);
      node.append(link.firstElementChild.cloneNode(true),name.cloneNode(true));
      const side=j%2 ? 1 : -1;
      const count=side<0 ? Math.ceil(entries.length/2) : Math.floor(entries.length/2);
      const y=.46+(Math.floor(j/2)-(count-1)/2)*.265;
      const color=link.querySelector(".folder") ? blue : cyan;
      Object.assign(node.style,{top:y*100+"%",color});
      node.className=side<0?"west":"east";
      node.onpointerenter=node.onfocus=()=>select(i);
      node.onpointerleave=node.onblur=()=>select(-1);
      nodes.append(node);
      ports.push({node,i,y,side,color});
    });
    dimensions();
    orbitMotion.cascade(nodes.children);
  }
  previous.onclick=()=>group(page-1);
  next.onclick=()=>group(page+1);
  links.forEach((link,i)=>{
    link.onfocus=link.onpointerenter=()=>{
      if(map.hidden)return;
      const n=Math.floor(i/size);
      if(page!==n)group(n);
      select(i);
    };
    link.onblur=link.onpointerleave=()=>select(-1);
  });
  function dimensions() {
    width=map.clientWidth;height=map.clientHeight;
    if(!width||!height)return;
    const dpr=Math.min(devicePixelRatio||1,1.65);
    canvas.width=Math.round(width*dpr);canvas.height=Math.round(height*dpr);
    ctx.setTransform(dpr,0,0,dpr,0,0);
    for(const port of ports) {
      const {node,side}=port;
      port.x=node.offsetLeft+(side<0?node.offsetWidth:0);
    }
    draw();
  }
  function draw() {
    if(!width||!height||map.hidden)return;
    ctx.clearRect(0,0,width,height);
    const x=width/2,y=height*.46,r=map.querySelector(".prism").clientWidth*.28;
    for(const port of ports) {
      const bright=active===port.i, start=x+port.side*r, end=port.x;
      const b=port.y*height;
      const mid=(start+end)/2;
      const gradient=ctx.createLinearGradient(start,0,end,0);
      gradient.addColorStop(0,port.color+"00");
      gradient.addColorStop(.55,port.color+(bright?"bf":"65"));
      gradient.addColorStop(1,port.color+(bright?"ef":"22"));
      ctx.lineWidth=bright?1.8:1;
      ctx.strokeStyle=gradient;
      ctx.beginPath();
      ctx.moveTo(start,y);
      ctx.bezierCurveTo(mid,y,mid,b,end,b);
      ctx.stroke();
    }
  }
  function expand(open) {
    map.hidden=!open;
    toggle.setAttribute("aria-expanded",String(open));
    if(open)dimensions();
  }
  new ResizeObserver(dimensions).observe(map);
  toggle.hidden=false;
  let open=true;
  try {open=localStorage.getItem("orbit.map")!=="off";} catch {}
  toggle.onclick=()=>{
    expand(map.hidden);
    try {localStorage.setItem("orbit.map",map.hidden?"off":"on");} catch {}
  };
  expand(open);
  group(0);
})();
