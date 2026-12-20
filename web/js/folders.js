import { api, h, run } from "./ui.js";

export const folders = { title: "Folders", render };

function render(main) {
  const list = h("div", { class: "panel" }, "Loading…");
  const load = async () => {
    const shares = await api("GET", "shares");
    list.replaceChildren(shares.length ? table(shares) : "No shared folders found.");
  };
  const refresh = h("button", { onclick: () => run(refresh, load) }, "Check again");
  main.append(
    h("div", { class: "row" }, h("h1", { class: "grow" }, "Shared folders"), refresh),
    list,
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
}

function table(shares) {
  return h("table", {},
    h("thead", {}, h("tr", {}, h("th", {}, "Folder"), h("th", {}, "Location"), h("th", {}, "Access"))),
    h("tbody", {}, shares.map((share) => h("tr", {},
      h("td", {}, share.name), h("td", { class: "muted path" }, share.path),
      h("td", {}, share.isWritable ? "Read/Write" : share.isReadable ? "Read only" : "No access")))));
}
