// Sample answers for /kit, shaped like GET /history and GET /history/diff.

const minutes = (n) => new Date(Date.now() - n * 60_000).toISOString();

const helm = { class: "automation", managers: ["helm"], source: { tool: "helm", name: "shop" } };

const change = (id, op, at, summary, actor, risk, extra = {}) => ({ id, op, seen: minutes(at), summary, actor, risk, ...extra });

export function historySample() {
  return {
    stored: true,
    recording: true,
    historySince: minutes(600),
    object: { uid: "uid-web", resource: "deployments", kind: "Deployment", namespace: "shop", name: "web" },
    versions: [
      { version: 4, seen: minutes(12), change: change("c4", "updated", 12, "memory limit 512Mi → 256Mi", helm, ["resources"]) },
      { version: 3, seen: minutes(95), lkg: true, change: change("c3", "updated", 95, "image web:1.4 → web:1.5", helm, ["image"]) },
      {
        version: 2,
        seen: minutes(300),
        change: change("c2", "updated", 300, "replicas 2 → 3", { class: "person", managers: ["kubectl"] }, ["replicas"], {
          between: { from: minutes(340), to: minutes(300) },
        }),
      },
      { version: 1, seen: minutes(600) },
    ],
    changes: [change("e1", "effective", 11, "web started with image sha256:4f1a2b3c4d5e", { class: "controller", managers: ["kubelet"] }, ["image"])],
    transitions: [
      { uid: "uid-web", from: "healthy", to: "failing", at: minutes(9) },
      { uid: "uid-web", from: "failing", to: "healthy", at: minutes(80) },
      { uid: "uid-web", from: "healthy", to: "failing", at: minutes(94) },
    ],
    gaps: [{ from: minutes(340), to: minutes(300), reason: "opscope_stopped" }],
    lkg: { version: 3, seen: minutes(95) },
    predecessors: [{ uid: "uid-web-old", seen: minutes(700), deleted: true }],
  };
}

const deploymentYAML = (image, memory) => `metadata:
  labels:
    app: web
  name: web
  namespace: shop
spec:
  replicas: 3
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
      - image: registry.example.com/shop/web:${image}
        name: web
        resources:
          limits:
            memory: ${memory}
          requests:
            cpu: 100m
`;

// sideBySideRows is what the server's line diff gives for two YAML texts:
// here, worked out the same way on the sample above.
export function sideBySideRows() {
  const a = deploymentYAML("1.5", "512Mi").trimEnd().split("\n");
  const b = deploymentYAML("1.5", "256Mi").trimEnd().split("\n");
  const rows = [];
  let skipped = 0;
  a.forEach((line, i) => {
    const changed = line !== b[i];
    const near = Math.abs(i - a.findIndex((l, j) => l !== b[j])) <= 3;
    if (!changed && !near) {
      skipped++;
      return;
    }
    if (skipped) rows.push({ op: "skip", count: skipped });
    skipped = 0;
    rows.push({ op: changed ? "changed" : "same", left: line, right: b[i], leftLine: i + 1, rightLine: i + 1 });
  });
  if (skipped) rows.push({ op: "skip", count: skipped });
  return rows;
}
