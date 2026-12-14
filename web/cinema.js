// Artwork, optics and a depth-projected dust field. Nothing leaves the browser.
(() => {
  const root = document.documentElement;
  const scene = document.querySelector(".space");
  const cinema = document.getElementById("panorama");
  const canvas = scene.querySelector("canvas");
  const ctx = canvas.getContext("2d");
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  const motion = document.querySelectorAll(".motion-button");
  const sceneNames = ["星门晨曦", "星环暗面"];
  const cover = document.body.matches(".view-login,.view-register,.view-repos");
  function read(key) { try { return localStorage.getItem("orbit." + key); } catch { return null; } }
  function save(key, value) { try { localStorage.setItem("orbit." + key, value); } catch {} }
  let index = read("scene") === "1" ? 1 : 0;
  let paused = reduced.matches || read("motion") === "off";
  let visible = true;
  let intro = false;
  try {
    if (cover && !paused && !sessionStorage.getItem("orbit.entered")) {
      intro = true;
      sessionStorage.setItem("orbit.entered", "1");
      root.classList.add("debut");
      scene.querySelector(".shutter").addEventListener("animationend", () => {
        root.classList.remove("debut");
      }, {once:true});
    }
  } catch {}
  let width, height, frame = 0, last = 0, t = 0, originX = .663, originY = .573;
  let pointerX = 0, pointerY = 0, dx = 0, dy = 0;
  const dust = Array.from({ length: 270 }, () => ({
    x: Math.random() * 2.2 - 1.4, y: Math.random() * 1.7 - .9,
    depth: .1 + Math.random(), power: .2 + Math.random() * .8, gold: Math.random() < .11
  }));
  function size() {
    if (!ctx) return;
    width = scene.clientWidth;
    height = scene.clientHeight;
    const scale = Math.min(devicePixelRatio || 1, 1.6);
    canvas.width = Math.round(width * scale);
    canvas.height = Math.round(height * scale);
    ctx.setTransform(scale,0,0,scale,0,0);
    ctx.globalCompositeOperation = "lighter";
    const auth = !cinema.open && document.body.matches(".view-login,.view-register");
    originX = width <= 760 ? .601 : (auth && width/height<=5/3 ? .53 : .663);
    originY = .573;
  }
  function glow(x,y,radius,color) {
    const g=ctx.createRadialGradient(x,y,0,x,y,radius);
    g.addColorStop(0,color);
    g.addColorStop(1,"rgba(0,0,0,0)");
    ctx.fillStyle=g;
    ctx.fillRect(x-radius,y-radius,2*radius,2*radius);
  }
  function paint(stamp) {
    frame = 0;
    if (!ctx || paused || !visible || document.hidden) return;
    frame = requestAnimationFrame(paint);
    if (stamp-last < 32) return;
    const elapsed = Math.min(.065,(stamp-last)/1000);
    last=stamp; t+=elapsed;
    dx += (pointerX-dx)*.065;
    dy += (pointerY-dy)*.065;
    ctx.clearRect(0,0,width,height);
    const photoWidth=Math.max(width,height*1939/811);
    const x0=width*originX+(.663-originX)*photoWidth, y0=height*originY;
    const approach = intro ? Math.max(0,1-t/2.3)**3 : 0;
    const speed=.018 + approach*.67;
    const flight=cinema.open || cover;
    for (const star of dust) {
      star.depth -= elapsed*speed;
      if (star.depth < .09) star.depth+=1;
      const z=star.depth;
      const x=(star.x*width+dx*14)/z;
      const y=(star.y*height+dy*9)/z;
      if (x0+x<0||x0+x>width||y0+y<0||y0+y>height) continue;
      const length=(.0006+approach*.049)/z;
      ctx.globalAlpha=Math.min(.9,star.power*(1.1-z)*(flight?1.05:.55));
      ctx.lineWidth=Math.min(2.1,.45+.27/z);
      ctx.strokeStyle=star.gold?"#ffaf6b":"#aff7ff";
      ctx.beginPath();
      ctx.moveTo(x0+x,y0+y);
      ctx.lineTo(x0+x*(1-length)+.42,y0+y*(1-length)+.32);
      ctx.stroke();
    }
    if (!index) {
      const w=photoWidth, h=w*811/1939;
      const pulse=.55+.22*Math.cos(t*1.52)+.16*Math.sin(t*2.3);
      ctx.globalAlpha=pulse;
      glow(x0,y0-h*.005,w*.105,"rgba(50,201,255,.48)");
      ctx.save();
      ctx.translate(x0,y0-h*.005);
      ctx.scale(1,.012);
      glow(0,0,w*.36,"rgba(83,215,255,.62)");
      ctx.restore();
      // Anchor the two engine glows to the shuttle in the panoramic plate.
      for (const [u,v] of [[.463,.65],[.487,.653]]) {
        const x=x0+(u-.663)*w, y=y0+(v-originY)*h;
        ctx.globalAlpha=.6+.25*Math.sin(t*9+u*64);
        glow(x,y,w*.022,"rgba(54,185,255,.78)");
      }
      // Small navigation lights near the station.
      for(const [u,v] of [[.535,.132],[.422,.356],[.881,.027],[.924,.18]]) {
        ctx.globalAlpha=Math.max(0,Math.cos(t*2.7+u*46))**7;
        glow(x0+(u-.663)*w,y0+(v-originY)*h,6,"rgba(255,92,43,.96)");
      }
    }
    ctx.globalAlpha=1;
  }
  function animate() {
    cancelAnimationFrame(frame);
    frame=0;
    if (paused) { if(ctx)ctx.clearRect(0,0,width,height); return; }
    if (visible && !document.hidden) frame=requestAnimationFrame(paint);
  }
  function sync() {
    root.classList.toggle("still",paused);
    root.dataset.orbit=String(index);
    for(const button of motion) {
      button.title=paused?"开启动效":"暂停动效";
      button.setAttribute("aria-label",button.title);
    }
    const label="0"+(index+1);
    document.querySelectorAll(".scene-index").forEach(el=>el.textContent=label);
    document.querySelectorAll(".scene-name").forEach(el=>el.textContent=sceneNames[index]);
    document.querySelector(".scene-code").textContent="ORBIT   /   "+label;
    animate();
  }
  document.querySelectorAll(".scene-switch").forEach(b=>b.addEventListener("click",()=>{
    index=1-index;save("scene",String(index));sync();
  }));
  motion.forEach(b=>b.addEventListener("click",()=>{
    paused=!paused;save("motion",paused?"off":"on");sync();
  }));
  document.querySelectorAll(".enter-show").forEach(b=>b.addEventListener("click",()=>{
    root.classList.remove("debut");
    cinema.showModal();
    cinema.prepend(scene);
    visible=true;size();animate();
  }));
  cinema.querySelector(".end-show").addEventListener("click",()=>cinema.close());
  cinema.addEventListener("close",()=>{
    document.body.prepend(scene);size();animate();
  });
  document.querySelectorAll(".scene-switch,.motion-button,.enter-show,.scene-toolbar").forEach(el=>el.hidden=false);
  document.addEventListener("pointermove",event=>{
    pointerX=event.clientX/innerWidth-.5;
    pointerY=event.clientY/innerHeight-.5;
  },{passive:true});
  document.addEventListener("visibilitychange",animate);
  reduced.addEventListener("change",()=>{paused=reduced.matches||read("motion")==="off";sync();});
  new IntersectionObserver(([entry])=>{visible=entry.isIntersecting;animate();}).observe(scene);
  new ResizeObserver(size).observe(scene);
  const clock=document.querySelector(".local-clock");
  if (clock) {
    const update=()=>{clock.textContent=new Date().toLocaleTimeString("zh-CN",{hour12:false});};
    update();setInterval(update,1000);
  }
  size();sync();
})();
