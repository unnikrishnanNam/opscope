import { describe, expect, test } from "vitest";
import {
  actorLabel,
  actorName,
  causedSummary,
  changeDetail,
  changeVerb,
  changesLink,
  changesPath,
  changesRequest,
  merged,
  stretchSummary,
  timeEnds,
  passiveVerb,
  timelinePath,
  withChangesFilter,
  withGaps,
} from "./changesRequest.js";

describe("changesRequest", () => {
  test("defaults to the last day, and reads every filter", () => {
    expect(changesRequest(new URLSearchParams(""))).toEqual({
      namespace: "",
      range: "24h",
      kind: "",
      actor: "",
      risk: "",
      pods: false,
      q: "",
      change: "",
    });
    const r = changesRequest(new URLSearchParams("ns=shop&range=7d&kind=deployments&actor=person&risk=image&pods=1&change=abc"));
    expect(r).toEqual({ namespace: "shop", range: "7d", kind: "deployments", actor: "person", risk: "image", pods: true, q: "", change: "abc" });
    expect(changesRequest(new URLSearchParams("q=+web+")).q).toBe("web");
    expect(changesRequest(new URLSearchParams("range=forever")).range).toBe("24h");
  });

  test("the API path asks the server to filter", () => {
    expect(changesPath("lab", changesRequest(new URLSearchParams("")))).toBe("/clusters/lab/changes?since=24h");
    const r = changesRequest(new URLSearchParams("ns=shop&range=all&risk=image&pods=1"));
    expect(changesPath("lab", r, "abc=")).toBe("/clusters/lab/changes?namespace=shop&risk=image&pods=true&cursor=abc%3D");
  });

  test("the chart asks for the same filters", () => {
    const r = changesRequest(new URLSearchParams("ns=shop&actor=person&q=web"));
    expect(timelinePath("lab", r)).toBe("/clusters/lab/changes/timeline?namespace=shop&since=24h&actor=person&q=web");
    expect(changesPath("lab", r)).toBe("/clusters/lab/changes?namespace=shop&since=24h&actor=person&q=web");
  });

  test("a filter set drops an opened row", () => {
    const next = withChangesFilter(new URLSearchParams("ns=shop&change=abc"), "risk", "image");
    expect(next.toString()).toBe("ns=shop&risk=image");
    expect(withChangesFilter(next, "risk", "").toString()).toBe("ns=shop");
  });

  test("links keep the namespace", () => {
    expect(changesLink("lab", { risk: "config" }, "?ns=shop")).toBe("/c/lab/changes?ns=shop&risk=config");
    expect(changesLink("lab", { range: "24h" })).toBe("/c/lab/changes");
  });

  test("actors read as a row says them", () => {
    expect(actorLabel({ class: "person", managers: ["kubectl-edit"] })).toBe("kubectl-edit");
    expect(actorLabel({ class: "automation", managers: ["helm"], source: { tool: "helm", name: "shop" } })).toBe("helm · release shop");
    expect(actorLabel({ class: "automation", managers: ["argocd-controller"], source: { tool: "argocd", name: "shop" } })).toBe(
      "argocd-controller · app shop",
    );
    expect(actorLabel({ class: "unknown", managers: [] })).toBe("unknown");
  });

  test("further pages don't repeat rows", () => {
    expect(merged([{ id: "a" }, { id: "b" }], [{ id: "b" }, { id: "c" }]).map((r) => r.id)).toEqual(["a", "b", "c"]);
  });

  test("a row shown under a row on another page isn't a row too", () => {
    const first = [{ id: "pod-2" }, { id: "deploy", children: [{ id: "pod-1" }] }];
    const older = [{ id: "pod-1" }, { id: "job", children: [{ id: "pod-2" }] }];
    expect(merged(first, older).map((r) => r.id)).toEqual(["deploy", "job"]);
  });

  test("gaps go among the rows by time", () => {
    const rows = [
      { id: "new", seen: "2026-12-06T10:30:00Z" },
      { id: "between", seen: "2026-12-06T10:15:00Z" },
      { id: "old", seen: "2026-12-06T10:00:00Z" },
    ];
    const gaps = [{ from: "2026-12-06T10:10:00Z", to: "2026-12-06T10:15:00Z", reason: "opscope_stopped" }];
    expect(withGaps(rows, gaps).map((i) => (i.kind === "gap" ? "gap" : i.row.id))).toEqual(["new", "gap", "between", "old"]);
  });
});

