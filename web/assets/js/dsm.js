// Calls to DSM itself, with the session of the administrator who uses this page.
// They are the same ones that Control Panel and Package Center make. Synology does not document them.
import { synoToken } from "./ui.js";

async function callDSM(parameters) {
  let answer;
  try {
    const response = await fetch("/webapi/entry.cgi", {
      method: "POST",
      headers: { "X-SYNO-TOKEN": synoToken() },
      body: new URLSearchParams(parameters),
    });
    answer = await response.json();
  } catch {
    throw new Error("DSM did not answer.");
  }
  if (!answer.success) throw new Error(`DSM refused it (error ${answer.error?.code ?? "unknown"}).`);
  return answer.data;
}

/** The size of each shared folder as DSM knows it, by path. Only volumes with Btrfs have it. */
export async function shareSizes() {
  const data = await callDSM({
    api: "SYNO.Core.Share", version: 1, method: "list", shareType: JSON.stringify("all"), additional: JSON.stringify(["share_quota"]),
  });
  return new Map(data.shares.filter((share) => share.share_quota_used > 0)
    .map((share) => [`${share.vol_path}/${share.name}`, share.share_quota_used * 1024 * 1024]));
}

/** Give TidyNAS access to a shared folder. The permissions of all others stay as they are. */
export function allowAccess(share, canWrite) {
  const permission = { name: "TidyNAS", is_readonly: !canWrite, is_writable: canWrite, is_deny: false, is_custom: false };
  return callDSM({
    api: "SYNO.Core.Share.Permission", version: 1, method: "set",
    name: JSON.stringify(share.name),
    user_group_type: JSON.stringify("system"), // DSM's name for “System internal user”
    permissions: JSON.stringify([permission]),
  });
}

/**
 * Let DSM read all added package sources again. Otherwise it can take hours until it notices a new version.
 * Returns the newest version of TidyNAS, or undefined when its source is not added.
 */
export async function newestVersion() {
  const data = await callDSM({
    api: "SYNO.Core.Package.Server", version: 2, method: "list", blforcereload: true, blloadothers: true,
  });
  return data.packages.filter((entry) => (entry.id ?? entry.package) === "TidyNAS")
    .map((entry) => entry.version).sort(compareVersions).at(-1);
}

/** Compare versions such as 0.7.1-20 number by number. */
export function compareVersions(first, second) {
  const [a, b] = [first, second].map((version) => version.split(/[.-]/).map(Number));
  for (let index = 0; index < Math.max(a.length, b.length); index++) {
    const difference = (a[index] || 0) - (b[index] || 0);
    if (difference) return difference;
  }
  return 0;
}

/** Open Package Center next to this window. Returns false outside the DSM desktop. */
export function openPackageCenter() {
  try {
    window.parent.SYNO.SDS.AppLaunch("SYNO.SDS.PkgManApp.Instance");
    return true;
  } catch {
    return false;
  }
}
