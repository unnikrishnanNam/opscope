// What the Changes page shows, from its URL (see Changes.jsx):
//
//   ?ns=shop                 the namespace picker's namespace
//   ?range=7d                how far back: 1h, 24h (the default), 7d, or all
//   ?kind=deployments        one kind of object
//   ?actor=person            one class of actor: person, automation, controller, unknown
//   ?risk=image              one tag
//   ?pods=1                  changes to objects others make (pods, ReplicaSets,
//                            a CronJob's Jobs) as rows too
//   ?q=web                   changes whose object, summary or actor has this in it
//   ?change=<id>             a row to open and scroll to
//
// Filtering happens on the server: history is too long to load whole.

export const RANGES = [
  { value: "1h", label: "Last hour" },
  { value: "24h", label: "24 hours" },
  { value: "7d", label: "7 days" },
  { value: "all", label: "All" },
];

export const ACTORS = [
  { value: "person", label: "People", about: "Someone ran a command: kubectl, k9s" },
  { value: "automation", label: "Automation", about: "A deployment tool: Helm, Argo CD, Flux, Terraform" },
  { value: "controller", label: "Controllers", about: "The cluster's own controllers and operators" },
  { value: "unknown", label: "Unknown", about: "A program Opscope doesn't know, or a deletion" },
];

// The risk tags, in the order changes show them (backend changes.Tags).
export const TAGS = [
  { value: "image", label: "image" },
  { value: "resources", label: "resources" },
  { value: "probes", label: "probes" },
  { value: "env", label: "env" },
  { value: "config", label: "config" },
  { value: "command", label: "command" },
  { value: "security", label: "security" },
  { value: "selector", label: "selector" },
  { value: "replicas", label: "replicas" },
  { value: "ports", label: "ports" },
  { value: "scheduling", label: "scheduling" },
  { value: "storage", label: "storage" },
  { value: "routing", label: "routing" },
  { value: "schedule", label: "schedule" },
  { value: "restart", label: "restart" },
  { value: "lifecycle", label: "lifecycle" },
  { value: "metadata", label: "metadata" },
  { value: "other", label: "other" },
];

export function changesRequest(params) {
  const range = params.get("range");
  return {
    namespace: params.get("ns") ?? "",
    range: RANGES.some((r) => r.value === range) ? range : "24h",
    kind: params.get("kind") ?? "",
    actor: params.get("actor") ?? "",
    risk: params.get("risk") ?? "",
    pods: params.get("pods") === "1",
    q: (params.get("q") ?? "").trim(),
    change: params.get("change") ?? "",
  };
}

// filterQuery is the API query for a request's filters, which /changes
// and /changes/timeline share.
function filterQuery(r) {
  const q = new URLSearchParams();
  if (r.namespace) q.set("namespace", r.namespace);
  if (r.range !== "all") q.set("since", r.range);
  if (r.kind) q.set("kind", r.kind);
  if (r.actor) q.set("actor", r.actor);
  if (r.risk) q.set("risk", r.risk);
  if (r.pods) q.set("pods", "true");
  if (r.q) q.set("q", r.q);
  return q;
}

// timelinePath is the API path for the chart above the list.
export function timelinePath(clusterId, r) {
  const query = filterQuery(r).toString();
  return `/clusters/${encodeURIComponent(clusterId)}/changes/timeline${query ? "?" + query : ""}`;
}

// changesPath is the API path for a request's first page (or the page
// after `cursor`).
export function changesPath(clusterId, r, cursor = "") {
  const q = filterQuery(r);
  if (cursor) q.set("cursor", cursor);
  const query = q.toString();
  return `/clusters/${encodeURIComponent(clusterId)}/changes${query ? "?" + query : ""}`;
}

// withChangesFilter is the query string with one filter set (or cleared,
// with ""), keeping the rest and dropping an opened row.
export function withChangesFilter(params, name, value) {
  const next = new URLSearchParams(params);
  if (value) next.set(name, value);
  else next.delete(name);
  next.delete("change");
  return next;
}

