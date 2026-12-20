import { shareSizes } from "./dsm.js";
import { api, formatCount, formatSize, h, run } from "./ui.js";

/** The scan status with its button. Calls onFinished when a running scan ends. Returns {element, stop}. */
export function scanPanel(onFinished) {
  const text = h("div", { class: "grow", role: "status" });
  const bar = h("progress", { hidden: true, "aria-label": "Scan progress" });
  const button = h("button", { class: "primary" });
  const element = h("div", { class: "panel row" }, text, bar, button);
  let timer;
  let wasRunning = false;
  let isStopped = false;
  let sizes; // of the folders that were not scanned before, from DSM

  const refresh = async () => {
    clearTimeout(timer);
    const state = await api("GET", "scan");
    if (isStopped) return;
    if (state.isRunning && state.unknownFolders.length && !sizes) {
      sizes = new Map();
      shareSizes().then((found) => { sizes = found; }).catch(() => {}); // it works without them
    }
    bar.hidden = !state.isRunning;
    if (state.isRunning) {
      const { text: progress, part } = progressOf(state, sizes ?? new Map());
      text.textContent = part === undefined ? progress : `${progress} (${Math.floor(part * 100)} %)`;
      if (part === undefined) bar.removeAttribute("value");
      else bar.value = part;
    } else {
      sizes = undefined; // ask again in the next scan
      text.textContent = describe(state);
    }
    button.textContent = state.isRunning ? "Stop" : "Scan now";
    button.className = state.isRunning ? "" : "primary";
    button.onclick = () => run(button, async () => {
      await api(state.isRunning ? "DELETE" : "POST", "scan");
      wasRunning = true; // a short scan can end before the next look
      await refresh();
    });
    if (state.isRunning) timer = setTimeout(() => refresh().catch(() => { timer = setTimeout(refresh, 5000); }), 1000);
    if (wasRunning && !state.isRunning) onFinished?.();
    wasRunning = state.isRunning;
  };
  run(null, refresh);
  return { element, stop: () => { isStopped = true; clearTimeout(timer); } };
}

/** What to show while a scan runs: the text, and the bar from 0 to 1, or undefined when the end is not known. */
function progressOf(state, sizes) {
  if (state.phase === "files") {
    const isKnown = state.unknownFolders.every((folder) => sizes.has(folder));
    const total = state.unknownFolders.reduce((sum, folder) => sum + (sizes.get(folder) ?? 0), state.bytesExpected);
    const found = `${formatCount(state.files, "file")}, ${formatSize(state.bytes)}`;
    // Folders can have grown since, or DSM counts in another way.
    if (!isKnown || state.bytes > total) return { text: `Step 1 of 3, looking for files: ${found}` };
    return { text: `Step 1 of 3, looking for files: ${found} of about ${formatSize(total)}`, part: state.bytes / total };
  }
  if (state.phase === "samples") {
    return {
      text: `Step 2 of 3, checking files of the same size: ${state.filesSampled.toLocaleString("en")} of ${state.filesToSample.toLocaleString("en")}`,
      part: state.filesToSample ? state.filesSampled / state.filesToSample : 1,
    };
  }
  return {
    text: `Step 3 of 3, comparing possible duplicates: ${formatSize(state.bytesRead)} of ${formatSize(state.bytesToRead)} read`,
    part: state.bytesToRead ? Math.min(1, state.bytesRead / state.bytesToRead) : 1,
  };
}

function describe(state) {
  const files = `${formatCount(state.files, "file")} (${formatSize(state.bytes)})`;
  if (!state.result) return "No scan yet.";
  const finished = new Date(state.finished).toLocaleString();
  const unreadable = state.unreadable ? ` ${formatCount(state.unreadable, "file or folder", "files or folders")} could not be read.` : "";
  return {
    done: `Last scan: ${finished}, ${files}.${unreadable}`,
    stopped: `The scan was stopped on ${finished}. The next one continues from there.`,
    failed: `The scan failed on ${finished}. The log of the package has the details.`,
  }[state.result];
}
