import { cleanUp } from "./cleanup.js";
import { comparisonBadges, compareFiles, markedPath } from "./compare.js";
import { fileStationLink } from "./dsm.js";
import { api, formatCount, formatSize, h, loadingIndicator, run, thumbnailURL, toast } from "./ui.js";

export const review = { title: "Photo review", render };

// How many photos, or groups of duplicates, are on a page. The choice is kept for the next time.
const pageSizes = [5, 10, 15, 20, 30, 50];

/** Photos that were probably not meant to stay. Here everything stays unless it is marked. */
const clutter = {
  screenshot: { title: "Screenshots", hint: "Found by their name, by a note in the file, or by the shape of a phone screen." },
  document: { title: "Notes, receipts and documents", hint: "Photos that look like writing on paper, the most certain ones first. Letters, recipes or certificates can be among them, so look closely." },
  failed: { title: "Blurred or dark photos", hint: "Photos without any sharp part, or nearly black ones. Fog or a soft background can look the same." },
  broken: { title: "Broken photos", hint: "Photos TidyNAS could not read, because they are damaged or cut off. Some still open in other apps, so look at them in File Station first." },
};

const nameOf = (file) => file.path.split("/").pop();

function render(main) {
  let tiles = []; // {file, group, isKept, isSkipped, isSeen, hasPreview, isTouched, element}
  let offset = 0;
  let total = 0;
  let lastClicked = null;
  let request = 0;

  const mode = h("select", { "aria-label": "What to review" },
    h("option", { value: "duplicates" }, "Duplicate photos"), h("option", { value: "folder" }, "All photos in a folder"),
    h("optgroup", { label: "Probably clutter" }, Object.entries(clutter).map(([value, { title }]) => h("option", { value }, title))));
  const folder = h("select", { "aria-label": "Folder", hidden: true });
  const perPage = h("select", { "aria-label": "Per page" }, pageSizes.map((count) => h("option", { value: count }, `${count} per page`)));
  perPage.value = pageSizes.includes(Number(localStorage.getItem("review-page-size"))) ? localStorage.getItem("review-page-size") : "20";
  const size = h("input", { type: "range", min: 100, max: 360, value: localStorage.getItem("thumbnail-size") ?? 180, "aria-label": "Thumbnail size" });
  const hint = h("p", { class: "muted" });
  const grid = h("div", { class: "photos" });
  const status = h("span", { class: "grow", role: "status" });
  const markAll = h("button", { hidden: true, onclick: () => { const isKept = tiles.every((tile) => !tile.isKept); for (const tile of tiles) setKept(tile, isKept); update(); } });
  const skip = h("button", {}, "Skip these");
  const done = h("button", { class: "primary" });
  const bar = h("div", { class: "review-bar row" }, status, markAll, skip, done);

  const isDuplicates = () => mode.value === "duplicates";
  const isClutter = () => mode.value in clutter;

  // A photo counts as seen once it has loaded and most of it was on the screen.
  const observer = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      const tile = tiles.find((candidate) => candidate.element === entry.target);
      if (tile) { tile.isVisible = entry.isIntersecting; markSeen(tile); }
    }
  }, { threshold: 0.6 });
  const markSeen = (tile) => {
    if (!tile.isVisible || !tile.isLoaded || tile.isSeen) return;
    tile.isSeen = true;
    update();
  };

  /** Sort the page into what gets removed, what stays, and what is left alone. */
  const plan = () => {
    const result = { groups: [], photos: [], keep: [], removed: [], left: 0, withoutKeeper: 0 };
    if (isDuplicates()) {
      for (const members of Map.groupBy(tiles, (tile) => tile.group).values()) {
        if (!members.every((tile) => tile.isSeen)) { result.left += members.length; continue; }
        const removed = members.filter((tile) => !tile.isKept);
        const hasNone = removed.length === members.length;
        if (hasNone) result.withoutKeeper++;
        result.groups.push({ hash: members[0].group.hash, remove: removed.map((tile) => tile.file.path), allowNone: hasNone });
        result.removed.push(...removed);
      }
      return result;
    }
    for (const tile of tiles) {
      // Never remove what could not be shown, unless it was marked on purpose.
      if (!tile.isSeen || tile.isSkipped || (!tile.hasPreview && !tile.isTouched)) { result.left++; continue; }
      const { path, version } = tile.file;
      if (tile.isKept) result.keep.push({ path, version });
      else { result.photos.push({ path, version }); result.removed.push(tile); }
    }
    return result;
  };

  const update = () => {
    for (const tile of tiles) {
      const isLeft = !isDuplicates() && !tile.hasPreview && !tile.isTouched && tile.isLoaded;
      tile.element.setAttribute("aria-checked", tile.isKept);
      tile.element.classList.toggle("seen", tile.isSeen && !isLeft);
      tile.label.textContent = tile.isSkipped ? "Later" : tile.isKept ? "✓ Keep" : isLeft ? "No preview, stays" : tile.isSeen ? "Remove" : "";
    }
    const { groups, photos, keep, removed, left } = plan();
    const bytes = removed.reduce((sum, tile) => sum + tile.file.size, 0);
    status.textContent = tiles.length
      ? `${formatCount(total, isDuplicates() ? "group" : "photo")} to review. On this page: ${removed.length} to remove (${formatSize(bytes)}), ${left} left alone.`
      : "Nothing left to review here.";
    done.textContent = removed.length ? `Done, next: remove ${removed.length}` : "Done, next";
    markAll.hidden = !isClutter() || !tiles.length;
    markAll.textContent = tiles.every((tile) => !tile.isKept) ? "Keep all on this page" : "Remove all on this page";
    done.disabled = !groups.length && !photos.length && !keep.length;
    skip.disabled = !tiles.length;
  };

  const setKept = (tile, isKept) => { tile.isKept = isKept; tile.isSkipped = false; tile.isTouched = true; };
  // A skipped photo is left as it is and comes again the next time.
  const setSkipped = (tile) => { tile.isSkipped = true; tile.isTouched = true; };
  const toggle = (tile, isRange) => {
    const isKept = !tile.isKept;
    const from = tiles.indexOf(lastClicked);
    const to = tiles.indexOf(tile);
    const range = isRange && from >= 0 ? tiles.slice(Math.min(from, to), Math.max(from, to) + 1) : [tile];
    // A range gets the state of the photo that was clicked first.
    for (const member of range) setKept(member, isRange && from >= 0 ? lastClicked.isKept : isKept);
    if (!isRange) lastClicked = tile;
    update();
  };

  const move = (tile, key) => {
    const index = tiles.indexOf(tile);
    if (key === "ArrowLeft") return tiles[index - 1];
    if (key === "ArrowRight") return tiles[index + 1];
    const box = tile.element.getBoundingClientRect();
    const rows = tiles.map((candidate) => ({ candidate, box: candidate.element.getBoundingClientRect() }))
      .filter((entry) => (key === "ArrowDown" ? entry.box.top > box.top + 5 : entry.box.top < box.top - 5));
    if (!rows.length) return undefined;
    const distance = (entry) => Math.abs(entry.box.top - box.top) * 10 + Math.abs(entry.box.left - box.left);
    return rows.reduce((best, entry) => (distance(entry) < distance(best) ? entry : best)).candidate;
  };

  const addTile = (file, group, isKept, caption) => {
    const tile = { file, group, isKept, isSeen: false, isLoaded: false, hasPreview: false, isTouched: false };
    const settle = (hasPreview) => { tile.isLoaded = true; tile.hasPreview = hasPreview; markSeen(tile); update(); };
    // Only photos near the screen are asked for, so that a large preview doesn't wait behind all of them.
    const image = h("img", { alt: "", draggable: "false", loading: "lazy", onload: () => settle(true), onerror: () => {
      image.replaceWith(h("span", { class: "placeholder" }, nameOf(file).split(".").pop().toUpperCase()));
      settle(false);
    } });
    tile.label = h("span", { class: "state" });
    tile.element = h("div", {
      class: "photo", role: "checkbox", tabindex: 0, "aria-label": `Keep ${file.path}`, title: file.path,
      onclick: (event) => toggle(tile, event.shiftKey),
      ondblclick: () => preview(tile),
      onkeydown: (event) => {
        if (event.key === " ") preview(tile);
        else if (event.key === "Enter" || event.key === "k") toggle(tile, false);
        else if (event.key.startsWith("Arrow")) move(tile, event.key)?.element.focus();
        else return;
        event.preventDefault();
      },
    }, image, tile.label, h("span", { class: group ? "caption full" : "caption" }, h("bdi", {}, ...[caption].flat())));
    // Without a preview, File Station is the way to look at a photo.
    if (file.problem) tile.element.append(Object.assign(fileStationLink(file.path), { className: "quiet icon open" }));
    tiles.push(tile);
    observer.observe(tile.element);
    image.src = thumbnailURL(file, "small");
    return tile.element;
  };

  const preview = (tile) => {
    const note = h("p", { class: "muted note" });
    const image = h("img", {
      alt: "", fetchpriority: "high",
      onload: () => { image.classList.remove("loading"); note.hidden = true; },
      onerror: () => { note.textContent = "This photo has no large preview. Open it in File Station with 🔗."; note.hidden = false; },
    });
    const caption = h("div", { class: "grow path" });
    // Both choices are shown, so that it is clear which one is made, and what it leads to.
    const choose = (isKept) => {
      if (isKept === undefined) setSkipped(tile);
      else setKept(tile, isKept);
      lastClicked = tile;
      update();
      show(tile);
      dialog.focus();
    };
    const keepButton = h("button", { onclick: () => choose(true) }, "✓ Keep");
    const skipButton = h("button", { onclick: () => choose(undefined) }, "Later");
    const removeButton = h("button", { onclick: () => choose(false) }, "Remove");
    const outcome = h("span", { class: "muted" });
    const state = h("div", { class: "row choice" }, h("div", { class: "segmented", role: "group", "aria-label": "This photo" }, keepButton, skipButton, removeButton), outcome);
    const show = (next) => {
      if (!next) return;
      tile = next;
      // The photo before stays hidden until this one is there.
      image.classList.add("loading");
      note.textContent = "Loading…";
      note.hidden = false;
      image.src = thumbnailURL(tile.file, "large");
      const { group } = tile;
      if (group) {
        // All copies look the same, so show what tells them apart.
        const copies = tiles.filter((candidate) => candidate.group === group);
        caption.replaceChildren(comparisonBadges(group.comparison, group.type), h("ul", { class: "files" }, copies.map((copy) =>
          h("li", { class: copy === tile && "current" },
            h("label", { class: "grow path" },
              h("input", { type: "checkbox", checked: copy.isKept, onchange: () => { toggle(copy, false); show(copy); dialog.focus(); } }), " ",
              markedPath(copy.file, group.comparison), " ", fileStationLink(copy.file.path)),
            h("span", { class: `part ${group.comparison.date[0]}` }, new Date(copy.file.modified).toLocaleDateString())))));
      } else {
        caption.replaceChildren(`${tile.file.path} (${formatSize(tile.file.size)}) `, fileStationLink(tile.file.path),
          tile.file.problem ? h("div", { class: "muted" }, tile.file.problem) : "");
      }
      state.hidden = Boolean(group);
      const isLeft = !tile.hasPreview && !tile.isTouched;
      keepButton.setAttribute("aria-pressed", !tile.isSkipped && (tile.isKept || isLeft));
      skipButton.setAttribute("aria-pressed", Boolean(tile.isSkipped));
      removeButton.setAttribute("aria-pressed", !tile.isSkipped && !tile.isKept && !isLeft);
      outcome.textContent = tile.isSkipped ? "Stays as it is, and is shown again next time."
        : isLeft ? "Stays, because it has no preview. Choose Remove to remove it anyway."
        : !tile.isKept ? "Goes to the quarantine when you click Done."
          : isClutter() ? "Stays, and is not shown here again after you click Done." : "Stays.";
    };
    const dialog = h("dialog", {
      class: "preview", tabindex: -1,
      onclose: () => { dialog.remove(); tile.element.focus(); },
      onkeydown: (event) => {
        if (event.key === "ArrowLeft" || event.key === "ArrowRight") show(move(tile, event.key));
        else if (event.key === "l" && !tile.group) choose(undefined);
        else if (event.key === "k" || event.key === "Enter") { toggle(tile, false); show(tile); }
        else if (event.key === " " && event.target.type === "checkbox") return;
        else if (event.key === " ") dialog.close();
        else return;
        event.preventDefault();
      },
    }, h("div", { class: "stage" }, image, note), h("div", { class: "row" }, caption, state, h("button", { onclick: () => dialog.close() }, "Close")));
    show(tile);
    document.body.append(dialog);
    dialog.showModal();
    dialog.focus();
  };

  const loading = loadingIndicator("Loading photos…");
  const load = async () => {
    const current = ++request;
    loading.start();
    grid.classList.add("stale");
    try {
      await showPage(current);
    } finally {
      if (current === request) {
        loading.stop();
        grid.classList.remove("stale");
      }
    }
  };
  const showPage = async (current) => {
    const query = isDuplicates()
      ? `groups?${new URLSearchParams({ type: "photo", offset, limit: perPage.value })}`
      : isClutter() ? `clutter?${new URLSearchParams({ kind: mode.value, offset, limit: perPage.value })}`
        : `photos?${new URLSearchParams({ folder: folder.value, offset, limit: perPage.value })}`;
    const page = await api("GET", query);
    if (current !== request) return;
    observer.disconnect();
    tiles = [];
    lastClicked = null;
    total = page.total;
    grid.replaceChildren();
    grid.classList.toggle("grouped", isDuplicates());
    if (isDuplicates()) {
      for (const group of page.groups) {
        group.comparison = compareFiles(group.files);
        grid.append(h("section", { class: "panel" }, comparisonBadges(group.comparison, group.type),
          h("div", { class: "photo-group" }, group.files.map((file, index) =>
            addTile({ ...file, size: group.size }, group, index === 0, [
              markedPath(file, group.comparison, true),
              h("span", { class: `part date ${group.comparison.date[0]}` }, new Date(file.modified).toLocaleDateString()),
              index === 0 && h("span", { class: "reason" }, `Suggested: ${group.keepReason}`),
            ].filter(Boolean))))));
      }
    } else {
      grid.append(...page.photos.map((file) => addTile(file, null, isClutter(),
        file.problem ? [nameOf(file), " ", h("span", { class: "problem" }, file.problem)] : nameOf(file))));
    }
    if (!tiles.length && offset > 0) { offset = 0; await load(); return; }
    hint.textContent = isDuplicates()
      ? "Click the photos to keep. One of each group is already marked. Green parts are the same in all copies, yellow ones similar, red ones different."
      : isClutter() ? `${clutter[mode.value].hint} Click the photos to remove. All others on the page stay and are not shown here again.`
        : "Click the photos to keep. All others on the page go to quarantine, even if there is no other copy.";
    if (isClutter()) {
      const { isRunning } = await api("GET", "analysis");
      if (current !== request) return;
      if (isRunning) hint.textContent += " TidyNAS is still looking into your photos, so more can follow.";
    }
    update();
    window.scrollTo(0, 0);
  };
  const restart = () => run(null, () => { offset = 0; return load(); });

  const loadFolders = async () => {
    const folders = await api("GET", "photos/folders");
    folder.replaceChildren(...folders.map((path) => h("option", { value: path }, path)));
  };

  skip.addEventListener("click", () => run(skip, () => {
    offset += isDuplicates() ? new Set(tiles.map((tile) => tile.group)).size : tiles.length;
    return load();
  }).then(update));
  done.addEventListener("click", () => run(done, async () => {
    const { groups, photos, keep, removed, left, withoutKeeper } = plan();
    if (withoutKeeper && !confirm(`In ${formatCount(withoutKeeper, "group")} no photo is marked to keep. Remove all copies?`)) return;
    // Photos without a preview stay, so with them not all are removed.
    if (!isDuplicates() && photos.length && !keep.length && !left
      && !confirm(`No photo is marked to keep. Remove all ${photos.length}?`)) return;
    // Groups where everything stays are remembered as intentional duplicates.
    for (const group of groups.filter((candidate) => !candidate.remove.length)) await api("PUT", `groups/${group.hash}/keep`);
    const cleanups = groups.filter((group) => group.remove.length);
    if (removed.length || keep.length) {
      await cleanUp({ groups: cleanups, photos, keep }, () => { if (main.contains(grid) && !tiles.length) restart(); });
    } else {
      toast("Marked as intentional.");
    }
    // What was left alone comes first again, except photos that can't be shown or are for later.
    if (!isDuplicates()) offset += tiles.filter((tile) => tile.isSeen && (tile.isSkipped || (!tile.hasPreview && !tile.isTouched))).length;
    await load();
  }).then(update));
  mode.addEventListener("change", () => run(null, async () => {
    folder.hidden = mode.value !== "folder";
    if (!folder.hidden) {
      loading.start();
      try {
        await loadFolders();
      } finally {
        loading.stop();
      }
    }
    offset = 0;
    await load();
  }));
  folder.addEventListener("change", restart);
  perPage.addEventListener("change", () => { localStorage.setItem("review-page-size", perPage.value); restart(); });
  const resize = () => { grid.style.setProperty("--size", `${size.value}px`); localStorage.setItem("thumbnail-size", size.value); };
  size.addEventListener("input", resize);
  resize();

  main.append(
    h("h1", {}, "Photo review"),
    h("div", { class: "row" }, mode, folder, h("label", { class: "row" }, "Size", size), h("span", { class: "grow" }), perPage),
    hint,
    loading.element,
    h("p", { class: "muted" }, "Space: large preview · Arrows: move · Enter: keep or remove · L in the preview: later · Shift+click: several at once"),
    grid, bar,
  );
  restart();
  return () => { request++; observer.disconnect(); };
}
