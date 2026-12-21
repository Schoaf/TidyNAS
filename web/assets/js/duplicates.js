import { cleanUp } from "./cleanup.js";
import { clusterPanel } from "./cluster.js";
import { comparisonBadges, compareFiles, markedPath } from "./compare.js";
import { showRuleDialog } from "./decisions.js";
import { fileStationLink } from "./dsm.js";
import { modifiedLine, showPictures, zoomButton } from "./pictures.js";
import { renameButton } from "./rename.js";
import { scanPanel } from "./scan.js";
import { api, foldButton, formatCount, formatSize, h, pager, run, thumbnailURL, toast, trashMark } from "./ui.js";

export const duplicates = { title: "Duplicates", render };

export const types = { "": "All types", photo: "Photos", video: "Videos", music: "Music", document: "Documents", other: "Other" };

function render(main) {
  const type = h("select", { "aria-label": "Type" }, Object.entries(types).map(([value, text]) => h("option", { value }, text)));
  const folder = h("select", { "aria-label": "Folder" }, h("option", { value: "" }, "All folders"));
  const text = h("input", { type: "search", placeholder: "Name or folder", "aria-label": "Name or folder" });
  const summary = h("p", { class: "muted" });
  const list = h("div");
  const pages = pager(list, "duplicates", async (isMore, isCurrent, isSummaryOnly) => {
    const query = new URLSearchParams({ type: type.value, folder: folder.value, text: text.value, offset: isMore ? list.children.length : 0, limit: isSummaryOnly ? 1 : 20 });
    const page = await api("GET", `clusters?${query}`);
    if (!isCurrent()) return 0;
    if (!isSummaryOnly && !isMore) list.replaceChildren();
    if (!isSummaryOnly) {
      list.append(...page.clusters.map((cluster) => (cluster.groups.length > 1
        ? clusterPanel(cluster, reload, pages.afterCleanup, afterDecision) : groupPanel(cluster.groups[0], reload, pages.afterCleanup, afterDecision))));
    }
    summary.textContent = page.total
      ? `${formatCount(page.groups, "duplicate group")}, up to ${formatSize(page.reclaimable)} could be freed. Checked files stay, the others go to quarantine.`
      : "No duplicates to show.";
    return page.total;
  });
  const reload = pages.reload;
  // A rule can settle groups all over the page. Those go, the others stay where they are.
  const afterDecision = () => run(null, async () => {
    const panels = [...list.children];
    const hashesOf = (panel) => panel.dataset.hashes.split(" ");
    const open = new Set(await api("POST", "groups/open", panels.flatMap(hashesOf)));
    for (const panel of panels) if (!hashesOf(panel).some((hash) => open.has(hash))) panel.remove();
    await pages.refreshCounts();
  });
  type.addEventListener("change", reload);
  folder.addEventListener("change", reload);
  let timer;
  text.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(reload, 300); });

  const scan = scanPanel(() => pages.offerReload("The scan has finished."));
  main.append(h("h1", {}, "Duplicates"), scan.element, h("div", { class: "row" }, type, folder, text), summary, list, pages.status, pages.more);
  run(null, async () => {
    const shares = await api("GET", "shares");
    const selected = shares.filter((share) => share.isSelected);
    folder.append(...selected.map((share) => h("option", { value: share.path }, share.name)));
    if (!selected.length) {
      scan.element.replaceChildren(h("span", {}, "To start, ", h("a", { href: "#folders" }, "choose the folders to scan"), "."));
    }
  });
  reload();
  return () => { pages.stop(); scan.stop(); clearTimeout(timer); };
}

function groupPanel(group, reload, afterCleanup, afterDecision) {
  const keep = h("button", {
    title: "These copies are there on purpose. Hide them until another copy turns up.",
    onclick: () => run(keep, async () => {
      await api("PUT", `groups/${group.hash}/keep`);
      panel.remove();
      toast("Marked as intentional.", {
        action: "Undo",
        onAction: () => run(null, async () => { await api("DELETE", `groups/${group.hash}/keep`); reload(); }),
      });
    }),
  }, "Keep all");
  const boxes = group.files.map((file, index) => h("input", {
    type: "checkbox", value: file.path, checked: index === 0, "aria-label": `Keep ${file.path}`, onchange: () => update(),
  }));
  const marks = group.files.map(() => trashMark());
  const rows = [];
  const removed = () => boxes.filter((box) => !box.checked).map((box) => box.value);
  const remove = h("button", {
    class: "primary",
    onclick: () => run(remove, async () => {
      const paths = removed();
      const hasNone = paths.length === boxes.length;
      if (hasNone && !confirm("No copy is marked to keep. Remove all of them?")) return;
      await cleanUp({ groups: [{ hash: group.hash, remove: paths, allowNone: hasNone }] }, afterCleanup);
      panel.remove();
    }).then(update),
  });
  const update = () => {
    const count = removed().length;
    remove.textContent = `Remove ${count}`;
    remove.disabled = !count;
    boxes.forEach((box, index) => {
      marks[index].hidden = box.checked;
      rows[index]?.classList.toggle("goes", !box.checked);
    });
  };
  const comparison = compareFiles(group.files);
  const panel = h("section", { class: "panel" },
    h("div", { class: "row" },
      h("strong", { class: "grow path" }, group.files[0].path.split("/").pop()),
      h("span", {}, `${group.files.length} × ${formatSize(group.size)}`),
      h("span", { class: "muted" }, `${formatSize(group.reclaimable)} extra`),
      h("button", { class: "quiet", onclick: () => showRuleDialog(foldersOf(group), afterDecision) }, "Keep by folder…"),
      keep, remove),
    comparisonBadges(comparison, group.type),
    h("ul", { class: "files" }, group.files.map((file, index) => h("li", {},
      h("label", { class: "grow path" }, marks[index], boxes[index], " ",
        group.type === "photo" && zoomButton(h("img", { class: "tiny", loading: "lazy", alt: "", src: thumbnailURL(file, "small") }),
          () => showPictures(group.files, index, { boxes, onChange: update, about: (position) => modifiedLine(group.files[position]) })),
        group.type === "photo" && " ", rows[index] = h("span", {}, markedPath(file, comparison)), " ", fileStationLink(file.path), renameButton(file.path.slice(0, file.path.lastIndexOf("/")), reload)),
      file.isNew && h("span", { class: "badge new" }, "New copy"),
      index === 0 && h("span", { class: "badge", title: `Suggested to keep: ${group.keepReason}` }, group.keepReason),
      h("span", { class: `part ${comparison.date[0]}` }, new Date(file.modified).toLocaleDateString())))));
  update();
  foldButton(panel, `group ${group.hash}`);
  panel.dataset.hashes = group.hash;
  return panel;
}

const foldersOf = (group) => [...new Set(group.files.map((file) => file.path.slice(0, file.path.lastIndexOf("/"))))];
