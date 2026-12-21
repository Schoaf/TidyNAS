// Files that resemble each other without being identical. Nothing is selected for removal in advance.
import { cleanUp } from "./cleanup.js";
import { fileStationLink } from "./dsm.js";
import { scanPanel } from "./scan.js";
import { api, formatCount, formatSize, h, run, thumbnailURL, toast } from "./ui.js";

export const similar = { title: "Similar", render };

const kinds = {
  photo: {
    title: "Same photo",
    hint: "The same picture in another size, quality or format, for example from a messenger, or with small changes.",
    hasPictures: true,
  },
  series: {
    title: "Photo series",
    hint: "Photos that were taken within seconds and look alike. The suggestion is only the sharpest one, so look at faces yourself.",
    hasPictures: true,
  },
  video: {
    title: "Same video",
    hint: "The same video in another size, quality or format. Videos of the same length are compared by pictures from inside, or else by their preview and name.",
    hasPictures: true,
  },
  music: {
    title: "Same song",
    hint: "The same artist, title and length in another format or quality. If the album differs, you may want to keep both.",
  },
  document: {
    title: "Same document",
    hint: "The same text in another format or version, such as a PDF and the Word file it was made from, or an older draft. Documents without readable text, such as scans, only count with the same name in another format. Look at the differences before you remove a version.",
  },
};

/** What to compare: the text, and a number where more is better. Without a number no value is better. */
const facts = {
  Artist: ({ details: { artist } }) => artist && [artist],
  Title: ({ details: { title } }) => title && [title],
  Album: ({ details: { album } }) => album && [album],
  Format: ({ path, details: { isLossless } }, kind) => (kind === "music" || kind === "document")
    && [`${path.split(".").pop().toUpperCase()}${isLossless ? ", lossless" : ""}`, kind === "music" ? (isLossless ? 1 : 0) : undefined],
  "Same text": ({ sameText }, kind) => kind === "document" && sameText !== undefined && [`${sameText} %`],
  Pages: ({ details: { pages } }) => pages && [String(pages), pages],
  Words: ({ details: { words } }) => words && [words.toLocaleString("en"), words],
  Resolution: ({ details: { width, height } }) => width && [`${width} × ${height}`, width * height],
  Size: ({ size }) => [formatSize(size), size],
  Length: ({ details: { duration } }) => duration && [formatDuration(duration)],
  Bitrate: ({ size, details: { duration } }) => duration && [`${formatSize(size / duration * 8).replace("B", "bit")}/s`, size / duration],
  Sharpness: ({ details: { sharpness } }, kind) => kind === "series" && sharpness > 0 && [String(sharpness), sharpness],
  Taken: ({ details: { taken } }) => taken && [new Date(taken).toLocaleString(undefined, { timeZone: "UTC" })],
  Camera: ({ details: { camera } }) => camera && [camera],
  Location: ({ details: { hasLocation } }) => hasLocation && ["yes"],
  "File date": ({ modified }) => [new Date(modified).toLocaleString()],
};

function formatDuration(seconds) {
  const whole = Math.round(seconds);
  const parts = [Math.floor(whole / 3600), Math.floor(whole / 60) % 60, whole % 60];
  return (parts[0] ? parts : parts.slice(1)).map((part, index) => (index ? String(part).padStart(2, "0") : part)).join(":");
}

const nameOf = (file) => file.path.split("/").pop();
const folderOf = (file) => file.path.slice(0, file.path.lastIndexOf("/") + 1);

function render(main) {
  const kind = h("select", { "aria-label": "Kind" }, Object.entries(kinds).map(([value, { title }]) => h("option", { value }, title)));
  const folder = h("select", { "aria-label": "Folder" }, h("option", { value: "" }, "All folders"));
  const text = h("input", { type: "search", placeholder: "Name or folder", "aria-label": "Name or folder" });
  const hint = h("p", { class: "muted" });
  const summary = h("p", { class: "muted" });
  const list = h("div");
  const more = h("button", { hidden: true }, "Show more");
  let request = 0;

  const load = async (isMore) => {
    const current = ++request;
    const query = new URLSearchParams({ kind: kind.value, folder: folder.value, text: text.value, offset: isMore ? list.children.length : 0, limit: 20 });
    const page = await api("GET", `similar?${query}`);
    if (current !== request) return;
    if (!isMore) list.replaceChildren();
    list.append(...page.groups.map((group) => groupPanel(group, reload)));
    more.hidden = list.children.length >= page.total;
    hint.textContent = kinds[kind.value].hint + (kind.value === "video" && !analysis.hasFFmpeg()
      ? " FFmpeg was not found on this NAS. To compare pictures from inside videos, install the package FFmpeg from SynoCommunity and scan again." : "");
    summary.textContent = page.total
      ? `${formatCount(page.total, "group")}, up to ${formatSize(page.reclaimable)} could be freed. Green is the same in all files, yellow differs, bold is the best value.`
      : "Nothing to show.";
  };
  const reload = () => run(null, () => load(false));
  let timer;
  text.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(reload, 300); });
  kind.addEventListener("change", reload);
  folder.addEventListener("change", reload);
  more.addEventListener("click", () => run(more, () => load(true)));

  const scan = scanPanel(() => analysis.refresh());
  const analysis = analysisPanel(reload);
  main.append(h("h1", {}, "Similar files"), scan.element, analysis.element, h("div", { class: "row" }, kind, folder, text), hint, summary, list, more);
  run(null, async () => {
    const shares = await api("GET", "shares");
    folder.append(...shares.filter((share) => share.isSelected).map((share) => h("option", { value: share.path }, share.name)));
  });
  reload();
  return () => { request++; scan.stop(); analysis.stop(); clearTimeout(timer); };
}

