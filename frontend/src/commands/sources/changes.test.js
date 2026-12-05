import { describe, expect, test } from "vitest";
import { changes } from "./changes.js";

describe("changes", () => {
  test("the namespace's changes, when one is picked", () => {
    expect(changes.commands({ cluster: { id: "lab" }, namespace: "", nsSearch: "" })).toEqual([]);
    const shop = changes.commands({ cluster: { id: "lab" }, namespace: "shop", nsSearch: "?ns=shop" });
    expect(shop.map((c) => [c.title, c.to])).toEqual([["Changes in shop", "/c/lab/changes?ns=shop"]]);
  });

  test("nothing without a cluster", () => {
    expect(changes.commands({})).toEqual([]);
  });
});
