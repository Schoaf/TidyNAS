// Giving a folder another name, with a way back.
import { api, h, run, toast } from "./ui.js";

const nameOf = (path) => path.split("/").pop();

/** A pencil next to a folder. onRenamed runs after the rename and after an undo. */
export function renameButton(folder, onRenamed) {
  const stay = (event) => event.stopPropagation(); // not a click or key of the checkbox around it
  return h("button", {
    type: "button", class: "quiet icon", title: `Rename ${nameOf(folder)}`, "aria-label": `Rename ${folder}`,
    onkeydown: stay,
    onclick: (event) => { event.preventDefault(); stay(event); showRenameDialog(folder, onRenamed); },
  }, "✏️");
}

function showRenameDialog(folder, onRenamed) {
  const input = h("input", { type: "text", value: nameOf(folder), "aria-label": "New name", class: "grow" });
  const save = h("button", { class: "primary", type: "submit" }, "Rename");
  const problem = h("p", { class: "error", role: "alert", hidden: true });
  const form = h("form", {
    method: "dialog",
    onsubmit: (event) => {
      event.preventDefault();
      // Errors show in the dialog, because toasts would be behind it.
      run(save, async () => {
        problem.hidden = true;
        let path;
        try {
          ({ path } = await api("POST", "folders/rename", { path: folder, name: input.value }));
        } catch (error) {
          problem.textContent = error.message;
          problem.hidden = false;
          return;
        }
        dialog.close();
        if (path === folder) return;
        onRenamed();
        toast(`Renamed to ${nameOf(path)}.`, {
          action: "Undo",
          onAction: () => run(null, async () => { await api("POST", "folders/rename", { path, name: nameOf(folder) }); onRenamed(); }),
        });
      });
    },
  },
  h("h2", {}, "Rename folder"),
  h("p", { class: "muted path" }, folder),
  h("div", { class: "row" }, input),
  problem,
  h("p", { class: "muted" }, "Everything in the folder stays as it is. TidyNAS keeps what it knows about the files."),
  h("div", { class: "row" }, h("span", { class: "grow" }), h("button", { type: "button", onclick: () => dialog.close() }, "Cancel"), save));
  const dialog = h("dialog", { class: "rename", onclose: () => dialog.remove() }, form);
  document.body.append(dialog);
  dialog.showModal();
  input.focus();
  input.select();
}
