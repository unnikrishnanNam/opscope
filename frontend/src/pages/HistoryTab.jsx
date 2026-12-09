import { Link } from "react-router";
import { useApi } from "../api.js";
import { Callout, EmptyState } from "../components/Callout.jsx";
import HistoryTimeline from "../components/HistoryTimeline.jsx";
import { Skeleton } from "../components/Loading.jsx";
import SideBySide from "../components/SideBySide.jsx";
import { ChangesIcon } from "../components/icons.jsx";
import { age } from "../format.js";
import { detailPath } from "../sections.js";
import { historyLink, pickedVersions } from "./historyRequest.js";
import { topologyLink } from "./scrubberRequest.js";
import { GRAPH_KINDS, objectParam } from "./topologyRequest.js";
import "./HistoryTab.css";

// The kinds the Topology page can draw an object of (the time machine's
// "Map at this version").
const GRAPHED = new Set(GRAPH_KINDS.filter((k) => k !== "endpointslices"));

// HistoryTab: one object's history on its detail page (tab 5): two of its
// versions side by side, then every version with its change, its health
// alongside, and the gaps. ?compare=3,4 picks the two (the newest two by
// default); ?compare=lkg its last known good and now; ?uid= an earlier
// object that had the same name.
//
//   history   GET /history's answer, read by the page
//   params    the page's search params; setParams to change them
export default function HistoryTab({ history: h, cluster, page, namespace, name, params, setParams, search }) {
  const picked = pickedVersions(params.get("compare"), h);
  const pick = (versions) => {
    const next = new URLSearchParams(params);
    if (versions.length) next.set("compare", versions.join(","));
    else next.delete("compare");
    setParams(next, { replace: true });
  };

  if (!h.stored) {
    return (
      <EmptyState icon={ChangesIcon} title="No history">
        {h.reason ? capitalize(h.reason) + "." : ""}
      </EmptyState>
    );
  }
  if (!h.object) {
    return (
      <EmptyState icon={ChangesIcon} title="Nothing in history yet">
        Opscope keeps a version each time this object changes
        {h.historySince ? `; history began ${new Date(h.historySince).toLocaleString()}` : ""}.
      </EmptyState>
    );
  }

  const uid = params.get("uid");
  const self = detailPath(cluster.id, page.resource, namespace, name);
  return (
    <div className="history-tab">
      {!h.recording && h.reason && (
        <Callout compact tone="warning">
          {capitalize(h.reason)}.
        </Callout>
      )}
      {uid && (
        <Callout compact>
          This is the history of an earlier {name}
          {h.deleted ? `, deleted ${age(h.versions[0]?.seen)} ago` : ""}.{" "}
          <Link to={historyLink(self, search)}>Back to the one there is now</Link>
        </Callout>
      )}
      {!uid && h.predecessors?.length > 0 && (
        <p className="history-tab-note">
          {h.predecessors.map((p, i) => (
            <span key={p.uid}>
              {i > 0 && " "}
              An earlier {name} was {p.deleted ? "deleted" : "last seen"}{" "}
              <span title={new Date(p.seen).toLocaleString()}>{age(p.seen)} ago</span>:{" "}
              <Link to={historyLink(self, search, { uid: p.uid })}>its history</Link>.
            </span>
          ))}
        </p>
      )}

      <LastKnownGood h={h} cluster={cluster} search={search} />

      <Compare h={h} cluster={cluster} page={page} namespace={namespace} name={name} picked={picked} uid={uid} />

      <HistoryTimeline
        history={h}
        picked={picked}
        onPick={pick}
        mapLink={
          GRAPHED.has(page.resource)
            ? (v) => topologyLink(cluster.id, { object: objectParam(page.resource, namespace, name), at: Date.parse(v.seen) }, search)
            : undefined
        }
      />
    </div>
  );
}

