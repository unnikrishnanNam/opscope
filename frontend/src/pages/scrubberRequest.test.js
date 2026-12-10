import { describe, expect, it } from "vitest";
import {
  atParam,
  beforeAndAfter,
  bookmarksFor,
  deletedNamespaces,
  exportHref,
  healthAt,
  momentText,
  momentsOf,
  pairText,
  nextMoment,
  parseAt,
  previousMoment,
  rangeCovers,
  rangeFor,
  scrubRange,
  snap,
  stepsOf,
  timelinePathFor,
  topologyLink,
  withAt,
  withCompare,
} from "./scrubberRequest.js";

const t = (m) => Date.UTC(2026, 11, 7, 14, m);

describe("the scrubber's URL", () => {
  it("reads and writes a moment", () => {
    expect(parseAt("2026-12-07T14:02:00.000Z")).toBe(t(2));
    expect(parseAt(null)).toBeNull();
    expect(parseAt("now")).toBeNull();
    expect(parseAt("yesterday")).toBeNull();
    expect(atParam(t(2))).toBe("2026-12-07T14:02:00.000Z");
    const params = new URLSearchParams("ns=shop&object=deployments/shop/web");
    expect(withAt(params, t(2)).toString()).toBe("ns=shop&object=deployments%2Fshop%2Fweb&at=2026-12-07T14%3A02%3A00.000Z");
    expect(withAt(withAt(params, t(2)), null).toString()).toBe(params.toString());
  });
  it("reads a range, 24 hours unless named", () => {
    expect(scrubRange(new URLSearchParams("range=7d"))).toBe("7d");
    expect(scrubRange(new URLSearchParams("range=2y"))).toBe("24h");
    expect(scrubRange(new URLSearchParams())).toBe("24h");
  });
  it("asks for the timeline of a namespace, with health and moments", () => {
    expect(timelinePathFor("lab", "shop", "6h")).toBe("/clusters/lab/changes/timeline?namespace=shop&since=6h&health=1");
    expect(timelinePathFor("lab", "", "all")).toBe("/clusters/lab/changes/timeline?health=1");
  });
});

describe("moments", () => {
  const moments = momentsOf({ moments: ["2026-12-07T14:10:00Z", "2026-12-07T14:05:00Z", "2026-12-07T14:20:00Z"] });
  const from = t(0);

  it("are sorted", () => expect(moments).toEqual([t(5), t(10), t(20)]));

  it("snap to the latest at or before a time", () => {
    expect(snap(t(12), moments, from)).toBe(t(10));
    expect(snap(t(10), moments, from)).toBe(t(10));
    expect(snap(t(25), moments, from)).toBe(t(20));
    expect(snap(t(3), moments, from)).toBe(from); // nothing before: the range's start
    expect(snap(t(3), [], from)).toBe(from);
  });

  it("step back and on", () => {
    expect(previousMoment(null, moments, from)).toBe(t(20)); // from now
    expect(previousMoment(t(10), moments, from)).toBe(t(5));
    expect(previousMoment(t(5), moments, from)).toBe(from);
    expect(previousMoment(from, moments, from)).toBeUndefined();
    expect(nextMoment(from, moments)).toBe(t(5));
    expect(nextMoment(t(10), moments)).toBe(t(20));
    expect(nextMoment(t(20), moments)).toBeNull(); // then now
    expect(nextMoment(null, moments)).toBeUndefined();
  });
});

