import { Link, useLocation, useOutletContext, useParams, useSearchParams } from "react-router";
import Button from "../components/Button.jsx";
import { useApi } from "../api.js";
import { useCommands } from "../commands/registry.jsx";
import { age, size } from "../format.js";
import { detailPath, nsQuery } from "../sections.js";
import { Callout } from "../components/Callout.jsx";
import { Card, Section } from "../components/Card.jsx";
import CodeBlock from "../components/CodeBlock.jsx";
import { SimpleTable } from "../components/DataTable.jsx";
import EventList from "../components/EventList.jsx";
import { Fact, FactGrid, KeyValueList } from "../components/Facts.jsx";
import { Skeleton, SkeletonText } from "../components/Loading.jsx";
import LogViewer from "../components/LogViewer.jsx";
import { PageHeader } from "../components/PageHeader.jsx";
import SecretKeys from "../components/SecretKeys.jsx";
import StatusBadge from "../components/StatusBadge.jsx";
import HealthBadge from "../components/HealthBadge.jsx";
import IssueList, { asGroups } from "../components/IssueList.jsx";
import { Tag } from "../components/Tag.jsx";
import { UsageBar, VolumeUsageNote } from "../components/Usage.jsx";
import Tabs from "../components/Tabs.jsx";
import { UNMEASURED_TEXT, USAGE_OFF, VOLUME_USAGE_NOTES, inodesText, spaceText, usageByClaim } from "../volumeUsage.js";
import { detailCommands } from "./detailCommands.js";
import HistoryTab from "./HistoryTab.jsx";
import { historyLink, lastChangeText } from "./historyRequest.js";
import "./ResourceDetail.css";

const REFRESH_MS = 10_000;
// The kubelet measures volumes about once a minute, and Opscope keeps its
// answer for 30 seconds.
const VOLUME_USAGE_REFRESH_MS = 30_000;

