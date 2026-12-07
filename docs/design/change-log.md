# Opscope: Change log

Opscope shows what the cluster looks like now, and since v1.6 what is wrong with it now. It can't
say what changed. When a Deployment starts crash-looping, the first question is usually "what was
different an hour ago?", and today the answer is in someone's shell history, a Git log or nowhere.
This record adds the **Change log**: a persistent ledger of every change Opscope sees to the
objects it watches. Each change is kept as a field-level diff, with **who made it** (a person with
kubectl, Helm, Argo CD or Flux, or a controller) read from the object's own `managedFields`, and
**risk tags** (image, limits, probes, config, …) that say what kind of change it was. On top of
the ledger it works out each workload's **last known good** version: the newest one that ran
healthy.

People see it in three places. A new **Changes** page lists what changed across the cluster, with
filters by namespace, kind, actor and risk. A **History** tab on every detail page shows one
object's versions and compares any two side by side. **"Diff vs last known good"** on an unhealthy
workload shows what changed since it last worked. The signals and health history from v1.6, which
are kept in memory today, are kept in the same store, so they survive a restart.

This is Opscope's first persistent data beyond saved clusters, and its first database. It is the
**State store, part 1** in the engine release plan: a `Store` interface with an embedded SQLite
backend in `/data`, as the storage design decided. The Postgres backend, multiple replicas, the
Helm chart and the time machine are v1.8. Opscope stays read-only, one image and one process, and
asks for no new permission in any cluster. The manifest gains a PersistentVolumeClaim, because
history in an `emptyDir` is lost whenever the pod is replaced.

This is v1.7.0 in the engine release plan. Phases are numbered **C0–C7** so they don't mix with the
build phases 0–8 or the D, G, I, L, P, R, S and T phases. All work happens on the `docs/change-log`
branch, one commit per phase, as in v1.4 to v1.6. Each phase is reviewed before it is committed,
and the next phase starts only after that.

**Status (2026-12-07):** done, released in v1.7.0, with the Changes page redesigned after C7.

**Legend:** `[x]` done · `[ ]` not done yet · `[~]` partly done or changed (see notes)

---

## Decisions

### The store

- **A `Store` interface, and one backend in this release: embedded SQLite.** The engines talk to
  the interface, never to a database. Only `internal/store` imports `database/sql`. This follows
  the storage design (2026-11-02), which settled the choice the engine plan left to this record
  (contract 10: "a single pure-Go dependency with a written reason, or standard-library files").
