// One entry for all duplicates that are in the same folders.
import { cleanUp } from "./cleanup.js";
import { compareFiles, comparisonBadges, markedPath } from "./compare.js";
import { showRuleDialog } from "./decisions.js";
import { fileStationLink } from "./dsm.js";
import { modifiedLine, showPictures, zoomButton } from "./pictures.js";
import { renameButton } from "./rename.js";
import { api, foldButton, formatCount, formatSize, h, run, thumbnailURL, trashMark } from "./ui.js";

const maxPreviews = 10;
const maxOpenFiles = 50;
const folderOf = (file) => file.path.slice(0, file.path.lastIndexOf("/"));
const nameOf = (path) => path.split("/").pop();

export function clusterPanel({ folders, groups, keepReason }, reload, afterCleanup = reload, afterDecision = reload) {
  const paths = folders.map((folder) => folder.path);
  const isOneFolder = folders.length === 1;
  const comparison = compareFiles(paths.map((path) => ({ path: `${path}/`, modified: 0 })));
  const keepBoxes = paths.map((path, index) => h("input", {
    type: "checkbox", checked: index === 0, disabled: isOneFolder, "aria-label": `Keep the files in ${path}`, onchange: () => update(),
  }));
  const notes = folders.map(() => h("span", { class: "compare" }));
  const groupBoxes = groups.map((group) => h("input", {
    type: "checkbox", "aria-label": `Clean up ${nameOf(group.files[0].path)}`, onchange: () => { updateParts(); updateButton(); },
  }));
  const folderMarks = folders.map(() => trashMark());
  // A folder whose files all go, also those below it, can go with them. The server removes it only if nothing else is left in it.
  const folderBoxes = paths.map((path) => h("input", { type: "checkbox", checked: true, "aria-label": `Also remove the folder ${path}`, onchange: () => updateButton() }));
  const folderOptions = folderBoxes.map((box) => h("label", { class: "compare", hidden: true }, box, " Also remove the folder"));
  const goingFiles = () => new Set(groups.filter((_, index) => groupBoxes[index].checked).flatMap((group) => removedFiles(group)));
  const isFolderOffered = (index, goes = goingFiles()) => !keepBoxes[index].checked
    && [...goes].filter((file) => folderOf(file) === paths[index]).length === folders[index].contents;
  const fileMarks = []; // {mark, keep, group, file}, filled when a list of files opens
  const moving = h("div");
  let moves = []; // {box, file}

  const keptFolders = () => paths.filter((_, index) => keepBoxes[index].checked);

  // A copy chosen to stay, for example because its name says more, by group. It takes the place of a copy in a kept folder.
  const chosen = new Map();
  // In each kept folder one copy stays, all others go.
  const removedFiles = (group) => {
    const open = new Set(keptFolders());
    const stays = group.files.filter((file) => open.delete(folderOf(file)));
    const copy = chosen.get(group);
    if (copy && !stays.includes(copy)) stays.splice(0, 1, copy);
    return group.files.filter((file) => !stays.includes(file));
  };
  const request = () => {
    const [target] = keptFolders();
    return {
      groups: groups.filter((_, index) => groupBoxes[index].checked)
        .map((group) => ({ hash: group.hash, remove: removedFiles(group).map((file) => file.path) }))
        .filter((group) => group.remove.length),
      moves: moves.filter(({ box }) => box.checked).map(({ file }) => ({ path: file.path, version: file.version, folder: target })),
      emptyFolders: paths.filter((_, index) => isFolderOffered(index) && folderBoxes[index].checked),
    };
  };

  const clean = h("button", {
    class: "primary",
    onclick: () => run(clean, async () => {
      await cleanUp(request(), afterCleanup);
      panel.remove();
    }).then(updateButton),
  });
  // A folder shows a trash icon when files of it go, each file when it goes itself.
  const updateMarks = () => {
    const goes = goingFiles();
    // A kept folder loses a file only when another copy was chosen to stay.
    folderMarks.forEach((mark, index) => {
      mark.hidden = isOneFolder || ![...goes].some((file) => folderOf(file) === paths[index]
        && (!keepBoxes[index].checked || chosen.has(groups.find((group) => group.files.includes(file)))));
    });
    for (const { mark, keep, group, file } of fileMarks) {
      mark.hidden = !goes.has(file);
      keep.hidden = !removedFiles(group).includes(file); // also before the file is checked
    }
    folderOptions.forEach((option, index) => { option.hidden = !isFolderOffered(index, goes); });
  };
  // A folder with files that are only there can still go as a whole, when those files aren't needed.
  const removeFolder = async (path) => {
    const size = await api("GET", `space/folder?${new URLSearchParams({ path })}`);
    const what = `“${nameOf(path)}” with all ${formatCount(size.files, "file")} (${formatSize(size.size)}), also those in subfolders`;
    if (!confirm(`Move ${what} to the quarantine? You can restore it from there.`)) return false;
    // A cluster of two folders is settled then. With more, the others are shown again as they are now.
    await cleanUp({ folders: [size], emptyFolders: [path] }, folders.length > 2 ? reload : afterCleanup);
    if (folders.length <= 2) panel.remove();
    return true;
  };
  // The copies of one file large, side by side, with those that would go marked.
  const showGroup = (group) => {
    const going = groupBoxes[groups.indexOf(group)].checked ? removedFiles(group) : [];
    showPictures(group.files, 0, { isRemoved: (position) => going.includes(group.files[position]), about: (position) => modifiedLine(group.files[position]) });
  };
  const markFor = (file) => {
    const mark = trashMark();
    const group = groups.find((candidate) => candidate.files.includes(file));
    const keep = h("button", {
      class: "link keep-copy", title: "Keep this copy instead of the one in the kept folder",
      onclick: (event) => {
        event.preventDefault(); // not the checkbox of the label
        chosen.set(group, file);
        groupBoxes[groups.indexOf(group)].checked = true;
        updateParts();
        updateButton();
      },
    }, "Keep this one");
    fileMarks.push({ mark, keep, group, file });
    queueMicrotask(updateMarks);
    return { mark, keep };
  };
  const updateButton = () => {
    updateMarks();
    const { groups: chosen, moves: movedFiles, emptyFolders } = request();
    const count = chosen.reduce((sum, group) => sum + group.remove.length, 0);
    clean.textContent = [`Remove ${count}`, emptyFolders.length && formatCount(emptyFolders.length, "folder"), movedFiles.length && `move ${movedFiles.length}`]
      .filter(Boolean).join(", ");
    clean.disabled = !keptFolders().length || !(count + movedFiles.length);
  };

  const update = () => {
    const kept = keptFolders();
    const missing = [];
    folders.forEach((folder, index) => {
      const note = notes[index];
      note.hidden = isOneFolder || !kept.length || keepBoxes[index].checked;
      if (note.hidden) return;
      const isListed = folder.onlyHere.length === folder.onlyHereCount;
      const onlyHere = folder.onlyHere.filter((file) => !kept.some((path) => file.in.includes(path)));
      missing.push(...onlyHere);
      const isComplete = isListed && !onlyHere.length;
      note.className = `compare ${isComplete ? "same" : "similar"}`;
      if (isComplete) note.textContent = "Everything in here is also in a kept folder";
      else if (isListed) {
        note.replaceChildren(h("button", {
          class: "link", title: "Show these files", onclick: () => showOnlyHere(folder.path, onlyHere, removeFolder),
        }, `${formatCount(onlyHere.length, "other file")} only here`));
      }
      else note.textContent = `${formatCount(folder.onlyHereCount, "file")} not in all of these folders`;
    });
    showMoves(kept.length === 1 ? missing : [], kept[0]);
    updateButton();
  };

  const showMoves = (missing, target) => {
    const seen = new Set();
    const files = missing.filter(({ hash }) => !hash || (!seen.has(hash) && seen.add(hash)));
    moves = files.map((file) => ({
      file, box: h("input", { type: "checkbox", "aria-label": `Move ${file.path}`, onchange: () => updateAll() }),
    }));
    moving.replaceChildren();
    if (!files.length) return;
    const all = h("input", {
      type: "checkbox",
      onchange: () => { for (const { box } of moves) box.checked = all.checked; updateButton(); },
    });
    const updateAll = () => {
      const count = moves.filter(({ box }) => box.checked).length;
      all.checked = count === moves.length;
      all.indeterminate = count > 0 && count < moves.length;
      updateButton();
    };
    moving.append(
      h("label", {}, all, ` Also move ${formatCount(files.length, "file")} missing in `, h("strong", {}, nameOf(target)), " there"),
      h("details", {}, h("summary", { class: "muted" }, "Choose files"),
        h("p", { class: "muted" }, "If a name is already taken there, the moved file gets a number."),
        h("ul", { class: "files" }, moves.map(({ box, file }) => h("li", {},
          h("label", { class: "row grow path" }, box, thumbnail(file), h("span", { class: "grow" }, file.path, " ", fileStationLink(file.path))),
          h("span", { class: "muted" }, `${formatSize(file.size)}, ${new Date(file.modified).toLocaleDateString()}`))))));
  };

  const parts = partsOf(groups);
  const sections = parts.map((part) => partSection(part, parts.length > 1, groupBoxes, markFor, showGroup));
  const updateParts = () => { for (const section of sections) section.update(); };

  const reclaimable = groups.reduce((sum, group) => sum + group.reclaimable, 0);
  const panel = h("section", { class: "panel cluster" },
    h("div", { class: "row" },
      h("strong", { class: "grow" }, `${formatCount(groups.length, "file")} ${isOneFolder ? "more than once in one folder" : `in the same ${folders.length} folders`}`),
      h("span", { class: "muted" }, `${formatSize(reclaimable)} extra`),
      h("button", { class: "quiet", onclick: () => showRuleDialog(paths, afterDecision) }, "Keep by folder…"), clean),
    h("ul", { class: "files" }, folders.map((folder, index) => h("li", {},
      h("label", { class: "grow path" }, folderMarks[index], keepBoxes[index], " ", isOneFolder ? folder.path : markedPath({ path: `${folder.path}/` }, comparison), " ", fileStationLink(`${folder.path}/`), renameButton(folder.path, reload)),
      index === 0 && keepReason && h("span", { class: "badge", title: `Suggested to keep: ${keepReason}` }, keepReason),
      notes[index], folderOptions[index],
      h("span", { class: "muted" }, `${formatCount(folder.fileCount, "file")} in total`)))),
    sections.map((section) => section.element), moving);
  panel.addEventListener("part-changed", () => updateButton());
  updateParts();
  update();
  foldButton(panel, `folders ${paths.join("\n")}`);
  panel.dataset.hashes = groups.map((group) => group.hash).join(" ");
  return panel;
}

