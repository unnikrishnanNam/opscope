import { useEffect, useId, useState } from "react";
import { Link } from "react-router";
import { age } from "../format.js";
import { actorClassLabel, actorLabel, actorName, causedSummary, changeDetail, changeVerb, passiveVerb, timeEnds, withGaps } from "../pages/changesRequest.js";
import { historyLink } from "../pages/historyRequest.js";
import { issuesLink } from "../pages/issuesRequest.js";
import { topologyLink } from "../pages/scrubberRequest.js";
import { allPages, detailPath } from "../sections.js";
import ActorIcon from "./ActorIcon.jsx";
import Button from "./Button.jsx";
import { ChevronDownIcon, ChevronRightIcon, ErrorIcon, PauseIcon, PencilIcon, PlayIcon, PlusIcon, TrashIcon, WarningIcon } from "./icons.jsx";
import { Skeleton } from "./Loading.jsx";
import "./ChangeList.css";

// ChangeList: the Change log's rows, newest first, with the gaps in what
// Opscope saw as lines among them. A row is one sentence, who did what to
// which object ("kubectl-patch changed the image of Deployment shop/web"),
// with the change's summary under it, and says when health got worse
// after it. It opens to the details: what happened next, what changed,
// what it caused (a rollout's ReplicaSet and pods), who made it, and links.
//
//   rows           from GET /changes (see docs/api.md)
//   gaps           the gaps in the rows' span
//   clusterId      for links to the objects' pages
//   search         the query string links keep (the namespace)
//   showNamespace  name each object's namespace (across namespaces)
//   open           the ID of a row to open and scroll to (?change=)
//   loadChange     (id) => Promise of one change with its diff

const OPS = {
  created: { icon: PlusIcon, label: "Created" },
  updated: { icon: PencilIcon, label: "Changed" },
  deleted: { icon: TrashIcon, label: "Deleted" },
  effective: { icon: PlayIcon, label: "Started" },
};

// Kinds that have a last known good to compare with.
const WORKLOADS = new Set(["deployments", "statefulsets", "daemonsets"]);

export default function ChangeList({ rows, gaps = [], clusterId, search = "", showNamespace = false, open, loadChange }) {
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
    <ul className="change-list">
      {withGaps(rows, gaps).map((item) =>
        item.kind === "gap" ? (
          <GapLine key={`gap-${item.gap.from}-${item.gap.reason}-${item.gap.resource ?? ""}`} gap={item.gap} />
        ) : (
          <ChangeRow
            key={item.row.id}
            row={item.row}
            clusterId={clusterId}
            search={search}
            showNamespace={showNamespace}
            isOpen={opened.has(item.row.id)}
            onToggle={() => toggle(item.row.id)}
            highlighted={item.row.id === open}
            loadChange={loadChange}
          />
        ),
      )}
    </ul>
  );
}

const rowId = (id) => `change-${id}`;

function ChangeRow({ row, clusterId, search, showNamespace, isOpen, onToggle, highlighted, loadChange }) {
  const panelId = useId();
  const who = actorName(row.actor);
  const detail = changeDetail(row);
  const r = row.resource;
  const object = (
    <>
      <span className="change-kind">{r.kind}</span>{" "}
      <span className="change-name">
        {showNamespace && r.namespace && <span className="change-namespace">{r.namespace}/</span>}
        {r.name}
      </span>
    </>
  );

  return (
    <li id={rowId(row.id)} className={["change", isOpen && "change-open", highlighted && "change-highlighted"].filter(Boolean).join(" ")}>
      <button type="button" className="change-row" aria-expanded={isOpen} aria-controls={panelId} onClick={onToggle}>
        <ActorIcon cls={row.actor?.class} size={20} />
        <span className="change-text">
          <span className="change-sentence">
            {who ? (
              <>
                <span className="change-who">{who}</span> {changeVerb(row)} {object}
              </>
            ) : (
              <>
                {object} {passiveVerb(row)}
              </>
            )}
          </span>
          {detail && <span className="change-detail">{detail}</span>}
        </span>
        <span className="change-side">
          {row.after && <AfterBadge after={row.after} />}
          <When row={row} />
          {isOpen ? <ChevronDownIcon size={16} className="change-chevron" /> : <ChevronRightIcon size={16} className="change-chevron" />}
        </span>
      </button>
      {isOpen && (
        <div id={panelId} className="change-details">
          <ChangeDetails row={row} clusterId={clusterId} search={search} showNamespace={showNamespace} loadChange={loadChange} />
        </div>
      )}
    </li>
  );
}

// AfterBadge: "Failing after this", on the row, never by colour alone.
function AfterBadge({ after }) {
  const failing = after.to === "failing";
  const Icon = failing ? ErrorIcon : WarningIcon;
  return (
    <span className={`change-after change-after-${failing ? "bad" : "warn"}`}>
      <Icon size={14} />
      {failing ? "Failing" : "Degraded"} after this
    </span>
  );
}

