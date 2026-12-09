// Sample Change-log answers for /kit, shaped like GET /changes and
// GET /changes/{id}.

const minutes = (n) => new Date(Date.now() - n * 60_000).toISOString();

const ref = (resource, kind, namespace, name) => ({ uid: `uid-${name}`, resource, kind, namespace, name });

const web = ref("deployments", "Deployment", "shop", "web");

function change(id, r, op, at, summary, actor, risk, extra = {}) {
  return { id, cluster: "kit", resource: r, op, version: 2, resourceVersion: "4812", seen: minutes(at), actor, risk, summary, ...extra };
}

const person = (manager) => ({ class: "person", managers: [manager], evidence: [`managedFields: ${manager} Update at 2026-12-06T10:02:11Z`] });
const controller = { class: "controller", managers: ["kube-controller-manager"], evidence: [] };

export function changeRows() {
  return [
    change("image", web, "updated", 4, "image web:1.4 → web:1.5", person("kubectl-set"), ["image"], {
      after: {
        to: "failing",
        at: minutes(3),
        signal: { id: "sig-web", type: "replicas_unavailable", severity: "critical", message: "0 of 3 replicas ready", resource: web },
      },
      children: [
        change("rs", ref("replicasets", "ReplicaSet", "shop", "web-6f5d87fd6"), "created", 4, "created", controller, ["lifecycle"], { owner: web }),
        change("pod-1", ref("pods", "Pod", "shop", "web-6f5d87fd6-8r5p4"), "created", 4, "created", controller, ["lifecycle"], { owner: web }),
        change("start-1", ref("pods", "Pod", "shop", "web-6f5d87fd6-8r5p4"), "effective", 3, "web started with image sha256:4f1a2b3c4d5e", { class: "controller", managers: ["kubelet"] }, ["image"], { owner: web }),
        change("pod-0", ref("pods", "Pod", "shop", "web-5d6f4f7cd5-ght9c"), "deleted", 3, "deleted", { class: "unknown", managers: [] }, ["lifecycle"], { owner: web }),
      ],
    }),
    change("digest", web, "updated", 9, "web:latest now resolves to sha256:9ab27c41e0d3 (was sha256:4f1a2b3c4d5e)", {
      class: "unknown", managers: [], evidence: ["the object didn't change; the image reference resolves to a new digest"],
    }, ["image"]),
    change("helm", ref("configmaps", "ConfigMap", "shop", "web-config"), "updated", 26, "key LOG_LEVEL changed, FEATURE_Y added", {
      class: "automation", managers: ["helm"], source: { tool: "helm", name: "shop" },
    }, ["config"]),
    change("selector", ref("services", "Service", "shop", "web"), "updated", 31, "app web → webb", {
      class: "automation", managers: ["argocd-controller"], source: { tool: "argocd", name: "shop" },
    }, ["selector", "routing"], {
      after: {
        to: "degraded",
        at: minutes(30),
        signal: { id: "sig-svc", type: "no_endpoints", severity: "warning", message: "no ready endpoints", resource: ref("services", "Service", "shop", "web"), resolved: minutes(20) },
      },
    }),
    change("between", ref("deployments", "Deployment", "shop", "worker"), "updated", 50, "replicas 3 → 2", person("kubectl"), ["replicas"], {
      between: { from: minutes(75), to: minutes(50) },
    }),
    change("deleted", ref("deployments", "Deployment", "jobs", "report"), "deleted", 50, "deleted", {
      class: "unknown", managers: [], evidence: ["deleted while Opscope wasn't watching"],
    }, ["lifecycle"], { between: { from: minutes(75), to: minutes(50) } }),
    change("scale", web, "updated", 90, "replicas 2 → 3", { class: "controller", managers: ["kube-controller-manager"] }, ["replicas"]),
    change("created", ref("cronjobs", "CronJob", "jobs", "nightly"), "created", 120, "created", person("kubectl-client-side-apply"), ["lifecycle"]),
  ];
}

export function changeGaps() {
  return [
    { cluster: "kit", from: minutes(75), to: minutes(50), reason: "opscope_stopped" },
    { cluster: "kit", resource: "pods", from: minutes(100), to: minutes(99), reason: "relist" },
  ];
}

const diffs = {
  image: [{ path: "spec.template.spec.containers[web].image", op: "change", old: "registry.example.com/shop/web:1.4", new: "registry.example.com/shop/web:1.5" }],
  digest: [{ path: "containers[web].imageID", op: "change", old: "web@sha256:4f1a2b3c4d5e…", new: "web@sha256:9ab27c41e0d3…" }],
  helm: [
    { path: "data.LOG_LEVEL", op: "change" },
    { path: "data.FEATURE_Y", op: "add" },
  ],
  selector: [{ path: "spec.selector.app", op: "change", old: "web", new: "webb" }],
  between: [{ path: "spec.replicas", op: "change", old: 3, new: 2 }],
  scale: [{ path: "spec.replicas", op: "change", old: 2, new: 3 }],
};

