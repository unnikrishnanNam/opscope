import { useEffect, useId, useState } from "react";
import { Link } from "react-router";
import { age } from "../format.js";
import { actorClassLabel, actorLabel, withGaps } from "../pages/changesRequest.js";
import { allPages, detailPath } from "../sections.js";
import { ChevronDownIcon, ChevronRightIcon, PauseIcon, PencilIcon, PlayIcon, PlusIcon, TrashIcon } from "./icons.jsx";
import { Skeleton } from "./Loading.jsx";
import "./ChangeList.css";

// ChangeList: the Change log's rows, newest first, with the gaps in what
// Opscope saw as lines among them. A row is one change: what changed, on
// which object, who did it and what kind of change it was. It opens to
// show the diff and what the change caused (a rollout's ReplicaSet and
// pods, what containers started with).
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
  const op = OPS[row.op] ?? OPS.updated;
  const Icon = op.icon;
  const children = row.children ?? [];
  const what = children.length
    ? `Diff and ${children.length}${row.moreChildren ? "+" : ""} ${children.length === 1 ? "change" : "changes"} it caused`
    : "Diff";

  return (
    <li id={rowId(row.id)} className={`change ${highlighted ? "change-highlighted" : ""}`}>
      <span className={`change-mark change-mark-${row.op}`}>
        <Icon size={16} />
        <span className="visually-hidden">{op.label}:</span>
      </span>
      <div className="change-main">
        <div className="change-head">
          <span className="change-summary">{row.summary}</span>
          <ObjectLink r={row.resource} clusterId={clusterId} search={search} showNamespace={showNamespace} gone={row.op === "deleted"} />
        </div>
        <div className="change-facts">
          <span className="change-actor" title={actorTitle(row.actor)}>
            {actorLabel(row.actor)}
          </span>
          {(row.risk ?? []).map((tag) => (
            <span key={tag} className="change-tag">
              {tag}
            </span>
          ))}
          <When row={row} inline />
        </div>
        {(row.op === "updated" || row.op === "effective" || children.length > 0) && (
          <button type="button" className="change-toggle" aria-expanded={isOpen} aria-controls={panelId} onClick={onToggle}>
            {isOpen ? <ChevronDownIcon size={14} /> : <ChevronRightIcon size={14} />}
            {row.op === "effective"
              ? "What it started with"
              : row.op === "updated"
                ? what
                : `${children.length}${row.moreChildren ? "+" : ""} ${children.length === 1 ? "change" : "changes"} it caused`}
          </button>
        )}
        {isOpen && (
          <div id={panelId} className="change-panel">
            {(row.op === "updated" || row.op === "effective") && <Diff id={row.id} loadChange={loadChange} />}
            {children.length > 0 && (
              <ChildList
                rows={children}
                more={row.moreChildren}
                clusterId={clusterId}
                search={search}
                showNamespace={showNamespace}
              />
            )}
          </div>
        )}
      </div>
      <When row={row} />
    </li>
  );
}

// When: "12m ago", or for a change made while Opscope wasn't watching,
// "between 02:10 and 02:40".
// The time sits at the row's end, or on narrow screens (inline) with the
// actor and tags; only one shows.
function When({ row, inline = false }) {
  const className = inline ? "change-when change-when-inline" : "change-when change-when-end";
  const seen = new Date(row.seen);
  if (row.between) {
    const from = new Date(row.between.from);
    return (
      <span
        className={className}
        title={`Made while Opscope wasn't watching, between ${from.toLocaleString()} and ${new Date(row.between.to).toLocaleString()}`}
      >
        between {shortTime(from)} and {shortTime(new Date(row.between.to))}
      </span>
    );
  }
  return (
    <span className={className} title={seen.toLocaleString()}>
      {age(row.seen)} ago
    </span>
  );
}

function actorTitle(actor) {
  const lines = [actorClassLabel(actor?.class)];
  for (const e of actor?.evidence ?? []) lines.push(e);
  return lines.join("\n");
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
      <h4 className="change-children-title">What it caused</h4>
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
      {more && <p className="change-children-more">And more: show pods to list them all.</p>}
    </>
  );
}

// GapLine: a time Opscope wasn't watching, or may have missed changes.
function GapLine({ gap }) {
  const from = new Date(gap.from);
  const to = new Date(gap.to);
  const span = `${shortTime(from)} to ${shortTime(to)}`;
  const text = {
    opscope_stopped: `Opscope wasn't running from ${span}. Changes made then are shown once, when it started again.`,
    stopped: `Opscope stopped watching this cluster from ${span}. Changes made then are shown once, when it started again.`,
    unreachable: `The cluster couldn't be reached from ${span}. Changes made then are shown once, when it answered again.`,
    cluster_replaced: `This cluster's name now points at a different cluster: the history from before ${shortTime(to)} was removed.`,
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

// shortTime: "14:03" today, "5 Dec 14:03" otherwise.
function shortTime(d) {
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
  if (d.toDateString() === new Date().toDateString()) return time;
  return `${d.toLocaleDateString([], { day: "numeric", month: "short" })} ${time}`;
}

// ObjectLink: "Deployment shop/web", linked to its page when Opscope has one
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
