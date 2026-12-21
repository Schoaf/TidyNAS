import { api, formatCount, run, toast } from "./ui.js";

const pause = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds));

/** Wait until a batch is finished and return its result. */
export async function waitForBatch(batch) {
  for (;;) {
    const status = await api("GET", "cleanup");
    const result = status.results.find((candidate) => candidate.batch === batch);
    if (result) return result;
    if (status.pending === 0) throw new Error("The package was restarted before everything was done.");
    await pause(500);
  }
}

export function showFailures(result, verb) {
  if (!result.failed.length) return;
  const [first] = result.failed;
  toast(`${formatCount(result.failed.length, "file was", "files were")} not ${verb}. ${first.path.split("/").pop()}: ${first.message}`, { isError: true });
}

/** Move files to the quarantine in the background and offer to undo it. */
export async function cleanUp(request, onSettled) {
  const { batch } = await api("POST", "cleanup", request);
  waitForBatch(batch).then((result) => {
    showFailures(result, "moved");
    onSettled?.(result);
    if (!result.done && !result.moved) return;
    const parts = [
      result.done && `${formatCount(result.done, "file")} moved to quarantine`,
      result.moved && `${formatCount(result.moved, "file")} moved to ${request.moves[0].folder.split("/").pop()}`,
    ];
    toast(`${parts.filter(Boolean).join(", ")}.`, {
      action: "Undo",
      onAction: () => run(null, async () => {
        const undo = await api("POST", "quarantine/restore", { batch, isUndo: true });
        const restored = await waitForBatch(undo.batch);
        showFailures(restored, "restored");
        toast(`${formatCount(restored.done + restored.moved, "file")} restored.`);
        onSettled?.(restored, true);
      }),
    });
  }).catch((error) => toast(error.message, { isError: true }));
}
