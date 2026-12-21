// Small helpers shared by all views.

/** Create an element: h("button", {class: "primary", onclick: fn}, "Text", child). */
export function h(tag, attributes = {}, ...children) {
  const element = document.createElement(tag);
  for (const [key, value] of Object.entries(attributes)) {
    if (value === undefined || value === null || value === false) continue;
    if (key.startsWith("on")) element.addEventListener(key.slice(2), value);
    else if (["checked", "disabled", "value", "hidden", "indeterminate"].includes(key)) element[key] = value;
    else element.setAttribute(key, value === true ? "" : value);
  }
  element.append(...children.flat().filter((child) => child !== null && child !== undefined && child !== false));
  return element;
}

export class ApiError extends Error {
  constructor(status, data) {
    super(data?.error ?? `The server answered with status ${status}.`);
    this.status = status;
    this.data = data;
  }
}

// DSM only knows api.cgi, so the route and the method are parameters.
export const apiURL = (route, parameters) => `api.cgi?${new URLSearchParams({ route, ...parameters })}`;

export const thumbnailURL = (file, size) => apiURL("thumbnail", { path: file.path, version: file.version, size });

export async function api(method, path, body) {
  const [route, query] = path.split("?");
  let answer;
  try {
    const response = await fetch(apiURL(route, { method, ...Object.fromEntries(new URLSearchParams(query)) }), {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-TidyNAS": "1", "X-SYNO-TOKEN": synoToken() },
      body: body === undefined ? "" : JSON.stringify(body),
    });
    answer = await response.json();
  } catch {
    throw new ApiError(0, { error: "The NAS can't be reached." });
  }
  if (answer.status === 401) window.dispatchEvent(new Event("signed-out"));
  if (answer.status !== 200) throw new ApiError(answer.status, answer.data);
  return answer.data;
}

// The DSM desktop around this page knows the token of the session.
export function synoToken() {
  try {
    return window.parent.SYNO.SDS.Session.SynoToken ?? "";
  } catch {
    return "";
  }
}

export function toast(message, { isError = false, action, onAction } = {}) {
  const element = h("div", { class: `toast${isError ? " error" : ""}` }, message);
  if (action) {
    element.append(" ", h("button", { onclick: () => { element.remove(); onAction(); } }, action));
  }
  if (isError) {
    element.append(h("button", { class: "quiet close", "aria-label": "Close", title: "Close", onclick: () => element.remove() }, "×"));
  }
  document.getElementById("toasts").append(element);
  setTimeout(() => element.remove(), action ? 15000 : 6000);
}

/** Run an action of a button: disabled meanwhile, errors shown. */
export async function run(button, action) {
  if (button) button.disabled = true;
  try {
    return await action();
  } catch (error) {
    toast(error.message, { isError: true });
  } finally {
    if (button) button.disabled = false;
  }
}

export function formatSize(bytes) {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let unit = 0;
  while (bytes >= 1000 && unit < units.length - 1) { bytes /= 1000; unit++; }
  return `${bytes.toLocaleString("en", { maximumFractionDigits: unit > 1 && bytes < 100 ? 1 : 0 })} ${units[unit]}`;
}

export const formatCount = (count, noun, plural = `${noun}s`) => `${count.toLocaleString("en")} ${count === 1 ? noun : plural}`;

/** A spinner with a text, for a page that loads in one go. Shown with start(), hidden with stop(). */
export function loadingIndicator(text) {
  const label = h("span");
  const element = h("p", { class: "loading muted", role: "status", hidden: true }, h("span", { class: "spinner", "aria-hidden": "true" }), label);
  let slowTimer;
  return {
    element,
    start() {
      label.textContent = text;
      element.hidden = false;
      clearTimeout(slowTimer);
      slowTimer = setTimeout(() => { label.textContent += " Right after a scan, a cleanup or an update this takes longer."; }, 3000);
    },
    stop() {
      element.hidden = true;
      clearTimeout(slowTimer);
    },
  };
}