// The page for one object, e.g. /c/lab/workloads/pods/web/api-1.
// The backend decides which sections apply; this page shows whichever are
// filled in. The open tab is kept in the URL as ?tab=yaml, so links can point at it.
export default function ResourceDetail({ page }) {
  const { cluster, reachable } = useOutletContext();
  const { namespace = "", name } = useParams(); // no :namespace for cluster-wide kinds
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = searchParams.get("tab") ?? "summary";

  const parts = page.clusterScoped ? [name] : [namespace, name];
  const path = reachable ? `/clusters/${cluster.id}/${page.resource}/${parts.map(encodeURIComponent).join("/")}` : null;
  const { data: d, error } = useApi(path, { refreshMs: REFRESH_MS });
  // Its health and signals, from the Signal engine: live, as the Issues page is.
  const healthQuery = new URLSearchParams({ resource: page.resource, name });
  if (!page.clusterScoped) healthQuery.set("namespace", namespace);
  const health = useApi(reachable ? `/clusters/${cluster.id}/health?${healthQuery}` : null, {
    refreshMs: REFRESH_MS,
    live: "issues",
  });
  const openSignals = (health.data?.signals ?? []).filter((s) => s.state !== "resolved");
  // Its history: versions, who changed it last, its last known good. Read
  // again when the ledger writes a change (live "changes").
  const historyQuery = new URLSearchParams(healthQuery);
  if (searchParams.get("uid")) historyQuery.set("uid", searchParams.get("uid"));
  const history = useApi(reachable ? `/clusters/${cluster.id}/history?${historyQuery}` : null, {
    refreshMs: REFRESH_MS,
    live: "changes",
  });

  function openTab(next) {
    const params = new URLSearchParams(searchParams);
    if (next === "summary") params.delete("tab");
    else params.set("tab", next);
    setSearchParams(params);
  }

  // Number keys open the tabs (see the shortcuts help).
  const tabs = [
    { value: "summary", label: "Summary", shortcut: "1" },
    { value: "yaml", label: "YAML", shortcut: "2" },
    { value: "events", label: "Events", count: d?.events.length, shortcut: "3" },
  ];
  if (page.resource === "pods") tabs.push({ value: "logs", label: "Logs", shortcut: "4" });
  // History keeps 5 on every page, so each tab has one key everywhere.
  tabs.push({ value: "history", label: "History", shortcut: "5" });

  const status = d?.fields.find((f) => f.label === "Status")?.value;
  const search = nsQuery(useLocation().search);
  const self = detailPath(cluster.id, page.resource, namespace, name);
  const lkgLink = diffVsLastKnownGood(page, health.data?.health, history.data, cluster.id, self, search);
  // The header is about the object there is now: not an earlier one's
  // history (?uid=).
  const lastChange = searchParams.get("uid") ? null : history.data?.lastChange;

  // The palette's "This page" commands: other tabs, copies, related pages.
  useCommands(
    "detail",
    d ? detailCommands({ d, page, clusterId: cluster.id, tab, tabs, openTab, search, lkgLink }) : [],
    [d, page, cluster.id, tab, search, lkgLink],
  );

  return (
    <section className="detail-page">
      <PageHeader
        before={<Tag>{d?.kind ?? page.label}</Tag>}
        title={name}
        after={
          (status || health.data?.health) && (
            <span className="detail-badges">
              {status && <StatusBadge status={status} />}
              <HealthBadge health={health.data?.health} title={healthTitle(health.data?.health)} />
            </span>
          )
        }
        description={
          <>
            {namespace && (
              <>
                Namespace{" "}
                {page.noList ? (
                  <span className="detail-namespace">{namespace}</span>
                ) : (
                  <Link
                    className="detail-namespace"
                    to={`/c/${cluster.id}/${page.path}?ns=${encodeURIComponent(namespace)}`}
                  >
                    {namespace}
                  </Link>
                )}
                {" · "}
              </>
            )}
            {d && <span title={new Date(d.created).toLocaleString()}>created {age(d.created)} ago</span>}
            {lastChange && lastChange.op !== "created" && (
              <>
                {" · "}
                <Link
                  className="detail-changed"
                  to={historyLink(self, search)}
                  title={`${lastChange.summary} (${new Date(lastChange.seen).toLocaleString()})`}
                >
                  {lastChangeText(lastChange, age)}
                </Link>
              </>
            )}
          </>
        }
        actions={
          lkgLink && (
            <Button size="sm" to={lkgLink}>
              Diff vs last known good
            </Button>
          )
        }
      />

      {error && (
        <Callout tone="error" title={`Couldn't load ${name}`} detail={error.detail}>
          {error.message}
        </Callout>
      )}

      {!d && !error && reachable && <DetailSkeleton />}

      {d && (
        <Tabs label={`${d.kind} details`} value={tab} onChange={openTab} tabs={tabs}>
          {tab === "summary" && <Summary d={d} cluster={cluster} resource={page.resource} signals={openSignals} />}
          {tab === "yaml" && (
            <CodeBlock
              code={d.yaml}
              language="yaml"
              title={`Read-only. managedFields are left out${page.resource === "secrets" ? "; secret values are hidden" : ""}.`}
            />
          )}
          {tab === "events" && (
            <EventList
              clusterId={cluster.id}
              events={d.events}
              showObject={false}
              emptyText="No recent events for this object."
            />
          )}
          {tab === "logs" && (
            <LogViewer clusterId={cluster.id} namespace={namespace} pod={name} containers={d.containers} />
          )}
          {tab === "history" &&
            (history.data ? (
              <HistoryTab
                history={history.data}
                cluster={cluster}
                page={page}
                namespace={namespace}
                name={name}
                params={searchParams}
                setParams={setSearchParams}
                search={search}
              />
            ) : history.error ? (
              <Callout tone="error" title="Couldn't load the history" detail={history.error.detail}>
                {history.error.message}
              </Callout>
            ) : (
              <Skeleton height={240} />
            ))}
        </Tabs>
      )}
    </section>
  );
}

// diffVsLastKnownGood is where "Diff vs last known good" goes, on an
// unhealthy workload or one of its pods: the workload's History tab with
// its last known good beside now (which says why when there's none).
function diffVsLastKnownGood(page, health, history, clusterId, self, search) {
  if (!history?.stored || !["degraded", "failing"].includes(health?.state)) return null;
  if (["deployments", "statefulsets", "daemonsets"].includes(page.resource)) return historyLink(self, search, { compare: "lkg" });
  const w = history.workload;
  if (page.resource === "pods" && w) {
    const to = detailPath(clusterId, w.resource, w.namespace, w.name);
    return to && historyLink(to, search, { compare: "lkg" });
  }
  return null;
}

// healthTitle says since when, on hover: "Failing since 14:02:11".
function healthTitle(h) {
  if (!h?.since) return undefined;
  const word = { healthy: "Healthy", degraded: "Degraded", failing: "Failing" }[h.state] ?? h.state;
  return `${word} since ${new Date(h.since).toLocaleString()}`;
}

