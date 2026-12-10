import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useLocation, useOutletContext, useSearchParams } from "react-router";
import { api, useApi } from "../api.js";
import { useCommands } from "../commands/registry.jsx";
import Button from "../components/Button.jsx";
import ChangeList from "../components/ChangeList.jsx";
import { Callout, EmptyState } from "../components/Callout.jsx";
import { Field, TextInput } from "../components/Field.jsx";
import { Skeleton } from "../components/Loading.jsx";
import { PageHeader } from "../components/PageHeader.jsx";
import Scrubber from "../components/Scrubber.jsx";
import { SegmentedControl } from "../components/Toggle.jsx";
import TopologyView from "../components/TopologyView.jsx";
import { ChangesIcon, CloseIcon, FlagIcon, NamespaceIcon, SearchIcon, TopologyIcon } from "../components/icons.jsx";
import { countOf, kindIcon, kindName } from "../graph/kinds.js";
import { typedNamespace } from "../namespaces.js";
import { detailPath } from "../sections.js";
import {
  atParam,
  bookmarksFor,
  deletedNamespaces,
  deletedNamespacesPath,
  momentText,
  pairText,
  rangeFor,
  scrubRange,
  timelinePathFor,
  topologyLink,
  withAt,
  withCompare,
} from "./scrubberRequest.js";
import TimeTools from "./TimeTools.jsx";
import { GRAPH_KINDS, topologyRequest } from "./topologyRequest.js";
import "./Topology.css";

// Without live updates (see live.js), or for kinds that can't be watched.
const REFRESH_MS = 10_000;

// The scrubber's handle, which "Topology at a moment…" focuses, and the
// button "Bookmark this moment" presses.
const HANDLE_ID = "topology-scrubber-handle";
const BOOKMARK_ID = "topology-bookmark";