/** Shows how far the files are compared. This goes on after a scan and can be interrupted. */
function analysisPanel(onFinished) {
  const text = h("div", { class: "grow", role: "status" });
  const bar = h("progress", { "aria-label": "Progress" });
  const button = h("button");
  const element = h("div", { class: "panel row", hidden: true }, text, bar, button);
  let timer;
  let wasRunning = false;
  let isStopped = false;
  let hasFFmpeg = true;
  const refresh = async () => {
    clearTimeout(timer);
    const state = await api("GET", "analysis");
    if (isStopped) return;
    hasFFmpeg = state.hasFFmpeg;
    element.hidden = !state.isRunning && state.result !== "stopped" && state.result !== "failed";
    const counts = `${state.done.toLocaleString("en")} of ${state.total.toLocaleString("en")}`;
    text.textContent = state.isRunning
      ? `Looking into ${state.kind || "file"} files… ${counts}. The first time can take hours. You can already clean up.`
      : state.result === "failed" ? "Looking for similar files failed. The log of the package has the details."
        : "Looking for similar files was paused. It continues where it was.";
    bar.hidden = !state.isRunning;
    bar.max = state.total || 1;
    bar.value = state.done;
    button.textContent = state.isRunning ? "Pause" : "Continue";
    button.onclick = () => run(button, async () => { await api(state.isRunning ? "DELETE" : "POST", "analysis"); wasRunning = true; await refresh(); });
    if (state.isRunning) timer = setTimeout(() => refresh().catch(() => { timer = setTimeout(refresh, 5000); }), 2000);
    if (wasRunning && !state.isRunning) onFinished();
    wasRunning = state.isRunning;
  };
  run(null, refresh);
  return { element, hasFFmpeg: () => hasFFmpeg, refresh: () => run(null, async () => { wasRunning = true; await refresh(); }), stop: () => { isStopped = true; clearTimeout(timer); } };
}

const refOf = ({ path, version }) => ({ path, version });

function groupPanel(group, reload) {
  const { files, keepReason } = group;
  const { hasPictures } = kinds[group.kind];
  const boxes = files.map((file) => h("input", { type: "checkbox", checked: true, "aria-label": `Keep ${file.path}`, onchange: () => update() }));
  const split = () => ({ keep: files.filter((_, index) => boxes[index].checked), removed: files.filter((_, index) => !boxes[index].checked) });

  const suggested = h("button", { onclick: () => { boxes.forEach((box, index) => { box.checked = index === 0; }); update(); } }, "Keep only the suggested one");
  const keepAll = h("button", {
    title: "Hide this group until another similar file turns up.",
    onclick: () => run(keepAll, async () => {
      const { id } = await api("POST", "similar/keep", files.map(refOf));
      panel.remove();
      toast("All files stay.", { action: "Undo", onAction: () => run(null, async () => { await api("DELETE", `similar/keep/${id}`); reload(); }) });
    }),
  }, "Keep all");
  const remove = h("button", {
    class: "primary",
    onclick: () => run(remove, async () => {
      const { keep, removed } = split();
      await cleanUp({ similar: [{ keep: keep.map(refOf), remove: removed.map(refOf) }] }, reload);
      panel.remove();
    }).then(update),
  });
  const update = () => {
    const { keep, removed } = split();
    const bytes = removed.reduce((sum, file) => sum + file.size, 0);
    remove.textContent = removed.length ? `Remove ${removed.length} (${formatSize(bytes)})` : "Remove 0";
    remove.disabled = !removed.length || !keep.length;
    cards.forEach((card, index) => card.classList.toggle("removed", !boxes[index].checked));
  };

  const table = compareFacts(files, group.kind);
  const cards = files.map((file, index) => h("div", { class: "similar-file" },
    hasPictures && pictureButton(file, () => showPictures(files, index, boxes, table, update)),
    h("label", { class: "path" }, boxes[index], " ", h("strong", {}, nameOf(file))),
    h("div", { class: "muted path" }, folderOf(file), " ", fileStationLink(file.path)),
    index === 0 && h("span", { class: "badge", title: `Suggested to keep: ${keepReason}` }, keepReason),
    file.copies > 0 && h("span", { class: "badge new", title: "Identical files are listed under Duplicates." }, `+ ${formatCount(file.copies, "identical copy", "identical copies")}`),
    factList(table, index)));
  const panel = h("section", { class: "panel" },
    h("div", { class: "row" }, h("strong", { class: "grow" }, formatCount(files.length, "file")),
      h("span", { class: "muted" }, `${formatSize(group.reclaimable)} extra`), suggested, keepAll, remove),
    h("div", { class: "similar-files" }, cards));
  update();
  return panel;
}

