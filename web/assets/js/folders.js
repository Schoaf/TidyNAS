import { allowAccess } from "./dsm.js";
import { scanPanel } from "./scan.js";
import { api, formatCount, h, run, toast } from "./ui.js";

export const folders = { title: "Folders", render };

const weekdays = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

/** When TidyNAS scans by itself, and whether it tells the administrators in DSM. */
function automationPanel() {
  const every = h("select", { "aria-label": "Scan automatically" },
    h("option", { value: "" }, "Only when I start it"), h("option", { value: "day" }, "Every day"), h("option", { value: "week" }, "Every week"));
  const weekday = h("select", { "aria-label": "Weekday" }, weekdays.map((name, index) => h("option", { value: index }, `on ${name}`)));
  const hour = h("select", { "aria-label": "Hour" }, Array.from({ length: 24 }, (_, index) => h("option", { value: index }, `at ${String(index).padStart(2, "0")}:00`)));
  const notify = h("input", { type: "checkbox" });
  const next = h("p", { class: "muted" });
  const problem = h("p", { class: "error", hidden: true });

  const show = (settings) => {
    every.value = settings.schedule.every;
    weekday.value = settings.schedule.weekday;
    hour.value = settings.schedule.hour;
    notify.checked = settings.notify;
    weekday.hidden = every.value !== "week";
    hour.hidden = !every.value;
    next.textContent = settings.nextScan
      ? `Next scan: ${new Date(settings.nextScan).toLocaleString(undefined, { dateStyle: "full", timeStyle: "short" })}, in the time of the NAS. A paused scan continues then.`
      : "";
    problem.hidden = !settings.notifyProblem;
    problem.textContent = `DSM did not show the last notification: ${settings.notifyProblem}`;
  };
  const save = (control) => run(control, async () => show(await api("PUT", "automation", {
    schedule: { every: every.value, weekday: Number(weekday.value), hour: Number(hour.value) }, notify: notify.checked,
  })));
  for (const control of [every, weekday, hour, notify]) control.addEventListener("change", () => save(control));
  run(null, async () => show(await api("GET", "automation")));

  return h("section", { class: "panel" },
    h("h2", {}, "Automatic scan"),
    h("div", { class: "row" }, "Scan", every, weekday, hour),
    next,
    h("label", { class: "row" }, notify, "Notify the administrators in DSM when a scan or the look into new photos, videos and music took longer than 5 minutes"),
    problem);
}

/** Folders that scans leave out, by path or by name. */
function skippedPanel() {
  const lines = (text) => text.split("\n").map((line) => line.trim()).filter(Boolean);
  const paths = h("textarea", { rows: 3, "aria-label": "Folders to leave out", placeholder: "/volume1/home/Projects" });
  const names = h("textarea", { rows: 4, "aria-label": "Folder names to leave out", placeholder: "node_modules\n.git" });
  const files = h("textarea", { rows: 2, "aria-label": "File names to leave out", placeholder: ".DS_Store\nThumbs.db" });
  const isHidingProjects = h("input", { type: "checkbox", checked: true });
  const projectCount = h("span", { class: "muted" });
  let libraries = [];
  // Only fills in the names. They take effect with Save, and can be changed before.
  const addLibraries = h("button", {
    onclick: () => {
      const known = lines(names.value);
      names.value = [...known, ...libraries.filter((name) => !known.includes(name))].join("\n");
      names.focus();
    },
  }, "Add the usual library folders");
  const save = h("button", { class: "primary" }, "Save");
  const problem = h("p", { class: "error", role: "alert", hidden: true });
  const show = (settings) => {
    paths.value = settings.paths.join("\n");
    names.value = settings.names.join("\n");
    files.value = settings.files.join("\n");
    isHidingProjects.checked = !settings.areProjectsShown;
    libraries = settings.libraries ?? [];
    projectCount.textContent = ` (${formatCount(settings.projects, "project")} found by the last scan)`;
  };
  save.addEventListener("click", () => run(save, async () => {
    problem.hidden = true;
    try {
      show(await api("PUT", "skipped", { paths: lines(paths.value), names: lines(names.value), files: lines(files.value), areProjectsShown: !isHidingProjects.checked }));
      toast("Saved. The lists show the change right away.");
    } catch (error) {
      problem.textContent = error.message;
      problem.hidden = false;
    }
  }));
  run(null, async () => show(await api("GET", "skipped")));
  return h("section", { class: "panel" },
    h("h2", {}, "Folders to leave out"),
    h("p", { class: "muted" }, "Scans don't look into these folders and files, for example projects that share the same libraries. Their files leave the lists right away, and nothing in them is cleaned up."),
    h("label", { class: "stack" }, "Full paths, one per line. Subfolders are left out too.", paths),
    h("label", { class: "stack" }, "Folder names, one per line, wherever they are. * stands for any characters, ? for one.", names),
    h("div", { class: "row" }, addLibraries),
    h("label", { class: "stack" }, "File names, one per line, wherever they are, such as .DS_Store or *.backup", files),
    h("label", {}, isHidingProjects, " Don't list duplicates that are only inside software projects", projectCount),
    h("p", { class: "muted" }, "A folder is a software project when it has a file such as package.json, go.mod, pom.xml or Cargo.toml, or a .git folder. Files that are also outside of projects are still listed."),
    problem,
    h("div", { class: "row" }, save));
}

