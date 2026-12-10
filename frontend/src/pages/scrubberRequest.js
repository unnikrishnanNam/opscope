// The time machine's scrubber on the Topology page (docs/design/time-machine.md, M4):
//
//   ?at=2026-12-07T14:02:10Z   the moment the map shows; none is now
//   ?from=2026-12-07T13:00:00Z comparing: the earlier moment, with ?at= (or
//                              now) the later one; a namespace's map only
//   ?range=24h                 how much of history the scrubber spans
//
// A moment is kept as milliseconds since the epoch; null is now.

export const SCRUB_RANGES = [
  { value: "1h", label: "1h", about: "the last hour" },
  { value: "6h", label: "6h", about: "the last 6 hours" },
  { value: "24h", label: "24h", about: "the last 24 hours" },
  { value: "7d", label: "7d", about: "the last 7 days" },
  { value: "all", label: "All", about: "everything history keeps" },
];

// scrubRange is the range from the URL: 24 hours unless it names another.
export function scrubRange(params) {
  const r = params.get("range");
  return SCRUB_RANGES.some((x) => x.value === r) ? r : "24h";
}

const RANGE_MS = { "1h": 3600_000, "6h": 6 * 3600_000, "24h": 24 * 3600_000, "7d": 7 * 24 * 3600_000 };

// rangeCovers says whether a range reaches back to a moment (null: now,
// which every range does). A moment the handle was put at the bar's start
// (Home, or dragged there) is a little older a minute later: it still
// counts, within 5% of the range or a minute, rather than the range
// growing under the handle.
export function rangeCovers(range, ms, now = Date.now()) {
  if (range === "all" || ms === null) return true;
  const span = RANGE_MS[range];
  return ms >= now - span - Math.max(60_000, span / 20);
}

// rangeFor is the range the scrubber shows moments in (null: now): the one
// asked for if it reaches back to all of them, else the shortest that
// does, so a moment never sits at the bar's start as if it were its
// oldest.
export function rangeFor(range, moments, now = Date.now()) {
  const shown = moments.filter((m) => m !== null && m !== undefined);
  const earliest = shown.length ? Math.min(...shown) : null;
  if (rangeCovers(range, earliest, now)) return range;
  return SCRUB_RANGES.find((r) => rangeCovers(r.value, earliest, now)).value;
}

// parseAt reads ?at=: a moment, or null for now (and for anything that
// isn't a moment).
export function parseAt(value) {
  if (!value || value === "now") return null;
  const ms = Date.parse(value);
  return Number.isFinite(ms) ? ms : null;
}

// atParam is what ?at= says for a moment.
export function atParam(ms) {
  return new Date(ms).toISOString();
}

// withAt is the page's URL at another moment (null: now), keeping the rest.
export function withAt(params, ms) {
  const next = new URLSearchParams(params);
  if (ms === null) next.delete("at");
  else next.set("at", atParam(ms));
  return next;
}

// withCompare is the page's URL comparing from a moment (null: not
// comparing), keeping the rest.
export function withCompare(params, ms) {
  const next = new URLSearchParams(params);
  if (ms === null) next.delete("from");
  else next.set("from", atParam(ms));
  return next;
}

// topologyLink is a link to the Topology page: a namespace's map, or an
// object's, at a moment (at), or comparing two (from, at). search is the
// page's own query, whose namespace it keeps. The range is the shortest
// that reaches back to the moments, so they aren't a sliver at the bar's
// end.
export function topologyLink(clusterId, { namespace, object, from, at, now = Date.now() } = {}, search = "") {
  const q = new URLSearchParams(search);
  for (const k of ["object", "q", "depth", "from", "at", "change", "tab", "compare"]) q.delete(k);
  if (namespace) q.set("ns", namespace);
  if (object) q.set("object", object);
  if (from !== undefined && from !== null) q.set("from", atParam(from));
  if (at !== undefined && at !== null) q.set("at", atParam(at));
  const moments = [from, at].filter((m) => m !== undefined && m !== null);
  if (moments.length) q.set("range", rangeFor("1h", moments, now));
  return `/c/${encodeURIComponent(clusterId)}/topology?${q}`;
}

// beforeAndAfter is what "Compare before and after" compares for a row of
// the Changes page: from just before the change (or the start of the gap
// it was made in) to once what it caused is in: its children, such as a
// rollout's ReplicaSets and pods. So the map, and the export, show what it
// did, and nothing else changed in between but by chance.
export function beforeAndAfter(row) {
  const seen = Date.parse(row.seen);
  const from = row.between ? Date.parse(row.between.from) : seen - 1;
  const ends = [seen, ...(row.children ?? []).map((c) => Date.parse(c.seen))];
  return { from, at: Math.max(...ends.filter(Number.isFinite)) };
}

// exportHref is the post-mortem file for a window of a namespace (to null:
// up to now), as a link the browser downloads.
export function exportHref(clusterId, namespace, from, to) {
  const q = new URLSearchParams({ namespace, from: atParam(from) });
  if (to !== null) q.set("to", atParam(to));
  return `/api/clusters/${encodeURIComponent(clusterId)}/export?${q}`;
}

// deletedNamespacesPath asks history for every change to a Namespace, to
// find the ones deleted (deletedNamespaces).
export function deletedNamespacesPath(clusterId) {
  return `/clusters/${encodeURIComponent(clusterId)}/changes?kind=namespaces&limit=500`;
}

