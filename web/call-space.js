// Project a small neighborhood of the call graph through a perspective camera.
// The actual labels are buttons, so the same graph works without a pointer.
function createCallSpace(world,select){
  const stage=world.querySelector(".call-stage"),canvas=stage.querySelector("canvas");
  const ctx=canvas.getContext("2d");
  const labels=stage.querySelector(".call-stars");
  const colors=["#b7a0ff","#6ee2ec","#ffba87","#8bafff","#ff9ebe"];
  const clamp=(v,min,max)=>Math.max(min,Math.min(max,v));
  let w=0,h=0,frame=0,last=0,time=0,drag,shown=false;
  let yaw=0,pitch=0,zoom=1,ty=0,tp=0,tz=1,points=[],links=[],active;
  let seed=31;
  const random=()=>((seed=Math.imul(seed,1664525)+1013904223>>>0)/4294967296);
  const stars=Array.from({length:540},()=>[random()*2-1,random()*2-1,random()-.5,random()]);
  const textures=new Map();
  // Bake a lit, banded sphere for each color once. Normals and the light vector
  // give each body a bright limb and a shadowed hemisphere.
  function planet(color){
    if(textures.has(color))return textures.get(color);
    const tile=document.createElement("canvas");
    tile.width=tile.height=180;
    const c=tile.getContext("2d"),image=c.createImageData(180,180);
    const channels=color.slice(1).match(/../g).map(x=>parseInt(x,16));
    for(let i=0;i<180*180;i++){
      const x=(i%180-89.5)/90,y=(Math.floor(i/180)-89.5)/90;
      const z=Math.sqrt(1-x*x-y*y);
      if(!Number.isFinite(z))continue;
      const light=Math.max(0,-x*.58-y*.73+z*.32);
      const lat=y+.33*x+.11*z+.018*Math.sin(x*8+y*13);
      const clouds=.86+.065*Math.sin(39*lat)+.035*Math.sin(168*lat)+.08*random();
      const rim=Math.pow(1-z,2.65),glint=Math.pow(light,9)*.42;
      for(let j=0;j<3;j++)image.data[i*4+j]=[9,10,31][j]+channels[j]*(clouds*light+rim*.82)+255*(glint+rim*light);
      image.data[i*4+3]=255;
    }
    c.putImageData(image,0,0);textures.set(color,tile);return tile;
  }
  function project(x,y,z){
    const a=x*Math.cos(yaw)-z*Math.sin(yaw),b=z*Math.cos(yaw)+x*Math.sin(yaw);
    const depth=b*Math.cos(pitch)+y*Math.sin(pitch);
    const scale=zoom*1.65/(1.65-depth);
    return {x:w*(.5+a*scale),y:h*(.47+(y*Math.cos(pitch)-b*Math.sin(pitch))*scale),scale,depth};
  }
  function glow(x,y,r,color){
    const gradient=ctx.createRadialGradient(x,y,0,x,y,r);
    gradient.addColorStop(0,color);gradient.addColorStop(1,color.slice(0,7)+"00");
    ctx.fillStyle=gradient;ctx.fillRect(x-r,y-r,r*2,r*2);
  }
  function ellipse(x,y,rx,ry,angle,color,start=0,end=Math.PI*2){
    ctx.beginPath();ctx.ellipse(x,y,rx,ry,angle,start,end);
    ctx.strokeStyle=color;ctx.stroke();
  }
  function drawLink({a,b,candidate}){
    const p=a.p,q=b.p,hot=a===active||b===active;
    const dx=q.x-p.x,dy=q.y-p.y,len=Math.hypot(dx,dy);
    if(len<1){
      ctx.lineWidth=1.25;ellipse(p.x,p.y-a.radius*1.45,a.radius*.88,a.radius*1.08,.35,a.color);
      return;
    }
    const bend=Math.min(67,len*.23)*(dy>0?1:-1);
    const point=(t,offset=0)=>{
      const arc=(bend+offset)*4*t*(1-t);
      return [p.x+t*dx-arc*dy/len,p.y+t*dy+arc*dx/len];
    };
    const grad=ctx.createLinearGradient(p.x,p.y,q.x,q.y);
    grad.addColorStop(0,a.color);grad.addColorStop(.5,"#e0e9ff");grad.addColorStop(1,b.color);
    ctx.strokeStyle=grad;
    for(let k=-2;k<=2;k++){
      ctx.globalAlpha=(hot?1:.52)*(k===0?.86:.16);
      ctx.lineWidth=k===0?1.5:.75;
      if(candidate&&k===0)ctx.setLineDash([5,4]);
      ctx.beginPath();ctx.moveTo(p.x,p.y);ctx.quadraticCurveTo(...point(.5,2*k+bend),q.x,q.y);ctx.stroke();
      ctx.setLineDash([]);
    }
    ctx.globalAlpha=hot?1:.7;
    const [x,y]=point(.58),[nx,ny]=point(.59);
    ctx.save();ctx.translate(x,y);ctx.rotate(Math.atan2(ny-y,nx-x));
    ctx.beginPath();ctx.moveTo(-4,-3);ctx.lineTo(3,0);ctx.lineTo(-4,3);
    ctx.strokeStyle="#ecf8ff";ctx.lineWidth=1.7;ctx.stroke();ctx.restore();
    const t=(time*.24+.31*a.id+.1*b.id)%1;
    const [px,py]=point(t);
    glow(px,py,13,b.color+"c0");
    ctx.fillStyle="#fff";ctx.beginPath();ctx.arc(px,py,hot?2.2:1.5,0,2*Math.PI);ctx.fill();
    ctx.globalAlpha=1;
  }
  function drawBody(node){
    const {x,y,depth,scale}=node.p,r=node.radius,selected=node===active;
    const color=node.color;
    glow(x,y,r*3.6,color+(selected?"57":"38"));
    ctx.lineWidth=1;
    if(selected){
      ellipse(x,y,r*2.12,r*.59,-.36,color+"96",Math.PI,Math.PI*2);
      ellipse(x,y,r*1.48,r*1.48,0,color+"55");
      ellipse(x,y,r*1.57,r*1.57,time*.32,"#dfedffcc",0,.45);
    }
    ctx.drawImage(planet(color),x-r,y-r,r*2,r*2);
    if(selected){
      for(let k=0;k<9;k++){
        ctx.lineWidth=k===3?1.4:.7;
        ellipse(x,y,r*(1.66+k*.06),r*(.48+k*.016),-.36,k===3?"#f9f4ff":color+"84",0,Math.PI);
      }
    }
    const label=node.el;
    label.style.transform="translate3d("+x+"px,"+(y+r+9)+"px,0) translateX(-50%) scale("+clamp(scale,.85,1.08)+")";
    label.style.zIndex=selected?20:Math.round(depth*10)+9;
    label.style.setProperty("--hit",(r*2+10)+"px");
  }
  function draw(now){
    frame=0;
    if(!shown||!w||!h||document.hidden)return;
    const moving=orbitMotion.enabled(),dt=last?Math.min(50,now-last):16;
    last=now;
    if(moving)time+=dt*.001;
    const k=moving&&!drag?1-Math.exp(-dt/92):1;
    yaw+=(ty-yaw)*k;pitch+=(tp-pitch)*k;zoom+=(tz-zoom)*k;
    ctx.clearRect(0,0,w,h);
    ctx.fillStyle="#e3ebff";
    for(const [x,y,z,f] of stars){
      const p=project(x,y,z);
      if(p.x<0||p.y<0||p.x>w||p.y>h)continue;
      ctx.globalAlpha=.13+f*.47+.1*Math.cos(time*f+x*300);
      ctx.fillRect(p.x,p.y,.42+f*f*1.35,.42+f*f*1.35);
    }
    ctx.globalAlpha=1;ctx.lineWidth=.75;
    for(let i=0;i<6;i++)ellipse(w*.45,h*.47,w*(.32+i*.052)*zoom,h*(.18+i*.028)*zoom,-.27+pitch*.6,"#adc7ff18");
    for(const node of points){
      node.p=project(node.x,node.y,node.z);
      node.radius=clamp(Math.min(w,h)*.046,13,24)*(node===active?1.45:.92)*clamp(node.p.scale,.64,1.45);
    }
    links.forEach(drawLink);
    [...points].sort((a,b)=>a.p.depth-b.p.depth).forEach(drawBody);
    if(moving)request();
  }
  function request(){if(shown&&!frame&&!document.hidden)frame=requestAnimationFrame(draw);}
  function resize(){
    w=stage.clientWidth;h=stage.clientHeight;
    const ratio=Math.min(2,devicePixelRatio||1);
    canvas.width=Math.round(w*ratio);canvas.height=Math.round(h*ratio);
    ctx.setTransform(ratio,0,0,ratio,0,0);request();
  }
  function reset(){ty=tp=0;tz=1;request();}
  function magnify(by){tz=clamp(tz*by,.56,2.3);request();}
  stage.onwheel=e=>{e.preventDefault();magnify(Math.exp(-e.deltaY*.0015));};
  stage.onpointerdown=e=>{
    if(e.button!==0||e.target.closest("button"))return;
    drag={x:e.clientX,y:e.clientY,yaw:ty,pitch:tp};
    stage.setPointerCapture(e.pointerId);
  };
  stage.onpointermove=e=>{
    if(!drag||!stage.hasPointerCapture(e.pointerId))return;
    ty=drag.yaw+(e.clientX-drag.x)*.007;
    tp=clamp(drag.pitch+(e.clientY-drag.y)*.006,-1.25,1.25);request();
  };
  stage.onlostpointercapture=()=>{drag=null;request();};
  for(const b of world.querySelectorAll("[data-camera]")){
    b.onclick=()=>b.dataset.camera==="reset"?reset():magnify(b.dataset.camera==="in"?1.2:1/1.2);
  }
  new ResizeObserver(resize).observe(stage);
  document.addEventListener("orbit:motion",request);
  document.addEventListener("visibilitychange",request);
  function focus(id){
    active=points.find(n=>n.id===id);
    for(const n of points)n.el.setAttribute("aria-pressed",String(n===active));
    request();
  }
  function show(nodes,edges,id){
    shown=true;last=0;reset();yaw=pitch=0;zoom=1;
    labels.replaceChildren();
    const colorsByFile=new Map();
    points=nodes.map(n=>{
      if(!colorsByFile.has(n.File))colorsByFile.set(n.File,colors[colorsByFile.size%colors.length]);
      const color=colorsByFile.get(n.File),el=document.createElement("button");
      el.type="button";el.className="call-node";el.style.setProperty("--node",color);
      el.title=n.File+" · L"+n.Start;
      el.setAttribute("aria-label","定位函数 "+n.Name+" · "+el.title);
      const name=document.createElement("span");name.textContent=n.Name;el.append(name);
      el.onclick=()=>select(n.id);labels.append(el);
      return {...n,el,color};
    });
    const byID=new Map(points.map(n=>[n.id,n]));
    links=edges.map(e=>({a:byID.get(e.from),b:byID.get(e.to),candidate:e.candidate}));
    focus(id);resize();
  }
  function hide(){shown=false;cancelAnimationFrame(frame);frame=0;drag=null;}
  return {show,focus,hide,color:id=>points.find(n=>n.id===id)?.color};
}
