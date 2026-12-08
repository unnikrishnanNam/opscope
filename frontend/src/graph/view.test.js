import { describe, expect, it } from "vitest";
import { cardKind, compareOf, pageOf, shape, statusSummary, unreadable, worstHealth } from "./view.js";

// Answers shaped like GET /graph/…: node(id) for "resource/namespace/name".
const KINDS = {
  deployments: "Deployment",
  replicasets: "ReplicaSet",
  pods: "Pod",
  services: "Service",
  endpointslices: "EndpointSlice",
  configmaps: "ConfigMap",
  secrets: "Secret",
  nodes: "Node",
  statefulsets: "StatefulSet",
};

function node(id, extra = {}) {
  const parts = id.split("/");
  return {
    id,
    resource: parts[0],
    kind: KINDS[parts[0]],
    namespace: parts.length === 3 ? parts[1] : undefined,
    name: parts.at(-1),
    presence: "present",
    status: "",
    health: null,
    ...extra,
  };
}

let n = 0;
function edge(from, to, kind, note = "") {
  return { id: `e${n++}`, from, to, kind, evidence: [{ builder: "b", field: `f${n}`, note }] };
}

// A Deployment with an old and a current ReplicaSet, three pods behind a
// Service and its EndpointSlice, each using a ConfigMap, on a node.
function shop({ rollout = false } = {}) {
  const pods = ["pods/shop/web-a", "pods/shop/web-b", "pods/shop/web-c"];
  return {
    focus: "deployments/shop/web",
    nodes: [
      node("deployments/shop/web"),
      node("replicasets/shop/web-new"),
      node("replicasets/shop/web-old"),
      ...pods.map((p, i) => node(p, { status: i === 2 ? "Pending" : "Running" })),
      node("services/shop/web"),
      node("endpointslices/shop/web-x"),
      node("configmaps/shop/settings"),
      node("nodes/n1"),
    ],
    edges: [
      edge("deployments/shop/web", "replicasets/shop/web-new", "owns"),
      edge("deployments/shop/web", "replicasets/shop/web-old", "owns"),
      edge("replicasets/shop/web-new", "pods/shop/web-a", "owns"),
      edge("replicasets/shop/web-new", "pods/shop/web-b", "owns"),
      edge(rollout ? "replicasets/shop/web-old" : "replicasets/shop/web-new", "pods/shop/web-c", "owns"),
      ...pods.map((p) => edge("services/shop/web", p, "selects")),
      edge("services/shop/web", "endpointslices/shop/web-x", "owns"),
      edge("endpointslices/shop/web-x", "pods/shop/web-a", "endpoints", "ready"),
      edge("endpointslices/shop/web-x", "pods/shop/web-b", "endpoints", "ready"),
      edge("endpointslices/shop/web-x", "pods/shop/web-c", "endpoints", "not ready"),
      ...pods.map((p) => edge(p, "configmaps/shop/settings", "references", "volume config")),
      ...pods.map((p) => edge(p, "nodes/n1", "runs-on")),
    ],
  };
}

const ids = (v) => v.nodes.map((n) => n.id);
const between = (v, from, to) => v.edges.filter((e) => e.from === from && e.to === to);

describe("shape", () => {
  it("draws no EndpointSlices, and counts their pods on the Service", () => {
    const v = shape(shop());
    expect(ids(v)).not.toContain("endpointslices/shop/web-x");
    expect(v.edges.some((e) => e.kind === "endpoints")).toBe(false);
    expect(v.nodes.find((x) => x.id === "services/shop/web").endpoints).toEqual({ ready: 2, notReady: 1 });
    expect(v.folded.endpointslices).toBe(1);
  });

  it("folds a Deployment's ReplicaSets into it, and its pods into one card", () => {
    const v = shape(shop());
    expect(ids(v)).toEqual([
      "configmaps/shop/settings",
      "deployments/shop/web",
      "nodes/n1",
      "pods:deployments/shop/web",
      "services/shop/web",
    ]);
    const group = v.nodes.find((x) => x.pods);
    expect(group.pods.members.map((p) => p.name)).toEqual(["web-a", "web-b", "web-c"]);
    expect(group.status).toBe("2 Running, 1 Pending");
    expect(cardKind(group)).toBe("3 pods");
    // One edge for the three, with all their evidence.
    const owns = between(v, "deployments/shop/web", "pods:deployments/shop/web");
    expect(owns).toHaveLength(1);
    expect(owns[0].count).toBe(3);
    expect(owns[0].evidence[0].note).toBe("through ReplicaSet web-new");
    const uses = between(v, "pods:deployments/shop/web", "configmaps/shop/settings");
    expect(uses[0].count).toBe(3);
    expect(uses[0].evidence).toHaveLength(3);
    expect(v.folded.replicasets).toBe(2);
  });

  it("draws the ReplicaSets with pods during a rollout", () => {
    const v = shape(shop({ rollout: true }));
    expect(ids(v)).toContain("replicasets/shop/web-new");
    expect(ids(v)).toContain("replicasets/shop/web-old");
    // web-c, alone under the old one, isn't a group.
    expect(ids(v)).toContain("pods/shop/web-c");
    expect(ids(v)).toContain("pods:replicasets/shop/web-new");
  });

  it("shows each pod of an expanded owner", () => {
    const v = shape(shop(), { expanded: new Set(["deployments/shop/web"]) });
    expect(ids(v).filter((id) => id.startsWith("pods/"))).toHaveLength(3);
    expect(v.nodes.some((x) => x.pods)).toBe(false);
  });

  it("never folds the object the map is about", () => {
    const answer = { ...shop(), focus: "pods/shop/web-a" };
    const v = shape(answer);
    expect(ids(v)).toContain("pods/shop/web-a");
    expect(v.nodes.find((x) => x.pods).pods.members.map((p) => p.name)).toEqual(["web-b", "web-c"]);
  });

  it("keeps one pod as itself", () => {
    const answer = shop();
    answer.edges = answer.edges.filter((e) => !(e.kind === "owns" && e.to !== "pods/shop/web-a" && e.to.startsWith("pods/")));
    const v = shape(answer);
    expect(ids(v)).toContain("pods/shop/web-a");
    expect(v.nodes.some((x) => x.pods)).toBe(false);
  });

  it("keeps an edge optional only when every edge it stands for is", () => {
    const answer = shop();
    for (const e of answer.edges) if (e.kind === "references") e.optional = e.from !== "pods/shop/web-a";
    const uses = between(shape(answer), "pods:deployments/shop/web", "configmaps/shop/settings")[0];
    expect(uses.optional).toBe(false);
  });
});

