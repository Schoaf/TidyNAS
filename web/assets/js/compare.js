// Shows what the copies of a file have in common and where they differ.
import { h } from "./ui.js";

const symbols = { same: "=", similar: "≈", different: "≠" };

/** Compare the names and folders of all files in a group. */
export function compareFiles(files) {
  const folders = files.map((file) => file.path.split("/").slice(1, -1));
  const names = files.map((file) => file.path.split("/").pop());
  const start = commonStart(folders);
  const rests = folders.map((parts) => parts.slice(start));
  const end = commonStart(rests.map((parts) => parts.toReversed()));
  const isInside = rests.some((parts) => parts.length === 0);

  // The folders between the common start and end, to see which of them other copies have too.
  const middles = rests.map((parts) => parts.slice(0, parts.length - end));
  const result = { start, end, names, middles };
  if (rests.every((parts) => parts.length === 0)) result.folder = ["same", "All copies are in the same folder."];
  else if (isInside) result.folder = ["similar", "Some copies are in a subfolder of another one."];
  else if (end > 0) result.folder = ["similar", "The folders have the same name, but in different places."];
  else result.folder = ["different", "The copies are in different folders."];

  const plain = names.map(plainName);
  if (names.every((name) => name === names[0])) result.name = ["same", "All copies have the same name."];
  else if (plain.every((name) => name === plain[0])) result.name = ["similar", "The names only differ in an addition such as “(1)” or “copy”, or in upper and lower case."];
  else if (new Set(names).size < names.length) result.name = ["similar", "Some copies have the same name, others a different one."];
  else result.name = ["different", "The copies have different names."];

  // Copying often drops the fractions of a second.
  const days = files.map((file) => Math.floor(new Date(file.modified).getTime() / 1000));
  result.date = days.every((day) => day === days[0])
    ? ["same", "All copies have the same file date."]
    : ["different", "The file dates differ. The date taken inside a photo is still the same."];
  return result;
}

function commonStart(lists) {
  let count = 0;
  while (lists.every((list) => count < list.length && list[count] === lists[0][count])) count++;
  return count;
}

const plainName = (name) => name.toLowerCase().replace(/\.[^.]*$/, "")
  .replace(/[\s_-]*(\(\d+\)|\b(copy|kopie)\b(\s*\d+)?)/g, "").trim() + (/\.[^.]*$/.exec(name.toLowerCase())?.[0] ?? "");

/** One label per property, in green, yellow or red. */
export function comparisonBadges(comparison, type) {
  const badge = (text, [state, title]) => h("span", { class: `compare ${state}`, title }, `${symbols[state]} ${text}`);
  return h("div", { class: "badges" },
    badge("Hash", ["same", "The content is identical, byte for byte."]),
    badge("Size", ["same", "Identical files have the same size."]),
    ["photo", "video", "music"].includes(type)
      && badge("Metadata", ["same", "Camera, GPS, date taken and tags are part of the file, so they are identical too."]),
    badge("Name", comparison.name), badge("Folder", comparison.folder), badge("Date", comparison.date));
}

/**
 * The path of a file: common parts in green. A folder that only some other copies have too is yellow,
 * one that no other copy has is red. A short path leaves out the common start.
 */
export function markedPath(file, comparison, isShort = false) {
  const parts = file.path.split("/").slice(1, -1);
  const name = file.path.split("/").pop();
  const { start, end } = comparison;
  const middle = parts.slice(start, parts.length - end);
  const span = (text, state) => text && h("span", { class: `part ${state}` }, text);
  const join = (list) => list.map((part) => `${part}/`).join("");
  // Keep one common folder for orientation when there is nothing else to show.
  const common = isShort ? `…/${join(parts.slice(middle.length + end ? start : start - 1, start))}` : `/${join(parts.slice(0, start))}`;
  return h("span", { class: "marked-path" },
    span(common, "same"), middle.map((part) => span(`${part}/`, partState(part, comparison))), span(join(parts.slice(parts.length - end)), "same"),
    h("wbr"), markedName(name, comparison));
}

function partState(part, { middles, folder: [groupState] }) {
  if (!middles) return groupState;
  const count = middles.filter((parts) => parts.includes(part)).length;
  if (count === middles.length) return "same";
  return count > 1 ? "similar" : "different";
}

function markedName(name, { names, name: [groupState] }) {
  const isShared = names.filter((other) => other === name).length > 1;
  const hasAddition = names.every((other) => plainName(other) === plainName(name));
  // In a mixed group, tell the names that occur more than once from the odd one out.
  const state = groupState === "similar" && !hasAddition && !isShared ? "different" : groupState;
  if (state === "similar" && !hasAddition) return h("strong", { class: "part similar" }, name);
  if (state === "same") return h("strong", { class: "part same" }, name);
  if (state === "different") return h("strong", { class: "part different" }, name);
  // Only mark the addition, such as “ (1)”.
  const characters = names.map((other) => [...other]);
  const start = commonStart(characters);
  const end = commonStart(characters.map((list) => list.slice(start).toReversed()));
  const own = [...name];
  const middle = own.slice(start, own.length - end).join("");
  return h("strong", {}, h("span", { class: "part same" }, own.slice(0, start).join("")),
    middle && h("span", { class: "part similar" }, middle), h("span", { class: "part same" }, own.slice(own.length - end).join("")));
}
