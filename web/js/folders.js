import { scanPanel } from "./scan.js";
import { api, h, run } from "./ui.js";

export const folders = { title: "Folders", render };

function render(main) {
  const list = h("div", { class: "panel" }, "Loading…");
  const load = async () => {
    const shares = await api("GET", "shares");
    list.replaceChildren(shares.length ? table(shares) : "No shared folders found.");
  };
  const refresh = h("button", { onclick: () => run(refresh, load) }, "Check again");
  const scan = scanPanel();
  main.append(
    h("div", { class: "row" }, h("h1", { class: "grow" }, "Shared folders"), refresh),
    h("p", { class: "muted" }, "Choose the folders to scan for duplicates."),
    list,
    scan.element,
    h("div", { class: "panel" },
      h("h2", {}, "Give TidyNAS access to a folder"),
      h("ol", {},
        h("li", {}, "In DSM, open Control Panel > Shared Folder."),
        h("li", {}, "Select the folder, then choose Edit > Permissions."),
        h("li", {}, "Change the list from “Local users” to “System internal user”."),
        h("li", {}, "Give TidyNAS “Read only” to find files, or “Read/Write” to also clean up."),
        h("li", {}, "Save, then choose “Check again” here."))),
  );
  run(refresh, load);
  return scan.stop;
}

function table(shares) {
  const save = (event) => {
    const box = event.target;
    const share = shares.find((candidate) => candidate.path === box.value);
    share.isSelected = box.checked;
    return run(box, () => api("PUT", "folders", shares.filter((candidate) => candidate.isSelected).map((candidate) => candidate.path)));
  };
  return h("table", {},
    h("thead", {}, h("tr", {}, h("th", {}, "Scan"), h("th", {}, "Folder"), h("th", {}, "Location"), h("th", {}, "Access"))),
    h("tbody", {}, shares.map((share) => h("tr", {},
      h("td", {}, h("input", {
        type: "checkbox", value: share.path, checked: share.isSelected, disabled: !share.isReadable,
        "aria-label": `Scan ${share.name}`, onchange: save,
      })),
      h("td", {}, share.name), h("td", { class: "muted path" }, share.path),
      h("td", {}, share.isWritable ? "Read/Write" : share.isReadable ? "Read only" : "No access")))));
}
