import { useCallback, useEffect, useId, useState } from "react";
import { useLocation, useOutletContext, useSearchParams } from "react-router";
import { api, useApi } from "../api.js";
import Button from "../components/Button.jsx";
import { Callout, EmptyState } from "../components/Callout.jsx";
import ChangeList from "../components/ChangeList.jsx";
import ChangesChart from "../components/ChangesChart.jsx";
import { SearchInput, Select } from "../components/Field.jsx";
import { Skeleton } from "../components/Loading.jsx";
import { PageHeader } from "../components/PageHeader.jsx";
import { SegmentedControl, Switch } from "../components/Toggle.jsx";
import { ChangesIcon, CloseIcon, FilterIcon } from "../components/icons.jsx";
import { singular } from "../format.js";
import { allPages, nsQuery } from "../sections.js";
import { ACTORS, RANGES, TAGS, changesPath, changesRequest, merged, timelinePath, withChangesFilter } from "./changesRequest.js";
import "./Changes.css";

// Without live updates (see live.js).
const REFRESH_MS = 10_000;

// The kinds the Change log records: every kind with a page, but Events and
// EndpointSlices.
const KINDS = allPages
  .filter((p) => p.resource && p.resource !== "endpointslices")
  .map((p) => ({ value: p.resource, label: singular(p.label) }))
  .sort((a, b) => a.label.localeCompare(b.label));

// What the chart says of each range.
const RANGE_WORDS = { "1h": "in the last hour", "24h": "in the last 24 hours", "7d": "in the last 7 days", all: "since history began" };

// The Changes page: a chart of when things changed and broke, then what
// changed, newest first, a row a sentence that opens to its details. A
// rollout is one row. Filters live in the URL (changesRequest.js) and are
// applied on the server; older changes load a page at a time.
export default function Changes({ page }) {
  const { cluster, reachable } = useOutletContext();
  const [params, setParams] = useSearchParams();
  const search = nsQuery(useLocation().search);
  const r = changesRequest(params);
  const path = reachable ? changesPath(cluster.id, r) : null;
  const { data, error } = useApi(path, { refreshMs: REFRESH_MS, live: "changes" });
  const { data: timeline } = useApi(reachable ? timelinePath(cluster.id, r) : null, { refreshMs: REFRESH_MS, live: "changes" });

  // Older pages, loaded on request; a new filter starts again.
  const [older, setOlder] = useState({ path, rows: [], gaps: [], next: null, loading: false, error: null });
  useEffect(() => setOlder({ path, rows: [], gaps: [], next: null, loading: false, error: null }), [path]);
  const next = older.path === path && older.next !== null ? older.next : data?.next;
  const loadOlder = async () => {
    setOlder((o) => ({ ...o, loading: true, error: null }));
    try {
      const more = await api(changesPath(cluster.id, r, next));
      setOlder((o) =>
        o.path !== path ? o : { path, rows: [...o.rows, ...more.rows], gaps: [...o.gaps, ...more.gaps], next: more.next ?? "", loading: false, error: null },
      );
    } catch (err) {
      setOlder((o) => ({ ...o, loading: false, error: err }));
    }
  };

  const rows = data ? merged(data.rows, older.path === path ? older.rows : []) : [];
  const gaps = data ? uniqueGaps([...data.gaps, ...(older.path === path ? older.gaps : [])]) : [];
  const loadChange = useCallback((id) => api(`/clusters/${encodeURIComponent(cluster.id)}/changes/${encodeURIComponent(id)}`), [cluster.id]);

  const set = (name, value) => setParams(withChangesFilter(params, name, value), { replace: true });
  const filtering = r.kind || r.actor || r.risk || r.q;

  return (
    <section className="changes-page">
      <PageHeader title={page.label} description={page.about} />

      {data && <About data={data} />}

      {data && !data.stored ? (
        <EmptyState icon={ChangesIcon} title="No history to show">
          {data.reason ? `${capitalize(data.reason)}.` : ""} Opscope keeps history in its data folder; see the deployment
          docs, "Storage".
        </EmptyState>
      ) : (
        <>
          {timeline?.stored && <ChangesChart timeline={timeline} range={RANGE_WORDS[r.range]} />}
          {!timeline && !error && <Skeleton height={168} />}

          <Toolbar r={r} params={params} setParams={setParams} set={set} />

          {error && !data ? (
            <Callout tone="error" title="Couldn't load the changes" detail={error.detail}>
              {error.message}
            </Callout>
          ) : !data ? (
            <Skeleton height={240} />
          ) : rows.length === 0 ? (
            <Nothing r={r} filtering={filtering} gaps={gaps} />
          ) : (
            <>
              <ChangeList
                rows={rows}
                gaps={gaps}
                clusterId={cluster.id}
                search={search}
                showNamespace={!r.namespace}
                open={r.change || undefined}
                loadChange={loadChange}
              />
              {older.error && (
                <Callout tone="error" compact title="Couldn't load older changes">
                  {older.error.message}
                </Callout>
              )}
              {next && (
                <div className="changes-more">
                  <Button size="sm" onClick={loadOlder} disabled={older.loading}>
                    {older.loading ? "Loading…" : "Load older changes"}
                  </Button>
                </div>
              )}
            </>
          )}
        </>
      )}
    </section>
  );
}

// The filters a Filters button opens, with what each says when set.
const FILTERS = [
  { name: "kind", label: "Kind", all: "All kinds", options: KINDS },
  { name: "actor", label: "By", all: "Anyone", options: ACTORS },
  { name: "risk", label: "Tag", all: "All tags", options: TAGS },
];