// The Topology page: how objects connect. Three ways in, from the URL:
//
//   ?ns=shop                        a namespace's map (the namespace picker's)
//   ?object=deployments/shop/api    one object and what's around it (&depth=1–3)
//   ?q=pods using db-creds          a graph search, from the command palette
//
// With none (All namespaces), it lists the namespaces to pick from. With
// ?at=, any of the three shows the map as it was at that moment, rebuilt
// from history, and the time machine's scrubber under the header picks the
// moment (?range= is how much of history it spans).
export default function Topology({ page }) {
  const { cluster, reachable } = useOutletContext();
  const [params, setParams] = useSearchParams();
  const request = topologyRequest(params);
  const base = reachable ? `/clusters/${cluster.id}` : null;
  const path = base && request.path && `${base}${request.path}`;
  // Cards carry health from the Signal engine, which changes on its own
  // (a signal resolving a minute after its cause): "issues" too. A moment
  // in the past doesn't change, so it's loaded once. From one moment to
  // the next the map stays up while the next one loads (keepKey).
  const at = request.at;
  const past = at !== null || request.compare !== null;
  const { data, error } = useApi(
    path,
    past ? { keepKey: request.key } : { refreshMs: REFRESH_MS, live: [...GRAPH_KINDS, "issues"], keepKey: request.key },
  );
  // The scrubber's timeline: changes, health and moments in the namespace,
  // over the range asked for, or a longer one when the moment shown is
  // older (a bookmark, a link): the URL then says the range shown.
  const askedRange = scrubRange(params);
  const range = rangeFor(askedRange, [at, request.compare?.from ?? null]);
  useEffect(() => {
    if (range === askedRange) return;
    const next = new URLSearchParams(params);
    next.set("range", range);
    setParams(next, { replace: true });
  }, [range, askedRange, params, setParams]);
  const timeline = useApi(base && request.mode !== "pick" && request.namespace ? timelinePathFor(cluster.id, request.namespace, range) : null, {
    refreshMs: REFRESH_MS,
    live: "changes",
  });
  const history = timeline.data?.stored ? timeline.data : null;
  // Bookmarks: the namespace's and the whole cluster's.
  const bookmarkList = useApi(base && history ? `${base}/bookmarks` : null);
  const bookmarks = bookmarksFor(bookmarkList.data?.bookmarks, request.namespace);
  // What "Export" covers: the two moments compared, or the bar's range up
  // to now, from when history was whole.
  const exportWindow = request.compare
    ? { from: request.compare.from, to: request.compare.to }
    : history && {
        from: Math.max(Date.parse(history.from), history.completeSince ? Date.parse(history.completeSince) : 0),
        to: null,
      };
  // Scrubbing (dragging, stepping with the keys) replaces the history
  // entry rather than adding one a moment. A jump (Back to now, a bookmark,
  // comparing or not, another range) adds one, so Back undoes it.
  const setAt = (ms, how = "jump") => setParams(withAt(params, ms), { replace: how === "scrub" });
  const setCompare = (ms, how = "jump") => setParams(withCompare(params, ms), { replace: how === "scrub" });
  // From the moment shown to now: the moment becomes the earlier one.
  const compareWithNow = () => setParams(withCompare(withAt(params, null), at));
  const setRange = (value) => {
    const next = new URLSearchParams(params);
    next.set("range", value);
    setParams(next);
  };

  useCommands(
    "topology-time",
    history
      ? [
          {
            id: "topology.at",
            title: "Topology at a moment…",
            group: "This page",
            icon: ChangesIcon,
            keywords: ["time machine", "history", "past", "rewind", "scrub", "when"],
            run: () => setTimeout(() => document.getElementById(HANDLE_ID)?.focus(), 0),
          },
          ...(request.namespace
            ? [
                {
                  id: "topology.bookmark",
                  title: "Bookmark this moment",
                  group: "This page",
                  icon: FlagIcon,
                  keywords: ["time machine", "name", "remember", "mark"],
                  run: () => setTimeout(() => document.getElementById(BOOKMARK_ID)?.click(), 0),
                },
              ]
            : []),
          ...(bookmarks.length
            ? [
                {
                  id: "topology.bookmarks",
                  title: "Go to bookmark…",
                  group: "This page",
                  icon: FlagIcon,
                  keywords: ["time machine", "bookmarks"],
                  items: () =>
                    bookmarks.map((b) => ({
                      id: `topology.bookmark.${b.id}`,
                      title: b.name,
                      group: "Bookmarks",
                      detail: momentText(b.ms),
                      icon: FlagIcon,
                      run: () => setAt(b.ms),
                    })),
                },
              ]
            : []),
          ...(request.mode === "namespace" && request.compare === null && at !== null
            ? [
                {
                  id: "topology.compare-now",
                  title: "Compare with now",
                  group: "This page",
                  icon: ChangesIcon,
                  keywords: ["time machine", "difference", "what changed", "diff"],
                  run: compareWithNow,
                },
              ]
            : []),
          ...(request.compare !== null
            ? [
                {
                  id: "topology.stop-compare",
                  title: "Stop comparing",
                  group: "This page",
                  icon: TopologyIcon,
                  run: () => setCompare(null),
                },
              ]
            : []),
          ...(at !== null
            ? [
                {
                  id: "topology.now",
                  title: "Back to now",
                  group: "This page",
                  icon: TopologyIcon,
                  keywords: ["time machine", "live", "present"],
                  run: () => setAt(null),
                },
              ]
            : []),
        ]
      : [],
    [history !== null, at, params, bookmarkList.data],
  );
  // The namespace list, when no namespace is picked: object counts from the name index.
  const names = useApi(base && request.mode === "pick" ? `${base}/names` : null, { refreshMs: REFRESH_MS, live: GRAPH_KINDS });
  // Whether a namespace with an empty map exists: a link can name one this
  // cluster doesn't have. In the past it may have existed then, whatever
  // the cluster holds now, so that's not asked.
  const emptyNamespace = request.mode === "namespace" && !past && data && !data.nodes?.length;
  const namespaces = useApi(base && (emptyNamespace || request.mode === "pick") ? `${base}/namespaces` : null, { live: "namespaces" });
  // Namespaces history saw deleted, which the cluster can't list any more:
  // offered with the list to pick from, and when a link names one.
  const deletedRows = useApi(base && (emptyNamespace || request.mode === "pick") ? deletedNamespacesPath(cluster.id) : null, {
    live: "changes",
  });
  const deleted = namespaces.data
    ? deletedNamespaces(deletedRows.data?.rows, new Set(namespaces.data.map((n) => n.name)))
    : [];

  // A namespace card, the clear button or an empty state's link goes away
  // with the view it led from, taking the keyboard's place with it. Keep
  // that place on the page, so the next Tab goes into the new view rather
  // than back to the top of the document.
  const pageRef = useRef(null);
  const lastKey = useRef(request.key);
  useEffect(() => {
    if (lastKey.current === request.key) return;
    lastKey.current = request.key;
    if (!document.activeElement || document.activeElement === document.body) pageRef.current?.focus({ preventScroll: true });
  });

  // Leaving an object or a search goes back to the namespace's map.
  const clear = () => {
    const next = new URLSearchParams();
    if (params.get("ns")) next.set("ns", params.get("ns"));
    setParams(next);
  };

  return (
    <section className="topology-page" ref={pageRef} tabIndex={-1}>
      <PageHeader title={page.label} description={page.about} />

      {request.mode === "object" && (
        <Scope icon={kindIcon(request.object.resource)} onClear={clear} clearLabel="Back to the namespace's map">
          Around {kindName(request.object.resource)} <strong>{request.object.name}</strong>
          {request.object.namespace && <span className="topology-scope-ns"> in {request.object.namespace}</span>}
          <span className="topology-scope-steps">
            <span aria-hidden="true">Steps away</span>
            <SegmentedControl
              label="Steps away from this object"
              size="sm"
              value={String(request.depth)}
              onChange={(v) => {
                const next = new URLSearchParams(params);
                next.set("depth", v);
                setParams(next, { replace: true });
              }}
              options={["1", "2", "3"].map((v) => ({ value: v, label: v }))}
            />
          </span>
        </Scope>
      )}
      {request.mode === "search" && (
        <Scope icon={SearchIcon} onClear={clear} clearLabel="Clear the search">
          <span className="topology-scope-q">“{request.q}”</span>
          {data && <span className="topology-scope-ns">{data.matches?.length ? countOf(data.matches.length, "match") : "no matches"}</span>}
          {request.namespace && <span className="topology-scope-ns">in {request.namespace}</span>}
        </Scope>
      )}

      {reachable && history && (
        <Scrubber
          timeline={history}
          at={at}
          onChange={setAt}
          range={range}
          onRange={setRange}
          subject={request.mode === "object" ? request.object.name : request.namespace}
          handleId={HANDLE_ID}
          compareFrom={request.compare?.from ?? null}
          onCompare={request.mode === "namespace" ? setCompare : undefined}
          bookmarks={bookmarks}
          footer={
            request.namespace && (
              <TimeTools
                clusterId={cluster.id}
                namespace={request.namespace}
                at={at}
                span={exportWindow}
                bookmarks={bookmarks}
                onChanged={bookmarkList.reload}
                onGo={setAt}
                bookmarkId={BOOKMARK_ID}
              />
            )
          }
        />
      )}

      {!reachable ? null : request.mode === "pick" ? (
        <NamespacePicker names={names} deleted={deleted} clusterId={cluster.id} />
      ) : (
        <MapOf
          request={request}
          data={data}
          error={error}
          cluster={cluster}
          namespaces={namespaces}
          deleted={deleted}
          onAt={setAt}
          onCompare={setCompare}
          onCompareWithNow={compareWithNow}
          storeOff={timeline.data && !timeline.data.stored}
        />
      )}
    </section>
  );
}