// changesLink is a link to the Changes page:
// changesLink("lab", { risk: "image" }, "?ns=shop").
export function changesLink(clusterId, { range, kind, actor, risk, pods, change } = {}, search = "") {
  const q = new URLSearchParams(search);
  if (range && range !== "24h") q.set("range", range);
  if (kind) q.set("kind", kind);
  if (actor) q.set("actor", actor);
  if (risk) q.set("risk", risk);
  if (pods) q.set("pods", "1");
  if (change) q.set("change", change);
  const query = q.toString();
  return `/c/${encodeURIComponent(clusterId)}/changes${query ? "?" + query : ""}`;
}

// actorLabel is who made a change, as a row says it: "kubectl-edit",
// "helm · release shop", "argocd-controller · app shop", "unknown".
export function actorLabel(actor) {
  const who = actor?.managers?.length ? actor.managers.join(", ") : "unknown";
  const s = actor?.source;
  if (!s) return who;
  const what = { helm: "release", argocd: "app", flux: "flux" }[s.tool] ?? s.tool;
  return `${who} · ${what} ${s.name}`;
}

// actorClassLabel: "person" → "A person", for the actor's tooltip.
export function actorClassLabel(cls) {
  return (
    { person: "A person", automation: "Automation", controller: "A controller", unknown: "Not known" }[cls] ?? cls
  );
}

// The classes of actor, in the order the chart stacks them and its legend
// lists them.
export const ACTOR_CLASSES = ["person", "automation", "controller", "unknown"];

// What each class of actor is, for the chart legend's tooltips. The
// field managers behind them are in backend/internal/changes/actor.go.
export const ACTOR_ABOUT = {
  person: "Someone ran a command by hand: kubectl, k9s.",
  automation: "A deployment tool applied it, usually from Git or a pipeline: Helm, Argo CD, Flux, Terraform, Pulumi.",
  controller:
    "The cluster carrying out another change: the Deployment controller making ReplicaSets and pods, the scheduler, the kubelet, operators.",
  unknown: "A program Opscope doesn't know (its name is still shown), or no record of who: Kubernetes doesn't record who deleted something.",
};

const BY = { person: "by people", automation: "by automation", controller: "by controllers", unknown: "by unknown actors" };

// stretchSummary: one stretch of the Changes chart in words, for screen
// readers and the hover card's first line. b has a count per class, and
// issues, gap and gapWhole (the gap covers all of it) as the chart works
// them out.
export function stretchSummary(b) {
  const total = ACTOR_CLASSES.reduce((n, c) => n + (b[c] ?? 0), 0);
  const parts = [];
  if (total === 0) parts.push(b.gapWhole ? "Opscope wasn't watching" : b.gap ? "no changes; Opscope wasn't watching for part of it" : "no changes");
  else {
    const by = ACTOR_CLASSES.filter((c) => b[c]).map((c) => `${b[c]} ${BY[c]}`);
    parts.push(`${total} ${total === 1 ? "change" : "changes"} (${by.join(", ")})`);
    if (b.gap) parts.push("Opscope wasn't watching for part of it");
  }
  const issues = b.issues?.length ?? 0;
  if (issues) parts.push(`${issues} ${issues === 1 ? "issue" : "issues"} opened`);
  return parts.join("; ");
}

// The tools a change's source names, as people write them.
const TOOLS = { helm: "Helm", argocd: "Argo CD", flux: "Flux" };

// actorName is who made a change, as a sentence starts: the field
// manager ("kubectl-patch"), the tool for a change from a release or app
// ("Helm"), or "" when no one is known.
export function actorName(actor) {
  const source = actor?.source;
  if (source && TOOLS[source.tool]) return TOOLS[source.tool];
  const managers = actor?.managers ?? [];
  if (managers.length === 0) return "";
  if (managers.length === 1) return managers[0];
  return `${managers[0]} and ${managers.length === 2 ? managers[1] : `${managers.length - 1} others`}`;
}

// What an update did, by its riskiest tag (changes list tags riskiest
// first): "kubectl-patch changed the image of Deployment shop/web".
const VERBS = {
  image: "changed the image of",
  resources: "changed the resources of",
  probes: "changed the probes of",
  env: "changed the env of",
  command: "changed the command of",
  security: "changed the security settings of",
  selector: "changed the selector of",
  replicas: "scaled",
  ports: "changed the ports of",
  scheduling: "changed the scheduling of",
  storage: "changed the storage of",
  routing: "changed the routing of",
  schedule: "changed the schedule of",
  restart: "restarted",
  metadata: "changed the labels or annotations of",
};