// usageClaim is the claim whose volume usage this page shows: the claim
// itself, or a volume's claim. Only while it has a volume: bound, or being
// deleted while a pod still uses it (Terminating).
function usageClaim(d, resource) {
  const field = (label) => d.fields.find((f) => f.label === label);
  const status = field("Status")?.value;
  if (resource === "persistentvolumeclaims" && field("Volume") && ["Bound", "Terminating"].includes(status)) {
    return { namespace: d.namespace, name: d.name };
  }
  if (resource === "persistentvolumes" && status === "Bound") return field("Claim")?.link ?? null;
  return null;
}

// VolumeUsage: how full a claim's volume is, read from the kubelets when
// volume usage is on, or a note saying why it isn't shown.
function VolumeUsage({ cluster, claim, block }) {
  const path = `/clusters/${cluster.id}/metrics/volumes?namespace=${encodeURIComponent(claim.namespace)}`;
  const { data, error } = useApi(path, { refreshMs: VOLUME_USAGE_REFRESH_MS, stopOn: USAGE_OFF });
  const u = usageByClaim(data)[`${claim.namespace}/${claim.name}`];

  let body;
  if (VOLUME_USAGE_NOTES.includes(error?.code)) {
    body = <VolumeUsageNote error={error} />;
  } else if (error) {
    body = (
      <Callout compact tone="warning" detail={error.detail}>
        Usage isn't available right now: {error.message}
      </Callout>
    );
  } else if (!data) {
    body = <Skeleton height={40} />;
  } else if (u?.capacity) {
    body = (
      <div className="volume-usage">
        <UsageBar used={u.capacity - u.available} total={u.capacity} width="100%" label={spaceText(u)} />
        <FactGrid>
          <Fact label="Used">{size(u.used)}</Fact>
          <Fact label="Free">{size(u.available)}</Fact>
          <Fact label="Filesystem size">{size(u.capacity)}</Fact>
          <Fact label="Inodes">{inodesText(u)}</Fact>
        </FactGrid>
      </div>
    );
  } else if (u?.unread) {
    body = (
      <Callout compact tone="warning" detail={u.unread.error}>
        Couldn't read usage from node {u.unread.node} just now.
      </Callout>
    );
  } else if (u?.unmeasured) {
    body = <Callout compact>{UNMEASURED_TEXT}</Callout>;
  } else if (block) {
    body = <Callout compact>This is a raw block device, with no filesystem to measure.</Callout>;
  } else {
    body = <Callout compact>No running pod mounts this claim. Usage is only measured while one does.</Callout>;
  }
  return <Section title="Usage">{body}</Section>;
}

function DetailSkeleton() {
  return (
    <div className="detail-sections" aria-hidden="true">
      <Skeleton height={40} />
      <div className="detail-skeleton-card">
        <SkeletonText lines={4} />
      </div>
    </div>
  );
}

// ObjectLink: text that names another object (a claim's volume, a pod's
// ConfigMap), as a link to its page when Opscope has one.
function ObjectLink({ cluster, link, text, search }) {
  const path = link && detailPath(cluster.id, link.resource, link.namespace, link.name);
  return path ? <Link to={path + search}>{text}</Link> : text;
}