// LastKnownGood: a workload's, a pod's workload's, or for a ConfigMap or
// Secret, each workload's that uses it with the keys changed since.
function LastKnownGood({ h, cluster, search }) {
  if (h.usedBy?.length) {
    return (
      <div className="history-tab-users">
        <h3 className="history-tab-heading">Used by</h3>
        <ul>
          {h.usedBy.map((u) => (
            <li key={u.workload.uid}>
              <WorkloadLink w={u.workload} cluster={cluster} search={search} compare />{" "}
              {u.lkg?.version ? (
                u.keys?.length ? (
                  <>
                    since its last known good ({age(u.lkg.seen)} ago): {keysText(u.keys)}
                  </>
                ) : (
                  <>nothing here changed since its last known good ({age(u.lkg.seen)} ago)</>
                )
              ) : (
                <>has no last known good: {u.lkg?.reason}</>
              )}
            </li>
          ))}
        </ul>
      </div>
    );
  }
  if (h.workload) {
    return (
      <p className="history-tab-note">
        A pod's last known good is its workload's:{" "}
        <WorkloadLink w={h.workload} cluster={cluster} search={search} compare label="diff vs last known good" />
        {h.lkg?.version ? `, version ${h.lkg.version}, ${age(h.lkg.seen)} ago.` : `. It has none: ${h.lkg?.reason}.`}
      </p>
    );
  }
  if (!h.lkg) return null;
  return (
    <p className="history-tab-note">
      {h.lkg.version ? (
        <>
          Last known good: version {h.lkg.version}, current from{" "}
          <span title={new Date(h.lkg.seen).toLocaleString()}>{age(h.lkg.seen)} ago</span>, the newest that was healthy for
          five minutes in a row.
        </>
      ) : (
        <>
          No last known good: {h.lkg.reason}
          {h.historySince && h.lkg.reason.endsWith("history began") ? `, ${new Date(h.historySince).toLocaleString()}` : ""}.
        </>
      )}
    </p>
  );
}

function WorkloadLink({ w, cluster, search, compare, label }) {
  const to = detailPath(cluster.id, w.resource, w.namespace, w.name);
  const text = (
    <>
      {w.kind} {w.name}
    </>
  );
  if (!to) return text;
  return (
    <>
      <Link to={to + search}>{text}</Link>
      {compare && (
        <>
          {" "}
          (<Link to={historyLink(to, search, { compare: "lkg" })}>{label ?? "diff vs last known good"}</Link>)
        </>
      )}
    </>
  );
}

// Compare: the two picked versions side by side.
function Compare({ h, cluster, page, namespace, name, picked, uid }) {
  const [from, to] = picked;
  const q = new URLSearchParams({ resource: page.resource, name });
  if (namespace) q.set("namespace", namespace);
  if (uid) q.set("uid", uid);
  if (from) q.set("from", from);
  if (to) q.set("to", to);
  const ready = picked.length === 2;
  const { data, error } = useApi(ready ? `/clusters/${cluster.id}/history/diff?${q}` : null);

  if (!ready) {
    return (
      <p className="history-tab-note">
        {h.versions.length < 2 ? "There's only one version so far: nothing to compare." : "Tick two versions below to compare them."}
      </p>
    );
  }
  const label = (n) => {
    const v = h.versions.find((x) => x.version === n);
    const parts = [`Version ${n}`];
    if (v?.lkg) parts.push("last known good");
    if (n === h.versions[0]?.version) parts.push(h.deleted ? "when deleted" : "now");
    else if (v) parts.push(`${age(v.seen)} ago`);
    return parts.join(" · ");
  };
  return (
    <section className="history-tab-compare" aria-label={`Version ${from} compared with version ${to}`}>
      {error ? (
        <Callout compact tone="error" detail={error.detail}>
          {error.message}
        </Callout>
      ) : !data ? (
        <Skeleton height={160} />
      ) : (
        <>
          <p className="history-tab-note">
            {data.fields.length === 0
              ? "Nothing Opscope records differs between these two."
              : `${data.fields.length} ${data.fields.length === 1 ? "field differs" : "fields differ"}.`}
          </p>
          <SideBySide rows={data.rows} left={label(from)} right={label(to)} />
        </>
      )}
    </section>
  );
}

function keysText(fields) {
  const verbs = { change: "changed", add: "added", remove: "removed" };
  return fields.map((f) => `${f.path.replace(/^(data|binaryData)[.[]/, "").replace(/]$/, "")} ${verbs[f.op] ?? f.op}`).join(", ");
}

function capitalize(s) {
  return s ? s[0].toUpperCase() + s.slice(1) : s;
}