// MapOf shows a graph answer, or why there isn't one.
function MapOf({ request, data, error, cluster, namespaces, deleted, onAt, onCompare, onCompareWithNow, storeOff }) {
  // A comparison answers both moments' info, and the two graphs together.
  const comparing = request.compare !== null;
  const answer = useMemo(() => {
    if (!data) return null;
    if (comparing && data.from) {
      const partial = [...(data.to.partial ?? [])];
      for (const p of data.from.partial ?? []) if (!partial.some((x) => x.resource === p.resource)) partial.push(p);
      const uncertain = data.to.uncertain ?? data.from.uncertain;
      return { built: "history", partial, uncertain, nodes: data.nodes ?? [], edges: data.edges ?? [], compared: data };
    }
    return { ...data, nodes: data.nodes ?? [], edges: data.edges ?? [] };
  }, [data, comparing]);
  if (error && !data && (request.at !== null || comparing) && (error.status === 409 || error.status === 400)) {
    return <PastError error={error} storeOff={storeOff} onAt={onAt} />;
  }
  if (error && !data) {
    if (error.status === 404 && request.mode === "object") {
      return (
        <Callout title={`Opscope can't find ${kindName(request.object.resource)} ${request.object.name}`} detail={error.message}>
          It may have been deleted, or its kind may not be one the topology holds.
        </Callout>
      );
    }
    if (error.status === 400 && request.mode === "search") {
      return <Callout title="Opscope can't read that search">{error.message}</Callout>;
    }
    if (error.status === 403) {
      return (
        <Callout tone="warning" title="Opscope isn't allowed to read this" detail={error.detail}>
          {error.message}
        </Callout>
      );
    }
    return (
      <Callout tone="error" title="Couldn't draw the map" detail={error.detail}>
        {error.message}
      </Callout>
    );
  }
  if (!answer) return <Skeleton height={480} />;
  if (answer.nodes.length === 0) {
    // An empty map in the past is still that moment: say which, with the
    // way back to now and any gap, and that it was empty then.
    if (answer.built === "history") {
      return (
        <>
          <PastNotes request={request} answer={answer} onAt={onAt} onCompare={onCompare} onCompareWithNow={onCompareWithNow} />
          <Nothing request={request} cluster={cluster} past />
        </>
      );
    }
    if (request.mode === "namespace" && !namespaces.data && !namespaces.error) return <Skeleton height={480} />;
    return <Nothing request={request} namespaces={namespaces.data} deleted={deleted} cluster={cluster} />;
  }

  const label =
    request.mode === "object"
      ? `Map around ${kindName(request.object.resource)} ${request.object.name}`
      : request.mode === "search"
        ? `Map of what matches ${request.q}`
        : `Map of ${request.namespace}`;
  return (
    <>
      {answer.built === "history" && <PastNotes request={request} answer={answer} onAt={onAt} onCompare={onCompare} onCompareWithNow={onCompareWithNow} />}
      {answer.built === "on_request" && (
        <Callout compact>
          This map is read from the cluster when you open it, and again every 10 seconds: Opscope isn't keeping a live copy
          of this cluster.
        </Callout>
      )}
      <TopologyView
        key={request.key}
        answer={answer}
        clusterId={cluster.id}
        label={
          comparing
            ? `${label}, compared ${pairText(request.compare.from, request.at)}`
            : request.at === null
              ? label
              : `${label}, as it was at ${momentText(request.at)}`
        }
        fitKey={request.fitPath}
        level={2}
        keepPlaces={request.at !== null || comparing}
      />
      {answer.compared && <CompareSummary request={request} compared={answer.compared} cluster={cluster} />}
    </>
  );
}

