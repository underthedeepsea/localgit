// Visual cues are optional. Navigation, clipboard payloads and patches stay native.
const orbitMotion = (() => {
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  try {if(document.body.matches(".view-tour") && localStorage.getItem("orbit.motion")==="off")document.documentElement.classList.add("still");} catch {}
  const enabled = () => !reduced.matches && !document.documentElement.classList.contains("still");
  const ease = "cubic-bezier(.18,.81,.24,1)";
  const effects = new Set();
  function animate(node, frames, duration, delay = 0) {
    if (!enabled() || !node?.animate) return;
    const effect = node.animate(frames, {duration, delay, easing:ease, fill:"backwards"});
    effects.add(effect);
    effect.onfinish = effect.oncancel = () => effects.delete(effect);
  }
  function refresh() {
    if (!enabled()) for (const effect of effects) effect.cancel();
    document.dispatchEvent(new Event("orbit:motion"));
  }
  new MutationObserver(refresh).observe(document.documentElement, {attributes:true, attributeFilter:["class"]});
  reduced.addEventListener("change", refresh);
  function cascade(nodes) {
    Array.from(nodes).slice(0,24).forEach((node,i) => animate(node,
      [{opacity:.35,transform:"translateY(9px)"},{opacity:1,transform:"none"}],410,i*24));
  }
  function reveal(panel) {
    if(!enabled())return;
    const source=panel.querySelector(".file-content");
    if(!source)return;
    const box=source.getBoundingClientRect();
    const elements=[];
    for (const row of source.querySelectorAll(".source-line")) {
      const bounds=row.getBoundingClientRect();
      if(bounds.top>box.bottom)break;
      if(bounds.bottom>=box.top)elements.push(row);
    }
    cascade(elements);
  }
  function svg(tag, attrs, parent) {
    const node = document.createElementNS("http://www.w3.org/2000/svg",tag);
    for (const [key,value] of Object.entries(attrs)) node.setAttribute(key,value);
    parent.append(node);
    return node;
  }

  const codeWindow = document.querySelector(".source-window");
  if(codeWindow) {
    requestAnimationFrame(()=>reveal(codeWindow));
    document.addEventListener("orbit:lines", ({detail:{low,high}}) => {
      const start = document.getElementById("L"+low);
      const end = document.getElementById("L"+high);
      for (const row of codeWindow.querySelectorAll(".edge-start,.edge-end")) row.classList.remove("edge-start","edge-end");
      if (!start || !end) return;
      start.classList.add("edge-start");end.classList.add("edge-end");
      animate(start.querySelector(".source-text"),[{transform:"translateX(6px)",opacity:.55},{transform:"none",opacity:1}],420);
      if (low!==high) animate(end,[{opacity:.48},{opacity:1}],340);
    });
  }
  cascade(document.querySelectorAll(".directory-layout .file-list li"));
  for (const link of document.querySelectorAll(".file-list a,.tree-list a,.repo-tabs a")) {
    link.addEventListener("click",()=>animate(link,[{opacity:1},{opacity:.55},{opacity:1}],300));
  }
  return {enabled,animate,reveal,cascade,svg};
})();
