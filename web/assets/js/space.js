// What takes up the space, by folder or as a list of the largest files.
import { cleanUp } from "./cleanup.js";
import { fileStationLink } from "./dsm.js";
import { types } from "./duplicates.js";
import { api, formatCount, formatSize, h, run, toast } from "./ui.js";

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
    const [data, empty] = await Promise.all([api("GET", `space?${new URLSearchParams({ folder })}`), api("GET", `empty-folders?${new URLSearchParams({ folder })}`)]);
    if (current !== request) return;
    showEmpty(empty);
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
    emptySection.replaceChildren();
    if (!isMore) {
      largest = files[0]?.size || 1;
      list.replaceChildren(files.length ? h("ul", { class: "space panel" }) : h("p", { class: "muted" }, "No files to show."));
    }
    list.querySelector("ul")?.append(...files.map((file) => fileRow(file, true)));
    shown += files.length;
    more.hidden = files.length < filesPerPage;
  };

  const emptySection = h("section");
  const showEmpty = (folders) => {
    if (!folders.length) { emptySection.replaceChildren(); return; }
    const boxes = folders.map((item) => h("input", { type: "checkbox", "aria-label": `Remove ${item.path}`, onchange: () => update() }));
    const all = h("input", { type: "checkbox", "aria-label": "Select all", onchange: () => { for (const box of boxes) box.checked = all.checked; update(); } });
    const remove = h("button", { class: "primary", onclick: () => run(remove, async () => {
      const chosen = folders.filter((_, index) => boxes[index].checked).map((item) => item.path);
      const result = await api("POST", "empty-folders/remove", chosen);
      if (result.failed.length) {
        const [first] = result.failed;
        toast(`${formatCount(result.failed.length, "folder was", "folders were")} not removed. ${first.path.split("/").pop()}: ${first.message}`, { isError: true });
      }
      if (result.done) {
        toast(`${formatCount(result.done, "empty folder")} removed.`, {
          action: "Undo", onAction: () => run(null, async () => { await api("POST", `empty-folders/${result.batch}/restore`); reload(); }),
        });
      }
      reload();
    }) });
    const update = () => {
      const count = boxes.filter((box) => box.checked).length;
      remove.textContent = `Remove ${count}`;
      remove.disabled = !count;
      all.checked = count === boxes.length;
    };
    emptySection.replaceChildren(
      h("h2", {}, `Empty folders (${folders.length}${folders.length >= 500 ? "+" : ""})`),
      h("p", { class: "muted" }, "Folders without any file, also below them. Thumbnails of DSM and notes of macOS and Windows such as .DS_Store or Thumbs.db go with them. A new file since the scan keeps a folder."),
      h("div", { class: "panel" },
        h("div", { class: "row" }, h("label", { class: "row grow" }, all, "All"), remove),
        h("ul", { class: "files" }, folders.map((item, index) => h("li", {},
          h("label", { class: "grow path" }, boxes[index], " ", item.path.slice(folder.length ? folder.length + 1 : 0), " ", fileStationLink(`${item.path}/`)),
          item.leftovers > 0 && h("span", { class: "muted" }, `only ${formatCount(item.leftovers, "system file")}`))))));
    update();
  };

  const reload = () => run(null, () => {
    const isFolders = mode.value === "folders";
    type.hidden = text.hidden = isFolders;
    return isFolders ? loadFolder() : loadFiles(false);
  });
  let timer;
  mode.addEventListener("change", reload);
  type.addEventListener("change", reload);
  text.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(reload, 300); });
  more.addEventListener("click", () => run(more, () => loadFiles(true)));

  main.append(h("h1", {}, "Disk space"),
    h("p", { class: "muted" }, "As of the last scan, without recycle bins, snapshots and the quarantine. When you remove a folder, its files go to quarantine and the empty folder stays."),
    h("div", { class: "row" }, mode, type, text), crumbs, list, more, emptySection);
  reload();
  return () => { request++; clearTimeout(timer); };
}
