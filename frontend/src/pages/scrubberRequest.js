// The time machine's scrubber on the Topology page (docs/design/time-machine.md, M4):
//
//   ?at=2026-12-07T14:02:10Z   the moment the map shows; none is now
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

// healthAt is the health strip's bucket a moment falls in.
export function healthAt(timeline, ms) {
  const step = (timeline?.step ?? 0) * 1000;
  const health = timeline?.health ?? [];
  for (let i = health.length - 1; i >= 0; i--) {
    const from = Date.parse(health[i].from);
    if (ms >= from && ms < from + step) return health[i];
  }
  return null;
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
