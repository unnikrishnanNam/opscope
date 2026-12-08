# Deploying Opscope

This guide is for running Opscope for a team: installing it, choosing what it may read, giving
people access, and keeping it up to date. To try Opscope on your own machine first, see
[Running Opscope on your machine](local.md). To work on Opscope's code, see
[CONTRIBUTING.md](../CONTRIBUTING.md).

Opscope ships as one container image that serves both the web UI and its API.

- [Before you start](#before-you-start)
- [Install in a cluster](#install-in-a-cluster)
- [Storage](#storage)
- [Permissions](#permissions)
- [Giving people access](#giving-people-access)
- [Run with Docker on a server](#run-with-docker-on-a-server)
- [Configuration](#configuration)
- [Upgrading](#upgrading)
- [Uninstalling](#uninstalling)

## Before you start

You need:

- A Kubernetes cluster whose API server Opscope can reach, and a service account or kubeconfig that
  can `get`, `list` and `watch` the resources it shows (see [Permissions](#permissions)).
- In the cluster: a default StorageClass, for the 1 GiB volume that keeps Opscope's history (see
  [Storage](#storage)). Most clusters have one; without it, Opscope can run without the volume.
- Optional: [metrics-server](https://github.com/kubernetes-sigs/metrics-server), for CPU and memory
  usage. Without it, the usage columns and charts explain that it's missing.
- Optional: [Gateway API](https://gateway-api.sigs.k8s.io/) (`gateway.networking.k8s.io/v1`), for
  Gateways, HTTPRoutes and GatewayClasses. Without it, those pages say it isn't installed.

Then choose where Opscope runs:

- **In the cluster it shows** (recommended). Opscope runs as a pod with its own read-only service
  account, so there are no kubeconfigs to hand out, and people reach it through a port-forward or an
  authenticating proxy. See [Install in a cluster](#install-in-a-cluster).
- **With Docker on a server**, when Opscope should show clusters it doesn't run in, or several
  clusters from one place. It reads them with kubeconfigs you give it. See
  [Run with Docker on a server](#run-with-docker-on-a-server).

Either way, more clusters can be added in the UI later.

## Install in a cluster

The manifests in [`deploy/kubernetes/`](../deploy/kubernetes/) run Opscope as a pod that shows the
cluster it runs in, using its own service account:

| File                  | Creates                                                                                    |
| --------------------- | ------------------------------------------------------------------------------------------ |
| `opscope.yaml`        | The `opscope` namespace, a service account, a read-only ClusterRole and its binding, a PersistentVolumeClaim for history, the Deployment and a ClusterIP Service |
| `secrets-access.yaml` | Optional: a second ClusterRole that allows reading Secrets (see [Secret access](#secret-access)) |
| `volume-usage.yaml`   | Optional: a ClusterRole that allows reading volume usage from the kubelets (see [Volume usage](#volume-usage)) |

The manifests in each release tag use that release's published image, so you can apply them
straight from GitHub:

```bash
kubectl apply -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.8.0/deploy/kubernetes/opscope.yaml
```

From a clone of the repository, apply `deploy/kubernetes/opscope.yaml` the same way. Apply the file,
not the whole folder: the folder also holds the two optional roles.

### Check that it's working

Wait for the pod to be ready:

```bash
kubectl -n opscope rollout status deployment/opscope
```

Then open Opscope through a port-forward:

```bash
kubectl -n opscope port-forward svc/opscope 8080:80
```

Open http://localhost:8080. The cluster appears as "this cluster" (set `OPSCOPE_CLUSTER_NAME` in the
Deployment to name it), and its overview shows its nodes and workloads. If the pod doesn't become
ready, its log says why:

```bash
kubectl -n opscope logs deployment/opscope
```

### How the pod runs

- As a non-root user, with a read-only root filesystem, no Linux capabilities and the default
  seccomp profile. It writes only to `/data`, the `opscope-data` volume (see [Storage](#storage)).
- Liveness and readiness probes use `/api/health`, which also says how the history store is doing.
- One replica, replaced with `strategy: Recreate`: the old pod stops before the new one starts,
  since the volume can be mounted by one node at a time and the history has one writer.
- Requests 20m CPU and 64 MiB of memory, with a 256 MiB memory limit, and `GOMEMLIMIT` set just
  under it (see [Memory](#memory)).
- On `SIGTERM`, Opscope stops accepting connections and gives running requests up to 10 seconds to
  finish; open log streams are closed after that.

### Memory

Opscope keeps a copy of the objects it shows, so its memory grows with the size of the clusters
it's connected to. It keeps less than the cluster sends: no Secret or ConfigMap values, no list of
fields each manager owns, and no `kubectl apply` copy of the object. Measured per 1,000 objects
in memory:

| Kind                                  | Per 1,000 objects                        |
| ------------------------------------- | ---------------------------------------- |
| Pods                                  | 11–15 MiB                                |
| Deployments, StatefulSets, DaemonSets | 6–12 MiB (each holds its pod template)   |
| Jobs                                  | about 8 MiB                              |
| Nodes                                 | 7–20 MiB (mostly the images they hold)   |
| PersistentVolumeClaims and volumes    | about 4 MiB                              |
| Services                              | about 2 MiB                              |
| ConfigMaps, Secrets                   | about 2 MiB, whatever their values' size |
| ReplicaSets                           | about 3.3 MiB (without their pod template) |
| EndpointSlices                        | about 2.7 MiB                            |
| ServiceAccounts                       | about 1.5 MiB                            |
| Events, Namespaces                    | about 1.3 MiB                            |

ReplicaSets, EndpointSlices and ServiceAccounts were added for the topology, and have pages since
v1.6. The topology's graph of how objects connect adds about 2.7 MiB per 1,000 objects of
every kind but Events and Namespaces; it shares the objects with the copy above. The signals
behind the health of each object add under 1 MiB per 1,000 pods (measured with a tenth of them
crash-looping), also sharing the objects. The Change log remembers each object's latest version
number and a hash of it: about 3 MiB per 10,000 objects.

On top of that copy and the graph, the process needs about 25 MiB, and the history store about
20 MiB more (its page cache, measured with 100 MB of history). The [time machine](#the-time-machine)
keeps the maps of the past it has drawn, for when someone goes back to the same moment: at most
32 MiB for every cluster together (about 2.4 KiB per object on a map; a namespace of 1,000
objects is about 2.5 MiB), then the least recently used go. Drawing one briefly needs a few MiB
more; a whole cluster of 10,000 objects, about 30. Go's garbage collector also lets memory grow
to about twice what Opscope holds before it cleans up, unless `GOMEMLIMIT` tells it to work harder
near a limit. The manifest sets it to 230 MiB, under its 256 MiB limit.

Pods and Events are most of it. Roughly, for one cluster:

| Cluster                                          | Copy and graph | Memory used | Memory limit (`GOMEMLIMIT`)    |
| ------------------------------------------------ | -------------- | ----------- | ------------------------------ |
| 500 pods, 2,000 events, 1,000 other objects      | 17 MiB         | 45–70 MiB   | 256 MiB (230 MiB), the default |
| 2,000 pods, 10,000 events, 4,000 other objects   | 70 MiB         | 130–170 MiB | 256 MiB (230 MiB), the default |
| 5,000 pods, 25,000 events, 10,000 other objects  | 185 MiB        | 300–400 MiB | 512 MiB (460 MiB)              |
| 10,000 pods, 50,000 events, 20,000 other objects | 360 MiB        | 550–750 MiB | 1 GiB (920 MiB)                |

Each connected cluster adds its own copy. To count a cluster's pods and events:

```bash
kubectl get pods -A --no-headers | wc -l
kubectl get events -A --no-headers | wc -l
```

If memory is tighter than this allows, [turn live data off](#turning-live-data-off): Opscope then
keeps no copy and uses 30–40 MiB, whatever the size of the cluster.

With Docker, there's no limit unless you set one. If you do (`--memory 512m`), set `GOMEMLIMIT`
about 10% under it (`-e GOMEMLIMIT=460MiB`).

## Storage

Opscope keeps two things in `/data`: the clusters added in its UI, and its **history**, the
Change log, one SQLite file (`opscope.db`). The manifest mounts a PersistentVolumeClaim there,
`opscope-data`, 1 GiB, so both survive the pod being replaced. `/api/health` says where the history
is, how big it is, and whether `/data` outlives the pod (`persistence`: `volume`, or `empty_dir`
and `container` when it doesn't, which the log warns about at startup).

### What is stored

- Every change Opscope sees to the objects it reads: which fields changed, from what to what, who
  made it (a program, from the object's `managedFields`: `kubectl`, `helm`, never a person's
  name), and its tags; and each object's versions, as Opscope's cache keeps them (statuses left
  out).
- Health changes and the issues the Issues feed opened and resolved.
- For ConfigMaps, and for Secrets with [Secret access](#secret-access): key names, and a keyed hash
  of each value (HMAC-SHA256, with a key Opscope makes once and keeps in `/data/hash.key`), so the
  history can say "key `LOG_LEVEL` changed". **Never a Secret's or ConfigMap's value.** Without
  Secret access, Secrets aren't read at all.
- Never log lines.
- [Bookmarks](#bookmarks-and-the-export): a name for a moment, and when.

### How much disk

Most of the history is pods: each one created and deleted adds about 11 KB. Changes to workloads
and the rest are small.

| Retention (defaults)                                  | Kept      |
| ----------------------------------------------------- | --------- |
| Changes and versions of everything but pods          | 14 days (`OPSCOPE_HISTORY_DAYS`) |
| Pods' changes, and what containers started with      | 3 days    |
| Health changes, issues, and gaps in what Opscope saw | 30 days   |

Roughly: a cluster that replaces 1,000 pods a day settles around 35 MB; one with a CronJob that
starts five pods a minute (7,200 a day), around 230 MB. 1 GiB holds about 10,000 pod replacements
a day. A workload's last known good version is kept however old it is, until a newer one replaces
it. So that the time machine can rebuild any moment of the 14 days, a version is kept until the one
that replaced it is older than that, not until it is itself: at most one more version of each
object, about 1 KB, and it doesn't grow over time.

The history never fills its volume: once it reaches 80% of the volume's filesystem, the oldest
rows go first, and `/api/health` says so (`retained.bySize`). Set `OPSCOPE_HISTORY_MAX_BYTES`
(such as `500Mi`) for a cap of your own. Some storage classes (local-path, hostPath) give a folder
on the node rather than a volume of the claim's size; there the 80% is of the node's disk, so set
`OPSCOPE_HISTORY_MAX_BYTES`.

### The time machine

The Topology page can show a namespace as it was at any moment history keeps, compare two moments,
and export a window of history as a file. It's drawn from the same history, so it needs the volume
above and nothing more: no new permission and no extra storage.

- **What a moment shows:** each object as it was then (its metadata and spec, which is what history
  records), how they connected, and each object's health then. Not what history doesn't keep:
  status text (so cards show health, not "Running"), EndpointSlices (Services show the pods their
  selectors pick), Events, or usage.
- **How far back:** 14 days for most objects, 3 days for pods (`OPSCOPE_HISTORY_DAYS` lengthens the
  14), and never before history began. Older than the pods' 3 days, a map shows workloads without
  their pods and says so. If the volume filled and the oldest history went, it goes back as far as
  what's left is whole.
- **Gaps:** while Opscope wasn't running or couldn't reach the cluster, it saw nothing. Changes made
  then are recorded when it noticed them, so a moment inside a gap may show objects as they were
  before it, and the page says so.
- **A new history** is whole once Opscope has read every kind once, usually seconds after it
  starts. The time machine starts there.

### Bookmarks and the export

A **bookmark** is a name for a moment ("before the 14:00 deploy"), for a namespace or the whole
cluster. Bookmarks are kept in the history store, shared by everyone who can open Opscope, until
someone removes them; removing a cluster in the UI removes its bookmarks with its history. A
cluster keeps up to 500.

The **export** is one JSON file for a window of a namespace's history: its objects as history kept
them at the window's start, every change in the window with what changed and who made it, health
changes, issues and gaps. It holds what history holds and nothing more: a ConfigMap's or Secret's
keys, never their values, nor the hashes history keeps of them. Its format is named in the file
(`opscope.postmortem/v1`) and described in [the API docs](api.md#get-apiclustersidexportnamespacefromto).

### Without a default StorageClass

The claim and the pod then stay `Pending`. `kubectl -n opscope get pvc` shows `Pending`, and the
claim's events say `no storage class is set`. Either name a class in the claim
(`storageClassName: <class>` in its `spec`), or run without the volume: in the Deployment, replace
the `data` volume with

```yaml
volumes:
  - name: data
    emptyDir: {}
```

Opscope then works as before, but its history and saved clusters last only until the pod is
replaced, and the Changes page says how far back history goes. `OPSCOPE_STORE=off` keeps no history
at all.

### With Docker

Keep `/data` on a named volume (`-v opscope-data:/data`). Without one, Docker makes an anonymous
volume for it, which goes when the container is removed.

## Permissions

Opscope only ever uses `get`, `list` and `watch`, all of them read verbs. It never creates, changes
or deletes anything.

For each connected cluster, Opscope lists every kind once and then watches it: the API server sends
each change as it happens, and Opscope keeps an up-to-date copy in memory that its pages read. Pages
load faster, every page shows the same moment, and the cluster gets one watch per kind instead of a
list for every page view. The detail page's YAML, logs and Secret values are still read from the
cluster each time you open them.

| API group                   | Resources                                             | Used for               |
| --------------------------- | ----------------------------------------------------- | ---------------------- |
| core (`""`)                 | namespaces, nodes, pods, services, configmaps, events | Lists and detail pages |
| core (`""`)                 | pods/log (`get`)                                      | The Logs tab, log signals |
| `apps`                      | deployments, statefulsets, daemonsets                 | Workloads              |
| `batch`                     | jobs, cronjobs                                        | Workloads              |
| `networking.k8s.io`         | ingresses                                             | Networking             |
| core (`""`)                 | persistentvolumeclaims, persistentvolumes             | Storage                |
| `storage.k8s.io`            | storageclasses                                        | Storage                |
| `gateway.networking.k8s.io` | gateways, httproutes, gatewayclasses                  | Gateway API (optional) |
| `apps`                      | replicasets                                           | Topology, revisions    |
| `discovery.k8s.io`          | endpointslices                                        | Topology, endpoints    |
| core (`""`)                 | serviceaccounts                                       | Topology, Config       |
| `metrics.k8s.io`            | nodes, pods                                           | CPU and memory usage   |
| core (`""`)                 | secrets (`secrets-access.yaml` only)                  | Secrets pages, Reveal  |
| core (`""`)                 | nodes/proxy (`get`, `volume-usage.yaml` only)         | Volume usage (opt-in)  |

Each row is `get`, `list` and `watch` unless it says otherwise; `metrics.k8s.io` has no watch, so it
gets `get` and `list`. `opscope.yaml` grants everything above except the last two rows. The same
applies to a kubeconfig used from outside the cluster: Opscope can show only what that user is
allowed to read. Anything it can't read is reported on the page that needs it, and the rest keeps
working.

### With less access

Opscope works with what the role allows, kind by kind:

- **Without `watch`,** it lists that kind every 30 seconds instead, so its pages are up to 30
  seconds behind.
- **Without `list` across all namespaces,** for example a kubeconfig user who can read only some
  namespaces, pages read that kind from the cluster each time, in the namespace you choose, as
  Opscope did before v1.4. If it can't list namespaces either, type one in the namespace picker;
  the Topology page also asks for one by name.
- **Without `list` at all,** the page for that kind says it isn't allowed.

It checks again every five minutes, so a permission granted later is picked up without a restart.
When a cluster stops answering, pages read it directly and show the error, rather than a copy that
may be out of date, until it answers again.

The top bar says which applies: **Live** when pages update within a few seconds of a change,
**Every 30 s** or **Every 10 s** when some kinds can't be watched or listed across namespaces.
Click it for the kinds and the reason. Detail pages always read **Every 10 s**: they're read from
the cluster each time, as before.

### Turning live data off

`OPSCOPE_LIVE=false` turns this off: Opscope keeps no copy, and every page asks the cluster when it
loads and again every 10 seconds, as before v1.4. It's a fallback, for example if memory is tight or
something looks wrong with live data; `watch` is then never used.

### Secret access

Secrets are listed by key name only. A value is fetched only when someone chooses "Reveal" on one
key, is sent with `Cache-Control: no-store`, and never appears in the YAML view.

With `watch`, the API server sends Opscope each Secret that changes, values included, just as it
does when the Secrets list is loaded. Opscope drops the values as each Secret arrives and keeps
only its type and key names, so values are never stored, cached or logged. For a TLS Secret it also
keeps when the certificate in `tls.crt` expires, read before the values go, so the Issues feed can
warn about certificates expiring within 30 days.

**Granting Secret access is a deliberate choice.** With `secrets-access.yaml` applied, the Opscope
pod can read every Secret in the cluster, and so can anyone who can reach Opscope. To grant it:

```bash
kubectl apply -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.8.0/deploy/kubernetes/secrets-access.yaml
```

To remove it again:

```bash
kubectl delete -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.8.0/deploy/kubernetes/secrets-access.yaml
```

The Secrets pages then say that this user isn't allowed to read them.

### Log signals

The Issues feed reads a little of the logs of containers that are already failing, so a crash loop
can say what the container said before it exited ("its log shows connection refused"). Only these
are read:

- for a crash-looping container, the log of the run that just ended (never one still running),
  and the current log of a running container whose readiness or liveness probe fails;
- the last 200 lines or 64 KiB, whichever is less;
- the same container at most once every 5 minutes, and at most 5 at once per cluster.

Each line (its first 16 KiB) is matched in memory against a short list of known patterns
(connection refused, refused credentials, a missing file, permission denied, out of memory, an
address in use, TLS and DNS failures, timeouts, panics and uncaught exceptions) and dropped. What's kept is the pattern's name and how many lines
matched, and how many other kinds of line there were: never a line, nor anything made from one, in
memory, in the answers or in Opscope's own log. It uses `get` on `pods/log`, which the role already
has for the Logs tab; without it, the signals stay and say their logs couldn't be read.
`OPSCOPE_LOG_SIGNALS=false` turns it off, and no log is read except when you open the Logs tab.

### Volume usage

Kubernetes doesn't record how full a volume is; only the kubelet on the node where it's mounted
knows. With volume usage on, the PersistentVolumeClaims list gets a "Used" column, claim and volume
pages show used and free space and inodes, and the overview counts claims that are 90% full or
more. It's off by default, because of the permission it needs.

Opscope reads each node's stats through the API server (`/api/v1/nodes/{node}/proxy/stats/summary`),
which needs `get` on `nodes/proxy`. Kubernetes has no narrower permission for this route:
`nodes/proxy` reaches the kubelet's whole API, including the parts that run commands in containers.
Opscope only ever asks for the stats summary, but the permission itself allows more, so, like
Secret access, it's worth turning on deliberately. Two steps turn it on:

1. Set `OPSCOPE_VOLUME_USAGE=true` (`-e OPSCOPE_VOLUME_USAGE=true` with Docker, or the commented
   lines in `opscope.yaml`). Without it, Opscope never calls the node proxy, whatever its
   credentials allow.
2. Grant the permission. In a cluster, apply `volume-usage.yaml` from the same release as
   `opscope.yaml`. With a kubeconfig, the user's own permissions decide; cluster admins usually
   have it.

If the setting is on but the permission is missing, the pages say which permission is needed, and
everything else keeps working.

A few things to know:

- Usage is only known for claims mounted by a running pod; the kubelet measures nothing else.
- The kubelet measures CSI volumes (most cloud and network storage) and `local` volumes, but not
  hostPath ones. Local clusters often provision claims as hostPath folders (the local-path
  provisioner on kind and k3s, for example); those claims show "Not measured".
- The kubelet measures volumes about once a minute. Opscope asks only the nodes that run pods with
  claims, and keeps each node's answer for 30 seconds.
- Raw block volumes (`volumeMode: Block`) have no filesystem to measure.

To turn it off, remove the setting, and delete `volume-usage.yaml` the same way you applied it.

## Giving people access

**Opscope has no login.** Anyone who can open it can read everything it can read, in every cluster
it knows, and can add or remove clusters in its UI. With the Change log, that includes **what
changed and when, for as long as history is kept** (14 days by default), not only what is there
now: the time machine shows any moment of it, and anyone can **export** a window of it as a file
and add or remove **bookmarks**, which everyone else sees. That is why:

- the Docker examples publish the port on `127.0.0.1` only;
- the Kubernetes Service is `ClusterIP`, reached with `kubectl port-forward`.

There are two safe ways to let people in:

- **Port-forward.** Each person runs `kubectl -n opscope port-forward svc/opscope 8080:80` with
  their own kubectl access, so only people allowed to port-forward in the `opscope` namespace can
  reach it.
- **An authenticating proxy** in front of Opscope, such as
  [oauth2-proxy](https://oauth2-proxy.github.io/oauth2-proxy/) or your platform's equivalent, which
  signs people in before passing requests on.

Don't expose Opscope with an Ingress, a Gateway or a `LoadBalancer` Service without such a proxy.

Each browser tab keeps one connection open for live updates
([server-sent events](api.md#get-apiclustersidlivestream)), with a message at least every 15
seconds. A proxy in front of Opscope must pass it on without buffering and without closing it
sooner than that; nginx is told not to buffer it, and other proxies' defaults are usually fine.
If the connection can't be kept, pages fall back to asking every 10 seconds, and the top bar says
**Reconnecting**.

## Run with Docker on a server

Each release is published to the GitHub Container Registry for `linux/amd64` and `linux/arm64`:

| Tag       | Points to                                         |
| --------- | ------------------------------------------------- |
| `v1.8.0`  | That release, never moved                         |
| `1.8`     | The latest release of that minor version          |
| `latest`  | The latest release (pre-releases are never tagged `latest`) |

On a server, pin a version tag, so that a restart never upgrades Opscope by surprise. The commands
are the same as on your own machine: see
[Running Opscope on your machine](local.md#run-it-with-docker) for adding clusters in the UI, giving
Opscope a kubeconfig file at startup, and reaching a cluster from the container. On a server:

- Keep the port on `127.0.0.1`, and put an authenticating proxy on the same server in front of it
  (see [Giving people access](#giving-people-access)).
- Keep the `opscope-data` volume: it holds the clusters added in the UI and the history.
- Add `--restart unless-stopped` instead of `--rm`, so Opscope comes back after a reboot.

## Configuration

Opscope is configured with environment variables:

| Variable               | Default            | Effect                                                            |
| ---------------------- | ------------------ | ----------------------------------------------------------------- |
| `PORT`                 | `8080`             | Port the server listens on                                        |
| `OPSCOPE_KUBECONFIG`   | (none)             | Kubeconfig file for a cluster loaded at startup                   |
| `OPSCOPE_CONTEXT`      | current context    | Which context of that file to use                                 |
| `OPSCOPE_IN_CLUSTER`   | (off)              | `true`: use the pod's service account, when running in a pod      |
| `OPSCOPE_CLUSTER_NAME` | context name       | Display name for the environment or in-cluster cluster            |
| `OPSCOPE_VOLUME_USAGE` | (off)              | `true`: show how full volumes are (see [Volume usage](#volume-usage)) |
| `OPSCOPE_LIVE`         | (on)               | `false`: keep no live copy; pages ask the cluster each time (see [Turning live data off](#turning-live-data-off)) |
| `OPSCOPE_LOG_SIGNALS`  | (on)               | `false`: never read failing containers' logs for the Issues feed (see [Log signals](#log-signals)) |
| `OPSCOPE_STORE`        | `embedded`         | `off`: keep no history (no Change log), as before v1.7           |
| `OPSCOPE_HISTORY_DAYS` | `14`               | How many days of changes to keep                                  |
| `OPSCOPE_HISTORY_MAX_BYTES` | (80% of the volume) | A size cap for the history, such as `2Gi`; the oldest goes first |
| `DATA_DIR`             | `../data`          | Where clusters added in the UI and the history are saved (`/data` in the image) |
| `STATIC_DIR`           | `../frontend/dist` | Folder with the built web UI (`/app/web` in the image)            |

Opscope never reads `~/.kube/config` or `KUBECONFIG` on its own, so a cluster is never picked up by
accident. If `OPSCOPE_KUBECONFIG` or `OPSCOPE_IN_CLUSTER` is set but can't be used, Opscope stops
with an error rather than starting without that cluster.

Clusters added in the UI are saved one file per cluster, readable only by Opscope's user, and contain
only the chosen context with its cluster and credentials.

## Upgrading

- **In a cluster:** apply the manifests from the new release's tag (including any optional roles
  you use), or change the image tag in the Deployment.
- **Docker:** pull and run the new tag. Saved clusters and the history in the `opscope-data`
  volume are kept.

**From v1.7 to v1.8,** nothing changes in the manifest but the image: no new permissions, settings
or volumes. At startup Opscope updates its history store in place; a v1.7 started on it afterwards
runs without history rather than touch it. v1.7 kept history slightly differently: it could delete
a version that was still current within the 14 days. So for history from before the upgrade, the
time machine starts at the oldest moment that is still whole, which may be later than when history
began; history after the upgrade is kept whole. The first minute or so of a history v1.7 began may
show only part of a namespace: v1.7 didn't wait for every kind to be read before history began.

**From v1.6 to v1.7,** applying `opscope.yaml` adds the `opscope-data` claim and moves `/data` onto
it, and the Deployment changes to `strategy: Recreate`. Clusters saved in the old `emptyDir` are
lost with the old pod, as they were whenever it was replaced: add them again. If you already made
an `opscope-data` claim for saved clusters, as earlier releases' docs said, it's used as it is and
its clusters are kept. `kubectl apply` then also tries to grow it to 1 GiB: a storage class that
can't resize claims refuses, and `kubectl` prints an error for the claim (and exits non-zero), but
applies everything else. A small claim works; the oldest history goes first when it's 80% full.

History starts when v1.7 first runs: there's nothing from before. CPU and memory usage history is
still kept in memory and starts empty after a restart. Each release's notes on
[GitHub](https://github.com/unnikrishnanNam/opscope/releases) say whether anything else changes.

## Uninstalling

**In a cluster,** delete the optional roles you applied, then `opscope.yaml`:

```bash
kubectl delete -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.8.0/deploy/kubernetes/secrets-access.yaml --ignore-not-found
```

```bash
kubectl delete -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.8.0/deploy/kubernetes/opscope.yaml
```

Do the same for `volume-usage.yaml` if you applied it. Deleting `opscope.yaml` deletes the
`opscope` namespace, and with it the `opscope-data` claim: the saved clusters and the history.

**With Docker,** stop the container, then remove the clusters it saved:

```bash
docker volume rm opscope-data
```
