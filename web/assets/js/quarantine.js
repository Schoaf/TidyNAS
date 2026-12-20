import { showFailures, waitForBatch } from "./cleanup.js";
import { fileStationLink } from "./dsm.js";
import { api, formatCount, formatSize, h, run, toast } from "./ui.js";

export const quarantine = { title: "Quarantine", render };

function render(main) {
  const summary = h("p", { class: "muted" }, "Loading…");
  const list = h("div");
  const deleteAll = h("button", { class: "danger", hidden: true }, "Delete all permanently…");

  const load = async () => {
    const items = await api("GET", "quarantine");
    const total = items.reduce((sum, item) => sum + item.size, 0);
    summary.textContent = items.length
      ? `${formatCount(items.length, "file")}, ${formatSize(total)}. The space is only freed when you delete them permanently.`
      : "The quarantine is empty.";
    deleteAll.hidden = !items.length;
    deleteAll.onclick = () => remove(deleteAll, { isAll: true }, items);
    list.replaceChildren(...[...Map.groupBy(items, (item) => item.batch).values()].map(batchPanel));
  };

  const act = (button, path, filter, verb) => run(button, async () => {
    const { batch } = await api("POST", path, filter);
    const result = await waitForBatch(batch);
    showFailures(result, verb);
    if (result.done) toast(`${formatCount(result.done, "file")} ${verb}.`);
    await load();
  });
  const restore = (button, filter) => act(button, "quarantine/restore", filter, "restored");
  const remove = (button, filter, items) => {
    if (confirm(`Permanently delete ${formatCount(items.length, "file")}? This cannot be undone.`)) {
      act(button, "quarantine/delete", filter, "deleted");
    }
  };

  const batchPanel = (items) => {
    const { batch } = items[0];
    const rows = h("ul", { class: "files" });
    const details = h("details", {
      class: "grow",
      ontoggle: () => {
        if (rows.children.length) return;
        rows.append(...items.map((item) => h("li", {},
          h("span", { class: "grow path" }, item.original, " ", fileStationLink(item.original)),
          h("span", { class: "muted" }, formatSize(item.size)),
          h("button", { onclick: (event) => restore(event.target, { id: item.id }) }, "Restore"),
          h("button", { class: "danger", onclick: (event) => remove(event.target, { id: item.id }, [item]) }, "Delete…"))));
      },
    }, h("summary", {}, `${new Date(items[0].moved).toLocaleString()} `, h("span", { class: "muted" },
      `${formatCount(items.length, "file")}, ${formatSize(items.reduce((sum, item) => sum + item.size, 0))}`)), rows);
    return h("section", { class: "panel row top" }, details,
      h("button", { onclick: (event) => restore(event.target, { batch }) }, "Restore all"),
      h("button", { class: "danger", onclick: (event) => remove(event.target, { batch }, items) }, "Delete all…"));
  };

  main.append(h("div", { class: "row" }, h("h1", { class: "grow" }, "Quarantine"), deleteAll), summary, list);
  run(null, load);
}
