const copyStatus = document.getElementById("copy-status");
const copyDialog = document.getElementById("manual-copy");
const manualContent = document.getElementById("manual-copy-content");
const copyTimers = new WeakMap();
let manualCopy;

function textToCopy(target) {
  if (target.dataset.copyBase64 !== undefined) {
    const bytes = Uint8Array.from(atob(target.dataset.copyBase64), (byte) => byte.charCodeAt(0));
    return new TextDecoder("utf-8", { ignoreBOM: true, fatal: true }).decode(bytes);
  }
  return target instanceof HTMLInputElement ? target.value : target.textContent;
}

function showCopied(button) {
  copyStatus.textContent = "已复制到剪贴板。";
  button.classList.add("copied");
  clearTimeout(copyTimers.get(button));
  copyTimers.set(button, setTimeout(() => button.classList.remove("copied"), 1800));
}

function showManualCopy(value, button) {
  manualCopy = { value, button };
  manualContent.textContent = value;
  if (!copyDialog.open) {
    copyDialog.showModal();
  }
  manualContent.focus();
  const selection = window.getSelection();
  const range = document.createRange();
  range.selectNodeContents(manualContent);
  selection.removeAllRanges();
  selection.addRange(range);
  copyStatus.textContent = "浏览器无法自动复制。内容已选中，可手动复制。";
}

if (copyDialog) {
  copyDialog.addEventListener("close", () => {
    manualContent.textContent = "";
    manualCopy = undefined;
  });
  document.addEventListener("copy", (event) => {
    if (!copyDialog.open || !manualCopy || !event.clipboardData) {
      return;
    }
    event.clipboardData.setData("text/plain", manualCopy.value);
    event.preventDefault();
    showCopied(manualCopy.button);
    copyDialog.close();
  });
}

async function copyValue(button,value) {
  try {
    await navigator.clipboard.writeText(value);
    showCopied(button);
  } catch {
    showManualCopy(value, button);
  }
}

document.querySelectorAll("[data-copy]").forEach((button) => {
  button.addEventListener("click", () => copyValue(button,textToCopy(document.getElementById(button.dataset.copy))));
});

function initializeLineLinks(source) {
  const rows = Array.from(source.querySelectorAll(".source-line"));
  const numbers = rows.map((row) => row.querySelector("button"));
  const output = document.getElementById("permanent-link");
  const copy = document.getElementById("copy-permalink");
  const status = document.getElementById("line-selection-status");
  let anchor = 0;
  let readyForSecond = false;
  let focusLine = 1;

  function setFocusable(line) {
    numbers[focusLine - 1].tabIndex = -1;
    numbers[line - 1].tabIndex = 0;
    focusLine = line;
  }

  function highlight(first, last, waiting) {
    anchor = first;
    readyForSecond = waiting;
    const low = Math.min(first, last);
    const high = Math.max(first, last);
    for (const [index, row] of rows.entries()) {
      const active = first !== 0 && index + 1 >= low && index + 1 <= high;
      row.classList.toggle("selected-line", active);
      if (numbers[index].getAttribute("aria-pressed") !== String(active)) {
        numbers[index].setAttribute("aria-pressed", String(active));
      }
    }

    document.dispatchEvent(new CustomEvent("orbit:lines", {detail:{low,high}}));
    copy.disabled = first === 0;
    if (first === 0) {
      output.value = "";
      status.textContent = "点击行号选一行，再点另一行选范围。";
      return;
    }
    const link = new URL(source.dataset.permalink, window.location.origin);
    link.hash = low === high ? "L" + low : "L" + low + "-L" + high;
    output.value = link.href;
    status.textContent = low === high
      ? "已选中第 " + low + " 行。再点一行可选范围。"
      : "已选中第 " + low + "–" + high + " 行。";
  }

  function select(line, extend) {
    setFocusable(line);
    if (anchor && (extend || (readyForSecond && anchor !== line))) {
      highlight(anchor, line, false);
    } else {
      highlight(line, line, true);
    }
  }

  source.addEventListener("click", (event) => {
    const row = event.target.closest(".source-line");
    if (row && (event.shiftKey || event.target.closest("button") || window.getSelection().isCollapsed)) {
      select(Number(row.id.slice(1)), event.shiftKey);
    }
  });

  source.addEventListener("keydown", (event) => {
    const number = event.target.closest("[data-line]");
    if (!number) {
      return;
    }
    const line = Number(number.dataset.line);
    if (event.shiftKey && (event.key === "Enter" || event.key === " ")) {
      event.preventDefault();
      select(line, true);
      return;
    }
    let next;
    switch (event.key) {
      case "ArrowUp": next = Math.max(1, line - 1); break;
      case "ArrowDown": next = Math.min(rows.length, line + 1); break;
      case "Home": next = 1; break;
      case "End": next = rows.length; break;
      default: return;
    }
    event.preventDefault();
    setFocusable(next);
    numbers[next - 1].focus();
    if (event.shiftKey) {
      highlight(anchor || line, next, false);
    }
  });

  function openFragment() {
    const match = /^#L([1-9][0-9]*)(?:-L([1-9][0-9]*))?$/.exec(window.location.hash);
    const first = match ? Number(match[1]) : 0;
    const last = match ? Number(match[2] || match[1]) : 0;
    if (!first || first > rows.length || last > rows.length) {
      highlight(0, 0, false);
      return;
    }
    highlight(first, last, first === last);
    setFocusable(first);
    const row = rows[Math.min(first, last) - 1];
    requestAnimationFrame(() => row.scrollIntoView({ block: "center", inline: "nearest" }));
  }

  window.addEventListener("hashchange", openFragment);
  document.querySelector(".symbols").addEventListener("click", (event) => {
    const link = event.target.closest("a");
    if (link && link.hash === window.location.hash) openFragment();
  });
  if (window.location.hash) {
    openFragment();
  }
  return (first,last=first)=>{
    if(!rows[first-1]||!rows[last-1])return;
    const hash="#L"+first+(first===last?"":"-L"+last);
    if(location.hash!==hash)history.pushState(null,"",hash);
    highlight(first,last,false);
    setFocusable(first);
    rows[first-1].scrollIntoView({block:"center",inline:"nearest"});
  };
}