/**
 * Split the groups by what their copies have in common, so that nothing hides in a summary.
 * Files whose copies differ in name or date are only selected when that is so for most of them.
 */
function partsOf(groups) {
  const parts = new Map();
  groups.forEach((group, index) => {
    const comparison = compareFiles(group.files);
    const key = JSON.stringify([comparison.name, comparison.date]);
    if (!parts.has(key)) parts.set(key, { comparison, items: [] });
    parts.get(key).items.push({ group, index, comparison });
  });
  const isEqual = ({ comparison }) => comparison.name[0] === "same" && comparison.date[0] === "same";
  const sorted = [...parts.values()].sort((a, b) => b.items.length - a.items.length || isEqual(b) - isEqual(a));
  for (const part of sorted) part.isSelected = isEqual(part) || part.items.length > groups.length / 2;
  return sorted.sort((a, b) => b.isSelected - a.isSelected);
}

const isMedia = (type) => ["photo", "video", "music"].includes(type);

/** The files of one part: what their copies have in common, and the files themselves. */
function partSection({ comparison, items, isSelected }, hasOthers, groupBoxes, markFor, showGroup) {
  const boxes = items.map(({ index }) => groupBoxes[index]);
  for (const box of boxes) box.checked = isSelected;
  const count = formatCount(items.length, "file");
  const title = `${count}: ${comparison.name[0]} name, ${comparison.date[0]} date`;
  const all = h("input", {
    type: "checkbox",
    onchange: () => {
      for (const box of boxes) box.checked = all.checked;
      element.dispatchEvent(new Event("part-changed", { bubbles: true }));
    },
  });

  const list = h("ul", { class: "files" });
  const fill = () => {
    if (list.children.length) return;
    list.append(...items.map(({ group, index, comparison: own }) => h("li", {},
      h("label", { class: "row grow path" }, groupBoxes[index], picture(group, "tiny", showGroup),
        h("span", { class: "grow" }, group.files.map((file) => {
          const { mark, keep } = markFor(file);
          return h("span", { class: "copy" },
            mark, markedPath(file, own, true), " ", fileStationLink(file.path), " ",
            h("span", { class: `part ${own.date[0]}` }, new Date(file.modified).toLocaleString()),
            file.isNew && h("span", { class: "badge new" }, "New copy"), " ", keep);
        }))),
      h("span", { class: "muted" }, `${group.files.length} × ${formatSize(group.size)}`))));
  };
  const details = h("details", { ontoggle: () => details.open && fill() },
    h("summary", {}, `Show ${count}`), h("p", { class: "muted" }, "Unchecked files are left as they are."), list);
  details.open = !isSelected && items.length <= maxOpenFiles;

  const photos = items.filter(({ group }) => group.type === "photo").slice(0, maxPreviews);
  const type = items.every(({ group }) => isMedia(group.type)) ? items[0].group.type : "other";
  const element = h("div", { class: `cluster-part${isSelected ? "" : " deviating"}` },
    hasOthers ? h("label", {}, all, " ", h("strong", {}, title)) : h("strong", {}, title),
    !isSelected && h("span", { class: "muted" }, " Not selected, because the copies differ in name or date."),
    comparisonBadges(comparison, type),
    isSelected && photos.length > 0 && h("div", { class: "strip" }, photos.map(({ group }) => picture(group, "", showGroup))),
    details);
  const update = () => {
    const checked = boxes.filter((box) => box.checked).length;
    all.checked = checked === boxes.length;
    all.indeterminate = checked > 0 && checked < boxes.length;
  };
  return { element, update };
}

