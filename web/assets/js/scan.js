import { shareSizes } from "./dsm.js";
import { api, formatCount, formatSize, h, run } from "./ui.js";

/** The scan status with its button. Calls onFinished when a running scan ends. Returns {element, stop}. */
export function scanPanel(onFinished) {
  const text = h("div", { class: "grow", role: "status" });
  const bar = h("progress", { hidden: true, "aria-label": "Scan progress" });
  const button = h("button", { class: "primary" });
  const fresh = h("button", { class: "quiet", hidden: true, title: "Forget where the paused scan was and find all files again." }, "Start over");
  const summary = h("summary", { title: "Show all steps" });
  const list = stepList();
  const details = h("details", { class: "grow", hidden: true }, summary, list.element);
  const element = h("div", { class: "panel row" }, text, details, bar, fresh, button);
  let timer;
  let wasRunning = false;
  let isStopped = false;
  let sizes; // of the folders that were not scanned before, from DSM

  const refresh = async () => {
    clearTimeout(timer);
    const state = await api("GET", "scan");
    if (isStopped) return;
    // Keep asking while a scan runs, even if showing one state fails.
    try {
      show(state);
    } finally {
      if (state.isRunning) timer = setTimeout(() => refresh().catch(() => { timer = setTimeout(refresh, 5000); }), 1000);
    }
    if (wasRunning && !state.isRunning) onFinished?.();
    wasRunning = state.isRunning;
  };
  const show = (state) => {
    if (state.isRunning && state.unknownFolders.length && !sizes) {
      sizes = new Map();
      shareSizes().then((found) => { sizes = found; }).catch(() => {}); // it works without them
    }
    text.hidden = state.isRunning;
    details.hidden = bar.hidden = !state.isRunning;
    if (state.isRunning) {
      const index = phases.indexOf(state.phase);
      const progress = steps[index].progress(state, sizes ?? new Map());
      summary.textContent = `Step ${index + 1} of ${steps.length}, ${steps[index].name}: ${withPercent(progress)}`;
      setBar(bar, progress.part);
      list.update(state, sizes ?? new Map());
    } else {
      sizes = undefined; // ask again in the next scan
      text.textContent = describe(state);
    }
    button.textContent = state.isRunning ? "Pause" : state.canContinue ? "Continue" : "Scan now";
    button.title = state.isRunning ? "Stop for now. Continue picks up at the same step." : "";
    button.className = state.isRunning ? "" : "primary";
    fresh.hidden = !state.canContinue;
    const act = (clicked, path) => run(clicked, async () => {
      await api(state.isRunning ? "DELETE" : "POST", path);
      wasRunning = true; // a short scan can end before the next look
      await refresh();
    });
    button.onclick = () => act(button, "scan");
    fresh.onclick = () => act(fresh, "scan?from=start");
  };
  run(null, refresh);
  return { element, stop: () => { isStopped = true; clearTimeout(timer); } };
}

const phases = ["files", "samples", "hashes"];

/**
 * The steps of a scan. The progress is a text and a part from 0 to 1, which is undefined when the end is not known.
 */
const steps = [
  {
    name: "Find files",
    description: "Goes through the chosen folders and notes the name, size and date of each file.",
    progress(state, sizes) {
      const isKnown = state.unknownFolders.every((folder) => sizes.has(folder));
      const total = state.unknownFolders.reduce((sum, folder) => sum + (sizes.get(folder) ?? 0), state.bytesExpected);
      const found = `${formatCount(state.files, "file")}, ${formatSize(state.bytes)}`;
      // Folders can have grown since, or DSM counts in another way. Once it is done, only the real size counts.
      // Right at the start nothing is known yet, which would give 0 of 0.
      if (!isKnown || !total || state.bytes > total || state.phase !== "files") return { text: found };
      return { text: `${found} of about ${formatSize(total)}`, part: state.bytes / total };
    },
  },
  {
    name: "Quick check",
    description: "Only files of the same size can be identical. Reads the start and the end of those, which rules out most of them.",
    progress: ({ filesSampled, filesToSample, isFinding }) => (isFinding ? { text: "finding files of the same size…" } : {
      text: `${filesSampled.toLocaleString("en")} of ${formatCount(filesToSample, "file")}`, part: filesToSample ? filesSampled / filesToSample : 1,
    }),
  },
  {
    name: "Full comparison",
    description: "Reads the remaining files completely and compares their checksums. Files that did not change since the last scan are skipped.",
    progress: ({ bytesRead, bytesToRead, isFinding }) => (isFinding ? { text: "finding files with the same start and end…" } : {
      text: `${formatSize(bytesRead)} of ${formatSize(bytesToRead)}`, part: bytesToRead ? Math.min(1, bytesRead / bytesToRead) : 1,
    }),
  },
];

const withPercent = ({ text, part }) => (!Number.isFinite(part) ? text : `${text} (${Math.floor(part * 100)} %)`);

function setBar(bar, part) {
  // A progress bar refuses NaN and Infinity.
  if (!Number.isFinite(part)) bar.removeAttribute("value");
  else bar.value = part;
}

/** The list of all steps, to see what is done and what is still to come. */
function stepList() {
  const rows = steps.map(({ name, description }, index) => {
    const status = h("span", { class: "muted" });
    const bar = h("progress", { "aria-label": name });
    const element = h("li", {}, h("div", { class: "grow" }, h("strong", {}, `${index + 1}. ${name}`), h("div", { class: "muted" }, description)), status, bar);
    return { element, status, bar };
  });
  const update = (state, sizes) => {
    const current = phases.indexOf(state.phase);
    rows.forEach(({ element, status, bar }, index) => {
      const progress = steps[index].progress(state, sizes);
      element.classList.toggle("waiting", index > current);
      status.textContent = index > current ? "Waiting" : index < current ? `✓ ${progress.text}` : withPercent(progress);
      setBar(bar, index > current ? 0 : index < current ? 1 : progress.part);
    });
  };
  return { element: h("ul", { class: "files steps" }, rows.map((row) => row.element)), update };
}

function pausedText(state, finished) {
  const index = Math.max(0, phases.indexOf(state.phase));
  const where = `Paused on ${finished} in step ${index + 1} of ${steps.length}, ${steps[index].name}.`;
  if (state.canContinue) return `${where} Continue picks up there.`;
  if (index === 0) return `${where} The next scan starts over. Files that were read before are not read again.`;
  return `${where} The chosen folders changed since, so the next scan starts over.`;
}

function describe(state) {
  const files = `${formatCount(state.files, "file")} (${formatSize(state.bytes)})`;
  if (!state.result) return "No scan yet.";
  const finished = new Date(state.finished).toLocaleString();
  const unreadable = state.unreadable ? ` ${formatCount(state.unreadable, "file or folder", "files or folders")} could not be read.` : "";
  return {
    done: `Last scan: ${finished}, ${files}.${unreadable}`,
    paused: pausedText(state, finished),
    stopped: pausedText(state, finished),
    failed: `The scan failed on ${finished}. The log of the package has the details.`,
  }[state.result];
}
