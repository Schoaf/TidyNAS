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
