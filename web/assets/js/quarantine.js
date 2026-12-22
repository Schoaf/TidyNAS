import { showFailures, waitForBatch } from "./cleanup.js";
import { fileStationLink } from "./dsm.js";
import { api, formatCount, formatSize, h, run, toast } from "./ui.js";

export const quarantine = { title: "Quarantine", render };

// Long lists are shown in parts, so that the page stays quick.
const pageSize = 200;
const nameOf = (path) => path.slice(path.lastIndexOf("/") + 1);
const folderOf = (path) => path.slice(0, path.lastIndexOf("/"));
const extensionOf = (path) => (nameOf(path).includes(".") ? nameOf(path).split(".").pop().toLowerCase() : "");
const typeNames = { photo: "Photo", video: "Video", music: "Music", document: "Document", other: "Other" };
const byName = (a, b) => nameOf(a.original).localeCompare(nameOf(b.original), undefined, { numeric: true }) || a.original.localeCompare(b.original);

// Each column sorts in its own direction first: the newest and largest files on top, names and types from A.
const columns = [
  { key: "name", title: "Name", compare: byName },
  { key: "type", title: "Type", compare: (a, b) => a.type.localeCompare(b.type) || extensionOf(a.original).localeCompare(extensionOf(b.original)) || byName(a, b) },
  { key: "size", title: "Size", compare: (a, b) => b.size - a.size || byName(a, b), class: "number" },
  { key: "moved", title: "Moved", compare: (a, b) => new Date(b.moved) - new Date(a.moved) || byName(a, b) },
];

function render(main) {
  const summary = h("p", { class: "muted" }, "Loading…");
  const table = h("table", { class: "quarantine" });
  const more = h("button", { hidden: true });
  const deleteAll = h("button", { class: "danger", hidden: true }, "Delete all permanently…");
  let items = [];
  let sorting = { key: "moved", isReversed: false };
  let shown = pageSize;

  const load = async () => {
    items = await api("GET", "quarantine");
    const total = items.reduce((sum, item) => sum + item.size, 0);
    summary.textContent = items.length
      ? `${formatCount(items.length, "file")}, ${formatSize(total)}. The space is only freed when you delete them permanently.`
      : "The quarantine is empty.";
    deleteAll.hidden = !items.length;
    deleteAll.onclick = () => remove(deleteAll, { isAll: true }, items);
    show();
  };

  const act = (button, path, filter, verb) => run(button, async () => {
    const { batch } = await api("POST", path, filter);
    const result = await waitForBatch(batch);
    showFailures(result, verb);
    if (result.done) toast(`${formatCount(result.done, "file")} ${verb}.`);
    await load();
  });
  const restore = (button, filter) => act(button, "quarantine/restore", filter, "restored");
  const remove = (button, filter, chosen) => {
    if (confirm(`Permanently delete ${formatCount(chosen.length, "file")}? This cannot be undone.`)) {
      act(button, "quarantine/delete", filter, "deleted");
    }
  };

  const sortBy = (key) => {
    sorting = { key, isReversed: sorting.key === key && !sorting.isReversed };
    shown = pageSize;
    show();
  };
  const header = () => h("thead", {}, h("tr", {},
    columns.map((column) => {
      const isSorted = sorting.key === column.key;
      return h("th", { class: column.class, "aria-sort": isSorted ? (sorting.isReversed ? "ascending" : "descending") : null },
        h("button", { class: "sort", title: `Sort by ${column.title.toLowerCase()}`, onclick: () => sortBy(column.key) },
          column.title, isSorted ? (sorting.isReversed ? " ▴" : " ▾") : ""));
    }),
    h("th", { "aria-label": "Actions" })));
  const row = (item) => h("tr", {},
    h("td", { class: "path" }, h("strong", {}, nameOf(item.original)), " ", fileStationLink(item.original),
      h("div", { class: "muted" }, folderOf(item.original)),
      item.kept && h("div", { class: "muted kept" }, "In favor of ", h("span", { class: "path" }, item.kept), " ", fileStationLink(item.kept))),
    h("td", {}, typeNames[item.type] ?? item.type, extensionOf(item.original) && h("span", { class: "muted" }, ` ${extensionOf(item.original).toUpperCase()}`)),
    h("td", { class: "number" }, formatSize(item.size)),
    h("td", {}, new Date(item.moved).toLocaleString()),
    h("td", { class: "actions" },
      h("button", { onclick: (event) => restore(event.target, { id: item.id }) }, "Restore"),
      h("button", { class: "danger", onclick: (event) => remove(event.target, { id: item.id }, [item]) }, "Delete…")));
  const show = () => {
    const { compare } = columns.find((column) => column.key === sorting.key);
    const sorted = items.toSorted(compare);
    if (sorting.isReversed) sorted.reverse();
    panel.hidden = !items.length;
    table.replaceChildren(header(), h("tbody", {}, sorted.slice(0, shown).map(row)));
    more.hidden = sorted.length <= shown;
    more.textContent = `Show ${formatCount(Math.min(pageSize, sorted.length - shown), "more file")}`;
  };
  more.addEventListener("click", () => { shown += pageSize; show(); });

  const panel = h("div", { class: "panel", hidden: true }, table, more);
  main.append(h("div", { class: "row" }, h("h1", { class: "grow" }, "Quarantine"), deleteAll), summary, panel);
  run(null, load);
}
