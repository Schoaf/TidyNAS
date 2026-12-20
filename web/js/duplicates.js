import { scanPanel } from "./scan.js";
import { api, formatCount, formatSize, h, run } from "./ui.js";

export const duplicates = { title: "Duplicates", render };

const types = { "": "All types", photo: "Photos", video: "Videos", music: "Music", document: "Documents", other: "Other" };

function render(main) {
  const type = h("select", { "aria-label": "Type" }, Object.entries(types).map(([value, text]) => h("option", { value }, text)));
  const folder = h("select", { "aria-label": "Folder" }, h("option", { value: "" }, "All folders"));
  const text = h("input", { type: "search", placeholder: "Name or folder", "aria-label": "Name or folder" });
  const summary = h("p", { class: "muted" });
  const list = h("div");
  const more = h("button", { hidden: true }, "Show more");
  let shown = 0;
  let request = 0;

  const load = async (isMore) => {
    const current = ++request;
    const query = new URLSearchParams({ type: type.value, folder: folder.value, text: text.value, offset: isMore ? shown : 0 });
    const page = await api("GET", `groups?${query}`);
    if (current !== request) return;
    if (!isMore) { list.replaceChildren(); shown = 0; }
    list.append(...page.groups.map(groupPanel));
    shown += page.groups.length;
    more.hidden = shown >= page.total;
    summary.textContent = page.total
      ? `${formatCount(page.total, "duplicate group")}, up to ${formatSize(page.reclaimable)} could be freed.`
      : "No duplicates to show.";
  };
  const reload = () => run(null, () => load(false));
  more.addEventListener("click", () => run(more, () => load(true)));
  type.addEventListener("change", reload);
  folder.addEventListener("change", reload);
  let timer;
  text.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(reload, 300); });

  const scan = scanPanel(reload);
  main.append(h("h1", {}, "Duplicates"), scan.element, h("div", { class: "row" }, type, folder, text), summary, list, more);
  run(null, async () => {
    const shares = await api("GET", "shares");
    const selected = shares.filter((share) => share.isSelected);
    folder.append(...selected.map((share) => h("option", { value: share.path }, share.name)));
    if (!selected.length) {
      scan.element.replaceChildren(h("span", {}, "To start, ", h("a", { href: "#folders" }, "choose the folders to scan"), "."));
    }
  });
  reload();
  return () => { scan.stop(); clearTimeout(timer); };
}

function groupPanel(group) {
  return h("section", { class: "panel" },
    h("div", { class: "row" },
      h("strong", { class: "grow path" }, group.files[0].path.split("/").pop()),
      h("span", {}, `${group.files.length} × ${formatSize(group.size)}`),
      h("span", { class: "muted" }, `${formatSize(group.reclaimable)} extra`)),
    h("ul", { class: "files" }, group.files.map((file, index) => h("li", {},
      h("span", { class: "grow path" }, file.path),
      index === 0 && h("span", { class: "badge", title: `Suggested to keep: ${group.keepReason}` }, `Keep: ${group.keepReason}`),
      h("span", { class: "muted" }, new Date(file.modified).toLocaleDateString())))));
}