- **The written reason for SQLite (`modernc.org/sqlite`, pure Go):**
  - **One query layer for two backends.** The schema and the SQL are nearly the same as
    Postgres, which comes in v1.8. With bbolt, v1.8 would mean writing the query layer a second
    time.
  - **The queries are relational.** "Every change to these UIDs between T1 and T2", "the newest
    version of X before T", "when was X last healthy?" are indexed range queries. A key-value store
    or plain files would need indexes written by hand, plus compaction for retention.
  - **Pure Go keeps the image as it is.** The cgo driver would break `CGO_ENABLED=0` and the static
    multi-architecture build. The pure-Go driver doesn't.
  - **Measured cost:** the stripped `linux/arm64` server binary is 34.2 MB today. The driver adds
    about 4.4 MB (13%). It brings `modernc.org/libc`, `mathutil` and `memory`, plus four small
    modules (`go-humanize`, `go-isatty`, `go-strftime`, `bigfft`); `google/uuid` and `x/sys` are
    already in the tree.
  - **Rejected:** bbolt (hand-written indexes, and a second query layer in v1.8); standard-library
    files (the same, plus compaction written by hand); the cgo SQLite driver (breaks the build);
    a time-series database (the storage design explains why the ledger isn't time series).
    (Answered in review, 2026-12-05.)
- **One conformance suite, written now.** `internal/store/storetest` runs every `Store` method's
  contract against a backend. SQLite runs it in this release; Postgres runs the same suite in v1.8,
  so the two can't drift apart.
- **Migrations are embedded and run at startup.** Numbered SQL files in an `embed.FS`, with the
  schema version in the database. An older Opscope that finds a newer schema doesn't touch it: it
  runs without history, and the pages say why (fail clearly). A downgrade never corrupts a
  database.
- **One file: `/data/opscope.db`, in WAL mode.** Saved clusters stay as files in `/data/clusters`;
  moving them into the database would change something that works for no gain in this release.
- **One writer, batched.** The ledger writes from one goroutine, one transaction per second or per
  500 rows, whichever comes first. SQLite's page cache is capped (8 MiB to start; C1 measures it),
  so the store stays inside the memory budget (contract 13).
- **Configuration:** `OPSCOPE_STORE=embedded` (the default) or `off`. `postgres` is added in v1.8,
  with `OPSCOPE_DATABASE_URL`. `off` keeps Opscope as stateless as v1.6: no Changes page, no
  History tab, and they say why.
- **When `/data` can't be written,** Opscope starts without history and says so on every page that
  needs it, as it does for a missing permission. When live data is off (`OPSCOPE_LIVE=false`) there
  is no bus and so no ledger, and the pages say that too.

### What the ledger records

- **A change is what someone or something set, not what the cluster reports.** The ledger records
  changes to `metadata` (labels, annotations, owner references) and to `spec` (or `data` for
  ConfigMaps and Secrets). It doesn't record `status`: status changes are what the Signal engine
  turns into signals and health transitions, which are recorded separately. Two status fields are
  exceptions, because they say which version of something is actually running: a pod's
  `containerStatuses[].imageID` (the image digest) and each container's start time (see
  [effective time](#effective-time)).
- **Every kind in the cache is recorded, except Events and EndpointSlices.** Events are
  observations, not changes, and v1.6 already reads them as evidence. EndpointSlices change with
  every pod that starts or stops; the endpoints behind a Service follow from its selector and
  pods, which are recorded. Leases aren't watched at all.
- **Per-kind noise rules, as data.** A table of field paths to drop, per kind, before diffing:
  `metadata.resourceVersion`, `generation`, `managedFields` (the actor is stored separately),
  `deployment.kubernetes.io/revision`, `endpoints.kubernetes.io/last-change-trigger-time`, a
  ReplicaSet's `spec.replicas` (the Deployment controller's rollout steps), a node's heartbeats and
  everything else under `status`. `kubectl.kubernetes.io/restartedAt` is kept: it is how
  `kubectl rollout restart` shows up. Adding a rule is one more entry, and C3 measures noise on the
  scenarios against the plan's target: under one irrelevant entry per real change.
- **Objects are versioned.** Each change stores the field-level diff and the whole normalized
  object after it, compressed, as a new **version** of that UID. Normalized means trimmed by the
  noise rules and the cache's transform. Keeping whole versions, not only diffs, makes "this object
  as it was at T" and "compare version 3 with version 7" a single read, and gives v1.8 most of what
  its keyframes need. C1 measures what that costs per 1,000 objects.
- **The diff is Opscope's own, in Go, with no dependency.** It walks two JSON trees and lists
  `{path, op, old, new}`. Lists that Kubernetes merges by a key (containers, env, ports, volumes,
  volume mounts, tolerations by key) are matched by that key, so reordering isn't a change and the
  path reads `spec.template.spec.containers[web].resources.limits.memory`.
- **Creation and deletion are changes too.** A created object's version 1 is the whole object; a
  deleted one gets a deletion entry with its last version kept. A UID that comes back never does,
  so a Deployment deleted and made again with the same name is two histories. The History tab
  links them by name ("an earlier `web` was deleted at 10:02").

### Changes made while Opscope wasn't watching

- **A restart or a broken watch is never a silent hole.** The collector already publishes
  `CollectorGap` (relists, unreachable clusters, stopped collectors, lagging subscribers). The
  ledger stores each gap with its time range and reason. While running, the store writes a
  heartbeat once a minute, and once more on a clean stop; on startup, the time since the last
  heartbeat is a gap too (`opscope_stopped`).
- **After a gap, the ledger reconciles.** The objects in the collector's first list are marked
  `Initial`, so they aren't changes. The ledger compares each one with the newest version it
  stored. Anything different becomes a change that happened **"between"** the gap's start and end,
  not at the moment Opscope noticed it. A UID it knew that is no longer listed becomes a deletion
  in the same range. The same comparison runs after a relist and after the ledger's own
  subscription fell behind.
- **Pages never imply the history is complete.** The Changes page and the History tab draw each
  gap as a line in the list ("Opscope wasn't watching from 02:10 to 02:40; changes in that time are
  shown as one"). Every answer says how far back history goes (`historySince`).

### Who made a change

- **The actor comes from `managedFields`, which the cache already keeps** without `fieldsV1` (v1.4
  kept the manager names for this release). The entries whose `time` moved between the old and the
  new object, or that are new, are the managers of this change. Entries for the `status`
  subresource are ignored, since status isn't recorded.
- **Managers map to four classes, through a table that is data:**

  | Class        | Managers (examples)                                                              |
  | ------------ | -------------------------------------------------------------------------------- |
  | `person`     | `kubectl`, `kubectl-client-side-apply`, `kubectl-edit`, `kubectl-patch`, `kubectl-rollout`, `kubectl-scale`, `kubectl-set`, `k9s` |
  | `automation` | `helm`, `argocd-controller`, `argocd-application-controller`, `kustomize-controller`, `helm-controller`, `terraform-provider-kubernetes` |
  | `controller` | `kube-controller-manager`, `kube-scheduler`, `kubelet`, `operator` (Calico's), other `*-controller` and `*-operator` managers |
  | `unknown`    | anything not in the table, shown with its manager name                           |

  An unknown manager's name is still shown, so nothing is hidden by the classification. A rule pack
  in v1.13 can add rows.
- **Where it came from, when the object says so.** Helm's `meta.helm.sh/release-name`, Argo CD's
  tracking annotation or `app.kubernetes.io/instance` label, and Flux's
  `kustomize.toolkit.fluxcd.io/name` and `helm.toolkit.fluxcd.io/name` labels give the release or
  application the change came from. The ledger keeps this as the change's `source`. Fix guidance
  in v1.11 reads it to say where to fix something.
- **Never who, as a person.** `managedFields` names a program, not a user, and that is all Opscope
  can know without reading the API server's audit log, which is out of scope. The pages say
  "kubectl", never a name. The plan's word "human" becomes `person` for the same reason: it means
  someone ran a command, not who.
- **The time is when Opscope saw the change.** `managedFields` times have one-second resolution and
  only say when a manager last wrote, so they are shown as evidence, not used as the change's time.

### Risk tags

- **Each change gets the tags of the fields it touches**, from a table of field paths: `image`,
  `resources` (requests and limits), `probes`, `env`, `config` (a ConfigMap's or Secret's content,
  or which ones a pod uses), `selector`, `replicas`, `ports`, `scheduling` (node selectors,
  affinity, tolerations, taints, cordons), `storage` (claims, volumes, classes), `routing`
  (Ingress rules, routes, backends), `restart` (`restartedAt`), `lifecycle` (created, deleted) and
  `metadata` (labels and annotations only). The plan's list, plus `ports`, `scheduling`, `storage`,
  `routing`, `restart` and `lifecycle`, so every change has at least one tag.
- **Tags are an API, like the signal vocabulary.** Diagnosis in v1.10 scores suspects by them, so
  tags are added, never renamed.

### ConfigMaps and Secrets

- **ConfigMaps: which keys changed, not their values.** The cache keeps only a content hash today
  (v1.4). The transform will also keep a short hash per key, so the ledger can say "keys `LOG_LEVEL`
  and `DB_HOST` changed, `FEATURE_X` added" without storing a value. Values stay out of the cache
  and the store, as now: people put things in ConfigMaps that should have been Secrets, and the
  detail page reads values directly when someone looks. (Answered in review, 2026-12-05.)
- **Secrets: key names always; which keys changed only with the optional Secret role.** Without
  the role, Secrets aren't in the cache, so there is nothing to record. With it, the transform
  computes an HMAC-SHA256 of each value, keyed with a random secret Opscope generates once and
  keeps in `/data` (mode 0600), and drops the values as it does now. A plain hash of a weak
  password could be guessed offline from a copy of the database; a keyed one can't without the key.
  The API only ever answers "changed" or "unchanged" per key; it never returns a hash. Contract 11
  holds: no Secret value reaches `/data` or an answer.
- **A test proves it,** like v1.6's log test. It runs Secrets and ConfigMaps with known values
  through the whole pipeline, then searches the database file, every API answer and Opscope's own
  log for those values.

### Effective time

- **A change and the moment it takes effect are recorded separately**, as the plan asks. Editing a
  ConfigMap that a pod reads through `env` changes nothing until the pod's containers start again.
  So the ledger also records, for each container start, what the container started with: its image
  digest and the content hashes of the ConfigMaps and Secrets it references (Secrets only with the
  Secret role; without it, which Secrets it references and nothing more). Diagnosis can then
  link "ConfigMap edited at 10:00" to "the container that started at 14:00 with the new hash is
  the one failing".
- **Only when something differs.** A crash-looping container restarts every few minutes with the
  same image and config. An effective record is written only when the digest or a hash differs
  from that container's previous start, so a crash loop writes nothing new.
- **Image digests catch moved tags.** When pods of one workload report a different `imageID` for
  the same image reference, the workload gets an `image` change: "`web:latest` now resolves to
  `sha256:4f1…` (was `sha256:9ab…`)", with the actor `unknown`: nobody changed the object, the
  registry did.

### Last known good

- **A workload's last known good (LKG) is the newest version that was healthy for five minutes
  in a row** while it was current. It covers Deployments, StatefulSets and DaemonSets, the
  workloads whose health v1.6 reads from their own signals (`replicas_unavailable`,
  `rollout_stuck`, …): never inferred from neighbours. A CronJob's only signal is
  `reference_missing`, which says nothing about whether its runs succeed, and a Job runs once, so
  neither gets an LKG in this release. Five minutes keeps a rollout
  that is briefly healthy before it starts crash-looping from counting. (Answered in review, 2026-12-05.)
- **LKG is computed from stored history, not kept as a flag.** It is a query over versions and
  health transitions, so it is correct after a restart and can be asked for any time
  (`LKG(uid, at)`, contract 2), which diagnosis needs in v1.10.
- **For objects that aren't workloads**, "Diff vs last known good" follows the object to what it
  belongs to: a pod uses its owner's, and a ConfigMap or Secret lists the keys changed since the
  LKG of each workload that uses it, from the graph's `references` edges.
- **No LKG is said plainly.** A workload that has never been healthy for five minutes since history
  began has none, and the page says that, with how far back history goes.

### Signals and health history

- **They move into the store.** v1.6 keeps health transitions in memory, capped at 10,000 per
  cluster, and resolved signals for an hour. The ledger subscribes to `HealthChanged`,
  `SignalRaised` and `SignalResolved` and stores transitions and each signal **occurrence** (its
  open and resolve times, count and evidence). `HealthChanged` gains the IDs of the signals behind
  it, which `Transition` already has.
- **After a restart, history continues.** The Signal engine works out what is open from the cluster
  again, as now. An occurrence that was open when Opscope stopped and is still open after it is
  continued, with the restart drawn as a gap; one that's no longer open is closed at "between the
  stop and the restart".
- **The in-memory cap stays** for what the engine needs live. History queries read the store, so
  the Issues page's Resolved tab can go back further than an hour (its range follows retention).

### Retention

- **By age, per class, with a size cap underneath.** Starting defaults, which C3 checks against
  measured growth: changes and versions 14 days; pod creations, deletions and effective records 3
  days (pods churn); health transitions, signal occurrences and gaps 30 days. A version that is a
  workload's current LKG is kept until a newer one replaces it, however old. (Answered in review, 2026-12-05.)
- **The store never fills its volume.** Retention also deletes the oldest rows once the database
  passes 80% of the filesystem it lives on (read with `statfs` from the standard library), and the
  store status says it did. `OPSCOPE_HISTORY_DAYS` changes the age for changes and versions;
  `OPSCOPE_HISTORY_MAX_BYTES` sets an absolute cap.
- **Retention runs hourly**, deletes in small batches so the writer isn't held up, and reclaims
  space with SQLite's incremental vacuum.
- **No summaries yet.** The plan mentions "full diffs for N days and a summary after that". A
  summary is only worth having once someone wants history older than two weeks; it can come with
  the Postgres backend's time partitions in v1.8.

### Clusters

- **Everything is keyed by cluster and UID** (contract 1). History of several clusters lives in one
  database.
- **A cluster is recognised by its `kube-system` namespace's UID,** recorded when its history
  starts. If a cluster ID later points at a different cluster (a kubeconfig context reused for a
  rebuilt cluster, as happened with multipass), the old history isn't mixed in: it is closed, and
  the new one starts fresh, with a note. Without `get` on namespaces this check is skipped, and the
  store status says so.
- **Removing a cluster in the UI deletes its history,** and the confirmation dialog says so. (Answered in review, 2026-12-05.)

### Pages

- **Changes page** in the Cluster group, after Issues (`g h`, palette "Changes" and "Changes in
  <namespace>"; `g c` is taken by Manage clusters). Newest first. Each row: when, the object
  (linked), a one-line summary ("memory limit 512Mi → 256Mi", "image web:1.4 → web:1.5", "3 keys
  changed"), the actor and source ("helm · release shop"), and the risk tags. Filters: namespace
  picker, kind, actor class, risk tag, and a time range (last hour, 24 hours, 7 days, all).
  Gaps appear as lines in the list. Updates live, like the Issues page. Built in `/kit` first.
  **Redesigned after C7:** a chart of changes over time first, then one sentence per change that
  opens to its details, with search and a Filters panel. See "Changes page redesign" in the phase
  notes.
- **A rollout is one row, not thirty.** The pods, ReplicaSets and effective records a Deployment's
  change causes are grouped under it (by owner and a short time window, like v1.6 groups pod
  signals), and open to show them. Pod changes don't show as rows of their own by default; a
  "Show pods" filter shows them. (Answered in review, 2026-12-05.)
- **History tab** on every detail page, after Events. Its shortcut is `5` everywhere, so Logs keeps
  `4` on pods and each tab keeps one key on every page. It shows the object's versions on a
  timeline with its health transitions alongside, each version with its actor, source and tags.
  Picking two versions shows a side-by-side diff in the existing YAML style, with only the changed
  parts expanded. Deleted predecessors with the same name are linked.
- **"Diff vs last known good"** on the detail page of an unhealthy workload, on its pods, and on
  Issues rows. It opens the History tab with the LKG and the current version picked, or says why
  there's no LKG.
- **The detail page's summary says when the object last changed**, and by whom ("Changed 12 min
  ago by helm"), linking to the History tab.
- **Palette:** "Changes", "Changes in <namespace>", "History" and "Diff vs last known good" on
  detail pages.
- **Topology doesn't change in this release.** Drawing the graph as it was at a time is the time
  machine (v1.8).

### Security

- **History without login.** Anyone who can open Opscope can now read what changed and when, for as
  long as retention keeps it, not only what is there now. `docs/deployment.md` says so in
  [Giving people access](../deployment.md#giving-people-access), next to the port-forward and proxy
  options, and the security notes in the README say it too, as the plan asks.
- **What is stored is listed in the docs:** object metadata and specs as the cache keeps them, key
  names and keyed hashes for Secrets (with the role), per-key hashes for ConfigMaps, actors,
  health and signals. Never Secret values, ConfigMap values or log lines.

### Memory and disk

- **Measured, as in every release.** C1 measures the store's memory (page cache, writer queue) and
  C3 measures growth: rows and bytes per 1,000 pods per day on the scenario cluster, and changes
  per hour on multipass (read-only), which the storage design asked for before deciding anything
  further. The "Memory" section of `docs/deployment.md` gets a "Disk" section next to it, and the
  manifest's PVC size follows the numbers.

## Design

### Packages

```
backend/internal/store/              Store interface, models, retention
backend/internal/store/sqlite/       the embedded backend and its migrations
backend/internal/store/storetest/    the conformance suite every backend runs
backend/internal/changes/            normalize, diff, noise rules, actors, risk tags, the ledger, LKG
backend/internal/collector/          transform.go: per-key ConfigMap hashes, keyed Secret hashes
backend/internal/server/             changes.go, history.go: the endpoints
frontend/src/pages/                  Changes.jsx
frontend/src/components/             ChangeList, DiffView, HistoryTimeline
```

`changes` imports `bus`, `store`, `resources` (for `Kinds()`) and `graph` (for "who uses this
ConfigMap"). `signals` doesn't import `store`: the ledger persists signals and health from the bus,
and the engine reads its history back through a small interface the ledger provides. The collector
doesn't know the ledger exists.

### Model

```go
type Change struct {
	ID        string    `json:"id"`        // hash(cluster, uid, resourceVersion) (contract 3)
	Cluster   string    `json:"cluster"`
	Resource  Ref       `json:"resource"`  // {uid, resource, kind, namespace, name}
	Owner     *Ref      `json:"owner,omitempty"` // the controlling workload, for grouping
	Op        string    `json:"op"`        // created, updated, deleted, effective
	Version   int       `json:"version"`   // per UID, from 1
	ResourceVersion string `json:"resourceVersion"`
	Seen      time.Time `json:"seen"`      // when Opscope saw it
	Between   *Range    `json:"between,omitempty"` // set when it happened during a gap
	Actor     Actor     `json:"actor"`
	Risk      []string  `json:"risk"`      // risk tags
	Summary   string    `json:"summary"`   // "memory limit 512Mi → 256Mi"
	Diff      []Field   `json:"diff,omitempty"`
}

type Actor struct {
	Class    string   `json:"class"`    // person, automation, controller, unknown
	Managers []string `json:"managers"` // from managedFields: "helm"
	Source   *Source  `json:"source,omitempty"` // {tool: "helm", name: "shop"}
	Evidence []string `json:"evidence"` // "managedFields[helm].time 14:02:11"
}

type Field struct {
	Path string          `json:"path"` // spec.template.spec.containers[web].resources.limits.memory
	Op   string          `json:"op"`   // add, remove, change
	Old  json.RawMessage `json:"old,omitempty"` // never a Secret or ConfigMap value
	New  json.RawMessage `json:"new,omitempty"`
}

type Gap struct {
	Cluster, Resource string
	From, To          time.Time
	Reason            string // relist, unreachable, stopped, subscriber_lagged, opscope_stopped
}

// Store is what engines use; backends implement it.
type Store interface {
	AppendChanges(ctx context.Context, cs []Change, versions []Version) error
	Changes(ctx context.Context, q ChangeQuery) ([]Change, Cursor, error)
	Version(ctx context.Context, cluster, uid string, n int) (Version, error)
	LatestVersions(ctx context.Context, cluster string) (iter.Seq[Version], error) // for reconciling
	AppendGaps(…); Gaps(…)
	AppendTransitions(…); Transitions(…)
	AppendOccurrences(…); Occurrences(…)
	Retain(ctx context.Context, p Policy) (Deleted, error)
	Status(ctx context.Context) Status // backend, size, since, schema, persistent
	Close() error
}
```

The exact methods are settled in C1 with the conformance suite. Every query that reads state takes
a time (contract 2). Evidence (contract 4): each change records the resourceVersion it came from
and the `managedFields` entries behind its actor.

### Schema (SQLite; Postgres in v1.8 is the same shape)

| Table         | Key                                | Holds                                               |
| ------------- | ---------------------------------- | --------------------------------------------------- |
| `clusters`    | cluster                            | fingerprint (`kube-system` UID), history start       |
| `changes`     | id; index (cluster, uid, seen), (cluster, seen), (cluster, namespace, seen) | op, version, actor, risk, summary, diff (JSON) |
| `versions`    | (cluster, uid, version)            | the normalized object, gzip-compressed               |
| `gaps`        | (cluster, from)                    | resource, to, reason                                 |
| `transitions` | (cluster, uid, at)                 | from, to, signals                                    |
| `occurrences` | (cluster, signal, opened)          | type, uid, severity, resolved, count, evidence       |
| `meta`        | key                                | schema version, heartbeat, the HMAC key's ID         |

### API

| Endpoint                                                         | Returns                                              |
| ---------------------------------------------------------------- | ---------------------------------------------------- |
| `GET /api/clusters/{id}/changes?namespace=&kind=&actor=&risk=&since=&until=&pods=&cursor=` | changes, grouped by rollout, with gaps in the range |
| `GET /api/clusters/{id}/changes/{change}`                        | one change with its full diff                        |
| `GET /api/clusters/{id}/history?resource=&namespace=&name=`      | one object's versions, transitions, gaps and LKG     |
| `GET /api/clusters/{id}/history/diff?resource=&namespace=&name=&from=&to=` | two versions' diff; `from=lkg`, `to=current` allowed |
| `GET /api/health`                                                | gains a `store` section: backend, size, history since, persistent or not |

Answers say what they couldn't see (`partial`: no Secret role, no store, live data off) and how far
back history goes (`historySince`). The stream sends `changes` events so the Changes page updates
without polling. All of it goes into `docs/api.md`.

### Deployment

- **The manifest gets a PersistentVolumeClaim `opscope-data`** (1 GiB to start; C3's numbers set
  it), mounted at `/data` in place of the `emptyDir`. The name is the one `docs/deployment.md`
  already tells people to create for saved clusters, so an existing claim is reused and saved
  clusters survive the upgrade.
- **The Deployment stays a Deployment, with `strategy: Recreate`.** A ReadWriteOnce volume can't be
  mounted by the old and the new pod at once, and SQLite wants one writer. The storage design's
  StatefulSet behaves the same with one replica, but switching kinds would leave the old Deployment
  running after `kubectl apply`; it can come with the Helm chart in v1.8. (Answered in review, 2026-12-05.)
- **Clusters without a default StorageClass:** the claim stays Pending and so does the pod.
  `docs/deployment.md` says how to see that and how to switch back to an `emptyDir` (history then
  lasts until the pod is replaced, and the pages say "history since 10:42").
- **Docker:** the docs show `-v opscope-data:/data`. Without it, history lasts as long as the
  container.

## Phase C0: Plan

Goal: this record is reviewed before the work starts.

- [x] Record written on `docs/change-log`
- [x] Reviewed, open questions answered and moved into Decisions

## Phase C1: Store

Goal: a tested store in `/data`, with nothing writing to it yet.

- [x] `internal/store`: the interface, models and policy; `store/sqlite` with embedded migrations,
      WAL, the capped page cache and the batched writer
- [~] `storetest`: the conformance suite (ordering, range queries, cursors, retention, ~~a newer
      schema refused, a full disk~~); a newer schema and a size cap are tested, not a full disk
      (see notes)
- [x] `OPSCOPE_STORE`; `/data` not writable and `off` both start without history and say so;
      `/api/health` reports the store
- [x] The dependency's reason in `CONTRIBUTING.md`'s principles section, next to the client
      libraries
- [x] Measured: binary and image size, the store's memory with an empty and a 100 MB database;
      changes per hour on multipass (read-only), as the storage design asked

## Phase C2: Diffs, actors and tags

Goal: given an old and a new object, Opscope can say what changed, who changed it and what kind of
change it was. Pure functions, nothing wired yet.

- [x] Normalization: the noise rules per kind as a table
- [x] The diff, with merge keys for containers, env, ports, volumes, mounts and tolerations, and a
      one-line summary for the common changes
- [x] Actors from `managedFields` with the manager table; sources from Helm, Argo CD and Flux
      metadata
- [~] Risk tags from field paths, with four tags more than planned (see notes)
- [~] The transform keeps per-key ~~ConfigMap hashes~~ keyed ConfigMap hashes and, with the Secret
      role, keyed Secret hashes; the HMAC key is made once in `/data` (see notes)
- [x] Tests on recorded objects: `kubectl edit`, `kubectl apply`, `kubectl set image`,
      `kubectl scale`, `kubectl rollout restart`, Helm upgrade, Argo CD sync, HPA scaling, a
      reordered env list (no change), status-only updates (no change)

## Phase C3: The ledger

Goal: every change is recorded, with gaps and reconciliation, and nothing records Secret values.

- [x] `changes.Ledger` per cluster, subscribed to the bus: changes, versions, deletions; gaps and
      the heartbeat; reconciliation after a gap, a relist, a lag and a restart
- [x] Effective records for container starts; image digest changes on workloads
- [~] Cluster fingerprints; removing a cluster deletes its history; a rebuilt cluster's earlier
      history is deleted, not kept apart (see notes)
- [x] Retention by age and by size, hourly
- [x] `test/scenarios/changes.yaml` and a script that makes each change with the right field
      manager (`kubectl --field-manager=helm`, …): a lowered memory limit, a bad image tag, a
      ConfigMap key edit followed by a restart, a broken selector, a scale-up, a Secret key added,
      a delete and recreate
- [x] On the scenario cluster: every scenario's change is recorded with the right actor and tags;
      noise under one irrelevant entry per real change; Opscope stopped for ten minutes while
      changes are made, and they show up "between" with a gap
- [~] The test that no Secret or ConfigMap value reaches the database, ~~an answer~~ or the log;
      the answers that read history come in C5 and C6, and add to it
- [x] Measured: rows and bytes per 1,000 pods per day; retention defaults and the PVC size follow

## Phase C4: Health history and last known good

Goal: health and signals survive a restart, and every workload has an LKG when it has one.

- [x] The ledger stores transitions and occurrences; `HealthChanged` carries signal IDs
- [x] The Signal engine reads history back after a restart; open occurrences continue or close
      "between"
- [~] `LKG(uid, at)` from versions and transitions, and a workload's pods (see notes); following
      pods to owners; ConfigMaps and Secrets: the keys changed since a time, with the workloads
      that use them found through the graph in C6
- [x] The Issues page's Resolved tab reads the store
- [x] Tests: a rollout that breaks after three minutes isn't an LKG; a restart doesn't lose or
      duplicate an occurrence; LKG is the same before and after a restart

## Phase C5: Changes page

Goal: the Changes page works on real clusters, live.

- [x] `/changes` endpoints and `changes` events on the stream; `docs/api.md`
- [x] `/kit`: the change row, rollout grouping, gap lines, actor and tag labels, in both themes, at
      375 px and wide
- [~] `pages/Changes.jsx`: filters, time range, grouping, ~~"Show pods"~~ "Show pods, ReplicaSets and
      Jobs", live updates, paging (see notes)
- [x] Sidebar entry and `g h`; "Changes" and "Changes in <namespace>" in the palette
- [x] The page says what it couldn't see, and when it has no history and why

## Phase C6: History and last known good on detail pages

Goal: every detail page shows its object's history, and unhealthy workloads show what changed
since they last worked.

- [x] `/history` endpoints
- [x] `/kit`: the history timeline with health alongside, the side-by-side diff
- [x] The History tab (`5`) on every detail page; deleted predecessors linked
- [x] "Diff vs last known good" on unhealthy workloads, their pods and Issues rows; "Changed …
      ago by …" in the summary
- [x] Palette commands on detail pages
- [x] Browser: light and dark, keyboard only, the accessibility tree, 375 px and wide, two clusters
      connected, with and without the Secret role, with the store off

## Phase C7: Release

Goal: v1.7.0 is ready to tag.

- [x] The manifest's PVC and `Recreate`; upgrading from v1.6 with and without an existing
      `opscope-data` claim, on the scenario cluster
- [x] `docs/deployment.md`: storage and the PVC, Disk next to Memory, what is stored, retention
      settings, history without login, Docker's volume; Upgrading
- [x] README features and screenshots; `CONTRIBUTING.md` (adding a noise rule, a manager, a risk
      tag)
- [x] Bugs found on the way fixed, one commit each (none in C7; see notes)
- [x] Every check CI runs: `make test`, `go vet`, `gofmt`, the frontend build, `make docker-build`
- [x] Image tag in `deploy/kubernetes/opscope.yaml` and the manifest URLs set to v1.7.0
- [x] Status line, design record table, release notes drafted (the tag is pushed by the maintainer)

## Not in this release

- **The Postgres backend, multiple replicas, advisory-lock leader election, the Helm chart:**
  v1.8, as the storage design plans.
- **Keyframes, `StateAt(T)`, Topology at a time, comparing two moments:** the time machine, v1.8.
- **Root causes** ("it broke because the limit was lowered"): diagnosis, v1.10. This release says
  what changed, not whether that's why something broke.
- **ConfigMap values in diffs:** per-key hashes only, see
  [ConfigMaps and Secrets](#configmaps-and-secrets).
- **Who, as a person:** that needs the API server's audit log.
- **History of Events and EndpointSlices:** see [What the ledger records](#what-the-ledger-records).
- **Summaries of old history:** see [Retention](#retention).
- **Rollback, or a command to restore a version:** never. Opscope doesn't offer commands that change
  a cluster, not even as text to copy. Fix guidance in v1.11 says where to make the change.
- **Prometheus usage trends and notifications:** their own records, later.

## Open questions

1. ~~**SQLite.**~~ Answered: SQLite (`modernc.org/sqlite`), as proposed (see Decisions).
2. ~~**The manifest.**~~ Answered: a PVC named `opscope-data`, a Deployment with
   `strategy: Recreate`; the StatefulSet waits for the Helm chart in v1.8.
3. ~~**ConfigMap values.**~~ Answered: per-key hashes only.
4. ~~**Retention defaults.**~~ Answered: as proposed, checked in C3 against measured growth.
5. ~~**What counts as last known good.**~~ Answered: healthy for five minutes in a row while
   current.
6. ~~**Removing a cluster.**~~ Answered: its history is deleted with it, and the dialog says so.
7. ~~**Pods on the Changes page.**~~ Answered: grouped under their workload's change, hidden as
   rows unless "Show pods" is on.

## Phase notes

### C0: Plan (2026-11-23)

- Written from the engine release plan (v1.7: Change log), the storage design (v1.7: the `Store`
  interface, embedded SQLite, schema, conformance tests), and what v1.4 to v1.6 left for this
  release: `ObjectChanged` with `Old`, `New` and `Initial`; `CollectorGap`; `managedFields` kept
  without `fieldsV1`; ConfigMaps hashed and Secrets without values in the cache; health
  transitions in memory with signal IDs. Branched from `main` at `01638e7` (v1.6.0 and its
  follow-ups).
- No open issues after v1.6.0, so there's no backlog to clear first. The only open pull request is
  Dependabot's update of `docker/login-action` (#21).
- Measured the store's binary cost: a stripped `linux/arm64` build of the server is 34.2 MB; a
  program with only `modernc.org/sqlite` v1.63.0 is 6.2 MB against 1.8 MB without it, so about
  4.4 MB.
- Changes per hour on a real cluster, which the storage design asked for, couldn't be measured
  today: multipass wasn't reachable. It moved into C1.
- The plan's actor class "human" is named `person` here, and the plan's risk tags gained `ports`,
  `scheduling`, `storage`, `routing`, `restart` and `lifecycle` (see Decisions).
- Reviewed on 2026-12-05: the seven open questions were answered as proposed and moved into
  Decisions. Dependabot's #21 has since been replaced by #26.

### C1: Store (2026-12-05)

- **What was built.** `internal/store`: the `Store` interface and its row types, the batched
  `Writer` (one transaction a second or per 500 rows, never blocking: `Add` says when its queue is
  full, so the ledger can record a gap), and `Persistence` and `FilesystemSize` for the status.
  `store/sqlite`: the embedded backend, with migration `001_ledger.sql` (the tables in the Design
  section) embedded in the binary. `store/storetest`: the conformance suite, 19 tests that any
  backend runs. `backend/store.go`: opening the store from `OPSCOPE_STORE`, the retention settings,
  and its upkeep: a heartbeat every minute and retention every hour, the first a minute after
  startup. Nothing writes changes yet; the ledger comes in C3.
- **`/api/health` has a `store` section** (backend, state, reason, path, schema, size, filesystem
  size, since when, persistence, the last deletions by size), documented in `docs/api.md`. The new
  settings are in the configuration table in `docs/deployment.md`; the rest of the deployment docs
  wait for C7.
- **Changed from the plan:**
  - "Persistent or not" became `persistence`, read from `/proc/self/mountinfo`: `empty_dir` (an
    `emptyDir`'s source path has `kubernetes.io~empty-dir` in it), `volume`, `container` (no mount
    of its own) or `unknown` (not Linux). Opscope logs a warning at startup for `empty_dir` and
    `container`. The image declares `VOLUME /data`, so even `docker run` without `-v` gets an
    anonymous volume and reports `volume`: it survives a restart, and goes when the container is
    removed. From inside the container the two kinds of volume look the same.
  - The page cache is two connections of 4 MiB each, not one cache of 8 MiB: SQLite keeps one per
    connection.
  - Retention by size counts the pages in use, not the file's size, since deleted rows leave free
    pages until the incremental vacuum returns them. It deletes the oldest 100 rows at a time and
    checks again, so it takes no more than it must: a batch of 1,000 removed every change of a
    small test database in one step.
  - Retention never removes the newest version of an object that still exists, however old it is:
    it's what the ledger compares a fresh list with after a restart. A deleted object's last
    version goes only after its older versions, so none of them is ever left looking like the
    newest version of a live object.
  - A database from a newer Opscope is checked through a read-only connection first. Opening it for
    writing changed two header bytes (SQLite's change counter) even with nothing written; the test
    that the file is left exactly as it was found this.
  - A read-only data folder says "can't write to /data, so no history is kept" rather than SQLite's
    "unable to open database file (14)". An unknown `OPSCOPE_STORE` stops Opscope with an error,
    like a broken `OPSCOPE_KUBECONFIG`; a store that can't be opened doesn't, and Opscope runs
    without history.
  - The conformance suite doesn't fill a disk: that can't be done portably in a test. The size cap
    is tested instead (it keeps the store from filling its volume), and so is the writer counting
    writes that fail. A newer schema is a SQLite test, since how a schema is stored is the
    backend's business.
  - `modernc.org/sqlite` v1.63.0 raised `golang.org/x/sys` from v0.47.0 to v0.49.0.
- **Found and fixed: compressing versions used hundreds of megabytes.** Each version was compressed
  with a new `gzip.Writer`, which allocates about 800 KB of state. Writing a 100 MB database
  allocated about 18 GB in all and left the process at 415 MiB resident, more than the 256 MiB
  limit. Writers and readers now come from a `sync.Pool`: 31 MiB, and writes twice as fast.
- **Measured** (`TestStoreMemory`, run with `OPSCOPE_STORE_MEMORY_MB=100`, on this Mac):

  | Stage                                                 | Resident memory |
  | ----------------------------------------------------- | --------------- |
  | Before opening                                        | 8 MiB           |
  | An empty database open                                | 11 MiB          |
  | After writing 100 MiB (76,000 changes and versions)   | 31 MiB          |
  | After 150 page queries and a full `Latest`            | 31 MiB          |

  So the store costs about 20 MiB at 100 MB of history, most of it the two page caches. Writes ran
  at 15,500 rows a second; a page of changes filtered by namespace and tag took about 11 ms;
  `Latest` over 5,000 objects took 139 ms. The stripped `linux/arm64` binary went from 34.2 MB to
  38.2 MB (+4.0 MB, 12%), and the image from 51.3 MB to 57 MB.
- **Changes per hour on multipass** (read-only, 30 minutes): a watcher over every kind the cache
  keeps, with the planned noise rules (status, `managedFields`, `resourceVersion` and the like
  dropped; ConfigMap and Secret data hashed in memory and never written). The first list was 308
  objects in the recorded kinds, 180 KiB compressed. After it came **120 recorded changes an hour**
  (24 created, 72 updated, 24 deleted), every one a CronJob's Job or its Pod, 12 of each an hour.
  The Job updates were its deletion (timestamp, grace period, finalizers); the Pod updates were
  scheduling (`spec.nodeName`), annotations and deletion. Of the 120 Pod updates an hour the API
  sent, half were status only and dropped. Node updates (34 an hour) were all status, so none
  recorded. Events (72 created an hour) aren't recorded. Nothing changed an image digest, and
  containers started 12 times an hour, the Jobs' Pods.
  Compressed versions came to 109 KiB an hour: 25 KiB of Jobs, kept 14 days (about 8 MiB), and
  83 KiB of Pods, kept 3 days (about 6 MiB). With the change rows and indexes a quiet cluster like
  this one settles at about 20 MiB at the default retention. C3 measures a busy one.
- **Checked:** `go test ./...`, `go vet`, `gofmt` and the frontend's tests pass. Opscope ran against
  multipass with the store in a scratch folder, and `/api/health` reported it. In the image: with a
  named volume (`volume`), without `-v` (`volume`, anonymous), and with the volume mounted read-only
  (`unavailable`, with the reason, and Opscope still serving).

### C2: Diffs, actors and tags (2026-12-05)

- **What was built.** `internal/changes`, pure functions with nothing wired to the bus yet:
  `Normalize` (the noise rules as a table), the diff, and `Describe`, which turns an object before
  and after a change into the op, the actor, the risk tags, a one-line summary, the field diff and
  the normalized object the ledger stores as the version. The collector's transform keeps a keyed
  hash of each ConfigMap and Secret value in an `opscope/key-hashes` annotation on the cached copy,
  and `Normalize` puts each hash where its value was. The key is `/data/hash.key`: 32 random bytes,
  made on the first start with the store, readable only by Opscope's user. With the store off or
  unavailable, the key is new each run.
- **Recorded, not made up.** `internal/changes/testdata/record.sh` makes each change on a kind
  cluster (Kubernetes v1.35.0) the way people and tools make it, and saves the object before and
  after, managedFields included. The tests run the objects through the collector's own transform
  (`collector.Trim`, exported for this), then `Describe`:

  | Change                       | Actor                                     | Tags             | Summary                                                    |
  | ---------------------------- | ----------------------------------------- | ---------------- | ---------------------------------------------------------- |
  | `kubectl edit`               | person · kubectl-edit                     | resources        | memory limit 256Mi → 128Mi                                 |
  | `kubectl apply`              | person · kubectl-client-side-apply        | resources, env   | env LOG_LEVEL changed, memory limit 128Mi → 256Mi          |
  | `kubectl set image`          | person · kubectl-set                      | image            | image nginx:1.27.0 → nginx:1.27.1                          |
  | `kubectl scale`              | person · kubectl                          | replicas         | replicas 2 → 3                                             |
  | `kubectl rollout restart`    | person · kubectl-rollout                  | restart          | restarted                                                  |
  | HPA scaling                  | controller · kube-controller-manager      | replicas         | replicas 3 → 4                                             |
  | Helm upgrade                 | automation · helm · release cart          | image, resources | image nginx:1.27.0 → nginx:1.27.1, cpu limit 200m → 500m   |
  | Argo CD sync                 | automation · argocd-controller · app shop | image            | image nginx:1.27.0 → nginx:1.27.1                          |
  | ConfigMap keys               | person · kubectl-patch                    | config           | key LOG_FORMAT changed, FEATURE_Y added, FEATURE_X removed |
  | Secret key added             | person · kubectl-patch                    | config           | key api-token added                                        |
  | `kubectl cordon`             | person · kubectl, kube-controller-manager | scheduling       | taints added, cordoned                                     |
  | A pod made by its ReplicaSet | controller · kube-controller-manager      | lifecycle        | created                                                    |
  | env reordered, status only   | not recorded                              |                  |                                                            |

  The `kubectl apply` case also undid the edit before it: the manifest still said 256Mi. Argo CD
  and the HPA were played by their field managers (`--field-manager=argocd-controller` with
  server-side apply and the tracking annotation; a patch of the scale subresource as
  `kube-controller-manager`); Helm is a real `helm upgrade` (v4.1.4).
- **Changed from the plan:**
  - ConfigMap values are hashed with the same key as Secrets, not with a plain hash: people put
    secrets in ConfigMaps, and a plain hash of a short value could be guessed from a copy of the
    database. Hashes are HMAC-SHA256 cut to 128 bits, enough to tell a changed value. A value with
    no hash never stays in a normalized object: it becomes empty.
  - Four more tags: `command` (command, args, working directory), `security` (security contexts,
    service accounts, pull secrets, host namespaces), `schedule` (a CronJob's schedule, suspending
    a CronJob or Job) and `other`, so a change to something no rule names (a Deployment's
    strategy) still has a tag. `metadata` applies only when nothing else does, so a rollout
    restart is `restart`, not also `metadata`.
  - Merge keys aren't a list per field: the diff tries `name`, `mountPath`, `devicePath`, `uid`,
    `containerPort`, `port`, `key` and `ip` in turn, and uses the first that every element of
    both lists has, unique in each. Two mounts of one volume are matched by mount path; tolerations
    without a key fall back to position. A list of plain values (args, finalizers) changes as a
    whole, since order matters there.
  - A map of plain values that appears or goes (labels, annotations, data) is listed key by key:
    a rollout restart adds the template's first annotation, and reads as "restarted".
  - Noise rules beyond the plan: Calico's pod annotations (`containerID`, `podIP`, `podIPs`, seen
    on multipass), Multus's `network-status`, static pods' `config.seen`, the ReplicaSet's
    `desired-replicas`, `max-replicas` and `revision-history`, and the DaemonSet's template
    generation. `endpoints.kubernetes.io/last-change-trigger-time` isn't in the table: it is only
    on Endpoints and EndpointSlices, which aren't recorded.
  - A deletion's actor is `unknown`, with the evidence "a deletion isn't recorded in
    managedFields"; its source still comes from the last version. When no managedFields entry
    moved (two writes in one second), the newest entries stand in, and the evidence says so.
    Several managers in one change are ranked person, automation, unknown, controller: a command
    is why a controller wrote in the same second.
  - The key's ID in the `meta` table waits for C3, where the ledger uses it to notice a lost key.
- **For C6:** a diff of a ConfigMap or Secret has paths and no values. Versions hold the keyed
  hashes in `data`, so the history endpoints must leave those out too.
- **Found on the way:**
  - Reordering env isn't a change to the Deployment, but Kubernetes still rolls the pods: the pod
    template's hash changes. The new ReplicaSet and pods are recorded as theirs.
  - `kubectl get -o json` leaves `managedFields` out unless `--show-managed-fields` is given; the
    first recording had no managers.
- **Checked:** `go test ./...`, `go vet` (also for Linux) and `gofmt` pass. Opscope ran against
  multipass (read-only) and made `hash.key` with mode 0600; ConfigMap and Secret list and detail
  answers don't carry Opscope's annotations.

### C3: The ledger (2026-12-06)

- **What was built.** `changes.Ledger`, started in `main.go` when the store is open and live data
  is on. One goroutine does everything, so its state needs no locks:
  - It keeps a small index per cluster: each object's version number, a hash of its normalized
    form, its resourceVersion and owner. That's about 320 bytes an object, 3 MiB for 10,000.
  - An event becomes a change and a version through `Describe`. A change waits two seconds before
    it goes to the writer, so a relist's gap, which the collector publishes once the relist is
    over, can still mark the changes it brought as "between".
  - **Reconciling** compares a kind's cache with the index, after a first list, a restart, a
    relist, an unreachable cluster, the ledger falling behind, or a kind's mode changing.
    Anything different changed "between" the gap's start and now; new objects were created then,
    and objects gone were deleted then. Their actor comes from the managedFields entries newer
    than the gap. The first list's own events are ignored: the cache already holds them.
  - **A kind the history has no objects of** starts from its list without changes, as on a first
    start: its objects were there before Opscope saw them.
  - **Gaps:** relists, unreachable clusters, a lagging subscription, collectors stopping (written
    with their end once the collector is back), `opscope_stopped` from the last heartbeat on
    startup, and `store_behind` when the writer's queue is full and a batch is lost. Every one of
    them is reconciled.
  - **Effective records:** when a container starts, its image digest and a fingerprint of each
    ConfigMap and Secret it reads (through env, envFrom or a mounted volume) are compared with the
    last start of the same container in the same workload. A record is written only when one
    differs, so a crash loop writes nothing. The diff names the ConfigMaps and Secrets that
    changed, never their hashes. When a workload's pods report a new digest for the same image
    reference, the workload gets an `image` change with actor `unknown`.
  - **Clusters:** the fingerprint is the `kube-system` UID, read from the namespaces cache, so it
    needs no permission beyond the list Opscope already has. A cluster removed in the UI has its
    history deleted, a few seconds later, once what's waiting for the store is written. With live
    data off, removing a cluster still deletes its earlier history. The confirmation dialog says
    so.
- **Changed from the plan:**
  - A cluster ID that now points at a different cluster has its earlier history **deleted**, with
    a `cluster_replaced` gap, rather than kept apart. Keeping it apart would need a second key
    for the same ID, and no page could show it in this release.
  - A deletion time that moves once deletion has started is no longer a change. The kubelet
    shortens it when a pod's containers have stopped, which gave every pod a second "deletion
    started" row on the scenario cluster.
  - When only replicas changed, the managers that wrote through the scale subresource are the
    actor. Their managedFields entries carry no time, so after the ten-minute stop `kubectl scale`
    was first put down to the `kubectl-rollout` entry, the newest with a time.
  - `kubectl rollout undo` writes as `kubectl`: a person, tagged `image` here.
  - Image digest changes are covered by the ledger's tests, not the scenarios: moving a tag needs
    a registry the cluster pulls from.
- **On the scenario cluster** (kind, Kubernetes v1.35.0; `test/scenarios/README.md`, "Change
  log"):
  - **Live:** each scenario change was recorded once, with the actor and tags in the README's
    table. That makes 10 rows that aren't pods and have no owner, for 10 real changes, and nothing
    from `kube-system`. The rollouts' ReplicaSets and pods (39 rows) are under their Deployment.
  - **Stopped:** Opscope was stopped for ten minutes while four changes were made. After the
    restart there was an `opscope_stopped` gap from the last heartbeat to the restart, and the
    four changes "between" its ends: `replicas 3 → 2`, `key FEATURE_CART changed`, `worker`
    deleted (with its ReplicaSet and pod under it) and ConfigMap `extra` created.
  - **Noise:** none at the top level, against a target of under one irrelevant entry per real
    change.
- **Measured: growth** (`changes.sh churn 15`: five Job pods a minute, and ten replicas restarted
  every three minutes):

  | In 15 minutes                       |                                                                                       |
  | ----------------------------------- | ------------------------------------------------------------------------------------- |
  | Pod lifecycles (created to deleted) | 135                                                                                   |
  | Pod rows                            | 620: created, scheduled, deletion started, deleted, and a Job pod's finalizer removed |
  | Other rows                          | 53: Jobs, ReplicaSets, and the 9 real changes                                         |
  | Store growth                        | 1.45 MB, about 10.7 KB a pod lifecycle                                                |
  | A pod's version, compressed         | about 860 bytes                                                                       |

  So **1,000 pods replaced a day cost about 11 MB a day**, nearly all of it pods' rows, which are
  kept 3 days: about 32 MB. Changes to workloads are small and kept 14 days. A cluster running
  1,000 pods that each roll once a day settles around 35 MB. One with a CronJob that starts five
  pods a minute (7,200 a day) settles around 230 MB. Multipass's 12 Job pods an hour come to
  about 3 MB a day, as C1 estimated.
- **So the defaults stay:** pods 3 days, changes 14 days, health 30 days. A 1 GiB claim holds
  about 10,000 pod replacements a day at those ages, and the size cap (80% of the volume) deletes
  the oldest rows before it fills. C7 uses 1 GiB for the manifest's claim and puts these numbers
  in the deployment docs' Disk section.
- **Checked:** `go test ./...` (the ledger's tests also with `-race`), `go vet` (also for Linux),
  `gofmt`, and the frontend's tests. The no-values test runs Secrets and ConfigMaps with known
  values through the collector's transform and the ledger, then searches the database file, its
  WAL and the ledger's log for each value, plain and in base64.

### C4: Health history and last known good (2026-12-06)

- **What was built.**
  - **Signals and health go to the store.** The ledger keeps each signal occurrence and each
    health transition from the bus. `SignalRaised` and `SignalResolved` carry the signal as the
    engine has it (as JSON, since the bus can't import `signals`), and `HealthChanged` carries the
    IDs of the signals behind it. An occurrence is keyed by its signal and when it opened, so
    raising it again only moves its count, message and evidence on. Migration `002_occurrences.sql`
    adds what the Resolved tab shows of a signal that's only in history: message, owner, last seen,
    and `resolved_from`. A database the C1 to C3 builds made is brought up to date, and a test
    checks it.
  - **After a restart, the engine reads history back** through `signals.History`, which the ledger
    provides, so `signals` still doesn't import the store. Before a cluster's world is first filled,
    it's given each object's last health and the signals that were open. A signal found open again
    is the same occurrence, with its first `firstSeen`. A failing object that's still failing
    gets no new transition. A signal that isn't found once the world has had every kind for a
    minute (`resolveAfter`, long enough for the timed detectors) is closed with
    `resolvedFrom` set to the last heartbeat: it resolved somewhere between. One still waiting out
    its type's `Wait` is left to open, and continue.
  - **The Issues page:** answers say `stored`. With a store, the tab is "Resolved" rather than
    "Resolved in the last hour", it lists the newest 1,000 from history (30 days by default) with
    those not written yet from memory, one signal's page finds it in history, and an object's
    transitions come from history. A group resolved while Opscope was stopped says so, with the
    span in its tooltip. Without a store, everything is as in v1.6.
  - **Last known good:** `LastKnownGood(uid, at)` works it out from stored versions, transitions
    and gaps, so it's the same after a restart. The ledger checks every 30 seconds for workloads
    whose newest version has been healthy five minutes, and pins the answer, letting the one
    before go. `WorkloadOf` follows a pod to its ReplicaSet's Deployment, or its StatefulSet or
    DaemonSet. `KeysChangedSince` lists which keys of a ConfigMap or Secret changed since a time,
    without values or hashes.
- **Changed from the plan:**
  - **A workload's pods count.** On the scenario cluster, a Deployment with a bad image stayed
    healthy: its old pods kept serving, and `rollout_stuck` only opens at the progress deadline
    (ten minutes). Its new pod failed at once. Without the pods, the bad version became the last
    known good after five minutes. A version is now healthy only while none of the workload's
    pods or ReplicaSets (the changes with it as `owner`) is failing or degraded, from their own
    transitions until they recover or are deleted. Signals are still raised on their own objects
    (v1.6); this only reads them together.
  - Time inside a gap is unknown, not healthy, for last known good.
  - Finding which workloads use a ConfigMap or Secret needs the graph, so it comes with the History
    tab in C6. C4 gives the keys changed since a time.
  - A workload whose last known good didn't change is asked again only every five minutes, so its
    failing pods don't cost a query every 30 seconds.
- **On the scenario cluster** (kind, Kubernetes v1.35.0):
  - **Broken:** `kubectl set image` to a tag that doesn't exist. The new pod's
    `image_pull_failed` was stored, with its transition to failing.
  - **Restarted:** Opscope was restarted while the pod still failed. One occurrence, opened at the
    same time, its last seen moved on, no new transition, history back to the first start, and the
    stop as a gap.
  - **Rolled back:** `kubectl rollout undo`. The same row got its resolve time. After another
    restart, the Resolved tab showed it from the store.
  - **Last known good:** the first run, before pods counted, had pinned the bad version 2. Five
    minutes after the rollback the current build pinned version 3 and let version 2 go.
- **Checked:** `go test ./...` (the ledger and engine also with `-race`), `go vet` (also for
  Linux), `gofmt`, the frontend's tests and build.

### C5: Changes page (2026-12-06)

- **What was built.**
  - **Endpoints.** `GET /changes` lists changes newest first, with server-side filters (namespace,
    kind, actor, tag, op, time range) and cursor paging. A change to a Deployment, StatefulSet,
    DaemonSet, CronJob or Job carries, under it, the changes to what it controls that followed it,
    up to its next change or 15 minutes: a rollout is one row. Each answer includes the gaps in
    its span, whether there's a store and whether this cluster is being recorded (and why not),
    and the kinds Opscope can't read. `GET /changes/{id}` returns one change with its diff.
  - **Live updates.** The ledger's writer reports each batch it writes, and the ledger publishes
    `HistoryWritten`. The stream turns that into `changed` for the resource `changes`, so the page
    reloads once the change is in the store, not before. On kind, a new label showed on the open
    page about four seconds after `kubectl label`.
  - **The page** (`g h`, after Issues): time range (last hour, 24 hours, 7 days, all), kind, actor
    and tag filters, all in the URL, "Load older changes" a page at a time, and `?change=` to open
    and scroll to a row. A row says what changed, on which object, who did it (with the release or
    app) and the tags, and opens to the diff, loaded then, and what it caused. Gaps are lines
    among the rows, and a change made during one says "between 23:28 and 23:53".
  - **The diff** shows old and new values with "was" and "now" for screen readers, never colour
    alone. A ConfigMap's or Secret's keys say "changed (value not kept)". Deleted objects aren't
    linked, since their pages are gone.
  - **When there's nothing to show:** with no store, the page says why ("OPSCOPE_STORE is off").
    Recording paused (live data off) is a warning above history from before. Kinds Opscope can't
    read are listed. An empty range says if Opscope wasn't watching for part of it.
- **Changed from the plan:**
  - **"Show pods" covers every owned object.** On multipass, a CronJob's Jobs would have been
    rows of their own every five minutes: they have an owner, but no change of their owner caused
    them. By default the list now leaves out every change to an object another object controls
    (pods, ReplicaSets, a CronJob's Jobs, what containers started with). They show under the
    change that caused them, and the switch, now "Show pods, ReplicaSets and Jobs", lists them as
    rows too. The store gained `NoOwned` for this. It's what C3 counted as the top level.
  - **`since` and `until` also take a span back from now** (`1h`, `7d`), so a page keeps one
    address and its live reloads see what's new.
  - **Summaries put labels and annotations last**, and a selector says it's a selector. On kind,
    Argo CD's change read "annotation argocd.argoproj.io/tracking-id added, app shop → shopp";
    it now reads "selector app shop → shopp, annotation … added".
- **For C7:** the "no history" state points to a "Storage" section of the deployment docs, which C7
  writes.
- **Checked in the browser:**
  - `/kit` in both themes.
  - The page on kind after `changes.sh live`: every scenario change as a row with its actor and
    tags, and the restart opening to its diff and ten caused changes, including "shop started with
    changed configmap/shop-config". Live updates. 375 px wide (the time moves next to the tags).
    `g h` keeps the namespace, and the palette has "Changes in changes-test".
  - With the store off: the reason. On multipass (read-only), a schema-1 database from the C1
    build was upgraded to schema 2 on start, and the page showed its empty state with the
    restart's gap.
  - On kind, the new cluster under the old ID was noticed: the earlier history removed, with a
    `cluster_replaced` gap.
- **Checked:** `go test ./...` (server and ledger also with `-race`), `go vet` (also for Linux),
  `gofmt`, the frontend's 171 tests and build.

### C6: History and last known good on detail pages (2026-12-06)

- **What was built.**
  - **Endpoints.** `GET /history` returns one object's versions, newest first, each with the
    change that made it; the changes without a version of their own (container starts, a moved
    tag); its health transitions and the gaps; who changed it last; its last known good; and
    earlier objects that had its name. `GET /history/diff` lines two versions up as YAML,
    side by side (`from=lkg` allowed). The line diff is a longest common subsequence in Go
    (`changes.SideBySide`), with three lines kept around each change and the rest folded.
    Objects over 3,000 lines are shown changed as a whole.
  - **The History tab** (`5` on every detail page, so Logs keeps `4` on pods): the two picked
    versions side by side (the newest two by default, `?compare=` in the URL), then the timeline
    with a checkbox per version. Ticking a third lets go of the one ticked first. Last known good
    is marked, health changes show as dots alongside, and gaps are lines. An earlier object with
    the same name is linked (`?uid=`), and its view says so, with a link back.
  - **Last known good on the page:** a workload's, with why when there's none. A pod points to
    its workload's. A ConfigMap or Secret lists the workloads that use it (from the graph's
    `references` edges, pods followed to their workloads), each with the keys changed since that
    workload's last known good.
  - **"Diff vs last known good"** is a button on an unhealthy Deployment, StatefulSet or
    DaemonSet, and on an unhealthy pod of one (it opens the workload's tab with `?compare=lkg`),
    a link on open Issues rows when there's a store, and a palette command. The header says
    "changed 12m ago by helm", linked to the tab. The palette lists "Show history" with its key.
- **ConfigMaps and Secrets, as C2 asked:** their versions hold keyed hashes, so the diff shows
  each value as "(value not kept)" or "(value not kept, changed)", and fields as paths without
  values. A server test checks that no hash is in the history, diff or change answers.
- **Changed from the plan:**
  - **Summaries name the riskiest field first**, in the tags' order (image, resources, probes,
    env, …), not alphabetically. On kind, a change that set a broken image and switched to
    Recreate read "maxSurge 25% removed, maxUnavailable 25% removed and 8 more changes", with the
    image among the eight. The C2 table's `kubectl apply` case now reads "memory limit 128Mi →
    256Mi, env LOG_LEVEL changed".
  - **The header's "changed … ago by …" is left out** while an earlier object's history is shown:
    the header is about the object there is now.
  - **Last known good's reason doesn't carry a time;** the page adds when history began, in the
    reader's time.
- **Found on the way:** breaking shop with `kubectl patch --type=merge` and a one-container list
  replaced the whole container: env, envFrom, ports and resources went. "Diff vs last known good"
  showed all ten fields, which is what the view is for.
- **Checked in the browser** (kind, Kubernetes v1.35.0, after `changes.sh live`):
  - **Tab and diff:** the History tab on shop with its six versions; ticking version 3 to compare
    with 6.
  - **Last known good:** pinned as version 6 five minutes after the scenarios. The button on the
    failing Deployment and on its failing pod, the link on both open Issues rows, and the palette
    command all lead to version 6 beside version 7.
  - **ConfigMap:** the History tab, opened with `5`, with "Used by Deployment shop".
  - **Earlier object:** `worker`'s earlier history, linked and back.
  - **Narrow and dark:** 375 px in dark, with no horizontal scroll and the diff one column.
  - **Accessibility tree:** checkboxes named "Version N", the diff a table named for its two
    versions, changed lines read as "was" and "now".
  - **Two clusters and the Secret role:** a second cluster with only the manifest's role (no
    Secret role) lists Secrets as not readable.
  - **Store off:** the tab says "No history. OPSCOPE_STORE is off.", with no button or
    changed-by line.
- **Checked:** `go test ./...` (server and ledger also with `-race`), `go vet` (also for Linux),
  `gofmt`, the frontend's 177 tests and build.

### C7: Release (2026-12-06)

- **The manifest** gains the `opscope-data` claim (1 GiB, ReadWriteOnce, the default StorageClass)
  mounted at `/data`, and `strategy: Recreate`. The comments say why, and how to run without the
  claim (`emptyDir: {}`).
- **Upgrading from v1.6 on the scenario cluster** (kind, Kubernetes v1.35.0, the local build loaded
  as `opscope:dev`):
  - **No claim before:** v1.6.0's manifest (the published image), then this one. The claim was made
    and bound, the old pod stopped before the new one started, and `/api/health` said `ok`,
    `volume`. Deleting the pod a minute later kept the history (the same `since`), with an
    `opscope_stopped` gap for the replacement.
  - **An `opscope-data` claim from before** (64Mi, as the old docs said, with a cluster saved in it
    through v1.6.0's API): applying this manifest kept the claim and the saved cluster, and the
    store came up `ok`. `kubectl apply` also tried to grow the claim to 1Gi; kind's `standard`
    class can't resize, so it printed `only dynamically provisioned pvc can be resized…` for the
    claim and exited non-zero, having applied the rest. Left as it is, and said in Upgrading:
    leaving the claim out of the manifest would make every new install apply two files.
  - **No default StorageClass:** the claim and the pod stayed `Pending` (`no storage class is set`;
    `unbound immediate PersistentVolumeClaims`). `docs/deployment.md` quotes both and says how to
    name a class or use an `emptyDir`.
  - **Found:** on kind's local-path class the store sees the node's disk (977 GB), not the claim's
    64Mi, since the volume is a folder on the node. The 80% cap then protects the node, not the
    claim. Storage says so, and suggests `OPSCOPE_HISTORY_MAX_BYTES` for such classes.
- **`docs/deployment.md`:**
  - **Storage, a new section:** what is stored (and never), how much disk with C3's numbers, the
    retention table, the size cap, no default StorageClass, Docker's volume.
  - **Memory:** the store's 20 MiB and the Change log's index.
  - **History without login,** in Giving people access.
  - **Upgrading from v1.6,** and Uninstalling deleting the history with the namespace.
  - **Removed:** "Keeping clusters added in the UI", which the manifest now does.
- **README:** the Change log, the History tab and "Diff vs last known good" in the features;
  Issues carrying on across restarts; `g i`, `g h` and `5` in the shortcuts; history without login
  and the keyed hashes in Security; and two screenshots, the Changes page and "Diff vs last known
  good", light and dark.
- **Screenshots:** taken with a small script driving headless Chrome over its DevTools protocol
  (1440 × 900 at 2×, scaled to 1600 × 1000), from a build stamped v1.7.0, on the scenario cluster
  as `lab`. The scenarios ran, shop's newest version became its last known good, then a patch set
  a missing image and `Recreate`.
- **CONTRIBUTING:** `internal/changes/` in the layout, and how to add a noise rule, a field manager
  or a risk tag, with `record.sh` for new recorded cases.
- **Version:** the manifest's image, the manifest URLs in the README and `docs/deployment.md`, the
  image tag table and the bug report placeholder say v1.7.0; `check-manifest-tag.sh v1.7.0`
  passes. The record is in the design records table.
- **Checks:** `make test` (Go and 177 frontend tests), `go vet` (also for Linux), `gofmt`,
  `go test -race ./...`, `npm ci` and the frontend build, `make docker-build` (whose image answers
  `/api/health` with v1.7.0 and a store on its volume).
- **Bugs:** none found in C7. The ones found while building are in each phase's notes, fixed in
  that phase.
- **Release notes** drafted for the maintainer: what's new, upgrading (the volume and its
  StorageClass, an existing claim, no new permissions, what's stored, disk, memory, history without
  login), and notes.

### Changes page redesign (2026-12-06)

After C7 the Changes page was redesigned, on the `feature/changes-redesign` branch from
`docs/change-log`. Two designs were drawn on a design canvas first: a bar chart with a side panel,
and a plain dot timeline with one-sentence rows. The chosen page takes **the bar chart from the
first and the rows and details from the second**, with an icon for who made each change instead of
a lettered circle.

- **What was built** (`d32c898`).
  - **The chart.** Bars of changes over the range, stacked by who made them (people, automation,
    controllers, unknown), in the same colours as the row icons. Issues that opened sit in a red
    lane under the bars; stretches when Opscope wasn't watching are hatched. When history began
    after the range's start, the chart starts then and says "since history began …".
  - **Who made it, as an icon in its colour:** an orange person, a blue automation icon, a grey
    gear for controllers, a purple question mark for unknown. The colours are `--actor-*` tokens,
    with enough contrast in light and dark.
  - **One sentence per row:** "kubectl-set changed the image of Deployment shop/web", or "Job
    shop/certgen was deleted" when no one is known, with the change under it. A row whose object
    got worse soon after says **"Failing after this"** or **"Degraded after this"**.
  - **Details, the important things first:** what happened next (with the issue's link), what
    changed, what it caused in one line ("1 ReplicaSet created, 3 Pods created…", with "Show all"),
    who made it and the evidence, then Diff vs last known good, History and Open.
  - **A simpler toolbar:** a search box (on the server, over all of history), a Filters button
    whose panel holds kind, actor, tag and "Show pods", chips for what's set, and the range.
  - **API:** `/changes` takes `q` and each row carries `after`, how its object's health got worse
    within 15 minutes or before its next change, with the signal; `GET /changes/timeline` returns
    the chart's counts, issues and gaps in about 48 round buckets. The store gained `CountChanges`
    and a text filter, both in the conformance suite.
- **Found in review and testing, and fixed** (`e89e795`).
  - **An open row looked like it covered two rows.** A live update adds rows above the open one;
    the row that slides under a still pointer takes the hover colour, which is close to an open
    row's, so the two read as one block. Seen on Calico's certgen Job, which is recreated every 5
    minutes. An open row is now framed, with a rail and firmer lines above and below.
  - **The same pods under two rows.** A Job's "deletion started" and "deleted" come about 15 ms
    apart, and each row's window looked back 2 seconds, into the other's. Each window now looks
    back only as far as the one before it ends, and the neighbours are read from the store, not the
    page, so paging and filters don't change it.
  - **Pods after a restart as rows of their own.** At a start-up catch-up a pod can be read before
    its ReplicaSet, and was saved with no owner. The owner is now looked up again when the change
    is written.
  - **Expired Events as "deleted between".** A collector gap in one kind reconciled that kind even
    when the history doesn't keep it. Events, EndpointSlices, Endpoints and Leases are now skipped
    there too.
  - **Gaps that began up to a minute early.** The gap starts at the last heartbeat, written once a
    minute. A clean stop now writes one as it stops, so the gap starts when Opscope stopped.
  - With "Show pods", a row on an older page that is already under another row isn't shown twice.
- **Added after review** (2026-12-06).
  - **Calico's `operator` is a controller.** The table matched `*-operator` but not the plain name
    Calico's Tigera operator uses, so its changes were unknown. Changes recorded before keep their
    class.
  - **The legend says what each entry means,** in a tooltip on hover and keyboard focus, and in the
    entry's words for screen readers: who counts as people, automation, controllers and unknown,
    what "Issues opened" and "Not watching" are.
  - **Pointing at the chart shows what happened then.** A card under the plot names the stretch's
    time, its changes by class, up to three of them as sentences (people's and tools' first, then
    the newest) with "and N more", the issues that opened with their messages, and when Opscope
    wasn't watching. A tap shows it on a phone, until a tap elsewhere. The chart is one tab stop:
    the arrow keys, Home and End move along it, Escape closes the card, and a live region reads
    each stretch. `/changes/timeline` gives each bucket a `top` of up to 3 changes from the
    range's newest 1,000; a bucket older than those has counts but no names.
  - **Buckets start on a round time** (14:30, not 14:31:07), so a stretch reads as what it is; the
    first reaches back before the range to its start. Hour-long buckets are round in UTC, so in a
    time zone with a half-hour offset they start at :30.
  - **A short gap shows seconds:** "from 17:39:02 to 17:39:41", never "from 17:39 to 17:39", now
    that a quick restart's gap is that short.
- **Checked** on Opscope's own multipass cluster (read-only) and on kind: the certgen Job's churn
  live with a row open, a broken image giving "Failing after this" two minutes later, a fix, a
  foreground Job deletion and a scale, light and dark, 375 px, the keyboard, links to one change,
  and every filter and range against `/changes/timeline`'s totals. `make test`, `go vet`, `gofmt`
  and `go test -race` on the server, store and changes packages pass.
- **Left for later.**
  - A Job's "deletion started" row is credited to whoever created the Job: Kubernetes doesn't
    record who deleted something, and the creator's entry is the newest.
  - A row for an object deleted since still offers "Open Job", which leads to a page that's gone.
  - Clicking a stretch of the chart could narrow the list to it.
  - Test databases from builds before the Events fix still hold Event rows; they age out with
    retention. No release has them.

### Before the release (2026-12-07)

A check of the docs, the phases and the versions after the redesign was merged
(`82f5846`), on the `docs/release-v1.7.0` branch.

- **In order:** the version (v1.7.0) in the manifest's image, every install link, the image tag
  table, the bug report template and `docs/api.md`, with `check-manifest-tag.sh v1.7.0` passing;
  every phase item done or explained in its notes; the open questions answered; this record in
  the design records table; `docs/api.md` covering `q`, `after`, `/changes/timeline` and `top`.
- **Out of date, and brought up to date:**
  - **The README's Changes screenshots,** taken in C7 before the redesign. Retaken the same way
    (the C7 script, 1440 × 900 at 2×, scaled to 1600 × 1000, a build stamped v1.7.0, the scenario
    cluster as `lab`) on a fresh history: `changes.sh live`, shop's last known good, then a
    strategic patch setting a missing image and `Recreate`. The page of `changes-test` with that
    change open, "Failing after this".
  - **The README's Change log feature,** which listed the C7 page: now the chart and its card,
    one sentence per change with the actor's icon, "Failing after this", what a change opens to,
    and search.
  - **The release notes' Changes page,** drafted in C7: the same, and a link to the API.
  - **"Changes made while Opscope wasn't watching"** in Decisions said the heartbeat is written
    once a minute; it's also written on a clean stop.
- **The kit's sample timeline** names changes in two stretches, so its hover card shows them.
- **The last checks, on `main` after #28 (`b8d5961`):** `make test`, `go vet` (also for Linux),
  `gofmt`, `go test -race ./...`, `npm ci` and the frontend build, and
  `check-manifest-tag.sh v1.7.0`, all passing, as did CI on both merges. `make docker-build` gave
  a 57.7 MB image that answered `/api/health` with v1.7.0 and a store `ok` on its volume.
