import { useEffect, useId, useState } from "react";
import { Link } from "react-router";
import { age } from "../format.js";
import { historyLink } from "../pages/historyRequest.js";
import { topologyLink } from "../pages/scrubberRequest.js";
import { objectParam } from "../pages/topologyRequest.js";
import { detailPath } from "../sections.js";
import Evidence from "./Evidence.jsx";
import { ChevronDownIcon, ChevronRightIcon, ErrorIcon, InfoIcon, SuccessIcon, WarningIcon } from "./icons.jsx";
import "./IssueList.css";

// IssueList: the Issues feed's rows. Each row is one signal, or one type of
// signal on several pods of one workload ("Crash loop · 3 pods of
// Deployment web"). A row opens to show what it was read from, or each pod.
//
//   groups         from GET /issues (see docs/api.md)
//   clusterId      for links to the objects' pages
//   search         the query string links keep (the namespace)
//   showNamespace  name each object's namespace (across namespaces)
//   open           the ID of a row to open and scroll to (?signal=)
//   hideObject     leave out each row's object, on that object's own page
//   stored         history is kept: open rows on a workload, or its pods,
//                  link to "Diff vs last known good"

export const SEVERITY = {
  critical: { icon: ErrorIcon, label: "Critical", tone: "bad" },
  warning: { icon: WarningIcon, label: "Warning", tone: "warn" },
  info: { icon: InfoIcon, label: "Info", tone: "info" },
};

export default function IssueList({ groups, clusterId, search = "", showNamespace = false, open, hideObject = false, stored = false }) {
  const [opened, setOpened] = useState(() => new Set(open ? [open] : []));
  useEffect(() => {
    if (!open) return;
    setOpened((s) => new Set(s).add(open));
    document.getElementById(rowId(open))?.scrollIntoView({ block: "center" });
  }, [open]);
  const toggle = (id) =>
    setOpened((s) => {
      const next = new Set(s);
      next.has(id) ? next.delete(id) : next.add(id);
      return next;
    });

  return (
    <ul className="issue-list">
      {groups.map((g) => (
        <IssueRow
          key={g.id}
          group={g}
          clusterId={clusterId}
          search={search}
          showNamespace={showNamespace}
          isOpen={opened.has(g.id)}
          onToggle={() => toggle(g.id)}
          highlighted={g.id === open}
          hideObject={hideObject}
          stored={stored}
        />
      ))}
    </ul>
  );
}

const rowId = (id) => `issue-${id.replaceAll(":", "-")}`;

// asGroups makes each signal a row of its own, for a list of one object's
// signals (GET /health), worst first.
export function asGroups(signals) {
  const rank = { critical: 3, warning: 2, info: 1 };
  return [...signals]
    .sort((a, b) => (rank[b.severity] ?? 0) - (rank[a.severity] ?? 0) || (a.firstSeen < b.firstSeen ? 1 : -1))
    .map((s) => ({
      id: s.id,
      type: s.type,
      title: s.title,
      severity: s.severity,
      state: s.state === "resolved" ? "resolved" : "open",
      firstSeen: s.firstSeen,
      lastSeen: s.lastSeen,
      signals: [s],
    }));
}

