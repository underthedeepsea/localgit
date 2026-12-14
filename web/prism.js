// One parametric ribbon per view. The twist is driven by the file position
// or by the current patch line. No textures, remote assets or model loader.
const orbitPrism = (() => {
  const vertex = `
    attribute vec2 uv;
    uniform vec4 phase;
    uniform vec2 tilt;
    uniform vec3 shape;
    uniform vec4 touchPoint;
    varying vec3 pos, norm;
    varying vec2 coord;
    mat2 turn(float a) {
      return mat2(cos(a),sin(a),-sin(a),cos(a));
    }
    vec3 fold(vec2 st) {
      float t=st.x, v=st.y;
      float twist=1.5*t+phase.x+.26*sin(2.*t-phase.y)
        +shape.y*.27*sin(3.*t+shape.x)+.075*shape.z*sin(4.*t-phase.x);
      vec2 strip=turn(twist)*vec2(.356*cos(v),.124*sin(v));
      float radius=.575+.041*sin(3.*t+phase.y)+strip.x;
      vec3 p=vec3(radius*cos(t),radius*sin(t),strip.y+.175*sin(t*2.+phase.y));
      p.yz=turn(.45+tilt.y+.14*sin(phase.y))*p.yz;
      p.xz=turn(-.26+tilt.x)*p.xz;
      p.xy=turn(phase.z)*p.xy;
      vec2 dist=p.xy-touchPoint.xy;
      float lens=exp(-5.4*dot(dist,dist))*touchPoint.z;
      p.z+=lens*.225+touchPoint.w*.12*cos(6.*t+phase.y);
      p.xy-=dist*lens*.44;
      return p;
    }
    void main(){
      coord=uv;
      pos=fold(uv);
      norm=normalize(cross(fold(uv+vec2(.002,0.))-pos,fold(uv+vec2(0.,.002))-pos));
      float w=1.-pos.z*.17;
      gl_Position=vec4(pos.xy*1.01,-pos.z*.68,w);
    }`;
  const fragment = `
    precision highp float;
    uniform vec4 phase;
    varying vec3 pos, norm;
    varying vec2 coord;
    float ribbon(float d,float width) {
      float a=d/width;
      return 1./(1.+a*a);
    }
    void main(){
      vec3 n=normalize(norm);
      vec3 eye=normalize(vec3(-pos.xy*.18,1.));
      vec3 r=reflect(-eye,n);
      float rim=pow(1.-abs(dot(n,eye)),2.);
      float v=coord.y, u=coord.x;
      float vein=cos(166.*v+3.*sin(4.*u));
      float stripe=pow(.5+.5*vein,7.);
      float wave=sin(u*3.+cos(v*2.)+phase.y);
      float h=r.y*.68+r.x*.29+.18*cos(r.z*3.+pos.x*2.)+.11*pos.y;
      float white=ribbon(h-.36,.063)+.65*ribbon(h+.51,.019);
      float tint=.5+.5*sin(3.2*r.x+2.6*pos.y+phase.x);
      vec3 ice=vec3(.35,.81,1.);
      vec3 iris=mix(vec3(.58,.47,.99),vec3(1.,.39,.39),phase.w);
      vec3 film=mix(iris,ice,tint);
      vec3 c=vec3(.029,.04,.095)+film*(.08+.21*(wave*.5+.5));
      c+=mix(vec3(.095,.22,.87),iris,tint)*ribbon(h+.19,.136)*.96;
      c+=film*(.26+.5*sin(u*2.+phase.x)*sin(u*2.+phase.x))*ribbon(h-.47,.17);
      c+=mix(film,vec3(1.),.85)*white*1.21;
      c+=vec3(1.,.68,.48)*ribbon(r.x+.7+.13*r.y,.046)*(.7+.3*r.z);
      c+=ice*ribbon(h+.62,.095)*.76;
      c*=.8+.2*pos.z+.14*vein;
      c+=film*stripe*(.28+.48*rim);
      c+=vec3(.65,.87,1.)*(rim*.88+.57*ribbon(sin(v),.034));
      c+=.27*vec3(.72,.87,1.)*ribbon(cos(u-phase.x),.07);
      gl_FragColor=vec4(c,1.);
    }`;
  function surface(gl) {
    const program=gl.createProgram();
    for (const [kind,code] of [[gl.VERTEX_SHADER,vertex],[gl.FRAGMENT_SHADER,fragment]]) {
      const shader=gl.createShader(kind);
      gl.shaderSource(shader,code);
      gl.compileShader(shader);
      gl.attachShader(program,shader);
      gl.deleteShader(shader);
    }
    gl.linkProgram(program);
    if (!gl.getProgramParameter(program,gl.LINK_STATUS)) {
      gl.deleteProgram(program);
      return null;
    }
    gl.useProgram(program);
    // Closing the strip after three half-turns reverses the cross-section.
    const slices=224, sides=80, stride=sides+1, uv=[], indices=[];
    for(let i=0;i<=slices;i++) for(let j=0;j<=sides;j++) {
      uv.push(2*Math.PI*i/slices,2*Math.PI*j/sides);
      if(i===slices || j===sides)continue;
      const k=i*stride+j;
      indices.push(k,k+stride,k+1,k+stride,k+stride+1,k+1);
    }
    function upload(target,data) {
      gl.bindBuffer(target,gl.createBuffer());
      gl.bufferData(target,data,gl.STATIC_DRAW);
    }
    upload(gl.ARRAY_BUFFER,new Float32Array(uv));
    upload(gl.ELEMENT_ARRAY_BUFFER,new Uint16Array(indices));
    const attr=gl.getAttribLocation(program,"uv");
    gl.enableVertexAttribArray(attr);
    gl.vertexAttribPointer(attr,2,gl.FLOAT,false,0,0);
    const phase=gl.getUniformLocation(program,"phase"),tilt=gl.getUniformLocation(program,"tilt");
    gl.enable(gl.DEPTH_TEST);
    const shape=gl.getUniformLocation(program,"shape"),touch=gl.getUniformLocation(program,"touchPoint");
    return (a,b,c,d,x,y,profile,point)=>{
      gl.uniform3fv(shape,profile);
      gl.uniform4fv(touch,point);
      gl.viewport(0,0,gl.drawingBufferWidth,gl.drawingBufferHeight);
      gl.clear(gl.COLOR_BUFFER_BIT|gl.DEPTH_BUFFER_BIT);
      gl.uniform4f(phase,a,b,c,d);
      gl.uniform2f(tilt,x,y);
      gl.drawElements(gl.TRIANGLES,indices.length,gl.UNSIGNED_SHORT,0);
    };
  }

  // The same twisted strip drawn as continuous fibres on non-WebGL devices.
  function fibres(canvas) {
    const ctx=canvas.getContext("2d");
    if (!ctx)return ()=>{};
    const {sin,cos,PI}=Math;
    return (a,b,c,d,x,y)=>{
      const s=canvas.width/2, tilt=.45+y+.14*sin(b), yaw=x-.26;
      ctx.setTransform(s,0,0,-s,s,s);
      ctx.clearRect(-1,-1,2,2);
      ctx.rotate(c);
      ctx.lineWidth=.004;
      ctx.globalCompositeOperation="lighter";
      for(let j=0;j<78;j++) {
        const v=PI*j/78;
        ctx.beginPath();
        for(let i=0;i<=260;i++) {
          const t=4*PI*i/260, twist=1.5*t+a+.26*sin(2*t-b);
          const r=.575+.041*sin(3*t+b)+.356*cos(v)*cos(twist)-.124*sin(v)*sin(twist);
          const z=.356*cos(v)*sin(twist)+.124*sin(v)*cos(twist)+.175*sin(2*t+b);
          const z1=z*cos(tilt)+r*sin(t)*sin(tilt);
          const w=1-.17*(r*cos(t)*sin(yaw)+z1*cos(yaw));
          ctx.lineTo((r*cos(t)*cos(yaw)-z1*sin(yaw))/w,(r*sin(t)*cos(tilt)-z*sin(tilt))/w);
        }
        ctx.strokeStyle="hsla("+(220+44*cos(v*4)+d*90)+",96%,73%,"+(j%7?.19:.52)+")";
        ctx.stroke();
      }
    };
  }
  return (host)=>{
    let canvas=document.createElement("canvas");
    const gl=canvas.getContext("webgl",{alpha:true,antialias:true,powerPreference:"low-power"});
    let render=gl&&surface(gl);
    if(!render) {
      canvas=document.createElement("canvas");
      render=fibres(canvas);
    } else {
      canvas.addEventListener("webglcontextlost",e=>{e.preventDefault();cancelAnimationFrame(frame);});
      canvas.addEventListener("webglcontextrestored",()=>{render=surface(gl);refresh();});
    }
    const meta=document.querySelector(".repo-workspace")?.dataset||{};
    const seed=Number(meta.seed||0)/360;
    const profile=new Float32Array([seed*6.28,Math.min(1,Math.log2(1+Number(meta.files||0))/7),
      Math.min(2,Math.log2(Math.max(1,Number(meta.heads||1))))]);
    const speed=.81+Math.min(.8,Number(meta.activity||0)*.055);
    const hue=Number(meta.hue||0)+seed*42-21;
    const point=new Float32Array([0,0,0,0]);
    canvas.style.filter="hue-rotate("+hue+"deg)";
    host.append(canvas);
    const stage=host.closest(".review-grid,#star-map,.tour");
    let aimX=0,aimY=0,pressure=0,velocity=0,impulse=0;
    function wave(scale=1){if(moving())impulse=Math.min(1.3,scale);}
    document.addEventListener("orbit:push",()=>wave(1.25));
    let frame=0, visible=false, last=0, time=0, x=0,y=0, tx=0,ty=0;
    let portion=0, progress=0, warm=0, heat=0;
    let lastHue;
    const moving=()=>orbitMotion.enabled() && !document.hidden;
    function draw() {
      if (!render || !host.clientWidth)return;
      const pixels=Math.min(820,Math.ceil(host.clientWidth*Math.min(2,devicePixelRatio)));
      if(canvas.width!==pixels) canvas.width=canvas.height=pixels;
      render(.63+seed*2+time*.19+progress*2.65,time*.28+progress*2.4+profile[0],
        .42+Math.sin(time*.19)*.35-progress*1.4,heat,x,y,profile,point);
      if(stage) {
        const tint=Math.round(239+hue+19*Math.sin(time*.6+progress*2)+heat*81);
        if(lastHue!==tint)stage.style.setProperty("--reflection","hsla("+tint+",85%,72%,.21)");
        lastHue=tint;
      }
    }
    function paint(now) {
      frame=requestAnimationFrame(paint);
      if(now-last<(gl?32:49))return;
      const dt=Math.min(.065,(now-last)/1000);
      last=now;time+=dt*speed;
      point[0]+=(aimX-point[0])*.24;point[1]+=(aimY-point[1])*.24;
      velocity+=((pressure-point[2])*102-12*velocity)*dt;
      point[2]+=velocity*dt;
      point[3]=impulse*Math.sin(impulse*6.28);impulse*=Math.exp(-2.6*dt);
      const blend=1-Math.exp(-6.4*dt);
      x+=(tx-x)*blend; y+=(ty-y)*blend;
      heat+=(warm-heat)*blend;progress+=(portion-progress)*blend;
      draw();
    }
    function refresh() {
      cancelAnimationFrame(frame);frame=0;
      if(!visible || document.hidden || (!host.closest("dialog") && document.querySelector("dialog[open]")))return;
      if(moving())frame=requestAnimationFrame(paint);
      else {heat=warm;progress=portion;draw();}
    }
    const parent=host.parentElement;
    parent.addEventListener("pointermove",e=>{
      const rect=parent.getBoundingClientRect();
      tx=(e.clientX-rect.left)/rect.width-.5;
      ty=.5-(e.clientY-rect.top)/rect.height;
      const box=host.getBoundingClientRect();
      if(!box.width||!box.height)return;
      aimX=2*(e.clientX-box.left)/box.width-1;
      aimY=1-2*(e.clientY-box.top)/box.height;
      pressure=Math.max(0,Math.min(1,(1.45-Math.hypot(aimX,aimY))*3));
    },{passive:true});
    parent.addEventListener("pointerleave",()=>{tx=ty=pressure=0;});
    new IntersectionObserver(([entry])=>{visible=entry.isIntersecting;refresh();}).observe(host);
    new ResizeObserver(()=>{if(visible && !frame)draw();}).observe(host);
    for(const modal of document.querySelectorAll("dialog"))new MutationObserver(refresh).observe(modal,{attributes:true,attributeFilter:["open"]});
    document.addEventListener("visibilitychange",refresh);
    document.addEventListener("orbit:motion",refresh);
    return (fraction,removed=false,pulse=0)=>{
      if(pulse)wave(pulse);
      portion=fraction;warm=Number(removed);
      if(!frame)refresh();
    };
  };
})();
