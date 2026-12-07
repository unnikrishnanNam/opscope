import { describe, expect, test } from "vitest";
import { historyLink, lastChangeText, pickedVersions } from "./historyRequest.js";

const h = { versions: [{ version: 4 }, { version: 3 }, { version: 2 }, { version: 1 }], lkg: { version: 2 } };

describe("historyRequest", () => {
  test("the newest two by default", () => {
    expect(pickedVersions(null, h)).toEqual([3, 4]);
    expect(pickedVersions(null, { versions: [{ version: 1 }] })).toEqual([1]);
    expect(pickedVersions(null, { versions: [] })).toEqual([]);
  });

  test("lkg is the last known good beside the newest", () => {
    expect(pickedVersions("lkg", h)).toEqual([2, 4]);
    expect(pickedVersions("lkg", { versions: [{ version: 2 }], lkg: { version: 2 } })).toEqual([2]);
    expect(pickedVersions("lkg", { versions: [{ version: 5 }], lkg: {} })).toEqual([5]);
  });

  test("two picked, older first, ignoring versions history doesn't have", () => {
    expect(pickedVersions("4,1", h)).toEqual([1, 4]);
    expect(pickedVersions("4,9", h)).toEqual([4]);
  });

  test("links keep the namespace", () => {
    expect(historyLink("/c/lab/workloads/deployments/shop/web", "?ns=shop", { compare: "lkg" })).toBe(
      "/c/lab/workloads/deployments/shop/web?ns=shop&tab=history&compare=lkg",
    );
  });

  test("who changed it last", () => {
    const age = () => "12m";
    expect(lastChangeText({ op: "updated", seen: "x", actor: { managers: ["helm"] } }, age)).toBe("changed 12m ago by helm");
    expect(lastChangeText({ op: "created", seen: "x", actor: { managers: [] } }, age)).toBe("created 12m ago by an unknown actor");
    expect(lastChangeText(null, age)).toBe("");
  });
});
