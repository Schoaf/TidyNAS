// What takes up the space, by folder or as a list of the largest files.
import { cleanUp } from "./cleanup.js";
import { fileStationLink } from "./dsm.js";
import { types } from "./duplicates.js";
import { api, formatCount, formatSize, h, loadingIndicator, run, toast } from "./ui.js";

export const space = { title: "Disk space", render };

const filesPerPage = 50;
const nameOf = (path) => path.split("/").pop();

function render(main) {
  const mode = h("select", { "aria-label": "View" }, h("option", { value: "folders" }, "Folders"), h("option", { value: "files" }, "Largest files"));
  const type = h("select", { "aria-label": "Type" }, Object.entries(types).map(([value, text]) => h("option", { value }, text)));
  const text = h("input", { type: "search", placeholder: "Name or folder", "aria-label": "Name or folder" });
  const crumbs = h("div", { class: "row crumbs" });
  const list = h("div");
  const more = h("button", { hidden: true }, "Show more");
  const loadingFolder = loadingIndicator("Reading the folder…");
  const loadingFiles = loadingIndicator("Loading files…");
  let folder = "";
  let shown = 0;
  let request = 0;
  let largest = 1;

  const open = (path) => { folder = path; reload(); };

  const removeButton = (what, cleanup) => {
    const button = h("button", { "aria-label": `Remove ${what}`, onclick: () => {
      if (!confirm(`Move ${what} to the quarantine? You can restore it from there. The space is free once you delete it there.`)) return;
      run(button, async () => {
        await cleanUp(cleanup, reload);
        button.closest("li").remove();
      });
    } }, "Remove");
    return button;
  };

  const folderRow = (item) => h("li", {},
    h("span", { class: "path" }, "📁 ", h("button", { class: "link", onclick: () => open(item.path) }, nameOf(item.path)), " ", fileStationLink(`${item.path}/`), " ",
      h("span", { class: "muted" }, formatCount(item.files, "file"))),
    h("meter", { max: largest, value: item.size, "aria-hidden": "true" }),
    h("span", { class: "size" }, formatSize(item.size)),
    folder ? removeButton(`“${nameOf(item.path)}” with ${formatCount(item.files, "file")} (${formatSize(item.size)})`, { folders: [item] }) : h("span"));

  const fileRow = (file, hasPath) => h("li", {},
    h("span", { class: "path" }, nameOf(file.path), " ", fileStationLink(file.path), " ",
      file.copies > 0 && h("span", { class: "badge", title: "Identical files" }, `+ ${formatCount(file.copies, "copy", "copies")}`), " ",
      h("span", { class: "muted" }, new Date(file.modified).toLocaleDateString()),
      hasPath && h("div", { class: "muted" }, file.path.slice(0, file.path.lastIndexOf("/") + 1))),
    h("meter", { max: largest, value: file.size, "aria-hidden": "true" }),
    h("span", { class: "size" }, formatSize(file.size)),
    removeButton(`“${nameOf(file.path)}” (${formatSize(file.size)})${file.copies ? "" : ", of which TidyNAS knows no other copy,"}`,
      { photos: [{ path: file.path, version: file.version }] }));

  const loadFolder = async () => {
    const current = ++request;
    const data = await api("GET", `space?${new URLSearchParams({ folder })}`);
    if (current !== request) return;
    if (data.isGone) {
      toast(`“${nameOf(folder)}” does not exist any more.`);
      open(folder.slice(0, folder.lastIndexOf("/")));
      return;
    }
    const steps = [];
    for (let path = folder; data.share && path.length >= data.share.length; path = path.slice(0, path.lastIndexOf("/"))) steps.unshift(path);
    crumbs.replaceChildren(
      h("button", { class: "quiet", disabled: !folder, onclick: () => open("") }, "All folders"),
      ...steps.flatMap((path) => ["›", h("button", { class: "quiet", disabled: path === folder, onclick: () => open(path) }, nameOf(path))]),
      h("span", { class: "grow" }), h("strong", {}, `${formatSize(data.size)}, ${formatCount(data.files, "file")}`));
    largest = Math.max(1, ...data.folders.map((item) => item.size), ...data.largest.map((file) => file.size));
    const rows = [...data.folders.map(folderRow), ...data.largest.map((file) => fileRow(file, false))];
    list.replaceChildren(rows.length ? h("ul", { class: "space panel" }, rows) : h("p", { class: "muted" }, "Nothing here. Scan your folders on the page “Duplicates” first."));
    more.hidden = true;
  };

  const loadFiles = async (isMore) => {
    const current = ++request;
    if (!isMore) shown = 0;
    const query = new URLSearchParams({ type: type.value, text: text.value, offset: shown, limit: filesPerPage });
    const files = await api("GET", `space/files?${query}`);
    if (current !== request) return;
    crumbs.replaceChildren();
    if (!isMore) {
      largest = files[0]?.size || 1;
      list.replaceChildren(files.length ? h("ul", { class: "space panel" }) : h("p", { class: "muted" }, "No files to show."));
    }
    list.querySelector("ul")?.append(...files.map((file) => fileRow(file, true)));
    shown += files.length;
    more.hidden = files.length < filesPerPage;
  };

  const reload = () => run(null, async () => {
    const isFolders = mode.value === "folders";
    type.hidden = text.hidden = isFolders;
    const loading = isFolders ? loadingFolder : loadingFiles;
    (isFolders ? loadingFiles : loadingFolder).stop();
    loading.start();
    const pending = isFolders ? loadFolder() : loadFiles(false);
    const current = request;
    try {
      await pending;
    } finally {
      // A newer load has its own spinner.
      if (current === request) loading.stop();
    }
  });
  let timer;
  mode.addEventListener("change", reload);
  type.addEventListener("change", reload);
  text.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(reload, 300); });
  more.addEventListener("click", () => run(more, () => loadFiles(true)));

  main.append(h("h1", {}, "Disk space"),
    h("p", { class: "muted" }, "As of the last scan, without recycle bins, snapshots and the quarantine. The folder you open is brought up to date: files that are gone leave the list. A new folder in it shows after the next scan. When you remove a folder, its files go to quarantine and the empty folder stays."),
    h("div", { class: "row" }, mode, type, text), crumbs, loadingFolder.element, loadingFiles.element, list, more);
  reload();
  return () => { request++; clearTimeout(timer); loadingFolder.stop(); loadingFiles.stop(); };
}
