# Deploying Opscope

This guide is for running Opscope for a team: installing it, choosing what it may read, giving
people access, and keeping it up to date. To try Opscope on your own machine first, see
[Running Opscope on your machine](local.md). To work on Opscope's code, see
[CONTRIBUTING.md](../CONTRIBUTING.md).

Opscope ships as one container image that serves both the web UI and its API.

- [Before you start](#before-you-start)
- [Install in a cluster](#install-in-a-cluster)
- [Permissions](#permissions)
- [Giving people access](#giving-people-access)
- [Keeping clusters added in the UI](#keeping-clusters-added-in-the-ui)
- [Run with Docker on a server](#run-with-docker-on-a-server)
- [Configuration](#configuration)
- [Upgrading](#upgrading)
- [Uninstalling](#uninstalling)

## Before you start

You need:

- A Kubernetes cluster whose API server Opscope can reach, and a service account or kubeconfig that
  can `get`, `list` and `watch` the resources it shows (see [Permissions](#permissions)).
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
| `opscope.yaml`        | The `opscope` namespace, a service account, a read-only ClusterRole and its binding, the Deployment and a ClusterIP Service |
| `secrets-access.yaml` | Optional: a second ClusterRole that allows reading Secrets (see [Secret access](#secret-access)) |
| `volume-usage.yaml`   | Optional: a ClusterRole that allows reading volume usage from the kubelets (see [Volume usage](#volume-usage)) |

The manifests in each release tag use that release's published image, so you can apply them
straight from GitHub:

```bash
kubectl apply -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.6.0/deploy/kubernetes/opscope.yaml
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
  seccomp profile. It writes only to `/data`.
- Liveness and readiness probes use `/api/health`.
- One replica: usage history is kept in memory, so one copy keeps it consistent.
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
crash-looping), also sharing the objects; they're kept in memory, so they start again when
Opscope restarts.

On top of that copy and the graph, the process needs about 25 MiB. Go's garbage collector also lets memory grow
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
kubectl apply -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.6.0/deploy/kubernetes/secrets-access.yaml
```

To remove it again:

```bash
kubectl delete -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.6.0/deploy/kubernetes/secrets-access.yaml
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
it knows, and can add or remove clusters in its UI. That is why:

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

## Keeping clusters added in the UI

Other clusters can be added in the UI of an in-cluster Opscope too. They are saved in `/data`, which
the manifest mounts as an `emptyDir`, so they are lost when the pod is replaced. To keep them, use a
PersistentVolumeClaim:

```yaml
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: opscope-data
  namespace: opscope
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests:
      storage: 64Mi # saved clusters are a few KB each; some storage classes round this up
```

and replace the `data` volume in the Deployment:

```yaml
volumes:
  - name: data
    persistentVolumeClaim:
      claimName: opscope-data
```

The pod's `fsGroup` makes the volume writable for Opscope's user.

## Run with Docker on a server

Each release is published to the GitHub Container Registry for `linux/amd64` and `linux/arm64`:

| Tag       | Points to                                         |
| --------- | ------------------------------------------------- |
| `v1.6.0`  | That release, never moved                         |
| `1.6`     | The latest release of that minor version          |
| `latest`  | The latest release (pre-releases are never tagged `latest`) |

On a server, pin a version tag, so that a restart never upgrades Opscope by surprise. The commands
are the same as on your own machine: see
[Running Opscope on your machine](local.md#run-it-with-docker) for adding clusters in the UI, giving
Opscope a kubeconfig file at startup, and reaching a cluster from the container. On a server:

- Keep the port on `127.0.0.1`, and put an authenticating proxy on the same server in front of it
  (see [Giving people access](#giving-people-access)).
- Keep the `opscope-data` volume: it holds the clusters added in the UI.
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
- **Docker:** pull and run the new tag. Saved clusters in the `opscope-data` volume are kept.

Usage history is kept in memory and starts empty after a restart. Each release's notes on
[GitHub](https://github.com/unnikrishnanNam/opscope/releases) say whether anything else changes.

## Uninstalling

**In a cluster,** delete the optional roles you applied, then `opscope.yaml`:

```bash
kubectl delete -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.6.0/deploy/kubernetes/secrets-access.yaml --ignore-not-found
```

```bash
kubectl delete -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.6.0/deploy/kubernetes/opscope.yaml
```

Do the same for `volume-usage.yaml` if you applied it. Deleting `opscope.yaml` deletes the
`opscope` namespace, and with it a PersistentVolumeClaim for saved clusters, if you added one.

**With Docker,** stop the container, then remove the clusters it saved:

```bash
docker volume rm opscope-data
```
