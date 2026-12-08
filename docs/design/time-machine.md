# Opscope: Time machine

Since v1.7, Opscope remembers what changed. It can show one object's history, compare two of its
versions, and say what a workload looked like when it last worked. It can't show the **cluster** as
it was. When a namespace breaks at 14:02, the first question is "what did it look like at 14:00,
and what's different now?". Answering it today means opening every object's History tab one at a
time and assembling the picture in your head.

This record adds the **time machine**. It rebuilds the objects of a namespace as they were at any
moment that history covers, and draws the Topology page from them. On top of that it adds:

- **a scrubber**: a time bar on the Topology page with the changes marked by who made them, a
  health strip that turns red when things break, and the gaps where Opscope wasn't watching
- **comparing two moments**: what was added, removed or changed between them, on the map and as
  a list
- **bookmarks** for moments worth coming back to ("before the 14:00 deploy")
- **a post-mortem export** of a time window: the state at its start, the changes in it and the
  health timeline, in one file

The rebuild is an engine method, not UI code. The state at a time, the graph at a time and the
comparison of two graphs are what diagnosis calls in v1.11.

This is the **State store, part 2** in the engine release plan. It needs no new permission in any
cluster and no new dependency. It adds no new database, because the versions the change log already
keeps are most of what a time machine needs (see [Decisions](#decisions)). Opscope stays read-only,
one image and one process.

This is v1.8.0 in the engine release plan. Phases are numbered **M0–M7** so they don't mix with the
build phases 0–8 or the C, D, G, I, L, P, R, S and T phases. All work happens on the
`feature/time-machine` branch, one commit per phase, as in v1.4 to v1.7. Each phase is reviewed
before it is committed, and the next phase starts only after that.

**Status (2026-12-08):** done: M0–M7, ready to release as v1.8.0 (the tag is pushed by the maintainer).

**Legend:** `[x]` done · `[ ]` not done yet · `[~]` partly done or changed (see notes)

---

## Decisions

### Scope: the time machine, without Postgres

- **This release is the time machine only. The storage design's Postgres work is a release of its
  own, after this one.** The storage design puts the Postgres backend, time partitions, advisory-lock
  leader election, multiple replicas and the Helm chart in v1.8, next to the engine plan's
  keyframes, `StateAt`, scrubber, comparison, bookmarks and export. Together that is two releases'
  work, and the two halves don't need each other:
  - The time machine runs on the `Store` interface. It works the same on SQLite and, later, on
    Postgres. Whatever it adds to the interface goes into the conformance suite, so the Postgres
    backend inherits it.
  - Postgres serves teams that want high availability or a database outside the pod. The time
    machine serves everyone who already has v1.7's history.
  - The engine plan names scope as its biggest risk: "ship each release small". One release with
    both halves would be the largest so far.

  So the Postgres work becomes its own design record and release, v1.9 ("External store"), and the
  rest of the engine plan moves along by one: the network path tracer becomes v1.10, diagnosis
  v1.11, fix guidance v1.12, AI assist v1.13 and rule packs v1.14. (Answered in review,
  2026-12-07.)
- **In this release, the past is shown on the Topology page.** Lists and detail pages stay "now".
  The History tab already shows one object's past, and it gains a link to the map at that version.
  Lists at a time can follow once people ask for them; the engine methods would already be there.

### What "the cluster at T" is

- **The objects that existed at T, each as its newest version seen at or before T.** These are
  v1.7's versions: the normalized object (metadata and spec, or a ConfigMap's or Secret's per-key
  hashes), without `status`. An object existed at T when its first version was seen at or before T
  and it hadn't been deleted by then.
- **Health at T comes from the health history, not from status.** The newest transition at or
  before T gives each object's health, and the signal occurrences open at T give the reasons. This
  is the same health the live map shows, read from the store instead of the Signal engine. A map
  card's `status` text ("CrashLoopBackOff") is read from `status`, which history doesn't keep, so at
  T the card shows its health and not that text.
- **What history doesn't keep isn't drawn, and the answer says so.**

  | Not at T | Why | What the map shows instead |
  | -------- | --- | -------------------------- |
  | EndpointSlices, so `endpoints` edges | v1.7 doesn't record them: they change with every pod start | `selects` edges from the Service's selector, which is recorded. `partial` gets `endpointslices` with the code `not_recorded` |
  | Events | observations, not changes | the health and signals at T |
  | Status text on cards | `status` isn't recorded | the health at T |
  | Secrets without the optional Secret role | not in the cache, so never recorded | the same `unknown` nodes the live map shows |
  | Usage | metrics are kept for 15 minutes, in memory | nothing |

- **During a gap the answer is uncertain, and it says so.** A change that happened while Opscope
  wasn't watching is recorded "between" the gap's start and end, with the time Opscope noticed it.
  So at a T inside a gap, an object shows its version from before the gap. The answer then carries
  the gap (`uncertain: {from, to, reason}`), and the scrubber draws it hatched.
- **Before history began, there is nothing to show.** A T before the cluster's `historySince`, or
  before what retention still keeps (see [How far back](#how-far-back)), is refused with the time
  history starts, not answered with an empty map.

### State at a time without snapshot copies

- **The plan's keyframes are, in effect, already stored.** The engine plan describes a full snapshot
  of the cache every N minutes, with deltas from the change ledger. v1.7 went further than the plan
  asked: every change stores the whole normalized object after it, compressed, as a new version.
  The versions table is therefore a per-object keyframe at every change. "The state at T" is one
  query: for every object in the namespace, the newest version at or before T. Nothing has to be
  replayed.
- **So there are no snapshot copies.** A full copy of a cluster's objects every 15 minutes would
  store the same bytes again and again. At v1.7's measured 860 bytes a pod version, 1,000 objects
  every 15 minutes is about 80 MB a day of copies of things that mostly didn't change. That is more
  than all of v1.7's history for that cluster.
- **Keyframes as lists of versions, if measurements show they're needed.** The query reads one index
  entry per object. If M1 measures it too slow on 10,000 objects, the fallback is a keyframe that
  holds no objects: every hour, a list of `(uid, version)` for every object that exists, about 40
  bytes an object. A rebuild would then read the keyframe before T and the versions seen between it
  and T. M1 decides with numbers. (Answered in review, 2026-12-07.) **M1 measured it: not needed.**
  A namespace of about 750 objects at T reads in 15 ms and decodes in 12 ms, the same in a history
  of 1,000 or 10,000 objects, because the query reads only the namespace's part of the index (see
  the phase notes).
- **The rebuilt objects go through the same graph builders as live ones.** The rebuild decodes each
  version into its typed object (`*corev1.Pod`, …) from the resource name, and `graph.Build` makes
  the graph from them. Nothing in `internal/graph` learns about time. The engine plan expected this:
  "no new graph code is needed, because the engines already take `at`".

### How far back

- **Retention changes so that every moment in the window rebuilds completely.** Today an object's
  older versions are deleted once they are older than the retention age, and the newest is kept as
  long as the object exists. That leaves holes. Take a Deployment unchanged for 20 days, then
  changed yesterday. Its version from 20 days ago is deleted, so at any T between 14 days ago and
  yesterday, it seems not to exist.
  The new rule: **a version is deleted once the version that replaced it is older than the window.**
  In other words, it goes only once it wasn't current at any moment the window covers. This keeps
  at most one extra version for each object that changed in the window: about 0.9 KB each, so at
  most about 9 MB for 10,000 objects, and it doesn't grow over time (measured in M1).
- **Health transitions follow the same rule** (found in M1). Today a transition goes once it's older
  than 30 days, even when it's an object's newest: a Deployment healthy for 40 days would then have
  no health at any T. Now a transition goes once the one after it is older than the window, or, for
  an object history no longer has any version of, once it is itself older than the window.
- **The window is per class, as retention is.** Objects that aren't pods are kept 14 days. Pods are
  kept 3 days, because they churn: v1.7 measured about 11 MB a day per 1,000 pods replaced. For a T
  older than the pods' window, the map shows workloads **without pods**. `partial` gets `pods` with
  the code `not_kept` ("pods are kept for 3 days"). Without it, the map would mislead, because only
  the pods that happen to still be running would be drawn. Pods stay at 3 days: 7 would cost about
  2.3 times their storage (around 75 MB for 1,000 pods replaced a day), and `OPSCOPE_HISTORY_DAYS`
  already lets people keep everything longer. (Answered in review, 2026-12-07.)
- **The store says how far back each class is complete.** Retention by size can delete rows newer
  than the age limit when the volume fills. Retention records, per cluster and class, the oldest
  moment that is still complete (`completeSince`). Rebuilds and the scrubber use that, not the
  configured age.
- **A database from v1.7 says where the old rule cut.** The old rule always deleted an object's
  oldest versions first, so an object whose oldest remaining version isn't version 1 lost some, and
  its history is whole only from that version on. Migration 003 records that per cluster and class.
  Whatever else the old rule removed is older than the window, which the first retention run after
  the upgrade (a minute after startup) records.

### Engines take `at`

- **Contract 2 at the engine boundary, not on every method.** The graph's query methods
  (`Neighbors`, `Upstream`, `Downstream`, `Path`, `Subgraph`) work on a `*Graph`, and a graph
  belongs to a moment. The engine gains `ReadAt(ctx, cluster, namespace, at, fn)`, shaped like its
  `Read` for now (it was `GraphAt` in the plan; see the M2 notes). Every query then runs on
  whichever graph it's given. `Query.At` is accepted when it names the graph's own moment, so the
  queries' contract-2 field finally means something. The builders don't change; a graph `Object`
  gains `Recorded`, so a node rebuilt from history has no status text.
- **Signals: `HealthAt` and `OpenAt`.** These are the health of every object at T, as a lookup, and
  the signals open at T in a namespace. Both read the store through the ledger's `History`, which
  gains the two methods. Health at T follows the live rule: an object with no transition by then is
  healthy if a detector reads its kind, and a kind no detector reads has no health. The Signal
  engine's live view stays as it is.
- **`ReadAt` and `graph.Compare` are engine methods.** They live in Go, are tested in Go, and are
  what diagnosis (now v1.11) calls. The UI only calls the API.

### Comparing two moments

- **A graph diff by ID.** Node IDs are UIDs and edge IDs are hashes of their content (contract 3),
  so comparing two graphs is set arithmetic:
  - **added:** only in B
  - **removed:** only in A
  - **changed:** in both, with a different version, health or edges
  - **same:** everything else

  `graph.Compare(a, b Snapshot)` is a pure function with its own tests, and `graph.Union(a, b)` is
  what the map draws.
- **Both moments come from history, "now" included** (found in M2). History keeps a version per
  recorded change, not per status write, so a node at T has the resourceVersion of its last real
  change. The live graph's resourceVersions move with every status update. Comparing a moment with
  the live graph would mark nearly every pod "changed" for status writes alone. "Compare with now"
  builds now from history too, a few seconds back.
- **The changes that explain the difference come with it.** A comparison lists the ledger's
  changes in the namespace between A and B, grouped by rollout as the Changes page does. A changed
  node links to its diff between the two versions.

### Deterministic and checked against the live map

- **The same question gets the same answer.** A rebuild of a namespace at T gives the same
  objects on every run while retention keeps them, and so the same graph, the same IDs and the same
  comparison. A test rebuilds a moment twice, and again after a restart, and compares snapshot
  hashes.
- **The map at "now", rebuilt from history, must match the live map.** The only allowed differences
  are what history doesn't keep (`endpoints` edges and status text). This is the strongest check
  that the ledger misses nothing. It runs in Go tests against the scenarios and, in M2, against the
  scenario cluster. Any other difference is a ledger bug, fixed in this release. On the cluster, the
  resourceVersions differ too, for the reason above; the check compares everything else.

### Memory and speed

- **Rebuilds are per namespace, and stream.** The Topology page already works one namespace at a
  time (or one object and its neighbours). A rebuild reads the namespace's objects plus the
  cluster-wide kinds the map draws: nodes, PersistentVolumes, StorageClasses and GatewayClasses.
  Gateways and HTTPRoutes are read from every namespace, because routes attach to Gateways across
  namespaces, in both directions; there are few of them. Any other reference into another
  namespace, such as a route's backend Service elsewhere, is read as a single object at T. Each
  version is decoded and handed to the graph one at a time, so typed objects are never all held at
  once, and the graph keeps only names, labels and edges. That makes a whole cluster affordable
  too, when a query has no namespace (M2: 230 ms for 10,000 objects).
- **Rebuilt graphs are cached, within a budget.** A graph of the past holds about 1.6 to 2.8 KiB a
  node (measured in M2); the cache counts 3 KiB an object. Graphs are kept by `(cluster,
  namespace, T)`, least recently used first out, with a cap of 32 MiB for all clusters together:
  about ten namespaces of 1,000 objects, or one whole cluster of 10,000. A cached graph is never
  changed, so readers share it without locks. A moment of the last 10 seconds isn't kept, since
  the ledger may not have written it all yet.
- **Scrubbing doesn't rebuild on every pixel.** The scrubber snaps to moments where something
  changed: a change, a health transition, a gap's edge. Those moments repeat as people drag back
  and forth, so the cache is keyed by the moment itself (the plan's "newest change at or before T"
  would need a query per drag to find the key). The timeline lists the moments (`moments`, with
  `?health=1`, M4), and a time snaps to the latest moment at or before it: the state there is the
  state at the time, so nothing between is skipped. Snapping to changes alone would skip health
  changes with no change behind them, a pod starting to crash, which is often the moment that
  matters.
- **History is whole once its first lists are in** (found in M4). A new history begins when the
  ledger starts, but what was already in the cluster is recorded as each kind's first list
  arrives, which on a cluster that's just starting can take a minute. Until then a moment shows
  part of the cluster, or none of it. The ledger now marks the history whole (`MarkComplete`) once
  every kind it records has its first list, and the time machine starts there
  (`completeSince`).
- **Targets, kept after M1's measurements:**

  | Target | Proposed | Measured |
  | ------ | -------- | -------- |
  | Rebuild a namespace of 1,000 objects, uncached | ≤ 300 ms on the scenario cluster's node | 21–40 ms through the engine (M2); 2–7 ms for the scenario cluster's namespaces |
  | A moment that's cached | ≤ 50 ms | 1 ms for a namespace, 9 ms for 10,000 objects (M2) |
  | Dragging across 24 hours of a busy namespace | every moment drawn within 500 ms of letting go | M4 |
  | Opscope's memory with the time machine in use | inside the manifest's 256 MiB limit, measured | the cache's 32 MiB cap, and a few MiB while a rebuild streams; M7 measures the server |

  The targets stay as proposed, with room for slower nodes than the Mac these were measured on.

  Together these are the engine plan's "done when" for scrubbing, with the targets it asked this
  record to set.

### Pages

- **The scrubber is on the Topology page,** under the header, whenever there is a history store.
  - It shows a range (1 hour, 6 hours, 24 hours, 7 days, everything kept), a strip of change
    markers coloured by actor class as on the Changes chart, a **health strip** (red while anything
    in the namespace is failing, amber while something is degraded) and the gaps hatched.
  - The handle rests at **Now**. Moving it shows the namespace as it was. The URL carries
    `?at=`, so a link opens the same moment.
  - While the map shows the past, live updates pause and a bar says so: "Showing shop as it was at
    14:02:10, 3 hours ago · Back to now".
- **Keyboard and screen readers.** The handle is a slider (`role="slider"`):
  - `←` and `→` go to the previous and next change, and `Shift` with them moves one bucket.
  - `Home` goes to the oldest moment kept, and `End` goes back to now.
  - Its `aria-valuetext` says the time and what happened there ("14:02, image changed on web by
    kubectl; 2 failing").
  - Palette: "Topology at…", "Back to now", "Compare with now".
- **Motion.** The map's layout already keeps cards that are still there in place. Across moments,
  cards that exist at both stay put, new ones find a place and removed ones fade. With
  `prefers-reduced-motion`, nothing animates.
- **Compare.** "Compare" adds a second handle, so there are two moments, A and B. The map draws
  the union of both moments:
  - added cards outlined green
  - removed cards dashed and dimmed
  - changed cards marked amber, with "what changed" in the panel

  A list beside the map says the same in words ("4 added, 1 removed, 3 changed") with the changes
  in between, so nothing is shown only by colour.
- **Ways in:**
  - a version row in the History tab: "Show on the map at this version"
  - a Changes row: "Compare before and after", which opens the map with A just before the change
    and B just after
  - an issue: "Map when this opened"
  - a bookmark: from the palette and from the scrubber
- **Built in `/kit` first,** as every page is: the scrubber with its strips, gaps and handles, in
  both themes, at 375 px and wide.

### Bookmarks

- **A bookmark is a name for a moment, in a cluster, optionally in a namespace:** "before the 14:00
  deploy". They appear as flags on the scrubber and in the palette ("Go to bookmark…").
- **Kept in the store, shared by everyone who can open Opscope.** A post-mortem is a team's work,
  and a bookmark in one person's browser doesn't help the rest. This is Opscope's first write that
  isn't adding a cluster: it writes to Opscope's own store, never to a cluster. Opscope has no
  login, so anyone who can open it can add or remove a bookmark. The docs say so next to "history
  without login". Keeping them per browser, in local storage, was considered and left out.
  (Answered in review, 2026-12-07.)
- **Bookmarks are kept until removed,** and a bookmark older than the window says its moment is no
  longer kept.

### Post-mortem export

- **One JSON file for a time window in a namespace:**
  - the state at the window's start: objects as history keeps them
  - the changes in the window, with their diffs, actors and tags
  - the health transitions and signal occurrences
  - the gaps

  It's downloaded from the scrubber ("Export this window"), named
  `opscope-<cluster>-<namespace>-<from>-<to>.json`.
- **Versioned and safe.** It has a `schema: "opscope.postmortem/v1"` field. It contains what history
  keeps and nothing more: Secret metadata and key names only (with the Secret role, per key only
  "changed" or "unchanged"), ConfigMap key names, no values and no log lines. v1.7's test that no
  Secret or ConfigMap value reaches `/data`, an answer or the log is extended to the export.
- **JSON only in this release.** A readable summary for a ticket is the "copy summary" in fix
  guidance (v1.12, after the move in open question 1). (Answered in review, 2026-12-07.)

### Security

- **Nothing new is read from clusters, and no new permission is needed.** Everything shown comes
  from history Opscope already keeps.
- **History without login, extended.** The export gathers a window of history in one file, and
  bookmarks can be written by anyone who can open Opscope. `docs/deployment.md` says both in
  [Giving people access](../deployment.md#giving-people-access).

## Design

### Packages

```
backend/internal/store/              ObjectsAt, CompleteSince, OccurrenceQuery.OpenAt, bookmarks; retention
backend/internal/store/sqlite/       migration 003 (M1); migration 004: bookmarks (M6)
backend/internal/store/storetest/    the conformance suite gains all of the above
backend/internal/state/              the engine's Past: moments, decoding versions into typed objects
backend/internal/graph/              past.go: Engine.ReadAt and its cache; compare.go: Compare, Union
backend/internal/signals/            HealthAt, OpenAt (read from the store through the ledger's History)
backend/internal/server/             at= on graph endpoints; compare; bookmarks; export
frontend/src/components/             Scrubber, HealthStrip
frontend/src/pages/                  Topology.jsx: the scrubber, the past, compare
```

`state` imports `store`, `resources` (to map a resource name to its Go type) and `graph` (for
`graph.Object`). `graph` doesn't import `state`. The engine is given a `graph.Past` (`SetPast`),
the same way it's given health today (`SetHealth`): `state.States` implements it, and `main`
gives it health at a moment from the Signal engine. The builders don't change. The collector and
the ledger don't change either, apart from the retention rule, which lives in the store, and two
methods on the ledger's `History`.

### Model

```go
// graph: what a graph of the past comes from, and the engine's side
type Past interface {
	Moment(ctx context.Context, cluster string, at time.Time) (Moment, error) // what history knows then
	Objects(ctx context.Context, cluster string, q PastQuery, fn func(Object) error) error
	Health(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *Health, error)
}
type PastQuery struct{ Namespaces, Resources []string; At time.Time }
type Moment struct {
	Partial   []PartialKind // not_kept: pods older than their window
	Uncertain *Uncertain    // the gap the moment falls in: {from, to, reason}
}
func (e *Engine) SetPast(p Past)
func (e *Engine) ReadAt(ctx context.Context, cluster, namespace string, at time.Time, fn func(*Graph, Info) error) error
// Info gains At and Uncertain; Built is "history"; PartialKind codes gain not_recorded and not_kept.

type Comparison struct {
	Nodes   map[string]string   // node ID → added, removed, changed, same
	Edges   map[string]string   // edge ID → added, removed, same
	Changed map[string][]string // node ID → what differs: version, presence, health, edges
}
func Compare(a, b Snapshot) Comparison
func Union(a, b Snapshot) Snapshot

// state: the Past
func New(s store.Store) *States
func (s *States) SetHealth(fn HealthFunc)
func Decode(v store.Version) (runtime.Object, error)
type BeforeHistoryError struct{ At, Since time.Time } // errors.Is(err, resources.ErrNoHistory)
var ErrNotYet error

// signals
func (e *Engine) HealthAt(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *Health, error)
func (e *Engine) OpenAt(ctx context.Context, cluster, namespace string, at time.Time) ([]Signal, error)

// store
ObjectsAt(ctx context.Context, q ObjectsQuery, fn func(Version) error) error
CompleteSince(ctx context.Context, cluster string) (map[string]time.Time, error)
OccurrenceQuery.OpenAt time.Time
Bookmarks(ctx context.Context, cluster string) ([]Bookmark, error) // M6
SetBookmark(ctx context.Context, b Bookmark) error                 // M6
DeleteBookmark(ctx context.Context, cluster, id string) error      // M6
```

Evidence (contract 4) is unchanged. A node at T carries the resourceVersion and seen time of the
version it was built from, and its edges' evidence points at that version's fields.

### Schema (migrations 003 and 004)

| Change | What |
| ------ | ---- |
| index `versions_at` on `versions (cluster, namespace, uid, version, seen, deleted)` | `ObjectsAt` finds a namespace's objects and their version at T from the index, and reads an object only for the version it returns (003) |
| table `complete` | `(cluster, class)` → the oldest moment retention left complete; seeded from what v1.7's rule removed (003) |
| column `transitions.namespace`, index `(cluster, namespace, at)` | the health strip for one namespace; filled for existing rows from their objects' versions (004, M3) |

Bookmarks get their table in M6, in migration 005, with the rest of that phase. Retention's rules
for versions and transitions become "replaced before the window's start". That is a query change,
not a schema change.

### API

| Endpoint | Returns |
| -------- | ------- |
| `GET /api/clusters/{id}/graph/…?at=` | every graph endpoint takes `at` (RFC 3339, or `now`); the answer's `built` is `history`, with `at` and `uncertain` |
| `GET /api/clusters/{id}/graph/compare?namespace=&from=&to=` | both moments' info, the union graph with each node and edge marked `added`, `removed`, `changed` or `same`, and counts; the changes between come from `/changes?since=&until=` |
| `GET /api/clusters/{id}/changes/timeline?…&health=1` | adds `health`, one entry per bucket: the most objects `failing` and `degraded` at once in it |
| `GET /api/clusters/{id}/bookmarks` | the cluster's bookmarks |
| `POST /api/clusters/{id}/bookmarks` | add one: `{name, namespace, at}` |
| `DELETE /api/clusters/{id}/bookmarks/{bookmark}` | remove one |
| `GET /api/clusters/{id}/export?namespace=&from=&to=` | the post-mortem file, as a download |

An `at` before history, or older than what's kept, is a `409` with `code: before_history` and
`historySince` (the oldest moment it can give), so the page can say from when. Without a store it's
a `409` with `code: no_history`; after now, a `400` with `code: not_yet`. All of it is in
`docs/api.md`.

## Phase M0: Plan

Goal: this record is reviewed before the work starts.

- [x] Record written on ~~`docs/time-machine`~~ `feature/time-machine` (renamed in M1: the branch
      carries code, and `feature/` is the repository's prefix for that)
- [x] Reviewed, open questions answered and moved into Decisions

## Phase M1: State at a time in the store

Goal: the store can answer "every object in this namespace at T", completely, for every T it
claims to cover, and the numbers say whether that's fast enough.

- [x] `ObjectsAt` and migration 003's index; `CompleteSince`
- [~] The retention rule: a version goes once it was replaced before the window. `complete` is
      written by retention by age and by size. Health transitions follow the same rule, and an
      upgraded v1.7 database records where the old rule cut (see notes)
- [~] `storetest`: `ObjectsAt` at a version's exact time, between versions, after a deletion,
      ~~during a gap~~, before history; retention never leaves a hole inside `completeSince` (see
      notes)
- [x] Measured on generated histories of 1,000 and 10,000 objects: `ObjectsAt` time, decode time,
      memory of the typed objects. These numbers decide keyframes (open question 2), the targets
      table and the cache cap
- [~] Measured: extra storage from the retention rule ~~on v1.7's churn scenario~~ on the generated
      history, with the bound worked out (see notes)

## Phase M2: Engines take `at`

Goal: the graph at any covered moment, with health, matching the live map at "now".

- [~] `internal/state`: ~~`StateAt`~~ the engine's `Past`, decoding versions into typed objects,
      `not_recorded` and `not_kept`, `uncertain`, references into other namespaces; ~~the rebuild
      cache with its cap~~ the cache is the engine's, of graphs (see notes)
- [~] `graph.Engine.ReadAt` (~~`GraphAt`~~); `graph.Compare` and `Union` with their tests
- [x] `signals`: `HealthAt`, `OpenAt`; nodes at T filled from them
- [x] Tests: the same moment twice and after a restart gives the same snapshot hash; the map at
      "now" from history equals the live map except `endpoints` edges and status text, on every
      scenario
- [x] The same check on the scenario cluster (a kind cluster of my own), after `changes.sh`; any
      difference fixed in the ledger, one commit each (none was needed)
- [x] Measured: rebuild times and memory against the targets

## Phase M3: API

Goal: everything the pages need, documented.

- [x] `at=` on every graph endpoint; `built: "history"`, `uncertain`, the `409` before history
- [~] `/graph/compare` (the changes between come from `/changes`; see notes)
- [~] `/changes/timeline?health=1` (a `health` list beside the buckets, from transitions that now
      keep their namespace: migration 004; see notes)
- [x] `docs/api.md`
- [x] Bugs found on the way fixed, one commit each: health transitions lost within one
      millisecond; the Health tab and Resolved list showing an entry twice; health and signals
      flipping at a restart (see notes)

## Phase M4: Scrubber

Goal: the Topology page shows any covered moment, by mouse, keyboard and screen reader.

- [x] `/kit`: the scrubber, the health strip, change markers by actor, hatched gaps, the handle, in
      both themes, at 375 px and wide
- [~] Topology: the scrubber under the header, `?at=` in the URL, live paused with the "Showing …"
      bar, "Back to now"; snapping to moments where something changed (the moments come from the
      timeline, and history now says when it became whole; see notes)
- [~] Cards that exist across moments stay put (with `keep` in the layout; see notes for when they
      move); reduced motion respected
- [x] The slider's keys and `aria-valuetext`; palette "Topology at a moment…" and "Back to now"
- [x] The Topology page and its scrubber load as their own chunk, so the main bundle stops growing
      (the build already warns at 500 kB)
- [x] Browser: light and dark, keyboard only, the accessibility tree, 375 px and wide, two
      clusters connected, with the store off

## Phase M5: Compare two moments

Goal: what changed between two moments, on the map and in words.

- [x] Two handles; the union map with added, removed and changed cards; the list beside it with the
      changes in between; both moments read from history, "now" too (see Comparing two moments).
      The map's list view marks them too (see notes)
- [x] "Compare with now"; "Compare before and after" on Changes rows; ~~"Show on the map at this
      version"~~ "Map at this version" in the History tab; "Map when this opened" on issues
- [x] Browser checks as in M4: light and dark, wide and 375 px, keyboard on both handles, every way
      in

## Phase M6: Bookmarks and export

Goal: moments can be named and a window taken away.

- [x] Bookmarks: ~~migration 004's~~ migration 005's table, `storetest`, the endpoints, flags on the
      scrubber, the palette's "Go to bookmark…"
- [x] The export: the endpoint, "Export this window", `opscope.postmortem/v1`
- [x] The no-values test covers the export
- [x] On the scenario cluster: every scenario's breaking moment is visible on the health strip, and
      its export holds the breaking change

## Phase M7: Release

Goal: v1.8.0 is ready to tag.

- [x] `docs/deployment.md`: what the time machine shows and from what, how far back, the cache's
      memory, bookmarks and export under "history without login"
- [x] README features and screenshots; `CONTRIBUTING.md` (what to do when a kind should appear at T)
- [~] Fixes from v1.7 and housekeeping: Dependabot's open actions update (#26), branches merged long
      ago pruned (see notes: left to the maintainer)
- [x] Bugs found on the way fixed, one commit each (none in M7)
- [x] Every check CI runs: `make test`, `go vet`, `gofmt`, the frontend build, `make docker-build`
- [x] Image tag in `deploy/kubernetes/opscope.yaml` and the manifest URLs set to v1.8.0
- [x] Status line, design record table, release notes drafted (the tag is pushed by the maintainer)

## Not in this release

- **The Postgres backend, time partitions, advisory-lock leader election, multiple replicas, the
  Helm chart:** their own record and release, v1.9.
- **Lists and detail pages at a time:** the Topology page and the History tab cover the past in this
  release; the engine methods are there when a page wants them.
- **EndpointSlices, Events, status and usage at T:** not recorded (see
  [What "the cluster at T" is](#what-the-cluster-at-t-is)). Recording EndpointSlices would make
  pods' ready state at T exact; it can be weighed once diagnosis needs it.
- **Root causes:** diagnosis. This release shows what was there and what changed, not why it broke.
- **Summaries of history older than the window:** with time partitions, in the Postgres release.

## Open questions

1. ~~**Postgres in its own release.**~~ Answered: yes. The Postgres backend, leader election,
   replicas and the Helm chart are v1.9, and the rest of the engine plan moves along by one.
2. ~~**Keyframes.**~~ Answered: no snapshot copies; lists of versions every hour only if M1
   measures the direct query too slow.
3. ~~**How long pods are kept.**~~ Answered: 3 days, as now; the map says so beyond that.
4. ~~**Bookmarks.**~~ Answered: shared, in the store.
5. ~~**Export format.**~~ Answered: JSON only in this release.

## Phase notes

### M0: Plan (2026-12-07)

- Written after a check of `main` at `2f329e7` (v1.7.0): CI green, no open issues, the store,
  ledger, graph and signals read for what the time machine can reuse.
- The main finding: v1.7's versions table already holds a whole object per change, so the engine
  plan's snapshot keyframes would mostly copy what is stored. `StateAt` reads versions directly.
- Two things found in the code that the plan didn't expect: retention deletes a version that was
  still current inside the window (fixed by the new rule in M1), and EndpointSlices and `status`
  aren't recorded (shown as `not_recorded` at T).
- A first draft had `state` and the graph engine importing each other; the engine is now given a
  rebuild function (`SetPast`), as it is given health.
- All five open questions answered as proposed in review.

### M1: State at a time in the store (2026-12-07)

- **`ObjectsAt(ctx, ObjectsQuery, fn)`** calls `fn` with every object that existed at `At`, as its
  newest version then, in UID order, filtered by namespaces (`""` for cluster-wide objects) and
  kinds. A deleted object's newest version is its deletion, so it isn't called. `CompleteSince`
  answers per class (changes, pods, health): the later of when the cluster's history began and
  what retention recorded. Both are in `storetest`, so the Postgres backend in v1.9 inherits them.
- **The query plan is what migration 003 aimed for:** `SEARCH v USING INDEX versions_at
  (cluster=? AND namespace=?)`, then for each object a search of the primary key for its newest
  version at T. Reading the rows alone takes 6–7 ms for a namespace whether the cluster's history
  holds 1,000 or 10,000 objects.
- **Measured** (`OPSCOPE_STATE_AT_OBJECTS=… go test ./internal/store/sqlite -run StateAtCost -v`,
  on this Mac). A generated history of objects in namespaces of 1,000 (a third Deployments, the
  rest pods, both without status), each changed every 12 hours to 5 days over 14 days, a tenth
  deleted along the way. The moment asked for is day 10:

  | History | Asked for | Objects | Query (rows only) | Decode into typed objects | Total | Typed objects hold |
  | ------- | --------- | ------- | ----------------- | ------------------------- | ----- | ------------------ |
  | 1,000 objects, 4,365 versions, 4.6 MiB | one namespace | 754 | 15 ms (6 ms) | 12 ms | 27 ms | 4.7 MiB |
  | 10,000 objects, 43,447 versions, 45 MiB | one namespace | 759 | 17 ms (7 ms) | 12 ms | 29 ms | 4.7 MiB |
  | 10,000 objects | one namespace, now | 663 | 12 ms (3 ms) | 11 ms | 22 ms | 3.8 MiB |
  | 10,000 objects | the whole cluster | 7,545 | 152 ms (68 ms) | 120 ms | 272 ms | 43.8 MiB |

  So: no keyframes (open question 2's fallback isn't needed), the 300 ms target has room for the
  graph and slower nodes, and the whole-cluster row is why rebuilds stay per namespace: 44 MiB for
  one moment would be a sixth of the memory limit. Decompressing is about half the query's time.
- **The retention rule's cost.** On the 10,000-object history at its end, with a 7-day window for
  objects and 3 days for pods, the old rule would delete 8,070 and 21,250 versions, the new one
  5,253 and 17,437. The 2,817 and 3,813 kept are 1.65 MiB and 3.28 MiB: one version per object
  that changed in the window, at most. That is the bound in general: about 0.9 KB for each object
  that exists, a fixed amount that doesn't grow with time. v1.7's churn scenario (five Job pods a
  minute) adds almost nothing: a pod that lives a minute has its versions replaced within that
  minute, so only the pods alive at the window's start keep one more. It wasn't run again on a
  kind cluster; the generated history and that bound answer the question without a 15-minute run.
- **Found: health transitions had the same hole.** Retention deleted any transition older than 30
  days, including an object's newest. A Deployment healthy for 40 days would have had no health at
  any T, and the Signal engine reading history after a restart would have lost when it became
  healthy. Transitions now follow the versions' rule, and those of an object history no longer has
  a version of go once they're older than the window.
- **Retention by size records what it removes.** It now picks versions by when they were replaced,
  oldest first (it picked by their own time before), and moves `CompleteSince` past each removed
  row's replacement. Transitions go by the same order, then resolved occurrences and gaps, and
  `CompleteSince` for health moves past them. When nothing is left that may go, it stops, as before.
- **Upgrading from v1.7.** Its rule deleted older versions by their own age, so a database it kept
  may have holes up to now. It always deleted an object's oldest versions first, so migration 003
  records, per cluster and class, the newest "first remaining version" among objects that lost
  some. Everything else the old rule removed is older than the window, and the first retention run
  under v1.8, a minute after startup, records that. A deleted object whose rows were all removed by
  size, before the upgrade, leaves no trace; that needed the volume to be 80% full.
  `TestUpgradeRecordsWhatOldRetentionRemoved` takes a database back to schema 2 and checks it.
- **Tests.** `ObjectsAt` at a version's exact time, between versions, at a deletion, now, before
  anything, by namespace and cluster-wide, by kind, in UID order. `CompleteSince` before and after
  retention, for a cluster younger than the window, after a run with a longer policy, after
  removing a cluster. `WindowStaysWholeByAge` and `WindowStaysWholeBySize` generate a month of 120
  objects with health, read every 5 hours before and after retention, and compare every moment
  `CompleteSince` still covers. With the old rules put back, `WindowStaysWholeByAge` fails at 216
  moments. "During a gap" isn't a store test: the store doesn't know what a gap means for a
  moment, so `uncertain` is tested in M2 with `StateAt`.
- **Fixed on the way:** `TestReopenKeepsHistory` expected schema 2 and now follows the migrations.
- **Checks:** `make test`, `go vet` (also for Linux), `gofmt`, `go test -race` for the store and the
  ledger, the frontend's tests.

### M2: Engines take `at` (2026-12-07)

- **What was built.**
  - `graph.Engine.ReadAt` builds a cluster's graph at a moment from a `graph.Past`, through the
    same builders as the live graph, and keeps it in a cache of graphs with a memory cap.
  - `state.States` is that `Past`, reading the store.
  - `graph.Compare` and `graph.Union` compare two snapshots.
  - `signals.Engine.HealthAt` and `OpenAt` give health and open signals at a moment, from
    history.
  - `main` wires the store, the Signal engine and the graph engine together. The time machine
    adds about 35 KB to the binary: the type registry it decodes with was already linked in.
- **Changed from the plan.**
  - `ReadAt(ctx, cluster, namespace, at, fn)` instead of `GraphAt` returning a graph. It's shaped
    like the engine's `Read`, so the server's handlers take either, and a graph handed to `fn` can
    be dropped from the cache once `fn` returns.
  - There's no `State` value and no cache of typed objects. Versions stream from the store
    through `Decode` into the graph, which keeps names, labels and edges only. The cache holds
    graphs, so whole-cluster rebuilds are affordable and the plan's "a whole cluster is never
    rebuilt" is dropped from "Not in this release".
  - The cache is keyed by the moment, not the newest change before it (see Memory and speed).
  - A graph `Object` gains `Recorded`, so a node rebuilt from history has no status text, and
    `Query.At` is accepted when it is the graph's own moment.
- **Which kinds a graph of the past can hold** follows how Opscope reads them in the cluster now:
  - A kind it's forbidden to list now, or that isn't installed, is named in `partial` with the
    same codes as live; history couldn't have recorded it either.
  - EndpointSlices are `not_recorded`.
  - Pods older than their window are `not_kept`.
  - With no collector for the cluster (live data off, say), every recorded kind is readable.
- **Decoding.**
  - Built-in kinds are decoded with client-go's scheme into the types the cache holds; Gateway
    API kinds into unstructured objects, as the dynamic client gives them.
  - ConfigMaps' and Secrets' `data` hold per-key hashes in history (and a Secret's `data` must be
    base64), so it's dropped on the way back; nothing in a graph reads it.
  - The resourceVersion comes back from the version's record, since normalization drops it.
- **Checked against the live map, in Go** (`state.TestHistoryMatchesLive`). Every object in
  `test/scenarios`, plus a hand-made rollout for what controllers add (owner references, a
  scheduled pod, an EndpointSlice), goes through the collector's trim, the ledger's `Describe`,
  SQLite, `States.Objects` and `graph.Build`. The result equals the live graph of the same objects,
  minus EndpointSlices and status text, across every edge kind. Breaking `Decode` (not restoring
  the resourceVersion) makes it fail at 115 nodes and edges.
- **Checked against a real cluster** (`TestTimeMachineAgainstCluster` in `backend/`, opt-in).
  - The setup: a kind cluster of my own, `opscope-tm`, with the topology, workloads, issues,
    changes, rollouts and storage scenarios, and Opscope from this branch recording it.
    `changes.sh live` made its nine changes.
  - For each of 9 namespaces, the live map from the running server's API and the same namespace
    rebuilt from its database three seconds later match: every node, edge, field, dangling
    selector and health state, including the failing pods in `issues-test`. Rebuilds took 2–7 ms.
  - The only differences were resourceVersions, 1 to 36 per namespace. History records a version
    per change of spec or metadata; the live objects' resourceVersions also move with status
    writes. That's correct, but it means "compare with now" must read now from history (now in
    Decisions and M5).
  - Comparing 17:52:05 (after history began, before the script) with now in `changes-test` lists
    exactly what the script did:
    - the worker Deployment deleted and made again, as a removed and an added UID with their
      ReplicaSets and pods
    - shop's rollouts: three new ReplicaSets, two old pods replaced by three after the HPA's
      scale-up
    - the Service's `selects` edges gone after Argo CD broke its selector
    - the ConfigMap and Secret changed
  - No ledger bug was found, so there are no fix commits.
- **Measured** (`OPSCOPE_STATE_AT_OBJECTS=… go test ./internal/state -run GraphAtCost -v`). A
  generated cluster of apps (a Deployment, a ReplicaSet, three pods on three nodes, a Service, a
  ConfigMap and a Secret each) in namespaces of about 1,000 objects, read through the engine,
  snapshot included:

  | Cluster | Asked for | Nodes, edges | Uncached | Cached | Cached graph holds |
  | ------- | --------- | ------------ | -------- | ------ | ------------------ |
  | 1,003 objects | its one namespace | 1,003, 2,250 | 21 ms | 1 ms | 1.5 MiB (1.6 KiB a node) |
  | 10,003 objects | one namespace | 1,003, 2,250 | 40 ms | 1 ms | 1.5 MiB |
  | 10,003 objects | the whole cluster | 10,003, 22,500 | 230 ms | 9 ms | about 26 MiB (2.6 KiB a node) |

  The cache counts 3 KiB an object against its 32 MiB cap.
- **Open signals at a moment** keep their last recorded count and last-seen time: an occurrence
  is one row, updated as it goes. Their state at the moment is "open", whatever happened after.
- **Tests.**
  - `graph`: `TestCompare`; `TestReadAt` (no `Past`, no moment, the graph's own moment in
    queries, the same namespace as live minus what history doesn't keep, the cache, recent moments
    not kept, errors not kept); `TestReadAtPartialAndElsewhere` (routes attached from other
    namespaces, a backend read from elsewhere and nothing else there, `not_kept` pods, forbidden
    Secrets, `uncertain`, the cap).
  - `signals`: `TestHealthAt`, `TestOpenAt`.
  - `state`: `TestHistoryMatchesLive`, `TestRebuildIsDeterministic` (twice, and after reopening
    the store), `TestMoment` (no history, before it, after now, inside a gap, at a relist, pods
    beyond their window, past retention), `TestDecode`.
  - `storetest`: occurrences open at a moment.
- **Checks:** `go vet`, `gofmt`, `go test ./...`.

### M3: API (2026-12-08)

- **`?at=` on every graph endpoint** goes to `graph.Engine.ReadAt`; no `at`, or `at=now`, is the
  live graph as before. The answer is the same shape with `built: "history"`, `at` and
  `uncertain`.
  - A moment history can't give is a `409`: `before_history` with `historySince` (the oldest
    moment it can give), or `no_history`. A moment after now is a `400`, `not_yet`. The store
    failing is a `500`.
  - The answer doesn't carry `historySince` as the plan said: the scrubber reads the range from
    the timeline, which has it, and only an error needs to say it.
- **`/graph/compare`** reads both moments from history ("now" two seconds back, as M2 found it
  must). It answers both moments' info, the union with each node and edge marked, what differs
  about each changed node, and counts. It doesn't list the changes between, as the plan said:
  `/changes?namespace=&since=&until=` already lists them, grouped as the Changes page shows them,
  and the page asks for them there.
- **The health strip** is `/changes/timeline?health=1`, a `health` list beside the buckets (not
  fields in each bucket: a list is left out whole when it isn't asked for).
  - It's worked out by `changes.HealthCounts` from three things: the transitions, the deletions in
    the change log, and which objects existed at the range's start. The Signal engine forgets a
    deleted object's health without a transition, so a failing pod that's deleted would otherwise
    count for ever.
  - For one namespace, transitions need their namespace. `bus.HealthChanged` had it but the store
    dropped it. Migration 004 adds the column and fills it for existing rows from their objects'
    versions; a transition about an object history no longer has a version of keeps none, and
    counts only for every namespace.
  - Events at the same moment are applied together before counting, and a bucket counts what it
    carried in only if nothing happened at its very start. Otherwise a transition exactly on a
    boundary, or two objects swapping at one moment, showed counts that never existed (found by the
    server test, fixed before it was ever right).
- **`ObjectsQuery.WithoutObjects`** lists which objects existed and their versions without reading
  the objects; the health strip uses it.
- **Checked on the kind cluster.** The server was restarted overnight (the machine slept), so it
  ran migration 004 on a database written since yesterday, and recorded the night as a gap.
  - At 17:52:05, `changes-test` is rebuilt as it was before `changes.sh`, with health. A moment
    inside the night's gap says `uncertain` with the gap. Before history is the `409` with
    `historySince` 17:52:01.61; a moment next year is the `400`.
  - `find` at a moment without a namespace rebuilds the whole cluster.
  - Compare 17:52:05 → 18:00 in `changes-test` gives 9 added, 5 removed, 6 changed, as in M2's
    check.
  - `issues-test`'s health strip shows 12 failing at 17:52 rising to 17 a minute later, as the
    scenario's pods started failing.
- **Bugs found, and fixed one commit each.** Comparing yesterday with now showed two objects in
  `issues-test` gone healthy that are broken on purpose. The history behind that was wrong, for
  three reasons, all in released code:
  1. **Health transitions lost within one millisecond (v1.7).** Transitions are keyed by object
     and millisecond, and a second one in the same millisecond was dropped. At a restart the
     Ingress `old` went failing → healthy → failing within 0.1 ms; the second was lost, and
     history said `old` was healthy while it was failing. Now a second transition moves the first
     on (it keeps its From and takes the new To), and one that ends where it began goes. It's in
     the conformance suite.
  2. **The Health tab and the Issues page's Resolved list showed some entries twice (v1.6).**
     Merging what's in memory with what's stored compared `time.Time` values, which carry a time
     zone: the store's are UTC, memory's local. In a container the zone is UTC and it never
     showed; run locally, it does. They're now compared by millisecond.
  3. **Health and signals flipped at every restart (v1.6).** A live world evaluates each object as
     its kind arrives. After a restart, Services are listed before pods, so a Service whose
     selector matches nothing was "healthy" (the detector says nothing while pods can't be read)
     and its restored health flipped. Nothing re-checked it once pods arrived, since a pod only
     re-checks the Services that select it, so a minute later its restored signal was closed
     "between the stop and now", and it stayed healthy until something touched it. An Ingress
     listed before Services was briefly "backend missing" the other way.
     - Now a live world settles first. It evaluates nothing until it has every kind it can read
       (or 30 seconds have passed, for clusters where some kind never arrives, such as pods read
       per namespace), and then evaluates every object once. It settles before it says it's
       complete, so no reader sees the health it had before.
     - `TestRestartSettlesBeforeEvaluating` plays the restart. Without the fix it fails as the
       cluster did.
  - **Checked by restarting Opscope on the kind cluster twice with the fixes.**
    - The first restart wrote only corrections of the damage the unfixed one had done. `old` and
      `web`'s signals continued and their health went back to failing. Four Services whose
      occurrences the bug had closed were found again and raised two minutes later, after their
      wait.
    - The second restart, from consistent history, wrote nothing at all. Over the 2½ minutes
      after it, longer than any detector's wait, there were no transitions and no signal
      opened or closed. The 42 open signals continued, and the one-second stop is a gap.
- **Tests:**
  - `server`: `TestGraphAt`, `TestGraphAtErrors`, `TestGraphCompare` and `TestTimelineHealth`.
  - `changes`: `TestHealthCounts` (deletions, namespaces, a swap at a bucket's start).
  - `signals`: `TestRestartSettlesBeforeEvaluating` and `TestMergeWithHistoryAcrossZones`.
  - `storetest`: transitions by namespace, two in one millisecond, and `WithoutObjects`.
  - `sqlite`: the upgrade test also undoes migration 004 and checks the namespaces it fills.
- **Checks:** `go vet` (also for Linux), `gofmt`, `go test ./...`, `go test -race` for signals,
  server, changes and graph.

### M4: Scrubber (2026-12-08)

- **The scrubber** (`components/Scrubber.jsx`) sits under the Topology page's header, for a
  namespace's map, an object's, or a search, whenever there's a history store.
  - It draws changes as bars coloured by actor class, and a health strip under them, red while
    something is failing and amber while degraded. Gaps are hatched, and the time before history
    was whole is greyed out.
  - Its range is 1h, 6h, 24h, 7d or everything kept (`?range=`, 24h unless named).
  - The handle is a slider: ← and → step to the previous and next moment, Shift with them one
    bucket, Home the oldest moment, End now. Its `aria-valuetext` says the moment and the health
    then ("18:32:18, 36 minutes ago; 1 degraded").
  - Dragging snaps to the latest moment at or before the pointer; the right end is now. Each
    moment replaces the URL's `?at=`, so scrubbing doesn't fill the browser's history.
  - In the past, the handle turns Signal orange, the moment is said in words, and "Back to now"
    appears. At now it's neutral.
- **The page at a moment** keeps the map up while the next moment loads (`useApi`'s new
  `keepKey`; an error for the new moment drops the old map rather than leaving it up as if it were
  the answer).
  - Live updates pause: a moment in the past doesn't change.
  - A bar says which moment is shown, with "Back to now". A moment inside a gap says Opscope
    wasn't watching. Pods not kept that far back are said.
  - A moment history can't give says why: history doesn't go back that far, with "Go to the
    oldest moment"; no history store, with "Show it now"; a moment that hasn't happened.
  - The map's own "can't read" note leaves out the history reasons (`not_recorded`, `not_kept`),
    and a group of pods with no status text at all shows none rather than "2 Unknown".
- **Palette:** "Topology at a moment…" focuses the handle; "Back to now" when the map is in the
  past.
- **The bundle:** the Topology page loads as its own chunk (53 kB, 18 kB gzipped). The main bundle
  is 468 kB, and the build no longer warns.
- **Added to M3's API:** the timeline with `?health=1` lists `moments` (changes, transitions and
  gap edges in the range, the newest 5,000) and `completeSince`. The bar needs to know where
  something happened and where it can start; `changes.Moments` reads both from the store.
- **Found: the start of a history wasn't whole.** `tm`'s history began at 17:52:01.61, but the
  first versions of what was already there were written over the next minute, up to 17:53:00, as
  the collector's first lists came in (the cluster was just set up). So the first moments showed
  part of the namespace or none of it.
  - The ledger now calls `Store.MarkComplete` once every kind it records has its first list (or
    is settled as one that can't be cached), and `CompleteSince` is at least that.
  - The scrubber starts there, and a moment before it is the "doesn't go back that far" answer.
  - Checked by adding the same kind cluster again as `tm2` (a new history). Its 204 first
    versions were written between 13:33:01.003 and .013, and it was marked whole at .014. Its
    first moment is the whole namespace. (At first I read that 12 ms as the mark coming too early;
    it wasn't: the ledger waits for namespaces before it starts, so by then the first lists were
    in.)
  - A database from before this has no mark, so its first minute can still be partial: `tm`'s is.
- **Found: a moment at a gap's very end was said to be uncertain.** At a gap's end the ledger has
  reconciled what it missed, so the state is whole. "Inside a gap" is now strictly between its
  ends. Dragging into a gap snaps to its start, the last moment before it, so the bar never lands
  on an uncertain moment by itself; a link with `?at=` inside one still says so.
- **Cards that stay put.** Stepping from moment to moment first moved most cards by 10–50 px:
  - every column's rows recentre around their connections
  - a column that appears, like ReplicaSets during a rollout, shifts the columns to its right

  `layout` gains `keep`: the previous layout's columns stay, empty or not, and its cards are held
  to their rows; new cards fit in around them. The Topology page asks for it at a moment in the
  past; the live map closes up as before.
  - Stepping back and forth across `changes.sh`'s rollouts on the kind cluster now moves no card,
    except where a new card has to fit between two (two ReplicaSets moved 1 px).
  - A column seen for the first time still pushes those to its right, once.
  - Positions don't animate. Edges are drawn from the positions, and moving cards with edges that
    jump would be worse. Reduced motion is the global rule in `base.css`.
- **Checked in the browser** on the kind cluster:
  - light and dark themes, wide and at 375 px (no sideways scroll; the list takes over there)
  - keyboard only: the handle's keys, the palette's two commands, focus staying on the handle
  - the accessibility tree; the range buttons now say "the last hour", not "1h"
  - dragging
  - an object's map and a search at a moment
  - a moment before history, and `OPSCOPE_STORE=off` (no scrubber, and a link with `?at=` says
    there's no history)
  - two clusters: `tm2`'s history is its own, and a moment from yesterday there is "doesn't go
    back that far"
- **Tests:**
  - frontend: `scrubberRequest.test.js` (the URL, snapping, stepping, words), a moment in
    `topologyRequest.test.js`, `layout.test.js`'s two `keep` cases, and `view.test.js` (no status,
    the history reasons).
  - Go: `TestMoments`, the timeline's `moments` and `completeSince`,
    `TestLedgerMarksHistoryWholeAfterTheFirstLists` and `MarkComplete` in the conformance suite.
    `TestMoment` adds a gap's edges.
- **Checks:** `go vet`, `gofmt`, `go test ./...`, the frontend's tests and build.

### M5: Compare two moments (2026-12-08)

- **`?from=`** (the earlier moment) turns a namespace's map into a comparison with `?at=`, or with
  now when there's none: the page asks `/graph/compare`, which reads both from history. Only a
  namespace's map compares; an object's and a search's don't (`topologyRequest`'s `compare`).
- **On the map**, added cards are outlined green, removed ones dashed and faded, changed ones
  amber, and each carries a tag in words ("Added", "Removed", "Changed"); their names for screen
  readers say it too. A group of pods is added or removed when every pod was, otherwise changed,
  and says the counts ("1 added, 1 removed") on its last line (`compareOf`). An edge merged from
  several pods is "same" unless every one of them came, or every one went. Edges that came are
  green, those that went dashed; `layout` now carries an edge's `compare` through. Places are kept
  as at a moment in the past (`keepPlaces`).
- **The scrubber** gets "Compare": an earlier handle, one moment before the later one, which can't
  pass it; the stretch between is shaded. Each handle is its own slider (with ← and →, Shift, Home;
  End only on the later one). Dragging moves the nearer one. "Stop comparing" takes it away.
- **Under the map,** "What's different": the counts, the added, removed and changed objects by kind
  and name (linked while they exist; a changed one says what: version, presence, health, edges),
  and the changes recorded in between, from `/changes?since=&until=`, in the Changes page's own list.
- **Words for two moments** (`pairText`): "14:00:00, 2 hours ago → now", and for two in the same
  second, a change's before and after, "just before and after 14:02:10".
- **Ways in:** "Compare with now" in the bar at a moment and in the palette (with "Stop comparing");
  "Compare before and after" on every change in a namespace, from just before it (or from the
  start of the gap it was made in) to when it was seen; "Map at this version" on each version in
  the History tab, for the kinds the map draws; "Map when this opened" on issues, around the object
  or the pods' workload.
- **Found and fixed:** the bar's "Compare with now" set the earlier moment without clearing `?at=`,
  so it compared a moment with itself. It now does what the palette command does.
- **Checked on the kind cluster:** `changes-test` from before `changes.sh` to 18:00 (9 added, 5
  removed, 6 changed, as M2's check found); before and after Argo CD broke the Service's selector
  (the Service changed, its pods lost their `selects` edges); the History tab's links (version 3,
  the bad tag rolling out); an issue's link; both handles' keys; dark mode and 375 px.
- **The list view** (what 375 px shows, `TopologyList`) was committed without the marks, and
  finished after. Each row carries the same tag as a card, with a line down its left edge; a
  removed row is faded. A changed row says what differs ("What differs: version, edges"), a group
  of pods its counts, and each pod of a group its own mark. A connection that came or went says so
  ("Owns ReplicaSet shop-866d9485b (added)"). A pod with no status at all, in the past, is listed by
  name rather than "(Unknown)".
- **A removed object doesn't link** (`pageOf`), in the list or the map's panel. It's gone, and a
  page of the same name now is another object, as the old and new `worker` Deployments showed. A
  group of pods still links to its workload, which may still be there.
- **Tests:** `topologyRequest.test.js` (comparing, namespace only), `scrubberRequest.test.js`
  (`topologyLink`, `withCompare`, `pairText`), `view.test.js` (`compareOf`, merged edges, no page
  for a removed object).
- **Checks:** `go vet`, `gofmt`, `go test ./...`, the frontend's tests (208) and build.

### M6: Bookmarks and export (2026-12-08)

- **Bookmarks** are a table of their own (migration 005: the bookmarks table, since 004 became
  transitions' namespace in M3) and three endpoints: list, add (`{name, namespace, at}`), remove.
  - They're in the conformance suite, and removing a cluster removes its bookmarks.
  - Since anyone who can open Opscope may write them, the server holds them to a name of 1–100
    characters, a namespace's name or none, a moment that has happened, and 500 a cluster. The ID
    is random, made by the server.
- **On the page,** the bar has a flag over each bookmark of the namespace or the whole cluster;
  each is a button that goes to its moment.
  - Under the bar, "Bookmark this moment" opens a short form for the name (Enter keeps it, Escape
    cancels).
  - "Bookmarks (n)" lists them with Go and Remove.
  - Palette: "Bookmark this moment", and "Go to bookmark…" with each one under "Bookmarks".
- **The export** is `GET /export?namespace=&from=&to=`, a download named for the cluster, the
  namespace and the window (`opscope.postmortem/v1`).
  - It holds:
    - the namespace's objects as history kept them at the window's start
    - the changes in the window with their diffs, oldest first, at most 5,000
    - the health transitions, the signals open at some moment of it, and the gaps
    - notes on what history doesn't keep
  - A ConfigMap's or Secret's data is its keys, each "(value not kept)" (`changes.Masked`), so
    the hashes history keeps of values don't leave the store either.
  - "Export …" under the bar covers the two moments compared, or the bar's range up to now; the
    button says which.
- **The no-values test** for the export (`TestExportHoldsNoValues`) runs a Secret and a ConfigMap
  with known values through the collector's trim and the ledger's `Describe` into the store, as
  the ledger records them. It then searches the exported file for the values, plain and base64,
  and for every hash the store keeps of them. Without the masking it finds four of the hashes.
- **Checked on the kind cluster:**
  - Bookmarked 17:52:05 in `changes-test` as "before changes.sh": its flag appeared, and the
    palette's "Go to bookmark…" went back to it from now.
  - The export of `changes-test` from there to 18:00 holds the namespace's 12 objects, the
    ConfigMaps' and the Secret's keys as placeholders, the 42 changes with every one `changes.sh`
    made (memory limit, bad tag, Helm's ConfigMap edit, the restart, Argo CD's selector, the
    scale-up, the Secret key) with their actors, and the Service's open signal. Its only long hex
    strings are the IDs of changes and signals.
  - Every scenario namespace's breaking moment shows on its health strip. `changes-test` turns
    amber at 17:55, two minutes after Argo CD broke the selector (the detector's wait).
    `issues-test`, `workloads-test`, `rollouts-test` and `storage-test` were applied broken, and are
    failing or degraded from their first minute.
  - An export from 17:52:01.61, `tm`'s first moment, has an empty state: that history is from
    before M4 marked histories whole, and its first minute is partial (see M4's notes).
- **Tests:** `storetest`'s `Bookmarks`; `server`'s `TestBookmarks` (adding, listing, the limits,
  removing, no store) and `TestExportHoldsNoValues` (also the file's name, its shape and its
  errors); `scrubberRequest.test.js` (`bookmarksFor`, `exportHref`).
- **Docs:** `docs/api.md` describes the bookmarks and the export. The deployment guide's "history
  without login" gets bookmarks and the export in M7, with the rest of the release's docs.
- **Checks:** `go vet`, `gofmt`, `go test ./...`, the frontend's tests and build.

### M7: Release (2026-12-08)

- **Memory, measured** on the real server against the kind cluster, before writing it down: 86 MiB
  resident at rest, 118 MiB after 360 namespace moments, 124 MiB after whole-cluster moments and
  comparisons. The cache's own heap is 25.6 MiB (about 2.4 KiB a node), under its 32 MiB cap; the
  rest is the garbage collector's slack, which the manifest's `GOMEMLIMIT` bounds.
- **`docs/deployment.md`:**
  - "The time machine": what a moment shows and doesn't, how far back, gaps, when a new history is
    whole.
  - "Bookmarks and the export"; Memory gains the cache; Disk says a version is kept until the
    one that replaced it is older than the window (at most one extra version, about 1 KB, per
    object).
  - Giving people access adds the export and bookmarks to "history without login".
  - Upgrading from v1.7: only the image changes; the store is updated in place and a v1.7 started
    on it afterwards runs without history; the time machine starts at the oldest whole moment, and
    the first minute of a history v1.7 began may be partial.
- **README:** the time machine in Features (with compare, bookmarks, export and the ways in), the
  palette's commands and the bar's keys, bookmarks and the export under Security, and two
  screenshots in both themes: a namespace at a moment, and a comparison.
- **The screenshots** come from the v1.8.0 build on `opscope-tm`, after playing `changes.sh` in a
  namespace of its own, `shop`, then two more changes a few minutes apart (Argo CD putting the
  selector back, Helm adding an env var to `worker`), so the last hour's bar has a story. Headless
  Chrome at 1440 × 900 at 2×, scaled to 1600 × 1000, as for v1.7.
  - The first try was at 15:16:30, 43 seconds after the selector broke: the Service wasn't marked
    yet, since the detector waits before it raises "selector matches nothing". The shot is at
    15:18:00, inside the amber stretch.
  - The comparison, from just before `changes.sh` to now, finds 10 added, 5 removed, 6 changed.
- **`CONTRIBUTING.md`:** `internal/state` in the layout, and "Making a kind appear on the map in the
  past": recorded (`notRecorded` in the ledger and in `graph/past.go`), noise rules, `Decode` and
  `withData`, builders reading spec and metadata only, `crossNamespace`, and the two tests that
  check it.
- **Versions:** the manifest's image, the manifest URLs in the README and the deployment guide, the
  image tag table, the bug report's placeholder and `docs/api.md`'s health example (which also
  showed schema 1; it's 5) are v1.8.0. `check-manifest-tag.sh v1.8.0` passes.
- **Checks:** `go vet` (also with `GOOS=linux`), `gofmt`, `go test ./...`, `go test -race ./...`,
  `npm ci`, the frontend's tests (210) and build (the main bundle 471 kB, the Topology chunk 63 kB),
  and `make docker-build VERSION=v1.8.0`: the image (58 MB) answers `/api/health` with `v1.8.0`,
  schema 5.
- **Left to the maintainer:**
  - Dependabot's #26 (two actions updates, its checks green) is a merge on GitHub.
  - Fifteen local branches are merged into `main` (fourteen also on GitHub).
  - `npm audit` reports two high advisories in Vite 8.3.2 and its `launch-editor`, both in the dev
    server only; the built files don't contain it. `npm audit fix` moves Vite to 8.4.2 and also
    react-router 8.4 to 8.5, so it's a change of its own.

