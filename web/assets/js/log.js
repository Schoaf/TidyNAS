// What TidyNAS wrote to its log since the package started.
import { api, h, run, toast } from "./ui.js";

export const log = { title: "Log", render };

function render(main) {
  const summary = h("p", { class: "muted" }, "Loading…");
  const output = h("pre", { class: "log panel", hidden: true });
  let lines = [];
  const load = async () => {
    const result = await api("GET", "log");
    lines = result.lines;
    summary.textContent = !lines.length ? "Nothing in the log since the package started."
      : `${lines.length.toLocaleString("en")} lines since the package started${result.isCut ? ", the newest ones" : ""}. The newest are on top.`;
    output.textContent = lines.join("\n");
    output.hidden = !lines.length;
  };
  const refresh = h("button", { onclick: () => run(refresh, load) }, "Refresh");
  const copy = h("button", { onclick: () => run(copy, async () => {
    try {
      await navigator.clipboard.writeText(lines.join("\n"));
    } catch {
      // In the DSM window the clipboard may be closed to the page, but a selection can still be copied.
      getSelection().selectAllChildren(output);
      if (!document.execCommand("copy")) throw new Error("The log could not be copied. It is selected, so copy it with the keyboard.");
    }
    toast("The log is copied.");
  }) }, "Copy");
  main.append(h("h1", {}, "Log"),
    h("p", { class: "muted" }, "Problems TidyNAS ran into, such as files it could not read. It begins anew each time the package starts. Package Center shows it too."),
    h("div", { class: "row" }, refresh, copy), summary, output);
  run(null, load);
}
