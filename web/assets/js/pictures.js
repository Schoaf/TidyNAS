// Pictures shown large, side by side.
import { fileStationLink } from "./dsm.js";
import { h, thumbnailURL, trashMark } from "./ui.js";

const nameOf = (file) => file.path.split("/").pop();
const folderOf = (file) => file.path.slice(0, file.path.lastIndexOf("/") + 1);

/**
 * All files of a group side by side and large. A click on a picture shows all of them in full size at the same spot,
 * the smaller ones enlarged to the largest,
 * and they scroll together, so that small differences stand out.
 * With boxes, each picture has its keep box; otherwise isRemoved(position) tells which files go.
 */
export function showPictures(files, index, { boxes, onChange, isRemoved, about = () => null }) {
  const frames = [];
  let isZoomed = false;
  let isSyncing = false;
  const zoom = h("button", {}, "Full size");
  const setZoom = (zoomed, part = { x: 0.5, y: 0.5 }) => {
    isZoomed = zoomed;
    dialog.classList.toggle("zoomed", zoomed);
    zoom.textContent = zoomed ? "Fit to window" : "Full size";
    const width = Math.max(...frames.map((frame) => frame.firstChild.naturalWidth));
    for (const frame of frames) frame.firstChild.style.width = zoomed && width ? `${width}px` : "";
    if (!zoomed) return;
    isSyncing = true;
    for (const frame of frames) {
      frame.scrollLeft = part.x * frame.scrollWidth - frame.clientWidth / 2;
      frame.scrollTop = part.y * frame.scrollHeight - frame.clientHeight / 2;
    }
    requestAnimationFrame(() => { isSyncing = false; });
  };
  const follow = (source) => {
    if (isSyncing || !isZoomed) return;
    isSyncing = true;
    const x = source.scrollLeft / Math.max(1, source.scrollWidth - source.clientWidth);
    const y = source.scrollTop / Math.max(1, source.scrollHeight - source.clientHeight);
    for (const frame of frames.filter((other) => other !== source)) {
      frame.scrollLeft = x * (frame.scrollWidth - frame.clientWidth);
      frame.scrollTop = y * (frame.scrollHeight - frame.clientHeight);
    }
    requestAnimationFrame(() => { isSyncing = false; });
  };
  const sides = files.map((file, position) => {
    const image = h("img", {
      alt: "", src: thumbnailURL(file, "large"),
      onclick: (event) => {
        const box = image.getBoundingClientRect();
        setZoom(!isZoomed, { x: (event.clientX - box.left) / box.width, y: (event.clientY - box.top) / box.height });
      },
    });
    const frame = h("div", { class: "frame", onscroll: () => follow(frame) }, image);
    frames.push(frame);
    const mark = trashMark();
    const update = (isGoing) => { side.classList.toggle("removed", isGoing); mark.hidden = !isGoing; };
    const keep = boxes && h("input", { type: "checkbox", checked: boxes[position].checked, onchange: () => { boxes[position].checked = keep.checked; onChange(); update(!keep.checked); } });
    const side = h("div", { class: `side${position === index ? " current" : ""}` }, frame,
      h("div", { class: "about" },
        h("label", { class: "path" }, mark, keep, keep && " ", keep ? `Keep ${position + 1}: ` : `${position + 1}: `, h("strong", {}, nameOf(file))),
        h("div", { class: "muted path" }, folderOf(file), " ", fileStationLink(file.path)),
        about(position)));
    update(boxes ? !boxes[position].checked : Boolean(isRemoved?.(position)));
    return side;
  });
  zoom.addEventListener("click", () => setZoom(!isZoomed));
  const dialog = h("dialog", { class: "preview side-by-side", tabindex: -1, onclose: () => dialog.remove() },
    h("div", { class: "sides" }, sides),
    h("div", { class: "row" }, h("span", { class: "grow muted" }, "Click a picture to see all at full size at that spot. They move together."),
      zoom, h("button", { onclick: () => dialog.close() }, "Close")));
  document.body.append(dialog);
  dialog.showModal();
  dialog.focus();
  sides[index].scrollIntoView({ inline: "nearest" });
}

/** A small picture that opens the large view. It may sit in a label, so the click must not reach the label's box. */
export function zoomButton(image, onclick) {
  return h("button", {
    type: "button", class: "zoom", title: "Show large, side by side",
    onclick: (event) => { event.preventDefault(); event.stopPropagation(); onclick(); },
  }, image);
}

/** When a file was changed last, for the large view. */
export const modifiedLine = (file) => h("div", { class: "muted" }, `Changed ${new Date(file.modified).toLocaleString()}`);
