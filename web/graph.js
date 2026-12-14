// A perspective camera over the Git DAG. Only pairs present in the selected
// history window are connected. Each waiting parent occupies its own lane.
(()=>{
  const panel=document.querySelector(".lineage");
  if(!panel)return;
  const stage=panel.querySelector(".graph-stage"),canvas=stage.querySelector("canvas");
  const ctx=canvas.getContext("2d");
  const rows=new Map([...document.querySelectorAll(".history-row")].map(row=>[row.dataset.oid,row]));
  const nodes=[...stage.querySelectorAll("a")].map((a,i)=>({
    a,i,id:a.dataset.id,parents:a.dataset.parents.split(" ").filter(Boolean),row:rows.get(a.dataset.id)
  }));
  if(!ctx||!nodes.length)return;
  const lookup=new Map(nodes.map(n=>[n.id,n])),lanes=[],edges=[];
  const colors=["#b3bcff","#89edda","#ffb9aa","#ecabff","#8ed6ff"];
  for(const node of nodes){
    let slot=lanes.indexOf(node.id);
    if(slot<0)slot=lanes.indexOf(null);
    if(slot<0)slot=lanes.length;
    node.lane=slot;lanes[slot]=null;
    node.color=colors[slot%colors.length];
    node.a.style.setProperty("--tint",node.color);
    for(const id of new Set(node.parents)){
      const parent=lookup.get(id);
      if(!parent)continue;
      edges.push([parent,node]);
      if(lanes.includes(id))continue;
      const free=lanes[slot]===null?slot:lanes.indexOf(null);
      lanes[free<0?lanes.length:free]=id;
    }
  }
  let width,height,active,drag,blockClick=false,zoom=1,yaw=-.23,pitch=.21;
  let frame=0,visible=false,stamp=0,elapsed=0;
  const count=nodes.length, {enabled,animate}=orbitMotion;
  function project(x,y,z){
    const dx=x*Math.cos(yaw)-z*Math.sin(yaw), dz=x*Math.sin(yaw)+z*Math.cos(yaw);
    const dy=y*Math.cos(pitch)-dz*Math.sin(pitch), depth=y*Math.sin(pitch)+dz*Math.cos(pitch);
    const scale=zoom*1000/(1000-depth);
    return {x:width/2+dx*scale,y:height*.46+dy*scale,scale,depth};
  }
  function draw(){
    if(!width||!height)return;
    const extent=Math.min(width*.37,Math.max(width*(panel.closest(".tour") ? .31 : .22),count*58));
    const laneGap=Math.min(90,165/Math.max(1,lanes.length-1));
    const single=lanes.length===1;
    const spacing=extent*2/Math.max(1,count-1);
    ctx.clearRect(0,0,width,height);
    for(const node of nodes){
      const u=count===1?0:1-2*node.i/(count-1);
      const phase=node.i*.82+elapsed*.44;
      const y=(node.lane-(lanes.length-1)/2)*laneGap+(single?28:10)*Math.sin(2.8*u)+Math.sin(phase)*5;
      const z=Math.cos(node.i*1.1)*35+node.lane*8;
      const p=project(u*extent,y,z);node.p=p;
      const focus=node===active;
      node.a.style.transform="translate3d("+p.x+"px,"+p.y+"px,0) translate(-50%,-50%) scale("+
        (Math.min(1.38,Math.max(.69,p.scale))*(focus?1.1:1))+")";
      node.a.style.zIndex=focus?1000:Math.round(500+p.depth);
      node.a.classList.toggle("compact",!focus&&spacing*zoom<88);
    }
    for(const [parent,child] of edges){
      const a=parent.p,b=child.p,bright=active===parent||active===child;
      const color=parent.lane>child.lane?parent.color:child.color;
      const bow=(child.i%2?-1:1)*Math.min(58,Math.abs(a.x-b.x)*.16);
      const mid=(a.x+b.x)/2;
      const grad=ctx.createLinearGradient(a.x,a.y,b.x,b.y);
      grad.addColorStop(0,color+"39");grad.addColorStop(.53,color+(bright?"fa":"84"));grad.addColorStop(1,child.color+"52");
      ctx.strokeStyle=grad;
      for(let i=-3;i<=3;i++){
        ctx.globalAlpha=i===0?1:.22;
        ctx.lineWidth=i===0?1.55:.8;
        ctx.beginPath();ctx.moveTo(a.x,a.y);
        ctx.bezierCurveTo(mid,a.y+bow+i*4,mid,b.y+bow-i*4,b.x,b.y);
        ctx.stroke();
      }
      if(!bright)continue;
      ctx.globalAlpha=.93;
      const t=(elapsed*.27+parent.i*.37)%1,k=1-t;
      const x=a.x*k*k*k+3*mid*k*t+b.x*t*t*t;
      const y=a.y*k*k*(1+2*t)+b.y*t*t*(1+2*k)+3*bow*k*t;
      ctx.fillStyle="white";ctx.beginPath();ctx.arc(x,y,2,0,2*Math.PI);ctx.fill();
    }
    ctx.globalAlpha=1;
  }
  function select(node){
    if(!node||active===node)return;
    active?.row?.classList.remove("linked");
    active?.a.classList.remove("current");active=node;
    node.row?.classList.add("linked");node.a.classList.add("current");
    panel.querySelector(".lineage-readout code").textContent=node.id.slice(0,8);
    panel.querySelector(".lineage-readout span").textContent=node.a.dataset.title;
    draw();
  }
  function paint(now){
    frame=requestAnimationFrame(paint);
    if(now-stamp<34)return;
    if(!drag)elapsed+=Math.min(.08,(now-stamp)/1000);
    stamp=now;draw();
  }
  function refresh(){
    cancelAnimationFrame(frame);frame=0;draw();
    if(visible&&enabled()&&!document.hidden&&!document.querySelector("dialog[open]"))frame=requestAnimationFrame(paint);
  }
  for(const node of nodes){
    node.a.onpointerenter=node.a.onfocus=()=>{if(!drag)select(node);};
    if(node.row)node.row.onpointerenter=node.row.onfocusin=()=>select(node);
    node.a.ondragstart=e=>e.preventDefault();
    node.a.onclick=e=>{
      if(blockClick){e.preventDefault();return;}
      if(!enabled()||e.metaKey||e.ctrlKey||e.shiftKey||e.altKey)return;
      e.preventDefault();
      const dx=width/2-node.p.x,dy=height/2-node.p.y;
      animate(stage,[{transform:"none"},{transform:"scale(1.48) translate("+dx+"px,"+dy+"px)",opacity:.3}],320);
      setTimeout(()=>location.assign(node.a.href),255);
    };
  }
  function rotate(dx,dy){yaw+=dx;pitch=Math.max(-1.15,Math.min(1.15,pitch+dy));draw();}
  // A guided scene can orbit the same projection. Manual drags override it.
  panel.addEventListener("orbit:camera",({detail:t})=>{
    if(drag)return;
    yaw=-.44+.97*t;pitch=.24-.38*Math.sin(Math.PI*t);
    select(nodes[Math.max(0,Math.min(count-1,Math.floor((1-t)*count)))]);
    draw();
  });
  function scale(f){zoom=Math.max(.55,Math.min(3,zoom*f));draw();}
  stage.onpointerdown=e=>{
    if(e.button!==0)return;
    blockClick=false;
    drag={x:e.clientX,y:e.clientY,id:e.pointerId};
  };
  stage.onpointermove=e=>{
    if(!drag||drag.id!==e.pointerId)return;
    const dx=e.clientX-drag.x,dy=e.clientY-drag.y;
    if(!blockClick&&Math.hypot(dx,dy)<4)return;
    blockClick=true;stage.setPointerCapture(e.pointerId);
    drag.x=e.clientX;drag.y=e.clientY;
    rotate(dx*.009,dy*.009);
  };
  const release=()=>{drag=null;setTimeout(()=>{blockClick=false;},0);};
  stage.onpointerup=stage.onpointercancel=stage.onlostpointercapture=release;
  stage.onpointerleave=()=>{if(!blockClick)drag=null;};
  const [less,more,reset]=panel.querySelectorAll("button");
  less.onclick=()=>scale(.8);more.onclick=()=>scale(1.25);
  reset.onclick=()=>{yaw=-.23;pitch=.21;zoom=1;draw();};
  stage.onkeydown=e=>{
    const keys={ArrowLeft:()=>rotate(-.2,0),ArrowRight:()=>rotate(.2,0),ArrowUp:()=>rotate(0,-.16),ArrowDown:()=>rotate(0,.16),
      "+":more.onclick,"-":less.onclick,"0":reset.onclick};
    if(Object.hasOwn(keys,e.key)){e.preventDefault();keys[e.key]();}
  };
  stage.addEventListener("wheel",e=>{if(e.ctrlKey||e.metaKey)return;e.preventDefault();scale(Math.exp(-e.deltaY*.002));},{passive:false});
  new ResizeObserver(()=>{
    width=stage.clientWidth;height=stage.clientHeight;
    const ratio=Math.min(2,devicePixelRatio);
    canvas.width=width*ratio;canvas.height=height*ratio;
    ctx.setTransform(ratio,0,0,ratio,0,0);draw();
  }).observe(stage);
  new IntersectionObserver(([item])=>{visible=item.isIntersecting;refresh();}).observe(stage);
  new MutationObserver(refresh).observe(document.body,{subtree:true,attributes:true,attributeFilter:["open"]});
  document.addEventListener("visibilitychange",refresh);
  document.addEventListener("orbit:motion",refresh);
  panel.hidden=false;
  select(lookup.get(orbitWorkspace.meta.oid)||nodes[0]);
  orbitMotion.cascade(document.querySelectorAll(".history-row"));
})();
