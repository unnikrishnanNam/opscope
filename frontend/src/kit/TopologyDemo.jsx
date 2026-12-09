import { useId, useMemo, useState } from "react";
import Scrubber from "../components/Scrubber.jsx";
import TopologyView from "../components/TopologyView.jsx";
import { scrubberTimelineSample } from "./changeSamples.js";
import { gapsAnswer, largeAnswer, shopAnswer } from "./topologySamples.js";

// The topology map on /kit, on sample graphs, before any page uses it.

function Shop() {
  const answer = useMemo(() => shopAnswer(), []);
  return <TopologyView answer={answer} clusterId="kit" label="Map of shop" height={560} fitKey="shop" />;
}

function AroundOneObject() {
  const answer = useMemo(() => shopAnswer({ focus: "deployments/shop/api" }), []);
  return (
    <TopologyView
      answer={answer}
      clusterId="kit"
      label="Map around Deployment api"
      height={520}
      fitKey="focus"
      initial={{ selected: answer.focus }}
    />
  );
}

function Gaps() {
  const answer = useMemo(() => gapsAnswer(), []);
  return (
    <TopologyView
      answer={answer}
      clusterId="kit"
      label="Map of team-a"
      height={440}
      fitKey="gaps"
      initial={{ selected: answer.nodes.find((n) => n.presence === "missing").id }}
    />
  );
}

function Large() {
  const answer = useMemo(() => largeAnswer(), []);
  return <TopologyView answer={answer} clusterId="kit" label="Map of big" height={560} fitKey="large" />;
}

function AsList() {
  const answer = useMemo(() => shopAnswer(), []);
  return <TopologyView answer={answer} clusterId="kit" label="Map of shop" initial={{ mode: "list" }} />;
}

function Empty() {
  return (
    <TopologyView
      answer={{ built: "live", partial: [], nodes: [], edges: [] }}
      clusterId="kit"
      label="Map of an empty namespace"
      height={200}
      fitKey="empty"
      empty="Nothing in this namespace yet."
    />
  );
}

// ScrubberAt is the time machine's bar, starting at a moment (null: now).
// Its moment and range are its own here; on the page they're in the URL.
function ScrubberAt({ start, width }) {
  const timeline = useMemo(() => scrubberTimelineSample(), []);
  const [at, setAt] = useState(start === "now" ? null : Date.parse(timeline.buckets[33].from) + 10 * 60_000);
  const [from, setFrom] = useState(start === "compare" ? Date.parse(timeline.buckets[29].from) : null);
  const [range, setRange] = useState("24h");
  const id = useId();
  return (
    <div style={{ maxWidth: width }}>
      <Scrubber
        timeline={timeline}
        at={at}
        onChange={setAt}
        range={range}
        onRange={setRange}
        subject="shop"
        handleId={`${id}-handle`}
        compareFrom={from}
        onCompare={setFrom}
      />
    </div>
  );
}

// Compared is the shop map as /graph/compare answers it: a new api pod and
// ConfigMap, the old web pods gone, the Deployment changed.
function Compared() {
  const answer = useMemo(() => {
    const a = shopAnswer();
    const mark = (n) => {
      if (n.name === "settings") return { ...n, compare: "added" };
      if (n.resource === "pods" && n.name.startsWith("web")) return { ...n, compare: "removed" };
      if (n.id === "deployments/shop/web") return { ...n, compare: "changed", changed: ["version", "edges"] };
      return { ...n, compare: "same" };
    };
    const nodes = a.nodes.map(mark);
    const byId = new Map(nodes.map((n) => [n.id, n]));
    const edges = a.edges.map((e) => {
      const c = [byId.get(e.from)?.compare, byId.get(e.to)?.compare];
      return { ...e, compare: c.includes("added") ? "added" : c.includes("removed") ? "removed" : "same" };
    });
    return { ...a, built: "history", nodes, edges };
  }, []);
  return <TopologyView answer={answer} clusterId="kit" label="Map of shop, compared" height={560} fitKey="compared" keepPlaces />;
}

export const topologySections = [
  {
    id: "scrubber-now",
    title: "Time machine: now",
    about:
      "The bar under the Topology page's header. Changes by who made them, a health strip under them (red while something is failing, amber while degraded), and the time Opscope wasn't watching, hatched. The handle rests at now. Drag it, or focus it and use ← and → to step from one change to the next.",
    render: () => <ScrubberAt start="now" />,
  },
  {
    id: "scrubber-past",
    title: "Time machine: in the past",
    about: "The handle at a moment in the past turns orange, the moment is said in words, and Back to now appears. End also comes back to now.",
    render: () => <ScrubberAt start="past" />,
  },
  {
    id: "scrubber-compare",
    title: "Time machine: comparing",
    about:
      "Compare adds an earlier handle, an outline of the later one; the stretch between them is shaded. Each handle is its own slider, and the earlier can't pass the later. Stop comparing takes it away.",
    render: () => <ScrubberAt start="compare" />,
  },
  {
    id: "topology-compared",
    title: "Map comparing two moments",
    about:
      "What came, went or changed between the two moments: added cards outlined green, removed ones dashed and faded, changed ones amber, and each says which in a tag (never colour alone). A group of pods says how many of each. Edges that came or went are green or dashed.",
    render: () => <Compared />,
  },
  {
    id: "scrubber-narrow",
    title: "Time machine at 375 px",
    about: "On a phone the moment goes under the range, and the hint is left out.",
    render: () => <ScrubberAt start="past" width={343} />,
  },
  {
    id: "topology-map",
    title: "Topology map",
    about:
      "A namespace with every kind of edge. Columns run the way traffic does, then what pods need. Click a card for its details; drag to pan, ⌘/Ctrl-scroll or pinch to zoom. Tab into the map, then arrows move along edges.",
    render: () => <Shop />,
  },
  {
    id: "topology-focus",
    title: "Map around one object",
    about: "The object the map is about has the orange line; its panel is open, and what isn't connected to it steps back.",
    render: () => <AroundOneObject />,
  },
  {
    id: "topology-gaps",
    title: "Gaps",
    about:
      "Secrets can't be read (as without secrets-access.yaml), an owner of a kind Opscope doesn't know, a Service whose selector matches nothing, and a ConfigMap referred to that doesn't exist.",
    render: () => <Gaps />,
  },
  {
    id: "topology-large",
    title: "A large namespace",
    about:
      "About 1,000 objects: 110 apps of three pods, with their ReplicaSets and EndpointSlices. Each app's pods are one card and the rest are folded in, so the map has 560 cards.",
    render: () => <Large />,
  },
  {
    id: "topology-list",
    title: "Map as a list",
    about: "The same objects and connections as text, in the same columns: what screen readers and phones get.",
    render: () => <AsList />,
  },
  {
    id: "topology-empty",
    title: "Empty map",
    about: "A namespace with nothing in it.",
    render: () => <Empty />,
  },
];