describe("statusSummary", () => {
  it("counts statuses, most first", () => {
    expect(statusSummary([{ status: "Pending" }, { status: "Running" }, { status: "Running" }, { status: "" }])).toBe(
      "2 Running, 1 Pending, 1 Unknown",
    );
  });
  it("says nothing for pods with no status at all: a map of the past", () => {
    expect(statusSummary([{ status: "" }, {}])).toBe("");
  });
});

describe("unreadable", () => {
  it("leaves out kinds the cluster doesn't have, and those history leaves out", () => {
    const partial = [
      { resource: "gateways", code: "not_installed", reason: "not installed on this cluster" },
      { resource: "secrets", code: "forbidden", reason: "listing across all namespaces isn't allowed" },
      { resource: "endpointslices", code: "not_recorded", reason: "history doesn't keep them" },
      { resource: "pods", code: "not_kept", reason: "kept for 3 days" },
    ];
    expect(unreadable(partial).map((p) => p.resource)).toEqual(["secrets"]);
    expect(unreadable(undefined)).toEqual([]);
  });
});

describe("worstHealth", () => {
  it("is a group's worst member's health", () => {
    const h = (state) => ({ health: state && { state } });
    expect(worstHealth([h("healthy"), h("failing"), h("degraded")])).toEqual({ state: "failing" });
    expect(worstHealth([h("healthy"), h("degraded")])).toEqual({ state: "degraded" });
    expect(worstHealth([h("healthy"), h(null)])).toEqual({ state: "healthy" });
    expect(worstHealth([h(null), h(null)])).toBe(null);
  });
});

describe("pageOf", () => {
  const present = { presence: "present", resource: "services", kind: "Service", namespace: "shop", name: "web" };
  it("is the object's own page", () => {
    expect(pageOf("lab", present)).toEqual({ path: "/c/lab/network/services/shop/web", kind: "Service" });
  });
  it("is none for an object removed between two compared moments", () => {
    expect(pageOf("lab", { ...present, compare: "removed" })).toBeNull();
    expect(pageOf("lab", { ...present, compare: "added" })).not.toBeNull();
  });
  it("is a group's workload's page", () => {
    const group = { ...present, resource: "pods", kind: "Pod", name: "api", pods: { owner: "uid-api", ownerKind: "ReplicaSet", members: [] } };
    expect(pageOf("lab", group)).toEqual({ path: "/c/lab/workloads/replicasets/shop/api", kind: "ReplicaSet" });
  });
  it("is nothing for a missing or unreadable object, a kind without a page, or no cluster", () => {
    expect(pageOf("lab", { ...present, presence: "missing" })).toBeNull();
    expect(pageOf("lab", { ...present, presence: "unknown" })).toBeNull();
    expect(pageOf("lab", { ...present, resource: undefined, kind: "Installation" })).toBeNull();
    expect(pageOf(undefined, present)).toBeNull();
  });
});

describe("compareOf: a group of pods between two moments", () => {
  it("is added or removed when every pod was, changed when any was", () => {
    expect(compareOf([{ compare: "added" }, { compare: "added" }])).toEqual({ compare: "added", compareNote: "2 added" });
    expect(compareOf([{ compare: "removed" }, { compare: "removed" }])).toEqual({ compare: "removed", compareNote: "2 removed" });
    expect(compareOf([{ compare: "added" }, { compare: "removed" }, { compare: "same" }])).toEqual({
      compare: "changed",
      compareNote: "1 added, 1 removed",
    });
    expect(compareOf([{ compare: "same" }, { compare: "same" }])).toEqual({ compare: "same" });
  });
  it("is nothing when not comparing", () => {
    expect(compareOf([{}, {}])).toEqual({});
  });
  it("marks an edge from a group same unless every pod's edge came or went", () => {
    const pod = (name, compare) => ({ id: name, resource: "pods", kind: "Pod", namespace: "shop", name, presence: "present", compare });
    const answer = {
      nodes: [
        { id: "d", resource: "deployments", kind: "Deployment", namespace: "shop", name: "web", presence: "present", compare: "same" },
        { id: "cm", resource: "configmaps", kind: "ConfigMap", namespace: "shop", name: "cfg", presence: "present", compare: "same" },
        pod("a", "removed"),
        pod("b", "added"),
      ],
      edges: [
        { id: "da", from: "d", to: "a", kind: "owns", compare: "removed" },
        { id: "db", from: "d", to: "b", kind: "owns", compare: "added" },
        { id: "acm", from: "a", to: "cm", kind: "references", compare: "removed" },
        { id: "bcm", from: "b", to: "cm", kind: "references", compare: "added" },
      ],
    };
    const v = shape(answer);
    const group = v.nodes.find((n) => n.pods);
    expect(group.compare).toBe("changed");
    expect(group.compareNote).toBe("1 added, 1 removed");
    expect(v.edges.map((e) => e.compare)).toEqual(["same", "same"]);
  });
});
