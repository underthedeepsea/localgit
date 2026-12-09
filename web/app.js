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

function showCopied(button, label) {
  copyStatus.textContent = "已复制到剪贴板。";
  button.textContent = "已复制";
  clearTimeout(copyTimers.get(button));
  copyTimers.set(button, setTimeout(() => { button.textContent = label; }, 2000));
}

function showManualCopy(value, button, label) {
  manualCopy = { value, button, label };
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
    showCopied(manualCopy.button, manualCopy.label);
    copyDialog.close();
  });
}

document.querySelectorAll("[data-copy]").forEach((button) => {
  const label = button.textContent;
  button.addEventListener("click", async () => {
    const target = document.getElementById(button.dataset.copy);
    const value = textToCopy(target);
    try {
      await navigator.clipboard.writeText(value);
      showCopied(button, label);
    } catch {
      showManualCopy(value, button, label);
    }
  });
});