function thumbnail(file) {
  if (file.type !== "photo") return null;
  const image = h("img", { class: "tiny", loading: "lazy", alt: "", title: nameOf(file.path), src: thumbnailURL(file, "small"), onerror: () => image.remove() });
  return image;
}

function picture(group, className, showGroup) {
  if (group.type !== "photo") return null;
  const file = group.files[0];
  const image = h("img", { class: className, loading: "lazy", alt: "", title: nameOf(file.path), src: thumbnailURL(file, "small"), onerror: () => button.remove() });
  const button = zoomButton(image, () => showGroup(group));
  return button;
}

/** The files of a folder that the kept folders miss, for example photos that were sorted out there on purpose. */
function showOnlyHere(folder, files, removeFolder) {
  const remove = h("button", {
    class: "danger", title: "For example when these are unsorted files that are not needed",
    onclick: () => run(remove, async () => { if (await removeFolder(folder)) dialog.close(); }),
  }, "Remove the whole folder…");
  const dialog = h("dialog", { class: "only-here", onclose: () => dialog.remove() },
    h("h2", {}, `${formatCount(files.length, "file")} only in `, h("span", { class: "path" }, nameOf(folder)), " ", fileStationLink(`${folder}/`)),
    h("p", { class: "muted path" }, folder),
    h("p", { class: "muted" }, "The kept folders don't have these files. Removing the copies leaves them where they are."),
    h("ul", { class: "only-files" }, files.map((file) => h("li", {},
      file.type === "photo"
        ? zoomButton(h("img", { class: "thumb", loading: "lazy", alt: "", src: thumbnailURL(file, "small") }),
          () => showPictures([file], 0, { about: () => modifiedLine(file) }))
        : h("span", { class: "thumb placeholder" }, nameOf(file.path).split(".").pop().toUpperCase()),
      h("div", { class: "path" }, h("strong", {}, nameOf(file.path)), " ", fileStationLink(file.path)),
      h("div", { class: "muted" }, `${formatSize(file.size)}, ${new Date(file.modified).toLocaleString()}`)))),
    h("div", { class: "row" }, remove, h("span", { class: "grow" }), h("button", { onclick: () => dialog.close() }, "Close")));
  document.body.append(dialog);
  dialog.showModal();
}