// PastNotes says which moment the map shows, with a way back to now, and
// what it can't show: changes made while Opscope wasn't watching, and kinds
// history doesn't keep, or no longer keeps that far back.
function PastNotes({ request, answer, onAt, onCompare, onCompareWithNow }) {
  const subject = request.mode === "object" ? request.object.name : request.mode === "search" ? `“${request.q}”` : request.namespace;
  const notKept = answer.partial?.filter((p) => p.code === "not_kept") ?? [];
  const u = answer.uncertain;
  const c = request.compare;
  return (
    <>
      <div className="topology-past" role="status">
        <ChangesIcon size={16} className="topology-past-icon" />
        {c ? (
          <span className="topology-past-text">
            Comparing <strong>{subject}</strong>, <strong>{pairText(c.from, request.at)}</strong>. Added cards are outlined
            green, removed ones dashed, changed ones amber; each says which.
          </span>
        ) : (
          <span className="topology-past-text">
            Showing <strong>{subject}</strong> as it was at <strong>{momentText(request.at)}</strong>. Cards show health then;
            live updates are paused.
          </span>
        )}
        {c ? (
          <Button size="sm" onClick={() => onCompare(null)}>
            Stop comparing
          </Button>
        ) : (
          request.mode === "namespace" && (
            <Button size="sm" onClick={onCompareWithNow}>
              Compare with now
            </Button>
          )
        )}
        {!c && (
          <Button size="sm" onClick={() => onAt(null)}>
            Back to now
          </Button>
        )}
      </div>
      {u && (
        <Callout compact tone="warning" title="Opscope wasn't watching then">
          From {momentText(Date.parse(u.from))} to {momentText(Date.parse(u.to))}. Changes made in that time were recorded
          when it started watching again, so the map may show some objects as they were before.
        </Callout>
      )}
      {notKept.map((p) => (
        <Callout compact key={p.resource}>
          No {p.resource} on this map: {p.reason.replace(/(\d{4}-\d\d-\d\dT[0-9:.]+Z)/, (iso) => momentText(Date.parse(iso)))}.
        </Callout>
      ))}
    </>
  );
}

