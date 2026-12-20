import { synoToken } from "./ui.js";

/**
 * Give TidyNAS access to a shared folder, with the DSM session of the administrator who uses this page.
 * It is the same call that Control Panel makes. Synology does not document it.
 * Only the entry of TidyNAS changes, the permissions of all others stay.
 */
export async function allowAccess(share, canWrite) {
  const permission = { name: "TidyNAS", is_readonly: !canWrite, is_writable: canWrite, is_deny: false, is_custom: false };
  let answer;
  try {
    const response = await fetch("/webapi/entry.cgi", {
      method: "POST",
      headers: { "X-SYNO-TOKEN": synoToken() },
      body: new URLSearchParams({
        api: "SYNO.Core.Share.Permission", version: 1, method: "set",
        name: JSON.stringify(share.name),
        user_group_type: JSON.stringify("system"), // DSM's name for “System internal user”
        permissions: JSON.stringify([permission]),
      }),
    });
    answer = await response.json();
  } catch {
    throw new Error("DSM did not answer.");
  }
  if (!answer.success) throw new Error(`DSM refused it (error ${answer.error?.code ?? "unknown"}).`);
}