// loadChange stands in for GET /changes/{id}, a moment later.
export function loadChange(id) {
  return new Promise((resolve) => setTimeout(() => resolve({ id, diff: diffs[id] ?? [] }), 300));
}

// The diff in every form: a value changed, added, removed, an object, and
// a ConfigMap's key whose value isn't kept.
export const diffSample = [
  { path: "spec.template.spec.containers[web].resources.limits.memory", op: "change", old: "512Mi", new: "256Mi" },
  { path: "spec.template.spec.containers[web].env[LOG_LEVEL]", op: "add", new: { name: "LOG_LEVEL", value: "debug" } },
  { path: "metadata.labels[app.kubernetes.io/version]", op: "remove", old: "1.4" },
  { path: "data.DB_PASSWORD", op: "change" },
];

// timelineSample stands in for GET /changes/timeline: 24 hours in
// half-hour buckets, a busy morning, a stop, and two issues.
export function timelineSample() {
  const step = 30 * 60_000;
  const to = Math.floor(Date.now() / step) * step;
  const from = to - 48 * step;
  const busy = { 3: [1, 0, 2, 0], 9: [0, 1, 1, 0], 20: [0, 0, 3, 0], 30: [2, 0, 1, 0], 31: [1, 1, 0, 1], 38: [0, 0, 4, 0], 44: [1, 0, 0, 0], 46: [1, 1, 1, 0], 47: [2, 0, 3, 0] };
  const buckets = Array.from({ length: 48 }, (_, i) => {
    const [person, automation, controller, unknown] = busy[i] ?? [0, 0, 0, 0];
    return { from: new Date(from + i * step).toISOString(), person, automation, controller, unknown };
  });
  const total = buckets.reduce((n, b) => n + b.person + b.automation + b.controller + b.unknown, 0);
  const at = (i) => new Date(from + i * step + 5 * 60_000).toISOString();
  // The changes the hover card names, in the two busiest stretches.
  const change = (id, i, actor, op, summary, risk = []) => ({ id, resource: web, op, seen: at(i), actor, summary, risk });
  buckets[47].top = [
    change("top-1", 47, person("kubectl-set"), "updated", "image web:1.4 → web:1.5", ["image"]),
    change("top-2", 47, person("kubectl-edit"), "updated", "memory limit 512Mi → 256Mi", ["resources"]),
    change("top-3", 47, controller, "updated", "replicas 2 → 3", ["replicas"]),
  ];
  buckets[31].top = [
    change("top-4", 31, { class: "automation", managers: ["helm"], evidence: [], source: { tool: "helm", name: "shop" } }, "updated", "image web:1.3 → web:1.4", ["image"]),
    change("top-5", 31, person("kubectl-rollout"), "updated", "restarted", ["lifecycle"]),
    change("top-6", 31, { class: "unknown", managers: ["my-script"], evidence: [] }, "updated", "label team changed"),
  ];
  return {
    stored: true,
    from: new Date(from).toISOString(),
    to: new Date(to).toISOString(),
    step: step / 1000,
    buckets,
    total,
    issues: [
      { signal: "sig-1", type: "crash_loop", severity: "critical", opened: at(31), resource: web, message: "Restarted 4 times" },
      { signal: "sig-web", type: "replicas_unavailable", severity: "critical", opened: at(47), resource: web, message: "0 of 3 replicas ready" },
    ],
    gaps: [{ cluster: "kit", from: new Date(from + 40 * step).toISOString(), to: new Date(from + 43 * step).toISOString(), reason: "opscope_stopped" }],
  };
}

// scrubberTimelineSample is the timeline with ?health=1: the health strip
// (pods failing after the 15:30 rollout, one degraded through the gap) and
// the moments something changed.
export function scrubberTimelineSample() {
  const t = timelineSample();
  const step = t.step * 1000;
  const from = Date.parse(t.from);
  t.health = t.buckets.map((b, i) => ({
    from: b.from,
    failing: i >= 31 && i <= 34 ? 2 : i >= 47 ? 3 : 0,
    degraded: i >= 38 && i <= 44 ? 1 : 0,
  }));
  const moments = [];
  t.buckets.forEach((b, i) => {
    const n = b.person + b.automation + b.controller + b.unknown;
    for (let k = 0; k < n; k++) moments.push(from + i * step + 5 * 60_000 + k * 60_000);
  });
  moments.push(from + 31 * step + 12 * 60_000, from + 35 * step, from + 38 * step + 20 * 60_000);
  for (const g of t.gaps) moments.push(Date.parse(g.from), Date.parse(g.to));
  t.moments = [...new Set(moments)].sort((a, b) => a - b).map((ms) => new Date(ms).toISOString());
  return t;
}