function IssueRow({ group: g, clusterId, search, showNamespace, isOpen, onToggle, highlighted, hideObject, stored }) {
  const panelId = useId();
  const sev = SEVERITY[g.severity] ?? SEVERITY.info;
  const one = g.signals.length === 1 ? g.signals[0] : null;
  const resolved = g.state === "resolved";
  const Icon = resolved ? SuccessIcon : sev.icon;
  const stale = g.signals.some((s) => s.stale);
  const resolving = !resolved && g.signals.every((s) => s.state === "resolving");
  const evidenceCount = one ? one.evidence.length : g.signals.length;

  return (
    <li id={rowId(g.id)} className={`issue ${resolved ? "issue-resolved" : ""} ${highlighted ? "issue-highlighted" : ""}`}>
      <span className={`issue-mark issue-mark-${sev.tone}`}>
        <Icon size={16} />
        <span className="visually-hidden">{resolved ? `Resolved, was ${sev.label.toLowerCase()}:` : `${sev.label}:`}</span>
      </span>
      <div className="issue-main">
        <div className="issue-head">
          <span className="issue-title">{g.title}</span>
          {!hideObject && (
          <span className="issue-object">
            {one ? (
              <ObjectLink r={one.resource} clusterId={clusterId} search={search} showNamespace={showNamespace} />
            ) : (
              <>
                {g.signals.length} pods of{" "}
                <ObjectLink r={g.owner} clusterId={clusterId} search={search} showNamespace={showNamespace} />
              </>
            )}
          </span>
          )}
          {resolving && <span className="issue-tag">going away</span>}
          {stale && (
            <span className="issue-tag" title="Opscope missed some changes to it and hasn't read it again yet">
              not checked since a gap
            </span>
          )}
        </div>
        <p className="issue-message">{one ? one.message : g.signals[0].message}</p>
        {stored && !resolved && <LastKnownGoodLink g={g} clusterId={clusterId} search={search} />}
        {stored && <MapWhenOpened g={g} one={one} clusterId={clusterId} search={search} />}
        <button type="button" className="issue-toggle" aria-expanded={isOpen} aria-controls={panelId} onClick={onToggle}>
          {isOpen ? <ChevronDownIcon size={14} /> : <ChevronRightIcon size={14} />}
          {one ? `Read from (${evidenceCount})` : `Each pod (${evidenceCount})`}
        </button>
        {isOpen && (
          <div id={panelId} className="issue-panel">
            {one ? (
              <Evidence evidence={one.evidence} object={one.resource} clusterId={clusterId} search={search} />
            ) : (
              <ul className="issue-pods">
                {g.signals.map((s) => (
                  <li key={s.id}>
                    <div className="issue-pod-head">
                      <ObjectLink r={s.resource} clusterId={clusterId} search={search} />
                      <span className="issue-pod-message">{s.message}</span>
                    </div>
                    <Evidence evidence={s.evidence} object={s.resource} clusterId={clusterId} search={search} />
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </div>
      <div className="issue-meta">
        {resolved ? (
          whileStopped(g.signals) ? (
            // It went away while Opscope wasn't running: somewhere in between.
            <span
              title={`Resolved between ${new Date(earliestFrom(g.signals)).toLocaleString()} and ${new Date(latest(g.signals)).toLocaleString()}`}
            >
              resolved while Opscope was stopped
            </span>
          ) : (
            <span title={new Date(latest(g.signals)).toLocaleString()}>resolved {age(latest(g.signals))} ago</span>
          )
        ) : (
          // Unknown when it was worked out on request, with no history.
          g.firstSeen && <span title={`Since ${new Date(g.firstSeen).toLocaleString()}`}>for {age(g.firstSeen)}</span>
        )}
        {one && one.count > 1 && <span className="issue-count">{one.count.toLocaleString()}×</span>}
      </div>
    </li>
  );
}

// LastKnownGoodLink: on an open issue with a workload (its own, or its
// pods'), "Diff vs last known good" opens that workload's History tab with
// its last known good beside now.
const WORKLOADS = ["deployments", "statefulsets", "daemonsets"];
function LastKnownGoodLink({ g, clusterId, search }) {
  const r = g.signals[0].resource;
  const w = WORKLOADS.includes(r.resource) ? r : (g.owner ?? g.signals[0].owner);
  if (!w || !WORKLOADS.includes(w.resource)) return null;
  const to = detailPath(clusterId, w.resource, w.namespace, w.name);
  if (!to) return null;
  return (
    <Link className="issue-lkg" to={historyLink(to, search, { compare: "lkg" })}>
      Diff {w.kind} {w.name} vs its last known good
    </Link>
  );
}

// MapWhenOpened: the Topology page around the object, or the pods'
// workload, at the moment the issue opened (the time machine).
function MapWhenOpened({ g, one, clusterId, search }) {
  const r = one ? one.resource : g.owner;
  if (!r?.resource || !r.name) return null;
  const opened = Math.min(...g.signals.map((s) => Date.parse(s.firstSeen)).filter(Number.isFinite));
  if (!Number.isFinite(opened)) return null;
  return (
    <Link className="issue-map" to={topologyLink(clusterId, { object: objectParam(r.resource, r.namespace, r.name), at: opened }, search)}>
      Map when this opened
    </Link>
  );
}

// latest is when the last of a group's signals resolved.
function latest(signals) {
  return signals.map((s) => s.resolved).sort().at(-1);
}

// whileStopped: every signal in the group went away while Opscope wasn't
// running, so all that's known is a span (resolvedFrom to resolved).
function whileStopped(signals) {
  return signals.every((s) => s.resolvedFrom);
}

function earliestFrom(signals) {
  return signals.map((s) => s.resolvedFrom).sort()[0];
}

// ObjectLink: "Deployment web", linked to its page when Opscope has one.
function ObjectLink({ r, clusterId, search, showNamespace }) {
  const link = detailPath(clusterId, r.resource, r.namespace, r.name);
  const name = (
    <>
      {showNamespace && r.namespace && <span className="issue-namespace">{r.namespace}/</span>}
      {r.name}
    </>
  );
  return (
    <span className="issue-ref">
      <span className="issue-kind">{r.kind}</span> {link ? <Link to={link + search}>{name}</Link> : name}
    </span>
  );
}