// CompareSummary says in words what the map of a comparison shows: what
// was added, removed and changed between the two moments, and the changes
// recorded in between, as the Changes page lists them.
function CompareSummary({ request, compared, cluster }) {
  const { from } = request.compare;
  const until = request.at ?? Date.parse(compared.to.at);
  const q = new URLSearchParams({ namespace: request.namespace, since: atParam(from), until: atParam(until) });
  const enc = encodeURIComponent;
  const changes = useApi(`/clusters/${enc(cluster.id)}/changes?${q}`);
  const loadChange = useCallback((id) => api(`/clusters/${enc(cluster.id)}/changes/${enc(id)}`), [cluster.id]);
  const nodes = (compared.nodes ?? []).filter((n) => n.presence === "present" || n.compare !== "same");
  const groups = [
    ["added", "Added", "only at the later moment"],
    ["removed", "Removed", "only at the earlier moment"],
    ["changed", "Changed", "in both, and different"],
  ].map(([key, title, about]) => ({
    key,
    title,
    about,
    items: nodes.filter((n) => n.compare === key).sort((a, b) => a.kind.localeCompare(b.kind) || a.name.localeCompare(b.name)),
  }));
  const counts = groups.filter((g) => g.items.length).map((g) => `${g.items.length} ${g.key}`);
  const rows = changes.data?.rows ?? [];
  return (
    <section className="topology-compare" aria-label="What's different between the two moments">
      <h2 className="topology-compare-title">What's different</h2>
      <p className="topology-compare-counts">
        {counts.length ? counts.join(" · ") : "Nothing Opscope draws differs between these two moments."}
      </p>
      <div className="topology-compare-groups">
        {groups
          .filter((g) => g.items.length)
          .map((g) => (
            <div key={g.key} className="topology-compare-group">
              <h3 className={`topology-compare-group-title topology-compare-${g.key}`}>
                {g.title} <span className="topology-compare-about">{g.about}</span>
              </h3>
              <ul>
                {g.items.map((n) => {
                  const live = n.presence === "present" && g.key !== "removed";
                  const to = live ? detailPath(cluster.id, n.resource, n.namespace, n.name) : null;
                  return (
                    <li key={n.id}>
                      <span className="topology-compare-kind">{n.kind}</span> {to ? <Link to={to}>{n.name}</Link> : n.name}
                      {n.changed?.length > 0 && <span className="topology-compare-what"> · {n.changed.join(", ")}</span>}
                    </li>
                  );
                })}
              </ul>
            </div>
          ))}
      </div>
      <h3 className="topology-compare-changes-title">Changes in between</h3>
      {changes.error ? (
        <Callout compact tone="error" detail={changes.error.detail}>
          {changes.error.message}
        </Callout>
      ) : !changes.data ? (
        <Skeleton height={120} />
      ) : rows.length === 0 ? (
        <p className="topology-compare-none">No changes were recorded in {request.namespace} between these two moments.</p>
      ) : (
        <ChangeList rows={rows} gaps={changes.data.gaps ?? []} clusterId={cluster.id} loadChange={loadChange} />
      )}
    </section>
  );
}