// deletedNamespaces is the namespaces history saw deleted that the cluster
// doesn't have now (live, a Set of names), newest first, each with when it
// was deleted and the last moment it was whole: just before its deletion
// started (a namespace's objects go first, then the namespace), or just
// before it went, when history didn't see it start. rows are the Changes
// API's, newest first; a namespace made again and deleted again counts its
// latest deletion.
export function deletedNamespaces(rows, live) {
  const found = new Map();
  const done = new Set();
  for (const r of rows ?? []) {
    const name = r.resource?.name;
    if (!name || live.has(name) || done.has(name)) continue;
    const seen = Date.parse(r.seen);
    const d = found.get(name);
    if (!d) {
      // Its newest change: deleted, or it's still there (or history can't say).
      if (r.op === "deleted") found.set(name, { name, deleted: seen, whole: seen - 1 });
      else done.add(name);
    } else if (r.op === "created") {
      done.add(name);
    } else if (r.op === "updated" && r.summary?.includes("deletion started")) {
      d.whole = seen - 1;
      done.add(name);
    }
  }
  return [...found.values()].sort((a, b) => b.deleted - a.deleted);
}

// bookmarksFor is the bookmarks a namespace's map shows: its own and the
// whole cluster's (namespace ""), oldest moment first, each with its
// moment in milliseconds.
export function bookmarksFor(list, namespace) {
  return (list ?? [])
    .filter((b) => !b.namespace || b.namespace === namespace)
    .map((b) => ({ ...b, ms: Date.parse(b.at) }))
    .sort((a, b) => a.ms - b.ms);
}

// timelinePathFor is the scrubber's timeline: changes, issues, gaps, the
// health strip and the moments, in one namespace.
export function timelinePathFor(clusterId, namespace, range) {
  const q = new URLSearchParams();
  if (namespace) q.set("namespace", namespace);
  if (range !== "all") q.set("since", range);
  q.set("health", "1");
  return `/clusters/${encodeURIComponent(clusterId)}/changes/timeline?${q}`;
}

// momentsOf is a timeline's moments as sorted milliseconds.
export function momentsOf(timeline) {
  return (timeline?.moments ?? []).map((m) => Date.parse(m)).sort((a, b) => a - b);
}

// BURST is how close moments are to be one step: what one command or one
// controller does (an apply's dozen objects, a rollout's ReplicaSet and
// pods) lands within it, a millisecond or so apart.
export const BURST = 1000;

// stepsOf is the moments the scrubber steps and snaps to: each burst's last
// moment, once all of it is in, rather than every half-applied millisecond
// of it. A burst is the moments within BURST of its first, so a namespace
// that changes all the time still steps a second at most.
export function stepsOf(moments) {
  const steps = [];
  let start = null;
  for (const m of moments) {
    if (start === null || m - start > BURST) start = m;
    else steps.pop();
    steps.push(m);
  }
  return steps;
}

// snap is the moment a time shows: the latest moment at or before it, since
// nothing changed between that moment and the time; from (the range's
// start) when there's none.
export function snap(t, moments, from) {
  let lo = 0;
  let hi = moments.length - 1;
  let found = null;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (moments[mid] <= t) {
      found = moments[mid];
      lo = mid + 1;
    } else hi = mid - 1;
  }
  return found ?? from;
}

// previousMoment and nextMoment step through the moments from at (null:
// now). Before the first there's the range's start; after the last, now
// (null). undefined means there's nowhere to go.
export function previousMoment(at, moments, from) {
  const t = at ?? Infinity;
  for (let i = moments.length - 1; i >= 0; i--) {
    if (moments[i] < t) return moments[i];
  }
  return at !== null && at > from ? from : undefined;
}

export function nextMoment(at, moments) {
  if (at === null) return undefined;
  for (const m of moments) {
    if (m > at) return m;
  }
  return null;
}

// healthAt is the health at a moment (null: now): the timeline's health
// step at or before it, exactly. A server without steps gives buckets,
// each its stretch's worst, so then it's the bucket the moment falls in.
export function healthAt(timeline, ms) {
  const steps = timeline?.healthSteps;
  if (steps?.length) {
    const t = ms ?? Infinity;
    let found = null;
    for (const s of steps) {
      if (Date.parse(s.at) > t) break;
      found = s;
    }
    return found;
  }
  const health = timeline?.health ?? [];
  if (ms === null) return health.at(-1) ?? null;
  const step = (timeline?.step ?? 0) * 1000;
  for (let i = health.length - 1; i >= 0; i--) {
    const from = Date.parse(health[i].from);
    if (ms >= from && ms < from + step) return health[i];
  }
  return null;
}

// pairText says two compared moments in words: "14:00:00, 2 hours ago →
// 15:00:00, an hour ago", or "just before and after 14:02:10, …" for two
// in the same second (a change, compared before and after).
export function pairText(from, to, now = Date.now()) {
  const later = to ?? now;
  if (to !== null && Math.floor(from / 1000) === Math.floor(later / 1000)) return `just before and after ${momentText(later, now)}`;
  return `${momentText(from, now)} → ${to === null ? "now" : momentText(to, now)}`;
}

// momentText says a moment in words: "14:02:10, 3 hours ago", or with the
// day when it's not today.
export function momentText(ms, now = Date.now()) {
  const d = new Date(ms);
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
  const today = new Date(now).toDateString() === d.toDateString();
  const day = today ? "" : `${d.toLocaleDateString([], { weekday: "short", day: "numeric", month: "short" })} `;
  return `${day}${time}, ${ago(now - ms)}`;
}

function ago(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return "just now";
  const m = Math.round(s / 60);
  if (m < 60) return `${m} ${m === 1 ? "minute" : "minutes"} ago`;
  const h = Math.round(m / 60);
  if (h < 48) return `${h} ${h === 1 ? "hour" : "hours"} ago`;
  const days = Math.round(h / 24);
  return `${days} days ago`;
}
