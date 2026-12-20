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

  const refresh = async () => {
    clearTimeout(timer);
    const state = await api("GET", "scan");
    if (isStopped) return;
    text.textContent = describe(state);
    const isHashing = state.isRunning && state.phase === "hashes" && state.bytesToRead > 0;
    bar.hidden = !isHashing;
    if (isHashing) { bar.max = state.bytesToRead; bar.value = state.bytesRead; }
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

function describe(state) {
  const files = `${formatCount(state.files, "file")} (${formatSize(state.bytes)})`;
  if (state.isRunning) {
    return state.phase === "files" ? `Looking for files… ${files}`
      : `Comparing files… ${formatSize(state.bytesRead)} of ${formatSize(state.bytesToRead)} read`;
  }
  if (!state.result) return "No scan yet.";
  const finished = new Date(state.finished).toLocaleString();
  const unreadable = state.unreadable ? ` ${formatCount(state.unreadable, "file or folder", "files or folders")} could not be read.` : "";
  return {
    done: `Last scan: ${finished}, ${files}.${unreadable}`,
    stopped: `The scan was stopped on ${finished}. The next one continues from there.`,
    failed: `The scan failed on ${finished}. The log of the package has the details.`,
  }[state.result];
}