describe("words", () => {
  it("say a moment and how long ago", () => {
    const now = new Date(2026, 11, 7, 17, 2, 10).getTime();
    expect(momentText(new Date(2026, 11, 7, 14, 2, 10).getTime(), now)).toBe("14:02:10, 3 hours ago");
    expect(momentText(now - 30_000, now)).toMatch(/just now$/);
    expect(momentText(now - 60_000, now)).toMatch(/1 minute ago$/);
    expect(momentText(new Date(2026, 11, 5, 9, 0, 0).getTime(), now)).toMatch(/Dec.*5.*09:00:00, 2 days ago$|5.*Dec.*09:00:00, 2 days ago$/);
  });
  it("say two compared moments, and one change's before and after", () => {
    const now = new Date(2026, 11, 7, 17, 2, 10).getTime();
    const at = new Date(2026, 11, 7, 14, 2, 10, 500).getTime();
    expect(pairText(at - 1, at, now)).toBe("just before and after 14:02:10, 3 hours ago");
    expect(pairText(at - 3600_000, at, now)).toBe("13:02:10, 4 hours ago → 14:02:10, 3 hours ago");
    expect(pairText(at, null, now)).toBe("14:02:10, 3 hours ago → now");
  });
  it("find the health strip's bucket", () => {
    const timeline = { step: 600, health: [{ from: "2026-12-07T14:00:00Z", failing: 1 }, { from: "2026-12-07T14:10:00Z", failing: 2 }] };
    expect(healthAt(timeline, t(12)).failing).toBe(2);
    expect(healthAt(timeline, t(9)).failing).toBe(1);
    expect(healthAt(timeline, t(30))).toBeNull();
  });
  it("say the health at a moment from the steps, not the bucket's worst", () => {
    // One fails at 14:05 and recovers at 14:07: the bucket from 14:00 says
    // 1 failing, but at 14:03 and 14:08 nothing was.
    const timeline = {
      step: 600,
      health: [{ from: "2026-12-07T14:00:00Z", failing: 1, degraded: 0 }],
      healthSteps: [
        { at: "2026-12-07T14:00:00Z", failing: 0, degraded: 0 },
        { at: "2026-12-07T14:05:00Z", failing: 1, degraded: 0 },
        { at: "2026-12-07T14:07:00Z", failing: 0, degraded: 1 },
      ],
    };
    expect(healthAt(timeline, t(3)).failing).toBe(0);
    expect(healthAt(timeline, t(5)).failing).toBe(1);
    expect(healthAt(timeline, t(8))).toMatchObject({ failing: 0, degraded: 1 });
    expect(healthAt(timeline, null)).toMatchObject({ failing: 0, degraded: 1 });
    expect(healthAt(timeline, t(-5))).toBeNull();
  });
});

describe("links into the time machine", () => {
  it("open a namespace comparing before and after a change, in the shortest range that holds it", () => {
    const link = topologyLink("lab", { namespace: "shop", from: t(2) - 1, at: t(2), now: t(30) }, "?ns=other&range=24h&tab=history");
    expect(link).toBe("/c/lab/topology?ns=shop&range=1h&from=2026-12-07T14%3A01%3A59.999Z&at=2026-12-07T14%3A02%3A00.000Z");
    expect(new URLSearchParams(topologyLink("lab", { namespace: "shop", from: t(2), now: t(2) + 30 * 3600_000 }).split("?")[1]).get("range")).toBe("7d");
  });
  it("open an object's map at a moment", () => {
    expect(topologyLink("lab", { object: "deployments/shop/web", at: t(2), now: t(30) })).toBe(
      "/c/lab/topology?object=deployments%2Fshop%2Fweb&at=2026-12-07T14%3A02%3A00.000Z&range=1h",
    );
  });
  it("compare a change before and after what it caused", () => {
    const iso = (m) => new Date(t(m)).toISOString();
    // A rollout: its pods came over the next minute. Its object failing
    // later isn't part of it: other changes may come in between.
    const row = { seen: iso(2), children: [{ seen: iso(2) }, { seen: iso(3) }], after: { to: "failing", at: iso(5) } };
    expect(beforeAndAfter(row)).toEqual({ from: t(2) - 1, at: t(3) });
    // A change on its own is compared just before and after it.
    expect(beforeAndAfter({ seen: iso(2) })).toEqual({ from: t(2) - 1, at: t(2) });
    // One made while Opscope wasn't watching, from the gap's start.
    expect(beforeAndAfter({ seen: iso(9), between: { from: iso(4) } })).toEqual({ from: t(4), at: t(9) });
  });
  it("turn comparing on and off", () => {
    const p = new URLSearchParams("ns=shop&at=2026-12-07T14:02:00.000Z");
    expect(withCompare(p, t(0)).get("from")).toBe("2026-12-07T14:00:00.000Z");
    expect(withCompare(withCompare(p, t(0)), null).has("from")).toBe(false);
  });
});

