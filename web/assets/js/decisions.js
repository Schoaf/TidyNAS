import { api, formatCount, formatSize, h, run } from "./ui.js";

export const decisions = { title: "Intentional", render };

function render(main) {
  const rules = h("div", { class: "panel" }, "Loading…");
  const groups = h("div", { class: "panel" }, "Loading…");
  const similar = h("div", { class: "panel" }, "Loading…");
  const load = async () => {
    const data = await api("GET", "decisions");
    const remove = (path, text) => {
      const button = h("button", { onclick: () => run(button, async () => { await api("DELETE", path); await load(); }) }, text);
      return button;
    };
    rules.replaceChildren(data.rules.length ? h("ul", { class: "files" }, data.rules.map((rule) => h("li", {},
      h("span", { class: "grow path" }, rule.first === rule.second ? `Within ${rule.first}` : `${rule.first} and ${rule.second}`),
      h("button", { onclick: () => showRuleDialog([rule.first, rule.second], () => run(null, load), rule) }, "Change…"),
      remove(`rules/${rule.id}`, "Remove rule")))) : "No folder rules yet.");
    groups.replaceChildren(data.groups.length ? h("ul", { class: "files" }, data.groups.map((group) => h("li", {},
      h("details", { class: "grow path" },
        h("summary", {}, `${group.paths[0].split("/").pop()} `, h("span", { class: "muted" },
          `${formatCount(group.paths.length, "copy", "copies")}, ${formatSize(group.size)} each, since ${new Date(group.created).toLocaleDateString()}`)),
        group.paths.map((path) => h("div", { class: "muted" }, path))),
      remove(`groups/${group.hash}/keep`, "Show again")))) : "No duplicates marked with “Keep all” yet.");
    similar.replaceChildren(data.similar.length ? h("ul", { class: "files" }, data.similar.map((group) => h("li", {},
      h("details", { class: "grow path" },
        h("summary", {}, `${group.paths[0].split("/").pop()} `, h("span", { class: "muted" },
          `${formatCount(group.paths.length, "similar file")}, since ${new Date(group.created).toLocaleDateString()}`)),
        group.paths.map((path) => h("div", { class: "muted" }, path))),
      remove(`similar/keep/${group.id}`, "Show again")))) : "No similar files marked to stay yet.");
  };
  main.append(
    h("h1", {}, "Intentional duplicates"),
    h("p", { class: "muted" }, "These stay hidden in the lists. No files are deleted here."),
    h("div", { class: "row" }, h("h2", { class: "grow" }, "Folder rules"),
      h("button", { onclick: () => showRuleDialog([], () => run(null, load)) }, "Add rule…")),
    rules,
    h("h2", {}, "Files"),
    groups,
    h("h2", {}, "Similar files"),
    similar,
  );
  run(null, load);
}

/** Ask for two folders whose duplicates are fine. With a rule, change that one. */
export function showRuleDialog(folders, onSaved, rule) {
  const options = h("datalist", { id: "rule-folders" }, withParents(folders).map((folder) => h("option", { value: folder })));
  const input = (value) => h("input", { value, list: "rule-folders", required: true, placeholder: "/volume1/photo" });
  const first = input(folders[0] ?? "");
  const second = input(folders[1] ?? folders[0] ?? "");
  const save = h("button", { class: "primary" }, "Save");
  const problem = h("p", { class: "error", role: "alert", hidden: true });
  const dialog = h("dialog", { class: "panel", onclose: () => dialog.remove() },
    h("form", {
      onsubmit: (event) => {
        event.preventDefault();
        // Errors show in the dialog, because toasts would be behind it.
        run(save, async () => {
          problem.hidden = true;
          try {
            const folders = { first: first.value.trim(), second: second.value.trim() };
            await (rule ? api("PUT", `rules/${rule.id}`, folders) : api("POST", "rules", folders));
          } catch (error) {
            problem.textContent = error.message;
            problem.hidden = false;
            return;
          }
          dialog.close();
          onSaved();
        });
      },
    },
    h("h2", {}, rule ? "Change: duplicates between these folders are fine" : "Duplicates between these folders are fine"),
    h("p", { class: "muted" }, "Subfolders are included. Two copies within only one of them are still shown. To allow those too, enter the same folder twice."),
    h("label", {}, "Folder", first), h("label", {}, "Other folder", second), options, problem,
    h("div", { class: "row" }, save, h("button", { type: "button", onclick: () => dialog.close() }, "Cancel"))));
  document.body.append(dialog);
  dialog.showModal();
}

// "/volume1/photo/2024" also suggests "/volume1/photo".
function withParents(folders) {
  const result = new Set();
  for (const folder of folders) {
    const parts = folder.split("/");
    for (let length = parts.length; length >= 3; length--) result.add(parts.slice(0, length).join("/"));
  }
  return [...result].sort();
}