/** For each fact, the text per file, whether all are the same, and which ones are the best. */
function compareFacts(files, kind) {
  return Object.entries(facts).map(([label, read]) => {
    const values = files.map((file) => read(file, kind) || null);
    const texts = values.map((value) => value?.[0] ?? "–");
    const numbers = values.map((value) => value?.[1]);
    const isSame = texts.every((value) => value === texts[0]);
    const best = Math.max(...numbers.map((number) => number ?? -Infinity));
    return { label, texts, isSame, isBest: numbers.map((number) => !isSame && number !== undefined && number === best), isEmpty: values.every((value) => !value) };
  }).filter((fact) => !fact.isEmpty);
}

const factList = (table, index) => h("dl", { class: "facts" }, table.flatMap(({ label, texts, isSame, isBest }) => [
  h("dt", {}, label),
  h("dd", {}, h(isBest[index] ? "strong" : "span", { class: `part ${isSame ? "same" : "similar"}` }, texts[index]))]));

function pictureButton(file, onclick) {
  const placeholder = () => h("span", { class: "placeholder" }, nameOf(file).split(".").pop().toUpperCase());
  const image = h("img", { alt: "", loading: "lazy", src: thumbnailURL(file, "small"), onerror: () => image.replaceWith(placeholder()) });
  return h("button", { class: "picture", "aria-label": `Large view of ${nameOf(file)}`, onclick }, image);
}

/**
 * All files of a group side by side and large. A click on a picture shows all of them in full size at the same spot,
 * the smaller ones enlarged to the largest,
 * and they scroll together, so that small differences stand out.
 */
function showPictures(files, index, boxes, table, onChange) {
  const frames = [];
  let isZoomed = false;
  let isSyncing = false;
  const zoom = h("button", {}, "Full size");
  const setZoom = (zoomed, part = { x: 0.5, y: 0.5 }) => {
    isZoomed = zoomed;
    dialog.classList.toggle("zoomed", zoomed);
    zoom.textContent = zoomed ? "Fit to window" : "Full size";
    const width = Math.max(...frames.map((frame) => frame.firstChild.naturalWidth));
    for (const frame of frames) frame.firstChild.style.width = zoomed && width ? `${width}px` : "";
    if (!zoomed) return;
    isSyncing = true;
    for (const frame of frames) {
      frame.scrollLeft = part.x * frame.scrollWidth - frame.clientWidth / 2;
      frame.scrollTop = part.y * frame.scrollHeight - frame.clientHeight / 2;
    }
    requestAnimationFrame(() => { isSyncing = false; });
  };
  const follow = (source) => {
    if (isSyncing || !isZoomed) return;
    isSyncing = true;
    const x = source.scrollLeft / Math.max(1, source.scrollWidth - source.clientWidth);
    const y = source.scrollTop / Math.max(1, source.scrollHeight - source.clientHeight);
    for (const frame of frames.filter((other) => other !== source)) {
      frame.scrollLeft = x * (frame.scrollWidth - frame.clientWidth);
      frame.scrollTop = y * (frame.scrollHeight - frame.clientHeight);
    }
    requestAnimationFrame(() => { isSyncing = false; });
  };
  const sides = files.map((file, position) => {
    const image = h("img", {
      alt: "", src: thumbnailURL(file, "large"),
      onclick: (event) => {
        const box = image.getBoundingClientRect();
        setZoom(!isZoomed, { x: (event.clientX - box.left) / box.width, y: (event.clientY - box.top) / box.height });
      },
    });
    const frame = h("div", { class: "frame", onscroll: () => follow(frame) }, image);
    frames.push(frame);
    const keep = h("input", { type: "checkbox", checked: boxes[position].checked, onchange: () => { boxes[position].checked = keep.checked; onChange(); side.classList.toggle("removed", !keep.checked); } });
    const side = h("div", { class: `side${position === index ? " current" : ""}${keep.checked ? "" : " removed"}` }, frame,
      h("div", { class: "about" },
        h("label", { class: "path" }, keep, ` Keep ${position + 1}: `, h("strong", {}, nameOf(file))),
        h("div", { class: "muted path" }, folderOf(file), " ", fileStationLink(file.path)),
        factList(table, position)));
    return side;
  });
  zoom.addEventListener("click", () => setZoom(!isZoomed));
  const dialog = h("dialog", { class: "preview side-by-side", tabindex: -1, onclose: () => dialog.remove() },
    h("div", { class: "sides" }, sides),
    h("div", { class: "row" }, h("span", { class: "grow muted" }, "Click a picture to see all at full size at that spot. They move together."),
      zoom, h("button", { onclick: () => dialog.close() }, "Close")));
  document.body.append(dialog);
  dialog.showModal();
  dialog.focus();
  sides[index].scrollIntoView({ inline: "nearest" });
}