// Toolbar: a search, the Filters button and what's filtered on, and the
// range. The search waits for a pause in typing before it asks again.
function Toolbar({ r, params, setParams, set }) {
  const [text, setText] = useState(r.q);
  const [open, setOpen] = useState(false);
  const panelId = useId();
  useEffect(() => setText(r.q), [r.q]);
  useEffect(() => {
    if (text.trim() === r.q) return;
    const t = setTimeout(() => set("q", text.trim()), 300);
    return () => clearTimeout(t);
  }, [text]); // eslint-disable-line react-hooks/exhaustive-deps

  const active = FILTERS.filter((f) => r[f.name]);
  const count = active.length + (r.pods ? 1 : 0);
  const clear = () => {
    let p = params;
    for (const f of ["kind", "actor", "risk", "pods"]) p = withChangesFilter(p, f, "");
    setParams(p, { replace: true });
  };

  return (
    <div className="changes-toolbar">
      <div className="changes-toolbar-row">
        <SearchInput className="changes-search" value={text} onChange={setText} label="Search the changes" placeholder="Search: a name, an image, helm…" />
        <Button icon={FilterIcon} aria-expanded={open} aria-controls={panelId} onClick={() => setOpen((o) => !o)}>
          Filters{count > 0 && <span className="changes-filter-count">{count}</span>}
        </Button>
        {!open &&
          active.map((f) => (
            <span key={f.name} className="changes-chip">
              {f.label}: {f.options.find((o) => o.value === r[f.name])?.label ?? r[f.name]}
              <button type="button" aria-label={`Clear ${f.label}`} onClick={() => set(f.name, "")}>
                <CloseIcon size={12} />
              </button>
            </span>
          ))}
        {!open && r.pods && (
          <span className="changes-chip">
            With pods and ReplicaSets
            <button type="button" aria-label="Clear: with pods and ReplicaSets" onClick={() => set("pods", "")}>
              <CloseIcon size={12} />
            </button>
          </span>
        )}
        <div className="changes-range">
          <SegmentedControl label="Time range" size="sm" value={r.range} onChange={(v) => set("range", v === "24h" ? "" : v)} options={RANGES} />
        </div>
      </div>
      {open && (
        <div id={panelId} className="changes-filters">
          {FILTERS.map((f) => (
            <FilterSelect key={f.name} label={f.label} value={r[f.name]} all={f.all} options={f.options} onChange={(v) => set(f.name, v)} />
          ))}
          <Switch
            checked={r.pods}
            onChange={(on) => set("pods", on ? "1" : "")}
            title="Also list the changes to objects others make, as rows of their own: a rollout's pods and ReplicaSets, a CronJob's Jobs. They're always under the change that caused them."
          >
            Pods, ReplicaSets and Jobs as rows
          </Switch>
          {count > 0 && (
            <Button size="sm" variant="quiet" onClick={clear}>
              Clear filters
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

// About says how far back history goes, whether changes are being
// recorded, and which kinds' changes Opscope can't see.
function About({ data }) {
  const partial = data.partial ?? [];
  return (
    <div className="changes-about">
      {data.stored && data.historySince && (
        <p className="changes-since">
          History since {new Date(data.historySince).toLocaleString()}.{" "}
          {data.recording ? "New changes show here within a few seconds." : ""}
        </p>
      )}
      {data.stored && !data.recording && data.reason && (
        <Callout compact tone="warning">
          {capitalize(data.reason)}.
        </Callout>
      )}
      {partial.length > 0 && (
        <Callout compact tone="warning">
          Opscope can't read {kindList(partial)}, so changes to {partial.length === 1 ? "them" : "those"} aren't recorded.
        </Callout>
      )}
    </div>
  );
}

function Nothing({ r, filtering, gaps }) {
  const where = r.namespace ? ` in ${r.namespace}` : "";
  const when = { "1h": " in the last hour", "24h": " in the last 24 hours", "7d": " in the last 7 days", all: "" }[r.range];
  return (
    <EmptyState icon={ChangesIcon} title={`Nothing changed${where}${when}${filtering ? " that matches these filters" : ""}`}>
      {filtering ? "Clear the search and filters, or pick a longer range." : r.range !== "all" ? "Pick a longer range." : "Changes show here as they happen."}
      {gaps.length > 0 && " Opscope wasn't watching for some of that time."}
    </EmptyState>
  );
}

// FilterSelect: a labelled native select with an "All" choice.
function FilterSelect({ label, value, all, options, onChange }) {
  return (
    <label className="changes-filter">
      <span className="changes-filter-label">{label}</span>
      <Select size="sm" value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">{all}</option>
        {options.map((o) => (
          <option key={o.value} value={o.value} title={o.about}>
            {o.label}
          </option>
        ))}
      </Select>
    </label>
  );
}

function uniqueGaps(gaps) {
  const seen = new Set();
  return gaps.filter((g) => {
    const key = `${g.from}|${g.to}|${g.reason}|${g.resource ?? ""}`;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

// kindList: "Secrets", "Secrets and Pods", "Secrets, Pods and 3 more".
function kindList(partial) {
  const names = partial.map((p) => allPages.find((x) => x.resource === p.resource)?.label ?? p.resource);
  if (names.length <= 2) return names.join(" and ");
  if (names.length <= 4) return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
  return `${names.slice(0, 3).join(", ")} and ${names.length - 3} more`;
}

function capitalize(s) {
  return s ? s[0].toUpperCase() + s.slice(1) : s;
}
