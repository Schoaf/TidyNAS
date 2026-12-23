// Folders without any file, and what the system still keeps in them.
import { fileStationLink } from "./dsm.js";
import { api, formatCount, h, run, toast } from "./ui.js";

export const emptyFolders = { title: "Empty folders", render };

const kindNames = { "@eaDir": "DSM thumbnails (@eaDir)", "._*": "Mac resource files (._*)" };

// describe tells what is left in a folder, such as "Thumbs.db, 2 empty folders".
function describe(folder) {
  const parts = Object.entries(folder.leftovers).sort(([a], [b]) => a.localeCompare(b))
    .map(([kind, count]) => (count > 1 ? `${count} × ${kindNames[kind] ?? kind}` : kindNames[kind] ?? kind));
  if (folder.folders) parts.push(formatCount(folder.folders, "empty folder"));
  return parts.join(", ");
}

const hasLeftovers = (folder) => Object.keys(folder.leftovers).length > 0;

function render(main) {
  const filter = h("select", { "aria-label": "Show" },
    h("option", { value: "all" }, "All empty folders"),
    h("option", { value: "bare" }, "Completely empty"),
    h("option", { value: "leftovers" }, "With system files"));
  const list = h("div", {}, h("p", { class: "muted" }, "Loading…"));
  let folders = [];
  let isGone = false;

  const show = () => {
    const shown = folders.filter((folder) => filter.value === "all" || (filter.value === "leftovers") === hasLeftovers(folder));
    if (!shown.length) {
      list.replaceChildren(h("p", { class: "muted" }, folders.length ? "No empty folders of this kind." : "No empty folders. Scan your folders on the page “Duplicates” first, if you haven't yet."));
      return;
    }
    const boxes = shown.map((folder) => h("input", { type: "checkbox", "aria-label": `Remove ${folder.path}`, onchange: () => update() }));
    const all = h("input", { type: "checkbox", "aria-label": "Select all", onchange: () => { for (const box of boxes) box.checked = all.checked; update(); } });
    const remove = h("button", { class: "primary", onclick: () => run(remove, async () => {
      const chosen = shown.filter((_, index) => boxes[index].checked).map((folder) => folder.path);
      const result = await api("POST", "empty-folders/remove", chosen);
      if (result.failed.length) {
        const [first] = result.failed;
        toast(`${formatCount(result.failed.length, "folder was", "folders were")} not removed. ${first.path.split("/").pop()}: ${first.message}`, { isError: true });
      }
      if (result.done) {
        toast(`${formatCount(result.done, "empty folder")} removed.`, {
          action: "Undo", onAction: () => run(null, async () => { await api("POST", `empty-folders/${result.batch}/restore`); load(); }),
        });
      }
      await load();
    }) });
    const update = () => {
      const count = boxes.filter((box) => box.checked).length;
      remove.textContent = `Remove ${count}`;
      remove.disabled = !count;
      all.checked = count === boxes.length;
    };
    list.replaceChildren(h("div", { class: "panel" },
      h("div", { class: "row" }, h("label", { class: "row grow" }, all, `All ${shown.length.toLocaleString("en")}`), remove),
      h("ul", { class: "files" }, shown.map((folder, index) => h("li", {},
        h("label", { class: "grow path" }, boxes[index], " ", folder.path, " ", fileStationLink(`${folder.path}/`)),
        !hasLeftovers(folder) && h("span", { class: "badge" }, "Completely empty"),
        describe(folder) && h("span", { class: "muted" }, describe(folder)))))));
    update();
  };

  const load = async () => {
    folders = await api("GET", "empty-folders");
    if (isGone) return;
    show();
  };

  filter.addEventListener("change", show);
  main.append(h("h1", {}, "Empty folders"),
    h("p", { class: "muted" }, "Folders without any file, also below them, as of the last scan. Thumbnails of DSM and notes of macOS and Windows such as .DS_Store or Thumbs.db don't count as files: they go with the folder. A new file since the scan keeps a folder. You can undo a removal right after it, but the system files are gone then."),
    h("div", { class: "row" }, filter), list);
  run(null, load);
  return () => { isGone = true; };
}