function Summary({ d, cluster, resource, signals }) {
  const search = nsQuery(useLocation().search);
  const facts = d.fields.filter((f) => f.label !== "Status"); // already in the header
  const claim = usageClaim(d, resource);

  return (
    <div className="detail-sections">
      {/* First: what's wrong with it, if anything, as the Issues page says. */}
      {signals.length > 0 && (
        <Section title="Issues" aside={signals.length}>
          <IssueList groups={asGroups(signals)} clusterId={cluster.id} search={search} hideObject />
        </Section>
      )}
      {(facts.length > 0 || d.owners.length > 0) && (
        <Card>
          <FactGrid>
            {facts.map((f) => (
              <Fact key={f.label} label={f.label}>
                {f.value ? <ObjectLink cluster={cluster} link={f.link} text={f.value} search={search} /> : <span className="cell-empty">–</span>}
              </Fact>
            ))}
            {d.owners.map((o) => {
              const link = o.resource && detailPath(cluster.id, o.resource, d.namespace, o.name);
              return (
                <Fact key={`${o.kind}/${o.name}`} label="Owned by">
                  {link ? <Link to={link + search}>{`${o.kind}/${o.name}`}</Link> : `${o.kind}/${o.name}`}
                </Fact>
              );
            })}
          </FactGrid>
        </Card>
      )}

      {claim && (
        <VolumeUsage
          cluster={cluster}
          claim={claim}
          block={d.fields.find((f) => f.label === "Volume mode")?.value === "Block"}
        />
      )}

      {resource === "secrets" && (
        <Section title="Keys" aside={d.secretKeys.length || undefined}>
          <SecretKeys cluster={cluster} secret={{ namespace: d.namespace, name: d.name, keys: d.secretKeys }} />
        </Section>
      )}

      {d.containers.length > 0 && (
        <Section title="Containers" aside={d.containers.length}>
          <Containers containers={d.containers} />
        </Section>
      )}

      {/* Before a ConfigMap's data, which can be long: "Used by" is what
          someone opening it usually wants. No other kind has both. */}
      {d.tables.map((t) => (
        <Section key={t.title} title={t.title}>
          <SimpleTable
            label={t.title}
            columns={t.columns.map((label) => ({ label }))}
            // Plain strings stay strings, so empty cells still get their dash.
            rows={t.rows.map((row, r) =>
              row.map((cell, c) => {
                const link = t.links?.[r]?.[c];
                return link && cell ? <ObjectLink cluster={cluster} link={link} text={cell} search={search} /> : cell;
              }),
            )}
          />
        </Section>
      ))}

      {d.data.length > 0 && (
        <Section title="Data" aside={d.data.length}>
          <div className="detail-data">
            {d.data.map((entry) =>
              entry.binary ? (
                <div key={entry.key} className="detail-binary">
                  <span className="mono">{entry.key}</span>
                  <span>Binary data, {entry.size} bytes, not shown.</span>
                </div>
              ) : (
                <CodeBlock
                  key={entry.key}
                  code={entry.value}
                  title={
                    <>
                      <span className="mono detail-data-key">{entry.key}</span> · {entry.size} bytes
                    </>
                  }
                  maxHeight="320px"
                />
              ),
            )}
          </div>
        </Section>
      )}

      {d.conditions.length > 0 && (
        <Section title="Conditions">
          <SimpleTable
            label="Conditions"
            columns={[
              { label: "Type", className: "nowrap" },
              { label: "Status", className: "nowrap" },
              { label: "Reason", className: "nowrap" },
              { label: "Message" },
              { label: "Changed", className: "nowrap" },
            ]}
            rows={d.conditions.map((c) => [
              <strong>{c.type}</strong>,
              c.status,
              c.reason,
              c.message,
              c.lastTransition ? `${age(c.lastTransition)} ago` : "",
            ])}
          />
        </Section>
      )}

      <Section title="Labels" aside={Object.keys(d.labels).length || undefined}>
        <KeyValueList values={d.labels} empty="No labels." />
      </Section>
      <Section title="Annotations" aside={Object.keys(d.annotations).length || undefined}>
        <KeyValueList values={d.annotations} empty="No annotations." />
      </Section>
    </div>
  );
}

// Containers with their live state (for pods) or just their spec (for templates).
function Containers({ containers }) {
  const live = containers.some((c) => c.ready !== null);
  const columns = [
    { label: "Name", className: "nowrap" },
    { label: "Image", className: "mono image" },
    ...(live ? [{ label: "State" }, { label: "Restarts", className: "num" }] : []),
    { label: "Ports", className: "mono" },
    { label: "Requests", className: "mono" },
    { label: "Limits", className: "mono" },
  ];
  const rows = containers.map((c) => [
    <span className="container-name">
      {c.name}
      {c.role && <Tag>{c.role}</Tag>}
    </span>,
    <BreakAt text={c.image} />,
    ...(live
      ? [
          <>
            <StatusBadge status={c.stateReason || c.state} />
            {c.lastExit && <div className="container-last-exit">Last exit: {c.lastExit}</div>}
          </>,
          c.restarts,
        ]
      : []),
    c.ports.join(", "),
    c.requests,
    c.limits,
  ]);
  return <SimpleTable label="Containers" columns={columns} rows={rows} />;
}

// A long image name may wrap only after "/", ":" or "@", so
// "quay.io/argoproj/argocd:v2.13.0" never splits inside "v2.13.0".
function BreakAt({ text }) {
  return text.split(/(?<=[/:@])/).map((part, i) => (
    <span key={i}>
      {i > 0 && <wbr />}
      {part}
    </span>
  ));
}