describe("a row's sentence", () => {
  const row = (op, risk, resource = "deployments", summary = "") => ({ op, risk, summary, resource: { resource, kind: "Deployment" } });

  test("the actor is the tool for a release or app, else the field manager", () => {
    expect(actorName({ class: "automation", managers: ["helm"], source: { tool: "helm", name: "cart" } })).toBe("Helm");
    expect(actorName({ class: "automation", managers: ["argocd-controller"], source: { tool: "argocd", name: "shop" } })).toBe("Argo CD");
    expect(actorName({ class: "person", managers: ["kubectl-patch"] })).toBe("kubectl-patch");
    expect(actorName({ class: "person", managers: ["kube-controller-manager", "kubectl"] })).toBe("kube-controller-manager and kubectl");
    expect(actorName({ class: "person", managers: ["a", "b", "c"] })).toBe("a and 2 others");
    expect(actorName({ class: "unknown", managers: [] })).toBe("");
  });

  test("the verb is the riskiest tag's", () => {
    expect(changeVerb(row("updated", ["image", "other"]))).toBe("changed the image of");
    expect(changeVerb(row("updated", ["replicas"]))).toBe("scaled");
    expect(changeVerb(row("updated", ["restart"]))).toBe("restarted");
    expect(changeVerb(row("updated", ["config"], "configmaps"))).toBe("changed keys in");
    expect(changeVerb(row("updated", ["config"]))).toBe("changed the config of");
    expect(changeVerb(row("updated", ["other"]))).toBe("changed");
    expect(changeVerb(row("created", ["lifecycle"]))).toBe("created");
    expect(changeVerb(row("deleted", ["lifecycle"]))).toBe("deleted");
    expect(passiveVerb(row("deleted", ["lifecycle"]))).toBe("was deleted");
    expect(passiveVerb(row("updated", ["image"]))).toBe("was changed");
  });

  test("the detail line doesn't repeat the sentence, and names the release", () => {
    expect(changeDetail(row("updated", ["image"], "deployments", "image web:1 → web:2"))).toBe("image web:1 → web:2");
    expect(changeDetail(row("updated", ["restart"], "deployments", "restarted"))).toBe("");
    expect(changeDetail({ ...row("updated", ["image"], "deployments", "image a → b"), actor: { source: { tool: "helm", name: "cart" } } })).toBe(
      "image a → b · release cart",
    );
  });

  test("what a change caused, counted", () => {
    const c = (kind, op) => ({ op, resource: { kind } });
    expect(
      causedSummary([c("Pod", "deleted"), c("ReplicaSet", "created"), c("Pod", "created"), c("Pod", "created"), c("Pod", "updated"), c("Pod", "effective")]),
    ).toBe("1 ReplicaSet created, 2 Pods created, 1 Pod changed, 1 Pod deleted");
    expect(causedSummary([])).toBe("");
  });

  test("a stretch of the chart in words", () => {
    expect(stretchSummary({ person: 0, automation: 0, controller: 0, unknown: 0 })).toBe("no changes");
    expect(stretchSummary({ person: 0, automation: 0, controller: 0, unknown: 0, gap: {}, gapWhole: true })).toBe("Opscope wasn't watching");
    expect(stretchSummary({ person: 0, automation: 0, controller: 0, unknown: 0, gap: {} })).toBe(
      "no changes; Opscope wasn't watching for part of it",
    );
    expect(stretchSummary({ person: 1, automation: 0, controller: 2, unknown: 0, issues: [{}] })).toBe(
      "3 changes (1 by people, 2 by controllers); 1 issue opened",
    );
    expect(stretchSummary({ person: 0, automation: 1, controller: 0, unknown: 0, gap: {}, issues: [] })).toBe(
      "1 change (1 by automation); Opscope wasn't watching for part of it",
    );
  });

  test("a span's ends never read the same", () => {
    const now = new Date(2026, 11, 6, 18, 0);
    const [a, b] = timeEnds(new Date(2026, 11, 6, 17, 39, 2), new Date(2026, 11, 6, 17, 39, 41), now);
    expect(a).not.toBe(b);
    expect(a).toMatch(/17.39.02/);
    const [c, d] = timeEnds(new Date(2026, 11, 6, 17, 2), new Date(2026, 11, 6, 17, 39, 41), now);
    expect([c, d]).toEqual([expect.stringMatching(/^17.02$/), expect.stringMatching(/^17.39$/)]);
    expect(timeEnds(new Date(2026, 11, 5, 9, 0), new Date(2026, 11, 5, 9, 0), now)[0]).toMatch(/Dec/);
  });
});