describe("bookmarks and the export", () => {
  it("are a namespace's own and the whole cluster's, oldest first", () => {
    const list = [
      { id: "a", namespace: "shop", name: "deploy", at: "2026-12-07T14:02:00Z" },
      { id: "b", namespace: "blog", name: "other", at: "2026-12-07T13:00:00Z" },
      { id: "c", name: "outage", at: "2026-12-07T12:00:00Z" },
    ];
    expect(bookmarksFor(list, "shop").map((b) => [b.id, b.ms])).toEqual([
      ["c", Date.UTC(2026, 11, 7, 12)],
      ["a", t(2)],
    ]);
    expect(bookmarksFor(undefined, "shop")).toEqual([]);
  });
  it("export a window up to a moment or now", () => {
    expect(exportHref("lab", "shop", t(0), t(2))).toBe(
      "/api/clusters/lab/export?namespace=shop&from=2026-12-07T14%3A00%3A00.000Z&to=2026-12-07T14%3A02%3A00.000Z",
    );
    expect(exportHref("lab", "shop", t(0), null)).toBe("/api/clusters/lab/export?namespace=shop&from=2026-12-07T14%3A00%3A00.000Z");
  });
});

describe("the range a moment needs", () => {
  const now = Date.UTC(2026, 11, 9, 17, 0);
  const hoursAgo = (h) => now - h * 3600_000;
  it("keeps the range asked for when it reaches back to the moment", () => {
    expect(rangeFor("1h", [hoursAgo(0.5)], now)).toBe("1h");
    expect(rangeFor("24h", [null], now)).toBe("24h");
    expect(rangeCovers("1h", null, now)).toBe(true);
  });
  it("widens to the shortest that does, for a moment or the earlier of two", () => {
    expect(rangeFor("1h", [hoursAgo(26)], now)).toBe("7d");
    expect(rangeFor("1h", [hoursAgo(3)], now)).toBe("6h");
    expect(rangeFor("6h", [null, hoursAgo(20)], now)).toBe("24h");
    expect(rangeFor("24h", [hoursAgo(24 * 9)], now)).toBe("all");
    expect(rangeCovers("7d", hoursAgo(26), now)).toBe(true);
    expect(rangeCovers("24h", hoursAgo(26), now)).toBe(false);
  });
  it("lets the bar's start age a little before it widens", () => {
    // Home put the handle at the 1h bar's start two minutes ago.
    expect(rangeFor("1h", [hoursAgo(1) - 2 * 60_000], now)).toBe("1h");
    expect(rangeFor("1h", [hoursAgo(1) - 10 * 60_000], now)).toBe("6h");
  });
});

describe("steps", () => {
  it("make each burst one step, at its end", () => {
    const s = (sec, ms = 0) => t(0) + sec * 1000 + ms;
    // An apply: a dozen objects within 40 ms. Then a change 3 s later, and
    // a rollout whose pods came over 1.4 s: the part past a second from its
    // start is a step of its own.
    const moments = [s(0), s(0, 10), s(0, 25), s(0, 40), s(3), s(10), s(10, 600), s(11, 400)];
    expect(stepsOf(moments)).toEqual([s(0, 40), s(3), s(10, 600), s(11, 400)]);
    expect(stepsOf([])).toEqual([]);
  });
  it("keep a namespace that changes all the time to a second a step", () => {
    const every300ms = Array.from({ length: 10 }, (_, i) => t(0) + i * 300);
    expect(stepsOf(every300ms)).toEqual([t(0) + 900, t(0) + 2100, t(0) + 2700]);
  });
});

describe("deleted namespaces", () => {
  const iso = (m) => new Date(t(m)).toISOString();
  const row = (name, op, m, summary = op) => ({ resource: { name }, op, seen: iso(m), summary });
  it("are the ones history saw go, whole until their deletion started", () => {
    const rows = [
      row("gone", "deleted", 9),
      row("gone", "updated", 8, "deletion started"),
      row("gone", "created", 1),
      row("shop", "updated", 7, "labels changed"),
      row("old", "deleted", 5),
      row("old", "created", 2),
    ];
    expect(deletedNamespaces(rows, new Set(["shop"]))).toEqual([
      { name: "gone", deleted: t(9), whole: t(8) - 1 },
      { name: "old", deleted: t(5), whole: t(5) - 1 },
    ]);
  });
  it("leave out one that's back, and count a second deletion", () => {
    const rows = [
      row("again", "deleted", 20),
      row("again", "updated", 19, "deletion started"),
      row("again", "created", 15),
      row("again", "deleted", 9),
      row("again", "updated", 8, "deletion started"),
      row("back", "created", 12),
      row("back", "deleted", 6),
    ];
    expect(deletedNamespaces(rows, new Set(["back"]))).toEqual([{ name: "again", deleted: t(20), whole: t(19) - 1 }]);
    expect(deletedNamespaces(rows, new Set())).toEqual([{ name: "again", deleted: t(20), whole: t(19) - 1 }]);
  });
});

