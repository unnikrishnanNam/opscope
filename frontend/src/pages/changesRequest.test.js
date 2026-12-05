import { describe, expect, test } from "vitest";
import { actorLabel, changesLink, changesPath, changesRequest, merged, withChangesFilter, withGaps } from "./changesRequest.js";

describe("changesRequest", () => {
  test("defaults to the last day, and reads every filter", () => {
    expect(changesRequest(new URLSearchParams(""))).toEqual({
      namespace: "",
      range: "24h",
      kind: "",
      actor: "",
      risk: "",
      pods: false,
      change: "",
    });
    const r = changesRequest(new URLSearchParams("ns=shop&range=7d&kind=deployments&actor=person&risk=image&pods=1&change=abc"));
    expect(r).toEqual({ namespace: "shop", range: "7d", kind: "deployments", actor: "person", risk: "image", pods: true, change: "abc" });
    expect(changesRequest(new URLSearchParams("range=forever")).range).toBe("24h");
  });

  test("the API path asks the server to filter", () => {
    expect(changesPath("lab", changesRequest(new URLSearchParams("")))).toBe("/clusters/lab/changes?since=24h");
    const r = changesRequest(new URLSearchParams("ns=shop&range=all&risk=image&pods=1"));
    expect(changesPath("lab", r, "abc=")).toBe("/clusters/lab/changes?namespace=shop&risk=image&pods=true&cursor=abc%3D");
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