const editor = document.querySelector(".editor");
const focusButton = document.getElementById("focus-code");
function setFocusMode(active) {
  const previous = editor.getBoundingClientRect();
  editor.classList.toggle("fullscreen", active);
  document.dispatchEvent(new Event("orbit:focus"));
  for(const surface of document.querySelectorAll(".top,.sky,.repo-nav,.explorer,.browse-toolbar")){
    orbitMotion.animate(surface,active?[{opacity:1,transform:"none"},{opacity:0,transform:"perspective(1100px) translateZ(-230px)"}]:
      [{opacity:0,transform:"perspective(1100px) translateZ(-230px)"},{opacity:1,transform:"none"}],400);
  }
  const next = editor.getBoundingClientRect();
  if (next.width && next.height) {
    orbitMotion.animate(editor,[
      {transformOrigin:"0 0",transform:"translate("+(previous.left-next.left)+"px,"+(previous.top-next.top)+"px) scale("+(previous.width/next.width)+","+(previous.height/next.height)+")"},
      {transformOrigin:"0 0",transform:"none"}],375);
  }
  focusButton.setAttribute("aria-pressed", String(active));
  focusButton.title = active ? "退出专注阅读 (Esc)" : "专注阅读";
  focusButton.setAttribute("aria-label", focusButton.title);
  for (const child of document.body.children) {
    if (child.contains(editor)) continue;
    child.inert = active;
  }
  for (const sibling of document.querySelectorAll(".browse-toolbar, .explorer")) {
    sibling.inert = active;
  }
  focusButton.focus({ preventScroll: true });
}
if (focusButton) {
  focusButton.addEventListener("click", () => setFocusMode(!editor.classList.contains("fullscreen")));
}

const menus = document.querySelectorAll(".clone-menu, .branch-menu, .archive-menu");
const currentTab = document.querySelector(".repo-tabs a[aria-current]");
if (currentTab) {
  const strip = currentTab.parentElement;
  if (currentTab.offsetLeft + currentTab.offsetWidth > strip.clientWidth) {
    strip.scrollLeft = currentTab.offsetLeft - (strip.clientWidth - currentTab.offsetWidth) / 2;
  }
}
document.addEventListener("click", event => {
  for (const menu of menus) {
    if (!menu.contains(event.target)) menu.open = false;
  }
});
document.addEventListener("keydown", event => {
  if (event.key !== "Escape" || document.querySelector("dialog[open]")) return;
  for (const menu of menus) {
    if (menu.open) {
      menu.open = false;
      menu.querySelector("summary").focus();
      return;
    }
  }
  if (editor?.classList.contains("fullscreen")) setFocusMode(false);
});

const lineReview = document.getElementById("line-review");
if (lineReview) {
  document.querySelectorAll("[data-review-file]").forEach((button) => {
    button.addEventListener("click", () => {
      const { reviewFile, reviewLine, reviewSide } = button.dataset;
      lineReview.elements.file.value = reviewFile;
      lineReview.elements.line.value = reviewLine;
      lineReview.elements.side.value = reviewSide;
      const label = document.getElementById("line-review-label");
      label.textContent = "行内评论 · 文件 " + reviewFile + " · " + (reviewSide === "new" ? "新版" : "旧版") + "第 " + reviewLine + " 行";
      lineReview.hidden = false;
      document.getElementById("line-review-body").focus();
    });
  });
}
