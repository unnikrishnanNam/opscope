import { useId } from "react";
import { Link } from "react-router";
import { age } from "../format.js";
import { actorClassLabel, actorLabel } from "../pages/changesRequest.js";
import HealthBadge from "./HealthBadge.jsx";
import { PauseIcon, PencilIcon, PlayIcon, PlusIcon, TrashIcon } from "./icons.jsx";
import "./HistoryTimeline.css";

// HistoryTimeline: one object's history, newest first: each version with the
// change that made it, its health changes alongside, what its containers
// started with, and the gaps in what Opscope saw. Two versions are picked to
// compare (`picked`, [older, newer]); ticking another replaces the one
// picked earlier.
//
//   history   from GET /history (see docs/api.md)
//   picked    the two version numbers compared, or fewer
//   onPick    (versions) => void, with the two (or one) picked

const OPS = { created: PlusIcon, updated: PencilIcon, deleted: TrashIcon, effective: PlayIcon };

//   mapLink   (version) => a link to the Topology page at that version, or
//             nothing (the time machine)
export default function HistoryTimeline({ history, picked = [], onPick, mapLink }) {
  const items = timeline(history);
  const toggle = (version) => {
    if (picked.includes(version)) {
      onPick(picked.filter((v) => v !== version));
      return;
    }
    const next = [...picked, version].slice(-2);
    onPick(next.sort((a, b) => a - b));
  };

  return (
    <ol className="history" aria-label="History, newest first">
      {items.map((item) => {
        switch (item.kind) {
          case "version":
            return (
              <VersionRow
                key={`v${item.v.version}`}
                v={item.v}
                picked={picked.includes(item.v.version)}
                onToggle={() => toggle(item.v.version)}
                first={item.first}
                mapTo={mapLink?.(item.v)}
              />
            );
          case "health":
            return (
              <li key={`h${item.t.at}`} className="history-health">
                <span className="history-mark" aria-hidden="true" />
                <span className="history-health-text">
                  Became <HealthBadge health={{ state: item.t.to }} />
                </span>
                <When at={item.t.at} />
              </li>
            );
          case "change":
            return <ChangeLine key={`c${item.c.id}`} c={item.c} />;
          case "gap":
            return (
              <li key={`g${item.g.from}${item.g.reason}`} className="history-gap">
                <PauseIcon size={14} />
                <span>{gapText(item.g)}</span>
              </li>
            );
          default:
            return null;
        }
      })}
    </ol>
  );
}

function VersionRow({ v, picked, onToggle, first, mapTo }) {
  const id = useId();
  const c = v.change;
  const Icon = OPS[c?.op ?? (v.deleted ? "deleted" : "created")] ?? PencilIcon;
  const summary = c ? c.summary : first ? "first seen by Opscope" : "changed";
  return (
    <li className={`history-version ${picked ? "history-picked" : ""}`}>
      <span className="history-mark history-mark-version">
        <Icon size={14} />
      </span>
      <div className="history-main">
        <div className="history-head">
          <label className="history-pick" htmlFor={id}>
            <input id={id} type="checkbox" checked={picked} onChange={onToggle} disabled={v.deleted && !c} />
            <span className="history-version-number">Version {v.version}</span>
          </label>
          <span className="history-summary">{summary}</span>
          {v.lkg && (
            <span className="history-lkg" title="The newest version that was healthy for five minutes in a row while it was current">
              last known good
            </span>
          )}
          {mapTo && !v.deleted && (
            <Link className="history-map" to={mapTo}>
              Map at this version
            </Link>
          )}
        </div>
        {c && (
          <div className="history-facts">
            <span className="history-actor" title={actorClassLabel(c.actor?.class)}>
              {actorLabel(c.actor)}
            </span>
            {(c.risk ?? []).map((tag) => (
              <span key={tag} className="history-tag">
                {tag}
              </span>
            ))}
            {c.between && (
              <span className="history-between">
                made while Opscope wasn't watching, between {shortTime(c.between.from)} and {shortTime(c.between.to)}
              </span>
            )}
          </div>
        )}
      </div>
      <When at={v.seen} />
    </li>
  );
}

// ChangeLine: a change without a version of its own: what a container
// started with, or a tag that moved to a new digest.
function ChangeLine({ c }) {
  const Icon = OPS[c.op] ?? PencilIcon;
  return (
    <li className="history-change">
      <span className="history-mark">
        <Icon size={12} />
      </span>
      <span className="history-change-text">
        {c.summary} <span className="history-actor">{actorLabel(c.actor)}</span>
      </span>
      <When at={c.seen} />
    </li>
  );
}

function When({ at }) {
  return (
    <span className="history-when" title={new Date(at).toLocaleString()}>
      {age(at)} ago
    </span>
  );
}

// timeline merges a history's versions, changes, transitions and gaps,
// newest first; at the same moment, a version comes before what followed
// from it.
export function timeline(history) {
  const items = [];
  const versions = history.versions ?? [];
  versions.forEach((v, i) => items.push({ kind: "version", at: v.seen, v, first: i === versions.length - 1 }));
  for (const c of history.changes ?? []) items.push({ kind: "change", at: c.seen, c });
  for (const t of history.transitions ?? []) items.push({ kind: "health", at: t.at, t });
  for (const g of history.gaps ?? []) items.push({ kind: "gap", at: g.to, g });
  const rank = { gap: 0, health: 1, change: 2, version: 3 };
  return items.sort((a, b) => new Date(b.at) - new Date(a.at) || rank[a.kind] - rank[b.kind]);
}

function gapText(g) {
  const span = `${shortTime(g.from)} to ${shortTime(g.to)}`;
  return (
    {
      opscope_stopped: `Opscope wasn't running from ${span}.`,
      stopped: `Opscope stopped watching this cluster from ${span}.`,
      unreachable: `The cluster couldn't be reached from ${span}.`,
      cluster_replaced: `History from before ${shortTime(g.to)} was removed: the cluster's name pointed at another cluster.`,
    }[g.reason] ?? `Opscope may have missed changes from ${span}.`
  );
}

function shortTime(t) {
  const d = new Date(t);
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
  if (d.toDateString() === new Date().toDateString()) return time;
  return `${d.toLocaleDateString([], { day: "numeric", month: "short" })} ${time}`;
}