// PastError says why a moment can't be shown: before history began, no
// history kept at all, or a moment that hasn't happened yet.
function PastError({ error, storeOff, onAt }) {
  if (error.code === "before_history" && error.since) {
    const since = Date.parse(error.since);
    return (
      <Callout
        title="History doesn't go back that far"
        action={
          <Button size="sm" onClick={() => onAt(since)}>
            Go to the oldest moment
          </Button>
        }
      >
        It goes back to {momentText(since)}.
      </Callout>
    );
  }
  if (error.code === "no_history" || error.code === "before_history" || storeOff) {
    return (
      <Callout
        title="Opscope keeps no history of this cluster"
        action={
          <Button size="sm" onClick={() => onAt(null)}>
            Show it now
          </Button>
        }
      >
        So only the map as it is now can be shown. History is kept when Opscope has a history store; the deployment
        guide says how.
      </Callout>
    );
  }
  return (
    <Callout title="That moment hasn't happened yet" action={<Button size="sm" onClick={() => onAt(null)}>Show it now</Button>}>
      {error.message}
    </Callout>
  );
}

// Nothing says why there's no map: a search that matched nothing, a
// namespace this cluster doesn't have (deleted, if history saw it go), or
// one with nothing the topology holds. (A map around an object always has
// the object.) In the past (past), it says so of that moment: the
// namespace may not have existed yet, or no longer.
function Nothing({ request, namespaces, deleted = [], cluster, past = false }) {
  const { pathname, search } = useLocation();
  if (past) {
    const when = request.compare ? "at either moment" : `at ${momentText(request.at)}`;
    if (request.mode === "search") {
      return (
        <EmptyState icon={SearchIcon} title={`Nothing matched “${request.q}” then`}>
          Nothing in history matched it {when}.
        </EmptyState>
      );
    }
    return (
      <EmptyState icon={TopologyIcon} title={`Nothing to map in ${request.namespace} then`}>
        {request.namespace} had no workloads, pods, Services, routes, config or storage {when}. It may not have existed
        yet, or had been deleted.
      </EmptyState>
    );
  }
  if (request.mode === "search") {
    return (
      <EmptyState icon={SearchIcon} title={`Nothing matches “${request.q}”`}>
        Search finds what uses an object, like <Example>pods using db-creds</Example>, or what runs on a node, like{" "}
        <Example>what runs on node-3</Example>.
      </EmptyState>
    );
  }
  const gone = deleted.find((d) => d.name === request.namespace);
  if (namespaces && gone) {
    return (
      <EmptyState
        icon={NamespaceIcon}
        title={`${request.namespace} was deleted`}
        action={
          <span className="topology-actions">
            <Button variant="primary" to={topologyLink(cluster.id, { namespace: gone.name, at: gone.whole }, search)}>
              Show it before it was deleted
            </Button>
            <Button to={pathname}>See its namespaces</Button>
          </span>
        }
      >
        History saw it go at {momentText(gone.deleted)}, and keeps it as it was before.
      </EmptyState>
    );
  }
  if (namespaces && !namespaces.some((n) => n.name === request.namespace)) {
    return (
      <EmptyState
        icon={NamespaceIcon}
        title={`${cluster.name} has no namespace ${request.namespace}`}
        action={<Button to={pathname}>See its namespaces</Button>}
      >
        The link may be from another cluster, or the namespace was deleted.
      </EmptyState>
    );
  }
  return (
    <EmptyState icon={TopologyIcon} title={`Nothing to map in ${request.namespace}`}>
      It has no workloads, pods, Services, routes, config or storage for Opscope to show.
    </EmptyState>
  );
}

// Example is a search to type, kept on one line.
function Example({ children }) {
  return <span className="topology-example">“{children}”</span>;
}

// Scope says what the map is limited to, with a way back.
function Scope({ icon: Icon, onClear, clearLabel, children }) {
  return (
    <div className="topology-scope">
      <Icon size={16} className="topology-scope-icon" />
      <div className="topology-scope-text">{children}</div>
      <button type="button" className="topology-scope-clear" onClick={onClear} title={clearLabel}>
        <CloseIcon size={14} />
        <span className="visually-hidden">{clearLabel}</span>
      </button>
    </div>
  );
}

