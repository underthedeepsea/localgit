// Only decorate text nodes. Copying always uses the original Git payload.
const source = document.getElementById("repo-source");
const rows = Array.from(source.querySelectorAll(".source-text"));
const extension = source.dataset.file.split(".").pop().toLowerCase();
const languages = new Set(["go", "js", "jsx", "ts", "tsx", "java", "c", "h", "cpp", "cs", "rs", "swift", "kt", "py", "rb", "sh", "bash", "json"]);
const hashComments = ["py", "rb", "sh", "bash"].includes(extension);
const keywords = new Set((
  "package import func var const type interface struct map chan go defer fallthrough select range " +
  "for if else switch case break continue default return new let class extends enum implements " +
  "public private protected static final void this super export from try catch throw finally " +
  "async await function yield while do of in def as with pass except raise elif assert not and or " +
  "fn use mod pub mut match impl trait self where guard end then done fi"
).split(" "));
const primitives = new Set("int uint int32 int64 uint32 uint64 float float32 float64 double string char bool error rune byte any number boolean".split(" "));
const constants = new Set("nil null true false None True False undefined".split(" "));
const tokenPattern = /\/\/|\/\*|#|["'`]|[a-zA-Z_$][\w$]*|\b(?:0[xX][\da-fA-F_]+|\d[\d_.]*)|:=|=>|[=+*/<>!&|%:-]/g;

function identifyToken(word, next) {
  if (keywords.has(word)) return "keyword";
  if (primitives.has(word)) return "type";
  if (constants.has(word) || /^\d/.test(word)) return "constant";
  if (/^[a-zA-Z_$]/.test(word)) {
    if (next === "(") return "function";
    if (/^[A-Z]/.test(word)) return "type";
    if (next === ".") return "object";
    return "";
  }
  return "operator";
}

function colorSource() {
  let continuing = "";
  let spansLeft = 30000;
  for (const row of rows) {
    const line = row.textContent;
    let start = 0;
    const fragment = document.createDocumentFragment();
    tokenPattern.lastIndex = 0;
    while (tokenPattern.lastIndex < line.length) {
      let kind;
      let offset = 0;
      let end = 0;
      const word = continuing || tokenPattern.exec(line)?.[0];
      if (!word) break;
      if (!continuing) offset = tokenPattern.lastIndex - word.length;
      if (hashComments ? word === "#" : word === "//") {
        kind = "comment";
        end = line.length;
      } else if (!hashComments && word === "/*") {
        const close = line.indexOf("*/", tokenPattern.lastIndex);
        continuing = close < 0 ? word : "";
        kind = "comment";
        end = close < 0 ? line.length : close + 2;
      } else if (word === '"' || word === "'" || word === "`") {
        kind = "string";
        end = tokenPattern.lastIndex;
        continuing = word === "`" ? word : "";
        while (end < line.length) {
          const c = line[end++];
          if (c === "\\" && !(extension === "go" && word === "`")) {
            end = Math.min(line.length, end + 1);
          } else if (c === word) {
            continuing = "";
            break;
          }
        }
      } else {
        end = tokenPattern.lastIndex;
        kind = identifyToken(word, line[end]);
        if (!kind) continue;
      }
      if (--spansLeft < 0) return;
      if (start < offset) fragment.append(line.slice(start, offset));
      const token = document.createElement("span");
      token.className = "syntax-" + kind;
      token.textContent = line.slice(offset, end);
      fragment.append(token);
      tokenPattern.lastIndex = start = end;
    }
    if (start) {
      fragment.append(line.slice(start));
      row.replaceChildren(fragment);
    }
  }
}

function buildOutline() {
  const panel = document.querySelector(".symbols");
  const list = panel.querySelector("ul");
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
  }
  panel.hidden = !list.childElementCount;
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
  new ResizeObserver(draw).observe(source);
  draw();
}

initializeLineLinks(source);
if (languages.has(extension)) {
  colorSource();
  buildOutline();
}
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
