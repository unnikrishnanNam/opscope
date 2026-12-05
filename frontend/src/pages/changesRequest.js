// What the Changes page shows, from its URL (see Changes.jsx):
//
//   ?ns=shop                 the namespace picker's namespace
//   ?range=7d                how far back: 1h, 24h (the default), 7d, or all
//   ?kind=deployments        one kind of object
//   ?actor=person            one class of actor: person, automation, controller, unknown
//   ?risk=image              one tag
//   ?pods=1                  changes to objects others make (pods, ReplicaSets,
//                            a CronJob's Jobs) as rows too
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
    change: params.get("change") ?? "",
  };
}

// changesPath is the API path for a request's first page (or the page
// after `cursor`).
export function changesPath(clusterId, r, cursor = "") {
  const q = new URLSearchParams();
  if (r.namespace) q.set("namespace", r.namespace);
  if (r.range !== "all") q.set("since", r.range);
  if (r.kind) q.set("kind", r.kind);
  if (r.actor) q.set("actor", r.actor);
  if (r.risk) q.set("risk", r.risk);
  if (r.pods) q.set("pods", "true");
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

// merged adds a further page's rows to those already shown, without the
// ones a reload of the first page has shown since.
export function merged(rows, more) {
  const seen = new Set(rows.map((r) => r.id));
  return [...rows, ...more.filter((r) => !seen.has(r.id))];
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
