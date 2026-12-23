import { decisions } from "./decisions.js";
import { compareVersions, newestVersion, openPackageCenter } from "./dsm.js";
import { duplicates } from "./duplicates.js";
import { emptyFolders } from "./emptyfolders.js";
import { folders } from "./folders.js";
import { log } from "./log.js";
import { quarantine } from "./quarantine.js";
import { review } from "./review.js";
import { similar } from "./similar.js";
import { space } from "./space.js";
import { api, h, run, toast } from "./ui.js";

// Each view renders into <main> and may return a function that cleans up after it.
const views = { duplicates, similar, review, space, emptyFolders, quarantine, decisions, folders, log };
const start = "duplicates";

const header = document.querySelector("header");
const main = document.querySelector("main");
const update = document.getElementById("update");
let leave;
let version;

// In a DSM window, look like the rest of DSM.
document.documentElement.classList.toggle("in-dsm", window.parent !== window);

function show() {
  if (header.hidden) return;
  const name = location.hash.slice(1) in views ? location.hash.slice(1) : start;
  leave?.();
  main.replaceChildren();
  document.querySelector("nav").replaceChildren(...Object.entries(views).map(([key, view]) =>
    h("a", { href: `#${key}`, "aria-current": key === name && "page" }, view.title)));
  leave = views[name].render(main);
}

async function open() {
  try {
    ({ version } = await api("GET", "session"));
    update.title = `Installed: ${version}`;
    header.hidden = false;
    show();
  } catch (error) {
    showProblem(error.message);
  }
}

function showProblem(message) {
  leave?.();
  leave = undefined;
  header.hidden = true;
  main.replaceChildren(h("div", { class: "panel problem" }, h("h1", {}, "TidyNAS"), h("p", {}, message),
    h("button", { class: "primary", onclick: open }, "Try again")));
}

update.addEventListener("click", () => run(update, async () => {
  const newest = await newestVersion();
  if (!newest) {
    toast("DSM does not find TidyNAS in your package sources. Add its source in Package Center > Settings.", { isError: true });
  } else if (compareVersions(newest, version) <= 0) {
    toast(`TidyNAS ${version} is up to date.`);
  } else {
    toast(`TidyNAS ${newest} is available, ${version} is installed.`, {
      action: "Open Package Center",
      onAction: () => { if (!openPackageCenter()) toast("Open Package Center in DSM to install the update."); },
    });
  }
}));
window.addEventListener("hashchange", show);
window.addEventListener("signed-out", () => { if (!header.hidden) showProblem("Your DSM session has ended. Please sign in to DSM again."); });
open();
