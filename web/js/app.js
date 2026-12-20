import { quarantine } from "./quarantine.js";
import { review } from "./review.js";
import { api, h, run } from "./ui.js";
import { decisions } from "./decisions.js";
import { duplicates } from "./duplicates.js";
import { folders } from "./folders.js";

// Each view renders into <main> and may return a function that cleans up after it.
const views = { duplicates, review, quarantine, decisions, folders };
const start = "duplicates";

const header = document.querySelector("header");
const main = document.querySelector("main");
let leave;

function show() {
  if (header.hidden) return;
  const name = location.hash.slice(1) in views ? location.hash.slice(1) : start;
  leave?.();
  main.replaceChildren();
  document.querySelector("nav").replaceChildren(...Object.entries(views).map(([key, view]) =>
    h("a", { href: `#${key}`, "aria-current": key === name && "page" }, view.title)));
  leave = views[name].render(main);
}

function showApp(session) {
  document.getElementById("user").textContent = session.user;
  document.getElementById("user").title = `TidyNAS ${session.version}`;
  header.hidden = false;
  show();
}

function showLogin() {
  leave?.();
  leave = undefined;
  header.hidden = true;
  const account = h("input", { name: "account", autocomplete: "username", required: true });
  const password = h("input", { name: "password", type: "password", autocomplete: "current-password", required: true });
  const otp = h("input", { name: "otp", inputmode: "numeric", autocomplete: "one-time-code" });
  const otpLabel = h("label", { hidden: true }, "Code", otp);
  const message = h("div", { class: "error", role: "alert" });
  const button = h("button", { class: "primary" }, "Sign in");
  const form = h("form", {
    class: "login panel",
    onsubmit: (event) => {
      event.preventDefault();
      message.textContent = "";
      run(button, async () => {
        try {
          showApp(await api("POST", "login", { account: account.value.trim(), password: password.value, otp: otp.value.trim() }));
        } catch (error) {
          message.textContent = error.message;
          if (error.data?.isOtpRequired) otpLabel.hidden = false;
          (otpLabel.hidden ? password : otp).select();
        }
      });
    },
  }, h("h1", {}, "TidyNAS"), h("div", { class: "muted" }, "Sign in with your DSM administrator account."),
  h("label", {}, "User name", account), h("label", {}, "Password", password), otpLabel, message, button);
  main.replaceChildren(form);
  account.focus();
}

window.addEventListener("hashchange", show);
window.addEventListener("signed-out", () => { if (!header.hidden) showLogin(); });
document.getElementById("logout").addEventListener("click", (event) =>
  run(event.target, async () => { await api("POST", "logout"); showLogin(); }));

api("GET", "session").then(showApp, showLogin);