function render(main) {
  const list = h("div", { class: "panel" }, "Loading…");
  const all = h("div", { class: "row" });
  const manual = h("details", { class: "panel" },
    h("summary", {}, "Change the access in DSM"),
    h("p", {}, "You can also give or take away access in DSM at any time:"),
    h("ol", {},
      h("li", {}, "Open Control Panel > Shared Folder."),
      h("li", {}, "Select the folder, then choose Edit > Permissions."),
      h("li", {}, "Change the list from “Local users” to “System internal user”."),
      h("li", {}, "Choose “Read only” for TidyNAS to find files, or “Read/Write” to also clean up."),
      h("li", {}, "Save, then choose “Check again” here.")));
  let shares = [];

  const load = async () => {
    shares = await api("GET", "shares");
    list.replaceChildren(shares.length ? table() : "No shared folders found.");
    const button = (text, canWrite) => {
      const missing = shares.filter((share) => !(canWrite ? share.isWritable : share.isReadable));
      return missing.length > 1 && h("button", {
        onclick: (event) => {
          const names = missing.map((share) => share.name).join(", ");
          const what = canWrite ? "read files and, when you clean up, move or delete them" : "read files";
          if (confirm(`Allow TidyNAS to ${what} in ${formatCount(missing.length, "shared folder")}?\n\n${names}`)) {
            run(event.target, () => allow(missing, canWrite));
          }
        },
      }, text);
    };
    all.replaceChildren(...[button("Allow reading in all folders", false), button("Allow cleaning up in all folders", true)].filter(Boolean));
  };

  const save = () => api("PUT", "folders", shares.filter((share) => share.isSelected).map((share) => share.path));

  const allow = async (chosen, canWrite) => {
    const problems = [];
    for (const share of chosen) {
      try {
        await allowAccess(share, canWrite);
      } catch (error) {
        problems.push(`${share.name}: ${error.message}`);
      }
    }
    const before = new Map(shares.map((share) => [share.path, share]));
    await load();
    // DSM may agree and the folder still be closed, for example on a drive without permissions.
    for (const share of shares.filter((candidate) => chosen.some((other) => other.path === candidate.path))) {
      const isAllowed = canWrite ? share.isWritable : share.isReadable;
      if (!isAllowed && !problems.some((problem) => problem.startsWith(`${share.name}:`))) problems.push(`${share.name}: still no access.`);
      // Who opens a folder to TidyNAS wants it scanned.
      if (share.isReadable && !before.get(share.path).isReadable) share.isSelected = true;
    }
    await save();
    list.replaceChildren(table());
    if (problems.length) {
      manual.open = true;
      toast(`${problems.join(" ")} You can change the access in DSM, see below.`, { isError: true });
    } else {
      toast(`TidyNAS now has access to ${chosen.length === 1 ? chosen[0].name : formatCount(chosen.length, "shared folder")}.`);
    }
  };

  const table = () => h("table", {},
    h("thead", {}, h("tr", {}, h("th", {}, "Scan"), h("th", {}, "Folder"), h("th", {}, "Location"), h("th", {}, "Access"), h("th", {}))),
    h("tbody", {}, shares.map((share) => h("tr", {},
      h("td", {}, h("input", {
        type: "checkbox", checked: share.isSelected, disabled: !share.isReadable, "aria-label": `Scan ${share.name}`,
        onchange: (event) => { share.isSelected = event.target.checked; run(event.target, save); },
      })),
      h("td", {}, share.name), h("td", { class: "muted path" }, share.path),
      h("td", {}, share.isWritable ? "Read/Write" : share.isReadable ? "Read only" : "No access"),
      h("td", {}, h("div", { class: "row end" },
        !share.isReadable && h("button", { onclick: (event) => run(event.target, () => allow([share], false)) }, "Allow reading"),
        !share.isWritable && h("button", { onclick: (event) => run(event.target, () => allow([share], true)) }, "Allow cleaning up")))))));

  const refresh = h("button", { onclick: () => run(refresh, load) }, "Check again");
  const scan = scanPanel();
  main.append(
    h("div", { class: "row" }, h("h1", { class: "grow" }, "Shared folders"), refresh),
    h("p", { class: "muted" }, "Choose the folders to scan. TidyNAS can only open the folders that you allow. Reading is enough to find files, cleaning up also needs to move them."),
    all, list, scan.element, automationPanel(), skippedPanel(), manual,
  );
  run(refresh, load);
  return scan.stop;
}
