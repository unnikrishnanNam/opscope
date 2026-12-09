import { useMemo } from "react";
import { Link, useLocation } from "react-router";
import { kindIcon, relation } from "../graph/kinds.js";
import { layout } from "../graph/layout.js";
import { cardKind, pageOf } from "../graph/view.js";
import { nsQuery } from "../sections.js";
import HealthBadge from "./HealthBadge.jsx";
import { COMPARED, gapTag, statusText, troubleOf } from "./TopologyGraph.jsx";
import "./TopologyList.css";

// TopologyList is a map as text: the same columns in the same order, each
// object with its status, any gap, and what it needs. It reads the same
// with a screen reader or on a phone, so nothing a map shows exists only in
// the picture.
export default function TopologyList({ view, focus, clusterId, empty = "Nothing to show.", level = 3 }) {
  const Heading = `h${level}`;
  const search = nsQuery(useLocation().search);
  const placed = useMemo(() => layout(view), [view]);
  const nodes = useMemo(() => new Map(view.nodes.map((n) => [n.id, n])), [view]);

  if (view.nodes.length === 0) return <p className="topo-list-empty">{empty}</p>;

  const columns = placed.columns.map((c, rank) => ({
    ...c,
    ids: Object.values(placed.nodes)
      .filter((p) => p.rank === rank)
      .sort((a, b) => a.y - b.y)
      .map((p) => p.id),
  }));

  return (
    <div className="topo-list">
      {columns.map((c) => (
        // Columns are plain sections under their heading, not landmarks: a
        // list of eleven landmarks is noise to a screen reader.
        <section key={c.key} className="topo-list-column">
          <Heading className="topo-list-heading">
            {c.label} <span className="topo-list-count">{c.ids.length}</span>
          </Heading>
          <ul className="topo-list-items">
            {c.ids.map((id) => (
              <Item key={id} n={nodes.get(id)} view={view} nodes={nodes} focus={focus} clusterId={clusterId} search={search} />
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

function Item({ n, view, nodes, focus, clusterId, search }) {
  const Icon = kindIcon(n.resource);
  const tag = gapTag(n);
  const status = statusText(n);
  // What it needs, by how: "Uses ConfigMap app-config, Secret db-creds".
  // Each edge is listed once, at the end that needs the other.
  const needs = new Map();
  for (const e of view.edges) {
    if (e.from !== n.id) continue;
    const words = relation(e.kind, true);
    if (!needs.has(words)) needs.set(words, []);
    needs.get(words).push({ ...nodes.get(e.to), edgeCompare: e.compare });
  }
  // Comparing two moments: what differs about it, in words.
  const compared = COMPARED[n.compare];
  const differs = n.compareNote ?? (n.compare === "changed" && n.changed?.length ? `What differs: ${n.changed.join(", ")}` : null);
  return (
    <li
      className={[
        "topo-list-item",
        `topo-list-${n.presence}`,
        n.id === focus && "topo-list-focus",
        compared && `topo-list-compare-${n.compare}`,
      ]
        .filter(Boolean)
        .join(" ")}
    >
      <div className="topo-list-head">
        <Icon size={16} className="topo-list-icon" />
        <span className="topo-list-kind">{n.pods ? `${cardKind(n)} of ${n.pods.ownerKind}` : n.kind}</span>
        <span className="topo-list-name">
          <Name n={n} clusterId={clusterId} search={search} />
        </span>
        {n.namespace && <span className="topo-list-ns">{n.namespace}</span>}
        {compared && <span className={`topo-list-tag topo-list-tag-${n.compare}`}>{compared}</span>}
        {tag && (
          <span className="topo-list-tag">
            <tag.Icon size={12} />
            {tag.label}
          </span>
        )}
        {n.id === focus && <span className="topo-list-tag topo-list-tag-here">This object</span>}
        {troubleOf(n) && <HealthBadge health={n.health} />}
      </div>
      {status && <p className="topo-list-status">{status}</p>}
      {differs && <p className="topo-list-status">{differs}</p>}
      {n.pods && <p className="topo-list-members">{n.pods.members.map(memberText).join(", ")}</p>}
      {needs.size > 0 && (
        <ul className="topo-list-needs">
          {[...needs].map(([words, others]) => (
            <li key={words}>
              <span className="topo-list-words">{words}</span>{" "}
              {others.map((o, i) => (
                <span key={o.id}>
                  {i > 0 && ", "}
                  <span className={`topo-list-other topo-list-other-${o.presence}`}>
                    {cardKind(o)} {o.name}
                    {o.presence !== "present" && ` (${gapTag(o).label.toLowerCase()})`}
                    {(o.edgeCompare === "added" || o.edgeCompare === "removed") && ` (${o.edgeCompare})`}
                  </span>
                </span>
              ))}
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

// memberText is one pod of a group: its name, with what it is compared
// between two moments, else its status. A pod of the past has no status.
function memberText(p) {
  const word = COMPARED[p.compare]?.toLowerCase() ?? p.status;
  return word ? `${p.name} (${word})` : p.name;
}

// Name links to the object's page, or for a group of pods to their
// workload's, when there is one.
function Name({ n, clusterId, search }) {
  const page = pageOf(clusterId, n);
  return page ? <Link to={page.path + search}>{n.name}</Link> : n.name;
}
