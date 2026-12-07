// The History tab's part of a detail page's URL (see HistoryTab.jsx):
//
//   ?tab=history              the tab
//   ?compare=3,4              two versions side by side; the newest two by default
//   ?compare=lkg              the last known good beside the newest
//   ?uid=<uid>                an earlier object that had the same name

// pickedVersions reads ?compare= against a history: the two version numbers
// to compare, older first, or fewer when there aren't two.
export function pickedVersions(compare, h) {
  const versions = (h?.versions ?? []).map((v) => v.version);
  const newest = versions[0];
  if (compare === "lkg") {
    const lkg = h?.lkg?.version;
    return lkg && newest && lkg !== newest ? [lkg, newest] : newest ? [newest] : [];
  }
  if (compare) {
    const picked = compare
      .split(",")
      .map(Number)
      .filter((n) => versions.includes(n));
    return [...new Set(picked)].sort((a, b) => a - b).slice(-2);
  }
  return versions.length >= 2 ? [versions[1], versions[0]] : versions.slice(0, 1);
}

// historyLink opens an object's History tab: historyLink("/c/lab/workloads/deployments/shop/web",
// "?ns=shop", { compare: "lkg" }).
export function historyLink(detail, search = "", { compare, uid } = {}) {
  const q = new URLSearchParams(search);
  q.set("tab", "history");
  if (compare) q.set("compare", compare);
  if (uid) q.set("uid", uid);
  return `${detail}?${q}`;
}

// lastChangeText: "changed 12m ago by helm".
export function lastChangeText(change, age) {
  if (!change) return "";
  const who = change.actor?.managers?.length ? change.actor.managers.join(", ") : "an unknown actor";
  const verb = { created: "created", deleted: "deleted" }[change.op] ?? "changed";
  return `${verb} ${age(change.seen)} ago by ${who}`;
}
