# HTTP API

Opscope's web UI is built on a small JSON API served by the same process, under `/api/`. This page
describes it for anyone who wants to script against a running Opscope or understand what the UI
asks for.

> **Not a stable API.** It exists to serve the web UI and may change between minor versions. Pin
> an Opscope version if you depend on it.

The API has no authentication of its own, like the UI. Anyone who can reach it can read everything
Opscope can read; see [Giving people access](deployment.md#giving-people-access).

## Conventions

- All endpoints are `GET` unless noted, and return JSON, except pod logs, which are plain text,
  and the live stream, which is server-sent events.
- Requests that read a cluster never change it. The only endpoints that change anything are
  `POST` and `DELETE` on `/api/clusters`, and they change Opscope's own list of clusters, not a
  cluster.
- `{id}` is a cluster's id from `GET /api/clusters`.
- CPU is in millicores, and memory and storage in bytes. Times are RFC 3339.
- Request bodies are limited to 1 MiB.

### Errors

Errors have a readable message and, when a cluster's API server returned the error, the original
error as `detail`:

```json
{ "error": "The cluster rejected the credentials in the kubeconfig. They may have expired.", "detail": "Unauthorized" }
```

| Status | When                                                                              |
| ------ | --------------------------------------------------------------------------------- |
| `400`  | The request is invalid (a bad body, a kubeconfig that can't be used, a bad log request) |
| `403`  | The cluster's RBAC doesn't allow the read (often Secrets)                         |
| `404`  | No such cluster, resource type, object or endpoint                                |
| `502`  | The cluster couldn't be reached or failed to answer                               |

Optional features answer with a `code` rather than failing, so a client can tell "not installed"
or "turned off" from an error:

| Status | `code`                   | Meaning                                                          |
| ------ | ------------------------ | ---------------------------------------------------------------- |
| `404`  | `not_installed`          | The cluster has no Gateway API (`gateway.networking.k8s.io/v1`)  |
| `404`  | `metrics_unavailable`    | The cluster has no working metrics-server                        |
| `404`  | `volume_usage_off`       | Volume usage is off (`OPSCOPE_VOLUME_USAGE` isn't `true`)        |
| `403`  | `volume_usage_forbidden` | Volume usage is on, but Opscope may not `get` `nodes/proxy`      |

## Health

### `GET /api/health`

```json
{
  "status": "ok",
  "version": "v1.8.0",
  "store": {
    "backend": "embedded",
    "state": "ok",
    "path": "/data/opscope.db",
    "schema": 5,
    "size": 4194304,
    "filesystem": 1063256064,
    "since": "2026-12-05T10:00:00Z",
    "persistence": "volume",
    "retained": { "byAge": 0, "bySize": 0 }
  }
}
```

Used by the Kubernetes liveness and readiness probes. It doesn't contact any cluster.

`store` is the history store (see [Configuration](deployment.md#configuration)):

- `state`: `ok`; `off` (`OPSCOPE_STORE=off`); or `unavailable`, with `reason` saying why (the data
  folder can't be written, or the database was written by a newer version of Opscope, which is
  left as it is). Opscope stays healthy either way: it runs without history.
- `size` and `filesystem`: the database's size and its filesystem's, in bytes.
- `since`: when the database was made. History goes back no further.
- `persistence`: whether the data folder outlives the pod or container: `volume` (a
  PersistentVolumeClaim or a Docker volume), `empty_dir` (lost when the pod is replaced),
  `container` (lost with the container), or `unknown`.
- `retained.bySize`: how many of the oldest rows the last retention run deleted to stay under the
  size cap.

## Clusters

### `GET /api/clusters`

Every cluster Opscope knows, environment clusters first:

```json
[
  { "id": "multipass", "name": "multipass", "source": "env", "context": "kubernetes-admin@kubernetes", "server": "https://10.0.0.10:6443" }
]
```

`source` is `env` for a cluster from `OPSCOPE_KUBECONFIG` or `OPSCOPE_IN_CLUSTER`, and `ui` for one
added in the UI.

### `GET /api/clusters/{id}`

The cluster, plus whether it answers. It returns `200` whenever the cluster exists; a cluster that
can't be reached has `reachable: false` and an explanation:

| Field       | Value                                                        |
| ----------- | ------------------------------------------------------------ |
| `reachable` | Whether the API server answered                              |
| `version`   | The Kubernetes version, when reachable (`v1.31.4`)           |
| `error`     | A readable explanation, when not                             |
| `detail`    | The original error, when not                                 |

### `POST /api/clusters/inspect`

Lists the contexts in a kubeconfig, without saving or connecting.

- Request: `{ "kubeconfig": "<kubeconfig YAML>" }`
- Response: `{ "contexts": [{ "name": "...", "server": "..." }], "current": "<current context>" }`

### `POST /api/clusters`

Adds a cluster. Opscope checks that the kubeconfig is safe to accept from a browser and that the
cluster answers, then saves only the chosen context.

- Request: `{ "name": "lab", "kubeconfig": "<kubeconfig YAML>", "context": "<context name>" }`
- `201` with the new cluster.
- `400` when the kubeconfig can't be used. Kubeconfigs sent this way must have their credentials
  embedded: `exec` and `auth-provider` (which run a program) and file paths (which read files on the
  Opscope server) are rejected.
- `502` when the cluster can't be reached, with `error` and `detail`.

### `DELETE /api/clusters/{id}`

Removes a cluster added in the UI and deletes its saved file. `204` when done, `404` for an unknown
id, and `400` for an environment cluster, which can only be removed by changing how Opscope is
started.

## Resources

### `GET /api/clusters/{id}/{resource}`

One row per object of a resource type, with the columns its table shows. Every row has `uid`,
`name`, `namespace` (namespaced kinds only) and `created`. The `uid` is the object's
`metadata.uid`: unlike the name, it isn't reused when an object is deleted and made again.

| Parameter    | Effect                                                         |
| ------------ | -------------------------------------------------------------- |
| `namespace`  | Only objects in this namespace (namespaced kinds)              |
| `type`       | Events only: `Warning` or `Normal`                             |

Events are returned newest first, at most 100.

### `GET /api/clusters/{id}/overview`

Counts for the overview page. `namespace` limits the namespaced counts.

```json
{
  "namespaces": 12,
  "nodes": { "total": 3, "ready": 3 },
  "pods": { "total": 54, "byStatus": { "Running": 52, "CrashLoopBackOff": 2 }, "unhealthy": 2 },
  "workloads": [{ "resource": "deployments", "total": 20, "unhealthy": 1, "types": ["replicas_unavailable", "rollout_stuck"] }],
  "storage": [{ "resource": "persistentvolumeclaims", "total": 8, "unhealthy": 1 }],
  "gatewayAPI": [{ "resource": "gateways", "total": 2, "unhealthy": 0 }],
  "signals": { "crash_loop": 2, "replicas_unavailable": 1, "pvc_unbound": 1 }
}
```

What needs a look comes from the Signal engine, so it's what the Issues feed lists. `signals` counts
the objects with an open signal of each type. `unhealthy` counts the objects of a kind with an open
signal of the types its row names: Deployments `replicas_unavailable` or `rollout_stuck`;
StatefulSets and DaemonSets `replicas_unavailable`; Jobs `job_failed`; claims `pvc_unbound`;
volumes `volume_released`; Gateways `gateway_not_programmed`; HTTPRoutes `route_not_accepted`.
`pods.unhealthy` counts pods with any open signal. CronJobs are never counted as unhealthy. `types`
lists those types, for a link to `/issues` filtered the same way.
PersistentVolumes, like nodes, are counted across the whole cluster whatever the `namespace`.
`storage` is `null` when the cluster has no claims and no volumes, or Opscope isn't allowed to list
them. `gatewayAPI` is `null` when the cluster has no Gateway API.

### `GET /api/clusters/{id}/health/counts`

How many objects have an open signal, by kind and by signal type, in `namespace` or the whole
cluster: what the overview's counts are made of.

```json
{
  "built": "live",
  "partial": [{ "resource": "gateways", "code": "not_installed", "reason": "not installed" }],
  "historySince": "2026-11-16T14:53:38Z",
  "stored": true,
  "kinds": { "pods": 11, "deployments": 3, "services": 2 },
  "types": { "crash_loop": 2, "replicas_unavailable": 3, "selector_matches_nothing": 1 }
}
```

`built` is `live` when the Signal engine keeps the cluster up to date from its watch cache, and
`on_request` when the answer was worked out for this request (live data off, or the cache still on
its first list): then there's no history, so `historySince` and signals' `firstSeen` are left out,
and containers' logs aren't read. `stored` is `true` when signals and health are kept in the
history store: they carry on when Opscope restarts (a signal still open is the same occurrence,
with the same `firstSeen`), `historySince` is when the cluster's history began, and resolved
signals go back as far as retention keeps them (30 days by default). Without a store
(`OPSCOPE_STORE=off`, or `/data` not writable) they're in memory, and resolved ones are kept for an
hour. `partial` lists the kinds
the detectors couldn't read, as the graph's answers do. Without the Secret role there are no
certificate checks; without Gateway API, no route or Gateway signals.

### `GET /api/clusters/{id}/issues`

The Issues feed: the Signal engine's signals, a workload's pods grouped. Query parameters, all
optional: `namespace`; `state` (`open`, the default, with open and going-away signals, or
`resolved`: from history when `stored`, the newest 1,000, else those resolved in the last hour);
`severity` (`critical`, `warning` or `info`); `type`,
one or more signal types, comma-separated; `kind`, the objects' kind by URL name
(`deployments`).

```json
{
  "built": "live",
  "partial": [],
  "historySince": "2026-11-17T14:54:10Z",
  "stored": true,
  "open": 27,
  "resolved": 1,
  "groups": [
    {
      "id": "group:5d2f7079-…:crash_loop",
      "type": "crash_loop",
      "title": "Crash loop",
      "severity": "critical",
      "state": "open",
      "owner": { "uid": "5d2f7079-…", "resource": "deployments", "kind": "Deployment", "namespace": "shop", "name": "order-service" },
      "firstSeen": "2026-11-17T09:10:00Z",
      "lastSeen": "2026-11-17T15:00:12Z",
      "signals": [
        {
          "id": "9d1719b5c0ca552a651d9de2470d50a9",
          "type": "crash_loop",
          "title": "Crash loop",
          "severity": "critical",
          "cluster": "lab",
          "resource": { "uid": "…", "resource": "pods", "kind": "Pod", "namespace": "shop", "name": "order-service-fb47c5848-9hpsf" },
          "owner": { "uid": "5d2f7079-…", "resource": "deployments", "kind": "Deployment", "namespace": "shop", "name": "order-service" },
          "message": "Container order-service restarted 656 times; last exit Error (exit 1); its log shows refused credentials",
          "firstSeen": "2026-11-17T09:10:00Z",
          "lastSeen": "2026-11-17T15:00:12Z",
          "count": 656,
          "state": "open",
          "evidence": [
            { "source": "field", "detector": "pods.containers", "field": "status.containerStatuses[0].state.waiting.reason", "value": "CrashLoopBackOff", "resourceVersion": "48211", "seen": "…" },
            { "source": "log", "detector": "pods.containers", "field": "log of container order-service, last run", "pattern": "auth_failed", "matches": 1, "seen": "…" }
          ]
        }
      ]
    }
  ]
}
```

A group is one signal, or the signals of one type on several pods of one workload (`owner`, and an
`id` starting `group:`); grouping is for display, and every signal keeps its own `id`. Groups come
worst first, then newest. `open` and `resolved` count the groups in `namespace` on either tab,
whatever the other filters. A signal's `id` is derived from its cluster, object UID and type, so it
stays the same across restarts. `state` is `open`, `resolving` (its condition went away less than a
minute ago) or `resolved` (with `resolved`, when; and `resolvedFrom` when it went away while
Opscope was stopped, so it resolved somewhere between the two); `stale` is set while Opscope has missed changes
to the object's kind and hasn't read it again. `evidence` says what the signal was read from:
`source` is `field` (`field`, `value`), `event` (`event`: `uid`, `reason`, `count`, `lastSeen`),
`log` (`pattern` and `matches`, or `value`; never a log line) or `metric` (`field`, `value`).
`built`, `partial`, `historySince` and `stored` are as for `/health/counts`. The signal types are listed in
`docs/design/issues.md` ("Vocabulary").

### `GET /api/clusters/{id}/issues/{signal}`

One signal by its `id`, open or resolved, with all its evidence: its newest occurrence from
history when it's no longer in memory; `404` otherwise.

### `GET /api/clusters/{id}/health?resource=&namespace=&name=`

One object's health, its signals (open, going away, and resolved in the last hour) and how its
health changed: from history when `stored`, as far back as retention keeps it, else since Opscope
started:

```json
{
  "built": "live",
  "partial": [],
  "health": { "state": "failing", "since": "2026-11-17T09:10:00Z", "signals": ["9d1719b5…"] },
  "signals": [],
  "transitions": [{ "uid": "…", "from": "healthy", "to": "failing", "at": "2026-11-17T09:10:00Z", "signals": ["9d1719b5…"] }]
}
```

`health` is `null` for a kind no detector reads, and for an object Opscope doesn't hold.
`resource` must be a kind Opscope knows (`400` otherwise).

### `GET /api/clusters/{id}/changes`

The Change log: every change Opscope saw to the cluster's objects, newest first, a page at a time,
from the history store. Query parameters, all optional: `namespace`; `kind`, `actor` (`person`,
`automation`, `controller`, `unknown`), `risk` (tags) and `op` (`created`, `updated`, `deleted`,
`effective`), each one or more, comma-separated; `since` and `until`, RFC 3339 times or a span back
from now (`1h`, `24h`, `7d`); `pods=true`, to list changes to objects others control (pods,
ReplicaSets, a CronJob's Jobs) as rows of their own; `q`, changes whose object's name, namespace
or kind, summary or actor contains it, in any case; `limit` (100 by default, at most 200); and
`cursor`, the previous page's `next`.

```json
{
  "stored": true,
  "recording": true,
  "historySince": "2026-12-06T09:12:40Z",
  "partial": [{ "resource": "secrets", "reason": "not allowed" }],
  "rows": [
    {
      "id": "6b2f0e…",
      "cluster": "lab",
      "resource": { "uid": "…", "resource": "deployments", "kind": "Deployment", "namespace": "shop", "name": "web" },
      "op": "updated",
      "version": 4,
      "resourceVersion": "48211",
      "seen": "2026-12-06T10:02:11Z",
      "actor": {
        "class": "automation",
        "managers": ["helm"],
        "source": { "tool": "helm", "name": "shop" },
        "evidence": ["managedFields: helm Apply at 2026-12-06T10:02:11Z", "meta.helm.sh/release-name: shop"]
      },
      "risk": ["image", "resources"],
      "summary": "image web:1.4 → web:1.5, cpu limit 200m → 500m",
      "children": [
        { "id": "…", "resource": { "resource": "replicasets", "kind": "ReplicaSet", "name": "web-7cdddb7cc9", "…": "…" }, "owner": { "…": "…" }, "op": "created", "summary": "created", "…": "…" },
        { "id": "…", "resource": { "resource": "pods", "kind": "Pod", "name": "web-7cdddb7cc9-2nmgq", "…": "…" }, "op": "effective", "summary": "web started with changed configmap/web-config", "…": "…" }
      ],
      "after": {
        "to": "failing",
        "at": "2026-12-06T10:03:02Z",
        "signal": { "id": "…", "type": "replicas_unavailable", "severity": "critical", "message": "0 of 3 replicas ready", "resource": { "…": "…" } }
      }
    }
  ],
  "gaps": [{ "cluster": "lab", "from": "2026-12-06T02:10:00Z", "to": "2026-12-06T02:40:00Z", "reason": "opscope_stopped" }],
  "next": "MTc2NDk…"
}
```

A row is one change: `op` is `created`, `updated`, `deleted`, or `effective` (what a container
started with, when that differed from its last start). `actor` says who made it, from the object's
`managedFields`: `class` is `person` (kubectl, k9s), `automation` (Helm, Argo CD, Flux, Terraform),
`controller` (the cluster's own) or `unknown`, with the `managers` behind it, the release or
application it came from (`source`), and the entries it was read from (`evidence`). It names a
program, never a user. `risk` lists the change's tags (`docs/design/change-log.md`, "Risk tags").
`between` (`from`, `to`) is set on a change made while Opscope wasn't watching: it happened
somewhere in that span. Lists leave the diff out.

A change to a Deployment, StatefulSet, DaemonSet, CronJob or Job has under it, in `children`
(oldest first), the changes to the objects it controls that followed it, up to its next change or
15 minutes: a rollout's ReplicaSet and pods, what their containers started with. Each is under
one change only, whatever the page or filter. At most 100; `moreChildren` says there were more.
Those changes aren't rows of their own.

`after` is set on a created or updated row whose object's health got worse (to `degraded` or
`failing`) after it, before its next change or within 15 minutes: when, and the signal that made it
so (the worst, if there were several; with `resolved` once it cleared). It says what followed the
change, not that the change caused it.

`gaps` are the times in the page's span when Opscope wasn't watching (`opscope_stopped`,
`stopped`, `unreachable`), may have missed changes (`relist`, `subscriber_lagged`,
`store_behind`; with `resource` when it was one kind), or when the cluster's ID began pointing at a
different cluster (`cluster_replaced`). `stored` is `false` without a history store, with `reason`
saying why, and no rows; `recording` is `false` while changes aren't being recorded (live data
off, or the cluster not watched yet), with `reason`. `partial` lists the kinds Opscope can't read,
whose changes aren't recorded.

### `GET /api/clusters/{id}/changes/timeline`

The Changes page's chart: how many changes `/changes` would list over a range, by actor class, in
about 48 buckets of a round length. It takes the same filters as `/changes` (but `limit` and
`cursor`). The range runs from `since` (or when history began, if that's later, or with no `since`)
to `until` (or now).

```json
{
  "stored": true,
  "from": "2026-12-05T10:30:00Z",
  "to": "2026-12-06T10:30:00Z",
  "historySince": "2026-11-30T08:00:00Z",
  "step": 1800,
  "buckets": [
    {
      "from": "2026-12-05T10:30:00Z", "person": 1, "automation": 0, "controller": 2, "unknown": 0,
      "top": [{ "id": "…", "resource": { "…": "…" }, "op": "updated", "seen": "2026-12-05T10:41:12Z", "actor": { "class": "person", "managers": ["kubectl-set"] }, "summary": "image web:1 → web:2" }]
    }
  ],
  "total": 38,
  "issues": [{ "signal": "…", "type": "replicas_unavailable", "severity": "critical", "opened": "2026-12-06T10:03:02Z", "resource": { "…": "…" }, "message": "0 of 3 replicas ready" }],
  "gaps": [{ "cluster": "lab", "from": "2026-12-06T02:10:00Z", "to": "2026-12-06T02:40:00Z", "reason": "opscope_stopped" }]
}
```

`step` is a bucket's length in seconds. Buckets start on a round time (10:30, not 10:31:07), so the
first one reaches back before `from` to its start. Each bucket's `top` names up to 3 of its changes
for the chart's hover card, as `/changes` lists them without children: people's and tools' first,
then the newest. Only the newest 1,000 changes of the range are named; a bucket older than those has
its counts but no `top`. `issues` are the warning and critical issues that opened in the range (in
the namespace, if one is given; the other filters don't apply to them). Without a history store,
`stored` is `false` and the rest is empty.

With `?health=1`, the answer adds `health`, one entry for each bucket: the most objects that were
`failing` and `degraded` at any one moment of it, in the namespace if one is given (the other
filters don't apply). It's read from the health history, and an object stops counting when it's
deleted.

```json
"health": [{ "from": "2026-12-05T10:30:00Z", "failing": 2, "degraded": 1 }],
"healthSteps": [
  { "at": "2026-12-05T10:30:00Z", "failing": 1, "degraded": 0 },
  { "at": "2026-12-05T10:41:12.004Z", "failing": 2, "degraded": 1 }
],
"moments": ["2026-12-05T10:41:12.004Z", "2026-12-05T10:43:00.518Z"],
"completeSince": "2026-11-30T08:01:02.310Z"
```

A bucket is its stretch's worst, so it can't say the health at one moment: `healthSteps` does. It
starts with the health at the first bucket's start and adds a step each time the counts changed; the
health at a moment is the last step at or before it.

It also adds `moments`: every moment in the range at which something in the namespace changed (a
change, a health transition, either end of a gap), oldest first. Between two of them the cluster's
state as history keeps it is the same, so the Topology page's scrubber snaps to them. Only the newest
5,000 are listed; `momentsCut` is `true` when there were more. `completeSince` is the oldest moment
`?at=` can rebuild: when history's first lists were all recorded, and no older than retention keeps
whole.

### `GET /api/clusters/{id}/changes/{change}`

One change by its `id`, with its diff: `diff` lists each changed `field` with its `path`
(`spec.template.spec.containers[web].image`, lists by their key), `op` (`add`, `remove`, `change`)
and its `old` and `new` values. A ConfigMap's or Secret's keys have no values: only that they
changed. `404` for an ID that isn't in history.

### `GET /api/clusters/{id}/history?resource=&namespace=&name=&uid=`

One object's history, for its detail page's History tab: its versions, newest first, each with the
change that made it (none for the first one Opscope saw); its health transitions and the gaps since
it was first seen; and its last known good.

```json
{
  "stored": true,
  "recording": true,
  "historySince": "2026-12-06T09:12:40Z",
  "object": { "uid": "…", "resource": "deployments", "kind": "Deployment", "namespace": "shop", "name": "web" },
  "deleted": false,
  "versions": [
    { "version": 7, "seen": "2026-12-06T10:02:11Z", "change": { "id": "…", "op": "updated", "summary": "image web:1.4 → web:1.5", "…": "…" } },
    { "version": 6, "seen": "2026-12-06T09:31:23Z", "lkg": true, "change": { "…": "…" } },
    { "version": 1, "seen": "2026-12-06T09:12:40Z" }
  ],
  "changes": [{ "id": "…", "op": "effective", "summary": "web started with image sha256:4f1a2b3c4d5e", "…": "…" }],
  "transitions": [{ "uid": "…", "from": "healthy", "to": "failing", "at": "2026-12-06T10:04:00Z", "signals": ["…"] }],
  "gaps": [],
  "lastChange": { "id": "…", "op": "updated", "summary": "image web:1.4 → web:1.5", "actor": { "managers": ["helm"], "…": "…" }, "…": "…" },
  "lkg": { "version": 6, "seen": "2026-12-06T09:31:23Z" },
  "predecessors": [{ "uid": "…", "seen": "2026-12-06T08:02:00Z", "deleted": true }]
}
```

`object` is the object that has the name now, or the last one that had it; `uid` picks an earlier
one from `predecessors` (a Deployment deleted and made again is two histories). `changes` are those
with no version of their own: what containers started with, and an image tag that moved to a new
digest. `lastChange` is the newest change that isn't a container start, for "changed … ago by …".

`lkg` is a Deployment's, StatefulSet's or DaemonSet's last known good: the newest version that was
healthy for five minutes in a row while it was current, with its pods healthy too; time Opscope
wasn't watching counts as unknown. Without one, `lkg` has a `reason`. A pod has its workload's, with
the workload in `workload`. A ConfigMap or Secret has `usedBy`: each workload that uses it (from the
graph's `references` edges, pods followed to their workloads), with that workload's `lkg` and the
`keys` changed since (paths and ops, never values). `stored`, `recording` and `reason` are as for
`/changes`; without a store, `object` is null.

### `GET /api/clusters/{id}/history/diff?resource=&namespace=&name=&from=&to=&uid=`

Two versions of one object side by side. `to` is a version number, or `current` (the default, the
newest); `from` a version number, or `lkg` for a workload's last known good (`400` for other kinds,
`404` when there's none); without `from`, the version before `to`.

```json
{
  "object": { "uid": "…", "resource": "deployments", "kind": "Deployment", "namespace": "shop", "name": "web" },
  "from": { "version": 6, "seen": "2026-12-06T09:31:23Z", "lkg": true },
  "to": { "version": 7, "seen": "2026-12-06T10:02:11Z" },
  "fields": [{ "path": "spec.template.spec.containers[web].image", "op": "change", "old": "web:1.4", "new": "web:1.5" }],
  "rows": [
    { "op": "skip", "count": 22, "leftLine": 1, "rightLine": 1 },
    { "op": "same", "left": "      containers:", "right": "      containers:", "leftLine": 23, "rightLine": 23 },
    { "op": "changed", "left": "      - image: web:1.4", "right": "      - image: web:1.5", "leftLine": 24, "rightLine": 24 }
  ]
}
```

`rows` are the two versions as YAML, lined up: `same`, `changed` (a line on each side), `removed`
(left only), `added` (right only), and `skip` for `count` unchanged lines left out; only three
lines are kept either side of a change. A ConfigMap's or Secret's values show as
`(value not kept)`, or `(value not kept, changed)` where the key's value differs between the two:
history keeps only keyed hashes, and never shows them. `404` when history doesn't have a version
(retention may have removed it).

### `GET /api/clusters/{id}/names`

Every object's resource type, UID, namespace and name, for search. Events are not included.

```json
{
  "objects": [{ "resource": "pods", "uid": "6f1c0d2e-…", "namespace": "web", "name": "api-7d9f" }],
  "skipped": [{ "resource": "secrets", "code": "forbidden" }]
}
```

A resource type that can't be listed is named in `skipped` instead of failing the request, with
`code` `not_installed`, `forbidden` or `failed` (with `error`). The request fails only when nothing
at all can be read.

### `GET /api/clusters/{id}/{resource}/{namespace}/{name}`
### `GET /api/clusters/{id}/{resource}/{name}`

One object, for its detail page. The second form is for cluster-wide kinds (`nodes`, `namespaces`,
`persistentvolumes`, `storageclasses`, `gatewayclasses`).

| Field                      | Contents                                                          |
| -------------------------- | ----------------------------------------------------------------- |
| `name`, `namespace`, `created`, `kind`, `uid` | Identity                                       |
| `labels`, `annotations`    | As on the object                                                  |
| `owners`                   | Owner references (`kind`, `name`, and `resource` when Opscope has a page for it) |
| `fields`                   | Short facts (`label`, `value`), such as a pod's node, and `link` when the value names another object |
| `containers`               | For pods and anything with a pod template                         |
| `conditions`               | From `status.conditions`                                          |
| `tables`                   | Kind-specific lists, such as a Service's ports or a pod's volumes; `links` matches `rows` cell by cell, where a cell names another object |
| `data`                     | ConfigMap entries                                                 |
| `secretKeys`               | Secret key names only                                             |
| `events`                   | Events about the object                                           |
| `yaml`                     | The object as YAML                                                |

A `link` is `{ "resource": "persistentvolumes", "name": "pvc-1a2b" }`, with `namespace` for
namespaced kinds. Sections that don't apply to a kind are empty. For Secrets, the YAML has every value replaced with
`(hidden, about N bytes)` and leaves out kubectl's `last-applied-configuration` annotation, which
would otherwise contain the values.

### `GET /api/clusters/{id}/secrets/{namespace}/{name}/{key}`

One value of one Secret. This is the only endpoint that returns a Secret value; the UI calls it
only when you choose "Reveal" on a key.

```json
{ "value": "s3cr3t", "base64": false }
```

`base64` is `true` when the value isn't readable text, and `value` is then base64-encoded. The
response is sent with `Cache-Control: no-store`.

### `GET /api/clusters/{id}/pods/{namespace}/{name}/logs`

A pod's logs as plain text, sent with `Cache-Control: no-store`.

| Parameter   | Effect                                                                          |
| ----------- | ------------------------------------------------------------------------------- |
| `container` | Which container; may be left out when the pod has only one                      |
| `tail`      | How many recent lines: default 500, at most 10,000                              |
| `previous`  | `true`: the previous run of the container, after a restart                      |
| `follow`    | `true`: keep the response open and send new lines as they're written            |

Without `follow`, a request is cut off after 30 seconds. A request the API server rejects (no
previous run, a container that doesn't exist) returns `400` with its message.

## Live updates

Opscope keeps a copy of each cluster in memory, watched for changes, and lists are read from it
(see [Permissions](deployment.md#permissions)). These endpoints say how that copy is kept and
when it changes. With live data turned off (`OPSCOPE_LIVE=false`), every
list is read from the cluster on each request.

### `GET /api/clusters/{id}/live`

```json
{
  "enabled": true,
  "state": "live",
  "kinds": [
    { "resource": "pods", "mode": "watch", "synced": true, "objects": 412, "lastChange": "2026-11-02T10:04:11Z" },
    { "resource": "secrets", "mode": "forbidden", "reason": "listing isn't allowed", "synced": false, "objects": 0, "lastChange": null },
    { "resource": "gateways", "mode": "not_installed", "reason": "not installed on this cluster", "synced": false, "objects": 0, "lastChange": null }
  ]
}
```

`state` is the cluster's as a whole:

| `state`       | Meaning                                                                        |
| ------------- | ------------------------------------------------------------------------------ |
| `live`        | Every kind is watched, or read from the cluster on each request                 |
| `partial`     | Some kinds may only be listed, not watched, so they're listed every 30 seconds |
| `connecting`  | Some kinds haven't been read for the first time yet                             |
| `unreachable` | The cluster doesn't answer; lists are read from it, and fail, until it does    |
| `off`         | Live data is turned off; `enabled` is `false` and `kinds` is empty             |

Each kind's `mode` says how it's read:

| `mode`          | How                                                                                 |
| --------------- | ----------------------------------------------------------------------------------- |
| `watch`         | Listed once, then watched                                                           |
| `poll`          | Listed every 30 seconds: watching isn't allowed                                     |
| `direct`        | Read from the cluster on each request, one namespace at a time: listing across all namespaces isn't allowed |
| `forbidden`     | Listing isn't allowed; its list answers `403`                                       |
| `not_installed` | The cluster doesn't have it (Gateway API)                                           |
| `pending`       | Not known yet, or the cluster didn't answer; read from the cluster meanwhile        |

`synced` is whether a watched or polled kind has its first list, `objects` how many objects it
holds, and `lastChange` when it last saw a change after that first list. `error` is the last
failed list, watch or probe while the kind isn't synced. Opscope probes the kinds that aren't
watched again every 5 minutes, so a permission granted or Gateway API installed is picked up
without a restart.

### `GET /api/clusters/{id}/live/stream`

[Server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html) that say
when to fetch again. They never carry objects: a page that's told its kind changed asks for its
list again.

```
event: status
data: {"state":"live","kinds":[{"resource":"pods","mode":"watch"},{"resource":"secrets","mode":"forbidden","reason":"listing isn't allowed"}]}

event: changed
data: {"resource":"pods","namespaces":["default","shop"]}

event: changed
data: {"resource":"nodes"}

event: heartbeat
data: {}
```

| Event       | When                                                                                       |
| ----------- | ------------------------------------------------------------------------------------------ |
| `status`    | First, and whenever `state` or a kind's mode changes; `/live` without counts or errors      |
| `changed`   | Objects of `resource` were added, changed or deleted, in `namespaces` (left out for cluster-wide kinds); at most once a second per resource. `"resource":"issues"` means a signal opened or resolved, or an object's health changed, in those namespaces; `"resource":"changes"`, that changes in those namespaces are in history, for the Changes page |
| `resync`    | Changes may have been missed (the stream fell behind): fetch everything again              |
| `heartbeat` | Every 15 seconds, so proxies keep the connection and a client can tell it's alive          |

The stream sets `Cache-Control: no-cache` and `X-Accel-Buffering: no`, so an nginx in front of
Opscope passes messages on at once. With live data off it answers `204 No Content`, which tells a
browser's `EventSource` not to reconnect. A cluster whose collector hasn't started yet (for a
moment after it's added) answers `503`.

After reconnecting, fetch everything again: changes made while disconnected aren't replayed.

## Graph

Opscope keeps a graph of how each cluster's objects connect: what a pod uses, what selects it, what
it runs on, what routes traffic to a Service. Every edge says which field it was read from. These
endpoints query it; the Topology page and detail pages' links are built on them.

Every answer has the same shape:

```json
{
  "built": "live",
  "partial": [{ "resource": "secrets", "code": "forbidden", "reason": "listing across all namespaces isn't allowed" }],
  "focus": "3f6c1e2a-…",
  "nodes": [
    {
      "id": "3f6c1e2a-…",
      "resource": "pods",
      "kind": "Pod",
      "namespace": "shop",
      "name": "web-7d9f-x1",
      "presence": "present",
      "status": "Running",
      "health": { "state": "healthy" },
      "resourceVersion": "48211"
    },
    {
      "id": "missing:secrets/shop/stripe-key",
      "resource": "secrets",
      "kind": "Secret",
      "namespace": "shop",
      "name": "stripe-key",
      "presence": "missing",
      "health": null
    }
  ],
  "edges": [
    {
      "id": "9b2e…",
      "from": "3f6c1e2a-…",
      "to": "missing:secrets/shop/stripe-key",
      "kind": "references",
      "evidence": [
        {
          "builder": "pods.spec",
          "field": "spec.containers[0].env[1].valueFrom.secretKeyRef.name",
          "note": "env STRIPE_KEY",
          "resourceVersion": "48211",
          "seen": "2026-11-10T12:00:00Z"
        }
      ]
    }
  ]
}
```

- `built` is `live` when the graph is kept up to date from the copy in memory, or `on_request`
  when it was built for this request from the cluster (live data off, the cluster unreachable, or
  pods readable only per namespace); a graph built on request is reused for 10 seconds.
- `partial` lists the kinds the graph couldn't read, and why: `code` is `not_installed` (the
  cluster doesn't have the kind, as with Gateway API) or `forbidden` (Opscope isn't allowed to
  list it), and `reason` says it in words. References to their objects are `unknown` nodes.
- `focus` is the node the query was about; `matches` (search only) the nodes that answer it.
- A node's `id` is its object's UID. An object that's referred to but doesn't exist is a
  `missing` node, `missing:<resource>/<namespace>/<name>`; one whose kind can't be read is
  `unknown`. A Service whose selector matches nothing has a `dangling` entry
  (`{"kind":"selects","field":"spec.selector","reason":"matches no pods"}`).
- `status` is what the node's list page shows, for display. `health` is the object's health from
  its open signals: `{"state": "healthy" | "degraded" | "failing", "since": …, "signals": [IDs]}`.
  `since` is left out when the health hasn't changed since Opscope started. `health` is `null` for
  kinds no detector reads (ConfigMaps, Services, … until v1.6's later phases), for missing and
  unknown nodes, and while the cluster isn't read live.
- An edge points from the object that needs to the one it needs: Pod → Secret, Service → Pod,
  HTTPRoute → Service. Its `id` is derived from its two ends and kind, so it's the same in every
  answer. Each piece of `evidence` is one field that makes it; `optional` is set when every
  reference behind it is marked optional.

| Edge `kind`  | From → To                                                                 |
| ------------ | ------------------------------------------------------------------------- |
| `owns`       | Deployment → ReplicaSet → Pod; StatefulSet, DaemonSet, Job → Pod; CronJob → Job; Service → EndpointSlice; any owner → what it owns |
| `references` | Pod or workload → ConfigMap, Secret, PersistentVolumeClaim, ServiceAccount; StatefulSet → its claims; Ingress, Gateway → TLS Secret |
| `binds`      | PersistentVolumeClaim → PersistentVolume → StorageClass; claim → StorageClass |
| `runs-on`    | Pod → Node                                                                |
| `selects`    | Service → Pod                                                             |
| `endpoints`  | EndpointSlice → Pod (`note`: `ready` or `not ready`)                      |
| `routes`     | Ingress, HTTPRoute → Service                                              |
| `attaches`   | HTTPRoute → Gateway → GatewayClass                                        |

Every endpoint takes `?namespace=`: a graph built on request reads that namespace (and the
cluster-wide kinds). Walks take `?depth=` (steps, 2 by default, at most 10) and `?kinds=` (edge
kinds to follow, comma-separated). A walk reaches a Node, StorageClass or GatewayClass but doesn't
go on through it, unless it starts there. Node IDs are passed in the query string, since a
placeholder's has slashes. An unknown node is `404`, a bad parameter `400`.

### The graph at a moment

Every graph endpoint also takes `?at=`, a moment in RFC 3339 (`2026-12-07T14:02:00Z`, with or
without fractions of a second). The answer is the graph as it was then, rebuilt from the history
store: `namespace` and the cluster-wide kinds, or the whole cluster without `namespace`. `at=now`,
or no `at`, is the graph now, as above.

```json
{
  "built": "history",
  "at": "2026-12-07T14:02:00Z",
  "uncertain": { "from": "2026-12-07T02:10:00Z", "to": "2026-12-07T14:30:00Z", "reason": "opscope_stopped" },
  "partial": [
    { "resource": "endpointslices", "code": "not_recorded", "reason": "history doesn't keep EndpointSlices; Services show the pods their selectors pick" },
    { "resource": "pods", "code": "not_kept", "reason": "history keeps pods for a shorter time; it has them from 2026-12-05T09:00:00Z" }
  ],
  "nodes": ["…"],
  "edges": ["…"]
}
```

- `built` is `history`, and `at` the moment asked for.
- `uncertain` is set when Opscope wasn't watching at that moment: changes made in the gap were
  recorded when it noticed them, at the gap's end, so the graph may show objects as they were
  before the gap.
- `partial` adds two codes to the live ones: `not_recorded` for kinds history doesn't keep
  (EndpointSlices, so there are no `endpoints` edges: Services still `select` their pods), and
  `not_kept` for kinds it no longer keeps that far back (pods are kept for less time than other
  objects). A kind Opscope can't read in the cluster now is named as it is live.
- A node has no `status` text: history doesn't keep status. Its `health` is its health at that
  moment, from the health history. Its `resourceVersion` is that of its last recorded change of
  spec or metadata, not of later status updates, so it can be older than the live one.
- A moment history can't give is `409`, with `code` `before_history` (before history began, or
  older than retention keeps whole: `historySince` says from when it can) or `no_history`
  (there's no history store). A moment after now is `400` with `code` `not_yet`.

### `GET /api/clusters/{id}/graph/compare?namespace=&from=&to=`

How a namespace (or, without `namespace`, the whole cluster) changed from one moment to another.
`from` is needed; `to` is a moment or `now` (the default). Both are read from history, `now`
too, a couple of seconds back: compared with the live graph, nearly every pod would show as
changed for its status updates alone.

```json
{
  "from": { "built": "history", "at": "2026-12-07T14:00:00Z", "partial": [] },
  "to": { "built": "history", "at": "2026-12-07T15:00:00Z", "partial": [] },
  "nodes": [
    { "id": "…", "kind": "Pod", "name": "web-5d8c-x1", "…": "…", "compare": "removed" },
    { "id": "…", "kind": "ConfigMap", "name": "flags", "…": "…", "compare": "changed", "changed": ["version", "edges"] }
  ],
  "edges": [{ "id": "…", "from": "…", "to": "…", "kind": "selects", "…": "…", "compare": "added" }],
  "counts": { "added": 4, "removed": 1, "changed": 3 }
}
```

`nodes` and `edges` are both moments together, each as it is at `to` where it's in both. Each
node's `compare` is `added` (only at `to`), `removed` (only at `from`), `changed` or `same`; a
changed node's `changed` says what differs: `version` (another resourceVersion), `presence`,
`health`, `edges` (an edge to or from it came or went). An edge is `added`, `removed` or `same`.
The changes that explain the difference are `/changes?namespace=&since=&until=` with the same
moments. Errors are as for `?at=`; `from` at or after `to` is `400`.

### `GET /api/clusters/{id}/graph/find?resource=&namespace=&name=&depth=`

One object, named the way pages name it, and everything one edge away, or `depth` edges either
way. A missing or unknown object is found as its placeholder.

### `GET /api/clusters/{id}/graph/node?id=`

One node by ID, and everything one edge away.

### `GET /api/clusters/{id}/graph/upstream?id=&depth=&kinds=`

What a node depends on: its edges followed forward.

### `GET /api/clusters/{id}/graph/downstream?id=&depth=&kinds=`

What depends on a node: its edges followed backward. For a Secret, every pod and workload that uses
it, and what sends traffic to those.

### `GET /api/clusters/{id}/graph/path?from=&to=&kinds=`

The shortest chain of edges between two nodes, in either direction, in order from `from`. `404`
when nothing joins them.

### `GET /api/clusters/{id}/graph/subgraph?id=&depth=&direction=&kinds=`
### `GET /api/clusters/{id}/graph/subgraph?namespace=`

With `id`, a node's neighbourhood: `direction` is `up`, `down` or `both` (the default). Without, a
whole namespace, with what it's joined to outside it one edge away.

### `GET /api/clusters/{id}/graph/search?q=&namespace=`

Graph search, as the command palette asks it. `q` is `using <name>` (what has an edge to any object
of that name) or `on <node>` (what runs on that node), with an optional kind first: `pods using
db-creds`, `what runs on node-3`. `<name>` can be `namespace/name`. With `namespace`, only answers
in that namespace or cluster-wide count. A phrase it can't read is `400`, with what it can.

## Bookmarks and the post-mortem export

The time machine's bookmarks are names for moments, kept in the history store and shared by everyone
who can open Opscope. Without a history store, these endpoints answer `409` with `code`
`no_history`.

### `GET /api/clusters/{id}/bookmarks`

```json
{
  "bookmarks": [
    { "cluster": "lab", "id": "9f2c41d07a3be815", "namespace": "shop", "name": "before the 14:00 deploy", "at": "2026-12-07T13:58:00Z", "created": "2026-12-07T15:10:22.401Z" }
  ]
}
```

Oldest moment first. A bookmark without `namespace` is for the whole cluster.

### `POST /api/clusters/{id}/bookmarks`

Adds one: `{"name": "before the 14:00 deploy", "namespace": "shop", "at": "2026-12-07T13:58:00Z"}`.
`name` is 1 to 100 characters, `namespace` is optional, and `at` is a moment in RFC 3339 that has
happened. Answers `201` with the bookmark. A cluster keeps at most 500: the next is a `409`.

### `DELETE /api/clusters/{id}/bookmarks/{bookmark}`

Removes one: `204`, or `404` when there's no such bookmark.

### `GET /api/clusters/{id}/export?namespace=&from=&to=`

A window of one namespace's history in one file, as a download
(`opscope-<cluster>-<namespace>-<from>-<to>.json`). `from` is needed; `to` is a moment or, left
out, now.

```json
{
  "schema": "opscope.postmortem/v1",
  "opscope": "v1.8.0",
  "cluster": "lab",
  "clusterName": "lab",
  "namespace": "shop",
  "from": "2026-12-07T13:00:00Z",
  "to": "2026-12-07T15:00:00Z",
  "exported": "2026-12-07T15:12:40Z",
  "historySince": "2026-11-30T08:01:02.31Z",
  "notes": ["Objects are as history keeps them: …"],
  "state": { "at": "2026-12-07T13:00:00Z", "objects": [{ "resource": { "…": "…" }, "version": 4, "resourceVersion": "48211", "seen": "…", "object": { "…": "…" } }] },
  "changes": [{ "id": "…", "op": "updated", "seen": "…", "actor": { "…": "…" }, "summary": "memory limit 512Mi → 256Mi", "diff": ["…"] }],
  "transitions": [{ "uid": "…", "from": "healthy", "to": "failing", "at": "…" }],
  "signals": [{ "signal": "…", "type": "oom_killed", "opened": "…", "resolved": "…", "…": "…" }],
  "gaps": [{ "from": "…", "to": "…", "reason": "opscope_stopped" }]
}
```

- `schema` names the file's shape; a change to it is a new version.
- `state` is the namespace's objects as history kept them at `from`: metadata and spec, without
  status. A ConfigMap's or Secret's `data` has its keys, each `"(value not kept)"`: values are never
  kept, and the hashes history keeps of them aren't in the file either. Pods are left out when
  `from` is older than history keeps pods, and `notes` says so.
- `changes` are oldest first, each with its diff, at most 5,000 (`changesCut` when there were more).
  `transitions` are the namespace's health changes in the window; `signals` the occurrences open at
  some moment of it; `gaps` the times Opscope wasn't watching.
- A `from` older than history is a `409` with `code` `before_history` and `historySince`.

## Usage

CPU and memory usage comes from metrics-server. Without it, these endpoints answer `404` with
`metrics_unavailable`.

### `GET /api/clusters/{id}/metrics/nodes`

```json
{
  "nodes": [{ "name": "worker-1", "cpu": 420, "memory": 2147483648, "cpuAllocatable": 4000, "memoryAllocatable": 8254390272 }],
  "total": { "name": "cluster", "cpu": 900, "memory": 5368709120, "cpuAllocatable": 12000, "memoryAllocatable": 24763170816 },
  "history": [{ "t": "2026-10-09T10:00:00Z", "cpu": 880, "memory": 5300000000 }],
  "nodeHistory": { "worker-1": [{ "t": "2026-10-09T10:00:00Z", "cpu": 410, "memory": 2100000000 }] }
}
```

Opscope samples each cluster's usage every 15 seconds in the background and keeps the last
15 minutes in memory for `history` and `nodeHistory` (oldest first). The history starts empty when
Opscope restarts.

### `GET /api/clusters/{id}/metrics/pods`

Usage per pod, with its containers added together. `namespace` limits it to one namespace.

```json
[{ "namespace": "web", "name": "api-7d9f", "cpu": 12, "memory": 73400320 }]
```

### `GET /api/clusters/{id}/metrics/volumes`

How full each claim's volume is, from the kubelets. Off unless Opscope runs with
`OPSCOPE_VOLUME_USAGE=true`; see [Volume usage](deployment.md#volume-usage) for what that needs.
`namespace` limits it to one namespace.

```json
{
  "volumes": [{ "namespace": "data", "name": "postgres-data", "used": 2254857830, "capacity": 10726932480, "available": 8455118848, "inodesUsed": 1204, "inodes": 655360 }],
  "unread": [{ "node": "worker-2", "error": "context deadline exceeded", "claims": ["data/logs"] }],
  "unmeasured": ["web/uploads"]
}
```

| Field        | Contents                                                                            |
| ------------ | ----------------------------------------------------------------------------------- |
| `volumes`    | Claims with numbers. `capacity` is the filesystem's size, which can differ a little from the claim's |
| `unread`     | Nodes that couldn't be read, with the claims mounted there                          |
| `unmeasured` | Claims that are mounted, but the kubelet gave no numbers (hostPath volumes, or just mounted) |

A claim in none of the lists isn't mounted by a running pod; the kubelet only measures mounted
volumes. Each node's answer is kept for 30 seconds.
## Resource types

The values of `{resource}`:

| `{resource}`             | Kind                  | Scope     | API group                   | Detail page |
| ------------------------ | --------------------- | --------- | --------------------------- | ----------- |
| `namespaces`             | Namespace             | cluster   | core                        | yes         |
| `nodes`                  | Node                  | cluster   | core                        | yes         |
| `events`                 | Event                 | namespace | core                        | no          |
| `pods`                   | Pod                   | namespace | core                        | yes         |
| `deployments`            | Deployment            | namespace | `apps`                      | yes         |
| `statefulsets`           | StatefulSet           | namespace | `apps`                      | yes         |
| `daemonsets`             | DaemonSet             | namespace | `apps`                      | yes         |
| `jobs`                   | Job                   | namespace | `batch`                     | yes         |
| `cronjobs`               | CronJob               | namespace | `batch`                     | yes         |
| `configmaps`             | ConfigMap             | namespace | core                        | yes         |
| `secrets`                | Secret                | namespace | core                        | yes         |
| `services`               | Service               | namespace | core                        | yes         |
| `ingresses`              | Ingress               | namespace | `networking.k8s.io`         | yes         |
| `gateways`               | Gateway               | namespace | `gateway.networking.k8s.io` | yes         |
| `httproutes`             | HTTPRoute             | namespace | `gateway.networking.k8s.io` | yes         |
| `gatewayclasses`         | GatewayClass          | cluster   | `gateway.networking.k8s.io` | yes         |
| `persistentvolumeclaims` | PersistentVolumeClaim | namespace | core                        | yes         |
| `persistentvolumes`      | PersistentVolume      | cluster   | core                        | yes         |
| `storageclasses`         | StorageClass          | cluster   | `storage.k8s.io`            | yes         |
| `serviceaccounts`        | ServiceAccount        | namespace | core                        | yes         |
| `replicasets`            | ReplicaSet            | namespace | `apps`                      | yes         |
| `endpointslices`         | EndpointSlice         | namespace | `discovery.k8s.io`          | detail only |

The list is defined in `backend/internal/resources/resources.go` (`Listers`) and, for detail
pages, `detail.go`. EndpointSlices have a detail view and no list: a Service's detail lists the
endpoints of all its slices, in an `Endpoints` table. A Deployment's detail lists the ReplicaSets
it owns, newest revision first, in a `Revisions` table; there's no ReplicaSet page in the
sidebar, but the list exists, and ReplicaSets are in `/names`. EndpointSlices aren't.

## Examples

```bash
curl -s http://localhost:8080/api/clusters
```

```bash
curl -s "http://localhost:8080/api/clusters/multipass/pods?namespace=kube-system"
```

```bash
curl -sN "http://localhost:8080/api/clusters/multipass/pods/web/api-7d9f/logs?tail=100&follow=true"
```
