# Opscope

A lightweight, read-only Kubernetes dashboard for day-to-day operations.

[![CI](https://github.com/unnikrishnanNam/opscope/actions/workflows/ci.yml/badge.svg)](https://github.com/unnikrishnanNam/opscope/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/unnikrishnanNam/opscope)](https://github.com/unnikrishnanNam/opscope/releases/latest)
[![Image](https://img.shields.io/badge/image-ghcr.io-blue)](https://github.com/unnikrishnanNam/opscope/pkgs/container/opscope)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

https://github.com/user-attachments/assets/68c13ac5-ac03-4cff-af9e-cf6c682194e9

*A 48-second tour of Opscope and its command palette.*

Opscope answers the everyday questions about a cluster in a browser: is anything unhealthy, why is
this pod restarting, what changed before it broke, what did this namespace look like an hour ago,
what does this Service route to, what did that job log. It shows nodes,
workloads, configuration, networking, events, logs and live resource usage, across as many clusters
as you connect, and finds any of it from one search box.

It is read-only by design. Opscope uses only `get`, `list` and `watch`, and nothing in it can
change a cluster, so it can be given to anyone who needs to look, such as developers, on-call engineers and
support, without granting write access. It ships as a single container image and runs on your own
machine or inside the cluster it shows.

## Features

- **Cluster overview:** a health summary, nodes and pods by status, CPU and memory usage, every
  resource kind with what needs attention, and recent warning events, each marked when the issue
  it raised is still open or has resolved.
- **Resources:** Nodes; Pods, Deployments, StatefulSets, DaemonSets, Jobs and CronJobs;
  ConfigMaps and Secrets; Services, Ingresses, and Gateway API Gateways, HTTPRoutes and
  GatewayClasses; PersistentVolumeClaims, PersistentVolumes and StorageClasses. Tables filter and
  sort, with kubectl-style statuses such as `CrashLoopBackOff` and `Init:1/2`.
- **Live updates:** lists and the overview change within a second or two of a change in the
  cluster, without reloading. Opscope watches each cluster and keeps a trimmed copy in memory, so
  pages load quickly and a cluster gets one watch per kind rather than a request per page view. The
  top bar says how fresh the page is. Without `watch`, Opscope polls and says so
  ([permissions](docs/deployment.md#with-less-access), [memory](docs/deployment.md#memory)).
- **Storage:** claims link to their volumes, StorageClasses and the pods that use them, pods and
  StatefulSets show their volumes and claims, and the overview counts claims that can't bind and
  volumes left behind. Optionally, how full each volume is
  ([volume usage](docs/deployment.md#volume-usage), off by default).
- **Topology:** a map of how objects connect in a namespace or around one object: what owns what,
  which Services select which pods, what each pod uses (ConfigMaps, Secrets, claims, its
  ServiceAccount), where traffic goes from Ingresses and routes, and which node each pod runs on.
  Every connection says which field it was read from, and something referred to that doesn't
  exist (a missing Secret, a Service with no pods) is shown as missing. Cards that are failing or
  degraded say so. Selecting a card lists what it needs and what needs it, each a link to that
  object's page. The map updates live and also comes as a list, for the keyboard and screen
  readers.
- **Time machine:** a bar under the map goes back in time. Drag it, or step from change to change
  with the arrow keys, and the map shows the namespace as it was at that moment, with its health
  then, read from history (no copies are kept). The bar shows when things changed and when
  something was failing, and the gaps when Opscope wasn't watching. **Compare** two moments: the
  map marks what was added, removed and changed between them, and lists it in words with the
  changes made in between. A link opens the same moment. Ways in: "Compare before and after" on a
  change, "Map at this version" in an object's History, "Map when this opened" on an issue.
  **Bookmarks** name a moment for the team ("before the 14:00 deploy"), and **Export** downloads a
  window of a namespace's history as one JSON file for a post-mortem: its objects at the start, the
  changes with their diffs, its health, and the gaps, with no Secret or ConfigMap values.
- **Issues:** what's wrong right now, worst first, in plain words: crash loops, images that can't
  be pulled, pods that can't be scheduled, rollouts that stopped, Services with no ready
  endpoints, routes to Services that don't exist, claims that won't bind, nodes that aren't
  ready, certificates about to expire, and more. Each issue says what it was read from: the fields,
  the events, and for a crashing container, what its log showed (a few lines read and matched,
  never kept). A workload's pods with the same problem are one row; the overview's counts link
  here, filtered; issues that clear stay listed, as far back as history goes. Each object's health
  shows on its page and on the map. An issue still open after a restart carries on as the same
  issue.
- **Change log:** every change to the cluster, under a chart of when things changed and broke.
  Each change is one sentence, newest first ("kubectl-set changed the image of Deployment
  shop/web"), with what changed under it ("memory limit 512Mi → 256Mi", "key LOG_LEVEL changed")
  and an icon for who made it: a person with kubectl, a tool (Helm, Argo CD, Flux), a controller,
  or unknown, read from the object's own `managedFields`, with the release or app it came from.
  **"Failing after this"** marks a change its object broke soon after. A change opens to what
  happened next, its diff, and what it caused: a rollout is one row, with the ReplicaSets and pods
  it made and what each container started with. Point at the chart to see who changed what and
  what broke at that time. Search all of history, filter by kind, actor and tag (image, resources,
  config, selector, …), live as changes happen. Changes made while Opscope was stopped are shown
  "between" its stop and restart, never silently missed. Kept in an embedded database in `/data`,
  14 days by default ([storage](docs/deployment.md#storage)).
- **Detail pages:** an object's health and its issues first, then a summary, containers,
  conditions, events and YAML for every object; a History tab with its versions, its health
  alongside, and any two versions side by side; "changed 12 min ago by helm"; and on a failing
  workload, **Diff vs last known good**: what changed since the newest version that ran healthy
  for five minutes. Links to
  owners and nodes, what uses a ConfigMap, Secret or ServiceAccount, a Deployment's revisions, the
  endpoints behind a Service and whether each is ready, and pod logs with the previous run and live
  follow. Links to objects that don't exist say so.
- **Live usage:** CPU and memory per node and pod from metrics-server, with the last 15 minutes as
  a trend.
- **Command palette:** press ⌘K (Ctrl+K) to jump to any page, object, namespace or cluster, to ask
  what uses an object ("pods using db-creds") or what runs on a node, to open the issues or the
  changes of a namespace, to go back to a moment, compare it with now or go to a bookmark, and to
  run what the current page offers, such as a diff against the last known good or copying a
  read-only kubectl command.
- **Keyboard shortcuts** for pages and tabs, listed in the app with `?`.
- **Multiple clusters:** connect clusters from kubeconfig files, the pod's service account, or the
  UI, and switch between them.
- **Light and dark themes**, small screens, and keyboard and screen reader support (WCAG 2.1 AA).

## Install

Pick the way that fits what you want to do:

| You want to…                                               | Start here                                        |
| ---------------------------------------------------------- | ------------------------------------------------- |
| Try Opscope on your machine, with clusters you already use | [Try it on your machine](#try-it-on-your-machine) |
| Run Opscope in a cluster for your team                     | [Run it for your team](#run-it-for-your-team)     |
| Work on Opscope's code                                     | [Work on the code](#work-on-the-code)             |

### Try it on your machine

With Docker:

```bash
docker run --rm -p 127.0.0.1:8080:8080 -v opscope-data:/data ghcr.io/unnikrishnannam/opscope:latest
```

Open http://localhost:8080 and add a cluster by pasting or uploading a kubeconfig.
[Running Opscope on your machine](docs/local.md) covers starting with a kubeconfig file, kind
clusters, and cleaning up.

### Run it for your team

In the cluster Opscope should show:

```bash
kubectl apply -f https://raw.githubusercontent.com/unnikrishnanNam/opscope/v1.8.0/deploy/kubernetes/opscope.yaml
```

```bash
kubectl -n opscope port-forward svc/opscope 8080:80
```

Open http://localhost:8080. Before others use it, read [Deploying Opscope](docs/deployment.md): it
covers the 1 GiB volume for history and what's kept there, the optional Secret and volume usage
roles, giving people access safely, running with Docker on a server, upgrading and uninstalling.

### Work on the code

With Go and Node.js, run the backend and the frontend in two terminals:

```bash
make dev-backend
```

```bash
make dev-frontend
```

Open http://localhost:5173. [CONTRIBUTING.md](CONTRIBUTING.md#development-setup) covers the setup,
test clusters, building the image, and how changes are checked.

### Connecting clusters

Opscope has no built-in cluster and never reads `~/.kube/config` on its own. It gets clusters in
three ways: added in the UI (*Clusters → Add a cluster*), from a kubeconfig file given at startup
(`OPSCOPE_KUBECONFIG`), or from the pod's service account when it runs in a cluster. It can show
only what that user or service account is allowed to read. Every setting is listed under
[Configuration](docs/deployment.md#configuration).

## Command palette and shortcuts

Press ⌘K (Ctrl+K on Windows and Linux), or the search box in the top bar, and type:

- a page: "pods", or kubectl's short names such as `po`, `svc` and `cm`
- an object's name, of any kind ("argocd-server"); start with a kind to search only that kind
  (`po api`, `gtw main`). Objects in the selected namespace come first
- what uses something, or what runs on a node: `using db-creds`, `pods using app-config`,
  `on node-3`. It opens the Topology page with the answer
- a namespace, another cluster ("switch to"), or the theme
- what the current page offers: open a tab, copy the name, the YAML or a kubectl command (`get`,
  `describe`, `logs`; read-only commands only), follow logs, go to the owner or the node, show the
  object in the topology, diff a failing workload against its last known good
- on the Topology page: "Topology at a moment…", "Back to now", "Compare with now", "Bookmark this
  moment" and "Go to bookmark…"

Enter runs the highlighted command, ⌘/Ctrl+Enter opens a link in a new tab, and Escape clears the
search, then closes the palette. Recently used commands come first when nothing is typed.

| Keys                         | Action                                                |
| ---------------------------- | ----------------------------------------------------- |
| `g` then `o` `n` `p` `d` `s` | Overview, Nodes, Pods, Deployments, Services          |
| `g` then `t` `i` `h`         | Topology, Issues, Changes                             |
| `g` then `c`                 | Manage clusters                                       |
| `1` `2` `3` `4` `5`          | An object's Summary, YAML, Events, Logs and History tabs |
| `/`                          | Filter the current list                               |
| `?`                          | Every shortcut available on the current page          |

Shortcuts are ignored while you type in a field. On the time machine's bar, ← and → step to the
previous and next change (with Shift, a little further), Home goes to the oldest moment kept and End
back to now.

## Security

- **Read-only access.** Opscope uses only `get`, `list` and `watch`, and the Kubernetes manifests
  grant nothing more. See [Permissions](docs/deployment.md#permissions).
- **No login.** Anyone who can open Opscope can read everything it can read, and with the Change
  log and the time machine, what changed and when for as long as history is kept, and can export a
  window of it. Anyone can also add and remove bookmarks, which Opscope keeps in its own store
  (never in a cluster). Keep it on `127.0.0.1`, reach it
  through `kubectl port-forward` in a cluster, or put an authenticating proxy in front of it. See
  [Giving people access](docs/deployment.md#giving-people-access).
- **Secrets** are listed by key name only. A value is fetched only when you choose "Reveal" on one
  key, is never cached (the live copy drops values as each Secret arrives), and never appears in
  the YAML view. Reading Secrets in a cluster needs a
  separate, optional role. The history keeps a Secret's or ConfigMap's key names and a keyed hash
  of each value, to say which keys changed: never a value
  ([what is stored](docs/deployment.md#what-is-stored)).
- **Volume usage** is off by default. It needs `get` on `nodes/proxy`, which reaches the kubelet's
  whole API, so it's turned on deliberately, with a setting and a separate, optional role. See
  [Volume usage](docs/deployment.md#volume-usage).
- **Logs** are never cached, since they can contain sensitive data. For the Issues feed, Opscope
  reads a few lines of a failing container's log, matches them against known patterns in memory,
  and keeps only the pattern names and counts. See [Log signals](docs/deployment.md#log-signals)
  (`OPSCOPE_LOG_SIGNALS=false` turns it off).
- **Kubeconfigs added in the UI** are checked before they're accepted (no login commands or file
  paths, which could run programs or read files on the server), and saved with only the chosen
  context, readable only by Opscope.

## Screenshots

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/overview-dark.png">
  <img src="docs/screenshots/overview-light.png" alt="The Opscope overview: a health summary, nodes, pods, CPU and memory usage, every resource kind with what needs attention, per-node usage, and the Live indicator in the top bar">
</picture>

| Pods | A pod's detail page |
| --- | --- |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/pods-dark.png"><img src="docs/screenshots/pods-light.png" alt="The pods list, with status, readiness, restarts and live usage"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/pod-dark.png"><img src="docs/screenshots/pod-light.png" alt="A crash-looping pod's detail page: facts, containers and conditions"></picture> |
| **Topology of a namespace** | **Around one object** |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/topology-dark.png"><img src="docs/screenshots/topology-light.png" alt="The Topology map of a namespace: a GatewayClass, Gateway and HTTPRoutes sending traffic to Services, which select the pods of their Deployments"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/topology-object-dark.png"><img src="docs/screenshots/topology-object-light.png" alt="The Topology map of a namespace with its failing and degraded cards marked, and a failing Deployment selected: its panel says it's failing, lists its three issues, links to its page and to the pod it owns, and says which field each connection was read from"></picture> |
| **Time machine: a namespace at a moment** | **Comparing two moments** |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/time-machine-dark.png"><img src="docs/screenshots/time-machine-light.png" alt="The Topology page of a namespace as it was five minutes earlier: the history bar above the map with changes coloured by who made them, a health strip amber where something was degraded, and its handle at the moment shown. A bar says the map shows the namespace as it was then, with Compare with now and Back to now. On the map, the Service is marked Degraded: its selector matches no pods"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/compare-dark.png"><img src="docs/screenshots/compare-light.png" alt="The Topology page comparing a namespace seven minutes ago with now: two handles on the history bar with the stretch between them shaded, and the map marking cards added in green, removed dashed and changed in amber, each with a tag saying which. The worker Deployment was removed and made again, the shop Deployment, Service, ConfigMap and Secret changed, and a new ReplicaSet and its pods were added. Under the map, What's different: 10 added, 5 removed, 6 changed"></picture> |
| **Issues** | **A failing Deployment's page** |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/issues-dark.png"><img src="docs/screenshots/issues-light.png" alt="The Issues page of a namespace, worst first: a crash loop open to show what it was read from, with its log showing connection refused, then a route to a missing Service, a Service with no ready endpoints, an image that can't be pulled and more"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/issue-detail-dark.png"><img src="docs/screenshots/issue-detail-light.png" alt="A Deployment's detail page marked Failing, with its two issues first: its rollout stopped, and no replica is ready"></picture> |
| **Changes** | **Diff vs last known good** |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/changes-dark.png"><img src="docs/screenshots/changes-light.png" alt="The Changes page of a namespace: a chart of changes by who made them with the issues that opened under it, then the changes newest first, one sentence each. A Deployment's image changed by kubectl-patch is marked Failing after this and open: failing 2 minutes after the change, its diff, the ReplicaSet and pods its rollout made, and who made it"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/history-dark.png"><img src="docs/screenshots/history-light.png" alt="A failing Deployment's History tab: its last known good version beside the current one, side by side as YAML with the strategy and image lines changed, and its versions below with their changes and health"></picture> |
| **PersistentVolumeClaims** | **A claim's detail page** |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/claims-dark.png"><img src="docs/screenshots/claims-light.png" alt="The PersistentVolumeClaims list, with status, volume, capacity, how full each volume is, and claims that are pending"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/claim-dark.png"><img src="docs/screenshots/claim-light.png" alt="A nearly full claim's detail page: its volume and StorageClass, used and free space, and the pod that uses it"></picture> |

## Documentation

| Document                                     | Contents                                                              |
| -------------------------------------------- | --------------------------------------------------------------------- |
| [Running Opscope on your machine](docs/local.md) | Trying Opscope with Docker: adding clusters, kubeconfig files, kind |
| [Deploying Opscope](docs/deployment.md)      | Running it for a team: installing, storage, permissions, access, configuration, upgrading, uninstalling |
| [HTTP API](docs/api.md)                      | The JSON API behind the UI                                            |
| [Contributing](CONTRIBUTING.md)              | Development setup, project layout, tests, code style, releases       |
| [Design records](docs/design/)               | How and why Opscope was built, feature by feature                    |
| [Releases](https://github.com/unnikrishnanNam/opscope/releases) | What changed in each version                       |

## Roadmap

Planned and proposed work is tracked as
[enhancement issues](https://github.com/unnikrishnanNam/opscope/issues?q=is%3Aissue+is%3Aopen+label%3Aenhancement).
Suggestions are welcome; open a feature request.

## Contributing

Bug reports, feature requests and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md)
explains the principles every change keeps, how to run Opscope from source, and how changes are
checked.

## License

Opscope is licensed under the [Apache License 2.0](LICENSE).

It bundles these third-party assets, under their own licences:

| Asset                                                  | Licence                                                    |
| ------------------------------------------------------ | ---------------------------------------------------------- |
| [Lucide](https://lucide.dev) icons (a subset)          | ISC, © Lucide Icons and Contributors                       |
| [Manrope](https://github.com/sharanda/manrope)         | SIL Open Font License 1.1, © The Manrope Project Authors   |
| [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) | SIL Open Font License 1.1, © The JetBrains Mono Project Authors |