// changeVerb is what a change did to its object, for a sentence with the
// actor first: "changed the image of", "created", "scaled".
export function changeVerb(row) {
  if (row.op === "created") return "created";
  if (row.op === "deleted") return "deleted";
  if (row.op === "effective") return "started";
  const tag = (row.risk ?? []).find((t) => t !== "lifecycle" && t !== "other");
  if (tag === "config") return ["configmaps", "secrets"].includes(row.resource?.resource) ? "changed keys in" : "changed the config of";
  return VERBS[tag] ?? "changed";
}

// passiveVerb is the same with no one to say made it: "Deployment
// shop/web was changed".
export function passiveVerb(row) {
  return { created: "was created", deleted: "was deleted", effective: "started" }[row.op] ?? "was changed";
}

// changeDetail is the line under a row's sentence: its summary, unless the
// sentence already says it ("restarted", "created"), and where it came
// from ("release cart").
export function changeDetail(row) {
  const parts = [];
  if (row.summary && !["created", "deleted", "restarted"].includes(row.summary)) parts.push(row.summary);
  const s = row.actor?.source;
  if (s) parts.push(`${{ helm: "release", argocd: "app", flux: "Flux" }[s.tool] ?? s.tool} ${s.name}`);
  return parts.join(" · ");
}

// causedSummary says what a change caused, from the changes under it:
// "1 ReplicaSet created, 3 Pods created, 3 Pods deleted".
export function causedSummary(children) {
  const counts = new Map();
  for (const c of children ?? []) {
    if (c.op === "effective") continue;
    const key = `${c.resource.kind}|${c.op === "updated" ? "changed" : c.op}`;
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  const order = { created: 0, changed: 1, deleted: 2 };
  return [...counts]
    .map(([key, n]) => {
      const [kind, op] = key.split("|");
      return { kind, op, n };
    })
    .sort((a, b) => order[a.op] - order[b.op])
    .map(({ kind, op, n }) => `${n} ${n === 1 ? kind : plural(kind)} ${op}`)
    .join(", ");
}

function plural(kind) {
  return kind.endsWith("s") ? kind + "es" : kind + "s";
}

// merged adds a further page's rows to those already shown, without the
// ones a reload of the first page has shown since, or that are shown
// under a row on another page (a pod's change, with pods shown).
export function merged(rows, more) {
  const all = [...rows];
  const seen = new Set(rows.map((r) => r.id));
  for (const r of more) {
    if (seen.has(r.id)) continue;
    seen.add(r.id);
    all.push(r);
  }
  const children = new Set(all.flatMap((r) => (r.children ?? []).map((c) => c.id)));
  return children.size ? all.filter((r) => !children.has(r.id)) : all;
}

// withGaps puts the gaps among the rows, newest first: each gap goes just
// above the first row seen before it ended. A row "between" a gap's ends
// comes right after it.
export function withGaps(rows, gaps) {
  const items = rows.map((row) => ({ kind: "change", at: row.seen, row }));
  for (const gap of gaps ?? []) items.push({ kind: "gap", at: gap.to, gap });
  return items.sort((a, b) => {
    const t = new Date(b.at) - new Date(a.at);
    if (t !== 0) return t;
    return a.kind === "gap" ? -1 : b.kind === "gap" ? 1 : 0;
  });
}

// timeEnds: a span's two ends as people read them: "14:03" today, "5 Dec
// 14:03" another day, with seconds when both fall in the same minute (a
// quick restart), so a span never reads "14:03 to 14:03".
export function timeEnds(from, to, now = new Date()) {
  const short = (d, seconds) => {
    const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: seconds ? "2-digit" : undefined, hour12: false });
    if (d.toDateString() === now.toDateString()) return time;
    return `${d.toLocaleDateString([], { day: "numeric", month: "short" })} ${time}`;
  };
  const same = from.getTime() !== to.getTime() && short(from) === short(to);
  return [short(from, same), short(to, same)];
}