// withNamespace is the URL of a namespace's map: no object, search or depth.
function withNamespace(params, ns) {
  const next = new URLSearchParams(params);
  next.set("ns", ns);
  next.delete("object");
  next.delete("q");
  next.delete("depth");
  return next;
}

// OpenNamespace asks for a namespace by name, for a user who can't list them.
function OpenNamespace() {
  const [params, setParams] = useSearchParams();
  const [text, setText] = useState("");
  const name = typedNamespace(text);
  const invalid = text.trim() !== "" && !name;
  return (
    <form
      className="topology-open-ns"
      onSubmit={(e) => {
        e.preventDefault();
        if (name) setParams(withNamespace(params, name));
      }}
    >
      <Field label="Namespace" error={invalid ? "A namespace's name has lowercase letters, digits and dashes" : null}>
        <TextInput
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="team-a"
          autoComplete="off"
          spellCheck={false}
        />
      </Field>
      <Button type="submit" variant="primary" disabled={!name}>
        Show its map
      </Button>
    </form>
  );
}

// NamespacePicker lists the cluster's namespaces with how many objects
// each holds, for "All namespaces", where a map of everything would be too
// much to read.
function NamespacePicker({ names, deleted = [], clusterId }) {
  const [params] = useSearchParams();
  const { search } = useLocation();
  if (names.error && !names.data) {
    return (
      <Callout tone="error" title="Couldn't list the namespaces" detail={names.error.detail}>
        {names.error.message}
      </Callout>
    );
  }
  if (!names.data) return <Skeleton height={160} />;
  const counts = new Map();
  for (const o of names.data.objects ?? []) {
    if (!o.namespace || !GRAPH_KINDS.includes(o.resource)) continue;
    counts.set(o.namespace, (counts.get(o.namespace) ?? 0) + 1);
  }
  const namespaces = [...counts].sort((a, b) => (a[0] < b[0] ? -1 : 1));
  if (namespaces.length === 0) {
    // A user who may read only some namespaces can't list any kind across
    // all of them, so the name index is empty: that's no reason to say
    // there's nothing to map. Let them say which namespace.
    if (names.data.skipped?.some((s) => s.code === "forbidden")) {
      return (
        <EmptyState
          icon={TopologyIcon}
          title="Opscope can't list objects across all namespaces"
          action={<OpenNamespace />}
        >
          It may only be allowed to read some namespaces. Enter one to see its map, or type it in the namespace picker
          above.
        </EmptyState>
      );
    }
    return (
      <EmptyState icon={TopologyIcon} title="Nothing to map yet">
        No namespace holds objects Opscope can read.
      </EmptyState>
    );
  }
  const linkTo = (ns) => `?${withNamespace(params, ns)}`;
  return (
    <div className="topology-pick">
      <p className="topology-pick-intro">
        Pick a namespace to see its map, or choose one in the namespace picker above. To find what uses an object, search
        from the command palette: <Example>pods using db-creds</Example>.
      </p>
      <ul className="topology-pick-list">
        {namespaces.map(([ns, n]) => (
          <li key={ns}>
            <Link to={linkTo(ns)} className="topology-pick-card">
              <NamespaceIcon size={16} className="topology-pick-icon" />
              <span className="topology-pick-text">
                <span className="topology-pick-name">{ns}</span>
                <span className="topology-pick-count">{countOf(n, "object")}</span>
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {deleted.length > 0 && (
        <section className="topology-pick-deleted" aria-labelledby="topology-deleted-title">
          <h2 id="topology-deleted-title" className="topology-pick-title">
            Deleted
          </h2>
          <p className="topology-pick-intro">
            Namespaces history saw deleted. Each opens as it was just before its deletion started.
          </p>
          <ul className="topology-pick-list">
            {deleted.map((d) => (
              <li key={d.name}>
                <Link to={topologyLink(clusterId, { namespace: d.name, at: d.whole }, search)} className="topology-pick-card">
                  <ChangesIcon size={16} className="topology-pick-icon" />
                  <span className="topology-pick-text">
                    <span className="topology-pick-name">{d.name}</span>
                    <span className="topology-pick-count">deleted {momentText(d.deleted)}</span>
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}