/**
 * Loads a list page by page. A spinner shows while a page loads, and the next page comes
 * when the end of the list scrolls into view. loadPage(isMore, isCurrent, isSummaryOnly) shows a page and
 * returns how many items there are in all; it must show nothing once isCurrent() is false.
 * With isSummaryOnly it only updates the counts above the list.
 */
export function pager(list, noun, loadPage) {
  const label = h("span");
  const status = h("p", { class: "loading muted", role: "status", hidden: true }, h("span", { class: "spinner", "aria-hidden": "true" }), label);
  const more = h("button", { hidden: true }, "Show more");
  let request = 0;
  let isLoading = false;
  let slowTimer;
  const observer = new IntersectionObserver((entries) => {
    if (!isLoading && !more.hidden && entries.some((entry) => entry.isIntersecting)) run(null, () => load(true));
  }, { rootMargin: "600px" });

  const load = async (isMore) => {
    const current = ++request;
    isLoading = true;
    status.hidden = false;
    // A new list loads above the old one, which fades until it is replaced; more items load below.
    if (isMore) list.after(status);
    else list.before(status);
    list.classList.toggle("stale", !isMore);
    if (isMore) more.hidden = true;
    label.textContent = `Loading ${isMore ? "more " : ""}${noun}…`;
    clearTimeout(slowTimer);
    slowTimer = setTimeout(() => { label.textContent += " Right after a scan, a cleanup or an update this takes longer."; }, 3000);
    const wasMore = !more.hidden || isMore;
    try {
      const total = await loadPage(isMore, () => current === request);
      if (current !== request) return;
      more.hidden = list.children.length >= total;
      // Observing again reports at once whether the end is still in view.
      observer.unobserve(more);
      observer.observe(more);
    } catch (error) {
      if (current === request) more.hidden = !wasMore;
      throw error;
    } finally {
      if (current === request) {
        isLoading = false;
        status.hidden = true;
        list.classList.remove("stale");
        clearTimeout(slowTimer);
      }
    }
  };
  more.addEventListener("click", () => run(more, () => load(true)));
  const reload = () => run(null, () => load(false));
  const refreshCounts = async () => {
    const total = await loadPage(false, () => true, true);
    if (!isLoading) more.hidden = list.children.length >= total;
  };
  return {
    status,
    more,
    reload,
    // After a cleanup its items are already gone from the list. Loading it again would move what is on screen.
    afterCleanup: (result, isUndo) => {
      if (isUndo || result.failed.length) return reload();
      return run(null, refreshCounts);
    },
    refreshCounts,
    // New results don't replace the list while it is being read.
    offerReload: (message) => {
      if (!list.children.length) return reload();
      toast(message, { action: "Show", onAction: reload });
    },
    stop: () => { request++; observer.disconnect(); clearTimeout(slowTimer); },
  };
}

/** A trash icon for a file that goes to quarantine. Hidden until the file is set to go. */
export const trashMark = () => h("span", { class: "trash", role: "img", title: "Goes to quarantine", "aria-label": "Goes to quarantine", hidden: true }, "🗑️");

// Groups folded away for now. They stay folded while TidyNAS is open, also when a list loads again.
const folded = new Set();

/** A button at the start of a panel's first row that folds the panel down to that row. */
export function foldButton(panel, key) {
  const button = h("button", { type: "button", class: "quiet icon fold" });
  const show = (isFolded) => {
    panel.classList.toggle("folded", isFolded);
    button.textContent = isFolded ? "▸" : "▾";
    button.title = isFolded ? "Show this group again" : "Fold this group away for now";
    button.setAttribute("aria-expanded", String(!isFolded));
  };
  button.addEventListener("click", () => {
    const isFolded = !folded.has(key);
    if (isFolded) folded.add(key);
    else folded.delete(key);
    show(isFolded);
  });
  show(folded.has(key));
  panel.firstElementChild.prepend(button);
  return button;
}
