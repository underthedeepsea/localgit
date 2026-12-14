// Render syntax through textContent only. Original copy payloads stay untouched.
const highlightCode = (() => {
  const languages = new Set(["go", "js", "jsx", "ts", "tsx", "java", "c", "h", "cpp", "cs", "rs", "swift", "kt", "py", "rb", "sh", "bash", "json"]);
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

  return (rows, path) => {
    const extension = path.split(".").pop().toLowerCase();
    if (!languages.has(extension)) return;
    const hashComments = ["py", "rb", "sh", "bash"].includes(extension);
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
  };
})();