// When: "12m ago", or for a change made while Opscope wasn't watching,
// "between 02:10 and 02:40".
function When({ row }) {
  if (row.between) {
    const from = new Date(row.between.from);
    const to = new Date(row.between.to);
    return (
      <span className="change-when" title={`Made while Opscope wasn't watching, between ${from.toLocaleString()} and ${to.toLocaleString()}`}>
        between {timeEnds(from, to).join(" and ")}
      </span>
    );
  }
  return (
    <span className="change-when" title={new Date(row.seen).toLocaleString()}>
      {age(row.seen)} ago
    </span>
  );
}

// ChangeDetails: an opened row. What happened next comes first: it's why
// people open a change.
function ChangeDetails({ row, clusterId, search, showNamespace, loadChange }) {
  const [showCaused, setShowCaused] = useState(false);
  const r = row.resource;
  const children = row.children ?? [];
  const gone = row.op === "deleted";
  const page = !gone && detailPath(clusterId, r.resource, r.namespace, r.name);
  const kindLabel = allPages.find((p) => p.resource === r.resource)?.label;
  const hasDiff = row.op === "updated" || row.op === "effective";

  return (
    <>
      {row.after && <AfterNote row={row} clusterId={clusterId} search={search} />}

      {(hasDiff || children.length > 0) && (
        <div className="change-sections">
          {hasDiff && (
            <section className="change-section">
              <h4 className="change-section-title">{row.op === "effective" ? "What it started with" : "What changed"}</h4>
              <Diff id={row.id} loadChange={loadChange} />
            </section>
          )}
          {children.length > 0 && (
            <section className="change-section">
              <h4 className="change-section-title">What it caused</h4>
              <p className="change-caused">
                {causedSummary(children) || `${children.length} changes`}
                {row.moreChildren && ", and more"}.
              </p>
              <button type="button" className="change-more" aria-expanded={showCaused} onClick={() => setShowCaused((s) => !s)}>
                {showCaused ? "Hide them" : `Show all ${children.length}${row.moreChildren ? "+" : ""}`}
              </button>
              {showCaused && <ChildList rows={children} more={row.moreChildren} clusterId={clusterId} search={search} showNamespace={showNamespace} />}
            </section>
          )}
        </div>
      )}

      <p className="change-by">
        <ActorIcon cls={row.actor?.class} size={14} decorative />
        <span>
          {row.actor?.managers?.length ? (
            <>
              <span className="change-by-who">{actorLabel(row.actor)}</span>,{" "}
              {row.actor.class === "unknown" ? "kind of actor not known" : actorClassLabel(row.actor.class).toLowerCase()}
            </>
          ) : (
            "Who made it isn't known"
          )}
          {row.actor?.evidence?.[0] && <span className="change-by-evidence">: {row.actor.evidence[0]}</span>}. Seen{" "}
          {new Date(row.seen).toLocaleString()}.
        </span>
      </p>

      {(page || r.namespace) && (
        <div className="change-actions">
          {page && WORKLOADS.has(r.resource) && (
            <Button size="sm" variant="primary" to={historyLink(page, search, { compare: "lkg" })}>
              Diff vs last known good
            </Button>
          )}
          {page && (
            <Button size="sm" to={historyLink(page, search)}>
              History
            </Button>
          )}
          {page && (
            <Button size="sm" to={page + search}>
              Open {r.kind}
            </Button>
          )}
          {r.namespace && (
            <Button size="sm" to={beforeAndAfter(row, clusterId, search)}>
              Compare before and after
            </Button>
          )}
        </div>
      )}
      {!page && gone && kindLabel && <p className="change-gone">This {r.kind} is gone, so there's no page to open.</p>}
    </>
  );
}

// AfterNote: how the object's health got worse after the change, with the
// issue that made it so.
function AfterNote({ row, clusterId, search }) {
  const { after } = row;
  const failing = after.to === "failing";
  const Icon = failing ? ErrorIcon : WarningIcon;
  const s = after.signal;
  const own = s && s.resource.uid === row.resource.uid;
  return (
    <div className={`change-next change-next-${failing ? "bad" : "warn"}`}>
      <Icon size={16} />
      <p>
        <strong>
          {failing ? "Failing" : "Degraded"} {duration(new Date(after.at) - new Date(row.seen))} after this change.
        </strong>{" "}
        {s?.message && (
          <>
            {!own && `${s.resource.kind} ${s.resource.name}: `}
            {s.message}.{" "}
          </>
        )}
        {s?.resolved && <>It cleared {age(s.resolved)} ago. </>}
        {s && (
          <Link to={issuesLink(clusterId, { signal: s.id, tab: s.resolved ? "resolved" : undefined }, search)}>
            {s.resolved ? "See the issue" : "Open the issue"}
          </Link>
        )}
      </p>
    </div>
  );
}

// duration: "41 s", "3 min".
function duration(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s} s`;
  return `${Math.round(s / 60)} min`;
}

// Diff loads one change's diff when its row opens.
function Diff({ id, loadChange }) {
  const [state, setState] = useState({ change: null, error: null });
  useEffect(() => {
    let cancelled = false;
    loadChange?.(id).then(
      (change) => !cancelled && setState({ change, error: null }),
      (error) => !cancelled && setState({ change: null, error }),
    );
    return () => {
      cancelled = true;
    };
  }, [id, loadChange]);
  if (state.error) return <p className="change-diff-error">Couldn't load the diff: {state.error.message}</p>;
  if (!state.change) return <Skeleton height={48} />;
  return <DiffFields fields={state.change.diff ?? []} />;
}

// DiffFields: each changed field, its path and what it was and became. A
// ConfigMap's or Secret's values are never kept, so their keys say only
// that they changed.
export function DiffFields({ fields }) {
  if (fields.length === 0) return <p className="change-diff-empty">No fields: the object as a whole was created or deleted.</p>;
  return (
    <dl className="change-diff">
      {fields.map((f) => (
        <div key={f.path} className="change-field">
          <dt className="change-path">{f.path}</dt>
          <dd className="change-values">
            <FieldValues field={f} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

function FieldValues({ field: f }) {
  const kept = f.old !== undefined || f.new !== undefined;
  if (!kept) {
    return <span className="change-op">{{ add: "added", remove: "removed", change: "changed" }[f.op]} (value not kept)</span>;
  }
  if (f.op === "add") return <Value v={f.new} tone="new" />;
  if (f.op === "remove") return <Value v={f.old} tone="old" />;
  return (
    <>
      <Value v={f.old} tone="old" />
      <span className="change-arrow" aria-label="became">
        →
      </span>
      <Value v={f.new} tone="new" />
    </>
  );
}

function Value({ v, tone }) {
  const text = typeof v === "string" ? v : JSON.stringify(v);
  return (
    <code className={`change-value change-value-${tone}`}>
      <span className="visually-hidden">{tone === "old" ? "was " : "now "}</span>
      {text}
    </code>
  );
}

// ChildList: what a change caused, oldest first.
function ChildList({ rows, more, clusterId, search, showNamespace }) {
  return (
    <>
      <ul className="change-children">
        {rows.map((c) => {
          const Icon = (OPS[c.op] ?? OPS.updated).icon;
          return (
            <li key={c.id} className="change-child">
              <Icon size={14} className={`change-mark-${c.op}`} />
              <span className="change-child-what">
                <ObjectLink r={c.resource} clusterId={clusterId} search={search} showNamespace={showNamespace} gone={c.op === "deleted"} />{" "}
                <span className="change-child-summary">{c.summary}</span>
              </span>
              <span className="change-child-when" title={new Date(c.seen).toLocaleString()}>
                {age(c.seen)} ago
              </span>
            </li>
          );
        })}
      </ul>
      {more && <p className="change-children-more">And more: turn on "Pods, ReplicaSets and Jobs" in the filters to list them all.</p>}
    </>
  );
}

// GapLine: a time Opscope wasn't watching, or may have missed changes.
function GapLine({ gap }) {
  const from = new Date(gap.from);
  const to = new Date(gap.to);
  const [a, b] = timeEnds(from, to);
  const span = `${a} to ${b}`;
  const text = {
    opscope_stopped: `Opscope wasn't running from ${span}. Changes made then are shown once, when it started again.`,
    stopped: `Opscope stopped watching this cluster from ${span}. Changes made then are shown once, when it started again.`,
    unreachable: `The cluster couldn't be reached from ${span}. Changes made then are shown once, when it answered again.`,
    cluster_replaced: `This cluster's name now points at a different cluster: the history from before ${timeEnds(to, to)[0]} was removed.`,
  }[gap.reason] ?? `Opscope may have missed changes${gap.resource ? ` to ${kindName(gap.resource)}` : ""} from ${span}. Each object's changes then are shown as one.`;
  return (
    <li className="change-gap" title={`${from.toLocaleString()} to ${to.toLocaleString()}`}>
      <PauseIcon size={14} />
      <span>{text}</span>
    </li>
  );
}

// kindName: "pods" → "Pods", as the sidebar says it.
function kindName(resource) {
  return allPages.find((p) => p.resource === resource)?.label ?? resource;
}


// ObjectLink: "Pod shop/web-1", linked to its page when Opscope has one
// and the object isn't gone.
function ObjectLink({ r, clusterId, search, showNamespace, gone = false }) {
  const link = !gone && detailPath(clusterId, r.resource, r.namespace, r.name);
  const name = (
    <>
      {showNamespace && r.namespace && <span className="change-namespace">{r.namespace}/</span>}
      {r.name}
    </>
  );
  return (
    <span className="change-ref">
      <span className="change-kind">{r.kind}</span> {link ? <Link to={link + search}>{name}</Link> : name}
    </span>
  );
}

// beforeAndAfter is the namespace's map compared from just before a change
// to the moment it was seen: what it changed, on the map (the time
// machine). One made while Opscope wasn't watching is compared from the
// start of that gap.
function beforeAndAfter(row, clusterId, search) {
  const seen = Date.parse(row.seen);
  const from = row.between ? Date.parse(row.between.from) : seen - 1;
  return topologyLink(clusterId, { namespace: row.resource.namespace, from, at: seen }, search);
}
