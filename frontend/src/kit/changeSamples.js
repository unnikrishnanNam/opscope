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
    }, ["selector", "routing"]),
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
