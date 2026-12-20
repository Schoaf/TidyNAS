import { decisions } from "./decisions.js";
import { duplicates } from "./duplicates.js";
import { folders } from "./folders.js";
import { quarantine } from "./quarantine.js";
import { review } from "./review.js";
import { api, h } from "./ui.js";

// Each view renders into <main> and may return a function that cleans up after it.
const views = { duplicates, review, quarantine, decisions, folders };
const start = "duplicates";

const header = document.querySelector("header");
const main = document.querySelector("main");
let leave;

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
    await api("GET", "session");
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

window.addEventListener("hashchange", show);
window.addEventListener("signed-out", () => { if (!header.hidden) showProblem("Your DSM session has ended. Please sign in to DSM again."); });
open();
