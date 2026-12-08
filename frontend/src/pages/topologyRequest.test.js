import { describe, expect, it } from "vitest";
import { objectParam, parseObject, topologyRequest } from "./topologyRequest.js";

const req = (query) => topologyRequest(new URLSearchParams(query));

describe("topologyRequest", () => {
  it("lists the namespaces with none picked", () => {
    expect(req("")).toMatchObject({ mode: "pick", path: null });
  });

  it("maps a namespace", () => {
    expect(req("ns=shop")).toMatchObject({ mode: "namespace", path: "/graph/subgraph?namespace=shop", namespace: "shop" });
  });

  it("maps around an object, in its own namespace, two steps out unless asked", () => {
    expect(req("ns=other&object=deployments/shop/api")).toMatchObject({
      mode: "object",
      path: "/graph/find?resource=deployments&namespace=shop&name=api&depth=2",
      namespace: "shop",
      object: { resource: "deployments", namespace: "shop", name: "api" },
    });
    expect(req("object=nodes/worker-1&depth=3").path).toBe("/graph/find?resource=nodes&name=worker-1&depth=3");
    expect(req("object=nodes/worker-1&depth=9").depth).toBe(3);
    expect(req("object=nodes/worker-1&depth=x").depth).toBe(2);
  });

  it("searches, in the picked namespace", () => {
    expect(req("ns=shop&q=pods using db-creds")).toMatchObject({
      mode: "search",
      path: "/graph/search?q=pods%20using%20db-creds&namespace=shop",
      q: "pods using db-creds",
    });
  });

  it("keeps the same view across depths, a new one for another object", () => {
    expect(req("object=pods/a/b&depth=1").key).toBe(req("object=pods/a/b&depth=3").key);
    expect(req("object=pods/a/b").key).not.toBe(req("object=pods/a/c").key);
  });

  it("reads and writes ?object= both ways", () => {
    expect(parseObject(objectParam("pods", "shop", "web-1"))).toEqual({ resource: "pods", namespace: "shop", name: "web-1" });
    expect(parseObject(objectParam("nodes", "", "n1"))).toEqual({ resource: "nodes", name: "n1" });
    expect(parseObject("nonsense")).toBeNull();
  });
});

describe("a moment in the past", () => {
  it("goes into the path, not the key or what's fitted", () => {
    const now = topologyRequest(new URLSearchParams("ns=shop"));
    const then = topologyRequest(new URLSearchParams("ns=shop&at=2026-12-07T14:02:00.000Z"));
    expect(then.path).toBe("/graph/subgraph?namespace=shop&at=2026-12-07T14%3A02%3A00.000Z");
    expect(then.fitPath).toBe(now.path);
    expect(then.key).toBe(now.key);
    expect(then.at).toBe(Date.UTC(2026, 11, 7, 14, 2));
    expect(now.at).toBeNull();
  });
  it("applies to an object and a search, and not to the namespace list", () => {
    const at = "&at=2026-12-07T14:02:00.000Z";
    expect(topologyRequest(new URLSearchParams("object=deployments/shop/api" + at)).path).toMatch(/&depth=2&at=2026/);
    expect(topologyRequest(new URLSearchParams("ns=shop&q=pods using x" + at)).path).toMatch(/&namespace=shop&at=2026/);
    expect(topologyRequest(new URLSearchParams(at.slice(1))).at).toBeNull();
  });
});

describe("comparing two moments", () => {
  const from = "&from=2026-12-07T14:00:00.000Z";
  it("asks for a comparison with ?from=, to ?at= or now", () => {
    const withNow = topologyRequest(new URLSearchParams("ns=shop" + from));
    expect(withNow.path).toBe("/graph/compare?namespace=shop&from=2026-12-07T14%3A00%3A00.000Z");
    expect(withNow.compare).toEqual({ from: Date.UTC(2026, 11, 7, 14), to: null });
    const withAt = topologyRequest(new URLSearchParams("ns=shop" + from + "&at=2026-12-07T15:00:00.000Z"));
    expect(withAt.path).toBe("/graph/compare?namespace=shop&from=2026-12-07T14%3A00%3A00.000Z&to=2026-12-07T15%3A00%3A00.000Z");
    expect(withAt.key).toBe(withNow.key);
    expect(withAt.fitPath).toBe("/graph/subgraph?namespace=shop");
  });
  it("is for a namespace's map only", () => {
    expect(topologyRequest(new URLSearchParams("object=deployments/shop/api" + from)).compare).toBeNull();
    expect(topologyRequest(new URLSearchParams("ns=shop&q=pods using x" + from)).compare).toBeNull();
    expect(topologyRequest(new URLSearchParams("ns=shop")).compare).toBeNull();
  });
});
