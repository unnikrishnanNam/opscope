# Contributing to Opscope

Thank you for your interest in Opscope. Bug reports, feature requests and pull requests are all
welcome. This guide covers what Opscope will and won't do, how to set up a development environment,
and how changes are checked and released.

- [Principles](#principles)
- [Issues and proposals](#issues-and-proposals)
- [Development setup](#development-setup)
- [Repository layout](#repository-layout)
- [Tests and checks](#tests-and-checks)
- [Code style](#code-style)
- [Common changes](#common-changes)
- [Documentation](#documentation)
- [Releases](#releases)
- [License](#license)

## Principles

Every change keeps these properties. A pull request that would break one needs a discussion in an
issue first.

- **Read-only.** Opscope uses only `get`, `list` and `watch`. It never creates, changes or deletes
  anything in a cluster, and it doesn't offer commands that would, not even as text to copy.
- **Safe by default.** Opscope has no login, so it listens on `127.0.0.1` in every example and is
  reached through a port-forward in a cluster. Secret values are fetched one key at a time and never
  cached; logs are never cached.
- **Few dependencies.** The Go standard library and the Kubernetes client libraries on the
  backend, plus [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite) for the history store;
  React, React Router and two bundled fonts on the frontend, with plain CSS. A new runtime
  dependency needs a clear reason. SQLite's is in
  [the change log's design record](docs/design/change-log.md#the-store): the history's queries
  are relational, the same SQL serves the Postgres backend later, and the pure-Go driver keeps the
  image a static binary.
- **One image.** The Go server serves both the API (`/api/*`) and the built web UI.
- **No built-in cluster.** Clusters come from the environment, the pod's service account, or the UI.
  Opscope never reads `~/.kube/config` on its own.
- **Fail clearly.** A missing permission, an unreachable cluster or a missing optional feature
  (metrics-server, Gateway API) is explained on the page that needs it; the rest keeps working.

## Issues and proposals

- **Bugs:** open an issue with the bug report form. Leave out kubeconfigs, tokens and Secret values.
- **Features:** open an issue with the feature request form. The
  [`enhancement`](https://github.com/unnikrishnanNam/opscope/issues?q=is%3Aissue+is%3Aopen+label%3Aenhancement)
  issues are also Opscope's roadmap.
- **Pull requests:** small, focused changes are easiest to review. For anything larger than a fix,
  such as a new page or a change to how data is loaded, open an issue first to agree on the approach.
- **Larger features** are planned in a short design record in [`docs/design/`](docs/design/) before
  the work starts; that folder explains how.

## Development setup

You need:

- Go 1.26 or newer
- Node.js 24 or newer
- A Kubernetes cluster to point Opscope at. A local [kind](https://kind.sigs.k8s.io/) cluster
  works; for usage numbers, install metrics-server in it.
- Docker, to build the image (optional)

Run the backend and the frontend in two terminals:

```bash
make dev-backend OPSCOPE_KUBECONFIG=$HOME/.kube/config
```

```bash
make dev-frontend
```

Open http://localhost:5173. Vite reloads the page when frontend files change and forwards `/api/*`
to the Go server on port 8080; set `OPSCOPE_API` (for example `OPSCOPE_API=http://localhost:8090`)
to use a server on another address. Restart `make dev-backend` after Go changes.

`OPSCOPE_KUBECONFIG` is optional: without it, add clusters in the UI. In development they are
saved under `data/`, which git and Docker ignore. `make help` lists every Makefile target.

### Test clusters

A throwaway [kind](https://kind.sigs.k8s.io/) cluster with its own kubeconfig keeps experiments away
from clusters you care about:

```bash
kind create cluster --name opscope-dev --kubeconfig /tmp/opscope-dev.kubeconfig
```

```bash
make dev-backend OPSCOPE_KUBECONFIG=/tmp/opscope-dev.kubeconfig
```

[`test/scenarios/`](test/scenarios/) has manifests for cases a healthy cluster doesn't have, such as
claims that can't bind, and says how to run them. Delete the cluster when you're done with
`kind delete cluster --name opscope-dev`.

### Building and running the image

```bash
make docker-build
```

This builds `opscope:dev`. `make docker-run` runs it like the published image (add clusters in the
UI), and `make docker-run-env KUBECONFIG_FILE=path` starts it with a kubeconfig file. Pass
`VERSION=v1.2.0` to any of them to set the image tag and the version Opscope reports. A container
can't reach a kind cluster at `127.0.0.1`; see
[Reaching the cluster from the container](docs/local.md#reaching-the-cluster-from-the-container).

To run a local build inside a kind cluster, load it into the cluster's nodes, then set `image:
opscope:dev` in `deploy/kubernetes/opscope.yaml` before applying it:

```bash
kind load docker-image opscope:dev --name opscope-dev
```

### The component kit

http://localhost:5173/kit shows every design token and component in both themes, with sample data
and no cluster needed. Build or change a component there before using it on a page. The kit exists
only in development and is left out of production builds.

## Repository layout

```
backend/                  Go server
  main.go                 entry point: reads env vars, loads clusters, serves, shuts down cleanly
  store.go                opens the history store and keeps it (heartbeat, retention)
  internal/clusters/      known clusters (environment, in-cluster, added in the UI), clients for each
  internal/collector/     one collector per cluster: watches every kind into an in-memory cache,
                          which pages read through a Source; falls back to polling or direct reads
                          where the cluster's permissions require it
  internal/bus/           typed events between parts of Opscope: every change a collector sees
  internal/resources/     one file per resource type: lists it and flattens it into table rows;
                          detail.go builds detail pages, gatewayapi.go reads Gateway API resources,
                          storage.go and storage_detail.go the storage kinds, names.go builds the
                          search index
  internal/graph/         the topology: how objects connect, built from the live copy; edge builders
                          by area (build_workloads.go, build_network.go, build_storage.go), the
                          engine that keeps a graph per cluster, and the queries behind /graph
  internal/signals/       the Issues feed: detectors by area (detect_pods.go, detect_workloads.go,
                          detect_network.go, detect_infra.go, detect_config.go), the vocabulary of
                          signal types, the engine that keeps each cluster's signals and health,
                          and logs/, which matches a few lines of failing containers' logs
  internal/changes/       the Change log: normalize.go (the noise rules), diff.go, actor.go (field
                          managers), source.go (Helm, Argo CD, Flux), risk.go (tags), summary.go;
                          ledger.go records every change from the bus, reconcile.go catches up after
                          a gap, effective.go records what containers start with, lkg.go works out
                          the last known good, sidebyside.go lines two versions up
  internal/state/         the time machine's past: a namespace at a moment, read from the change
                          log's versions and decoded back into the types the live cache holds
                          (Decode); the graph engine reads it through graph.Past (past.go there
                          rebuilds and caches graphs of the past, compare.go compares two)
  internal/metrics/       live usage from metrics-server and the in-memory history; volumes.go reads
                          volume usage from the kubelets
  internal/store/         the history store's interface and models, the batched writer and
                          retention; sqlite/ is the embedded backend with its migrations, and
                          storetest/ the conformance suite every backend runs
  internal/server/        HTTP routes, middleware, static file serving
frontend/                 React app (Vite, plain JavaScript)
  src/api.js              fetch helper and the useApi hook
  src/clusters.jsx        shared list of clusters (React context)
  src/sections.js         every page, with its icon, short names and shortcut; drives the sidebar,
                          the routes and the command palette
  src/columns.jsx         table columns for each resource type
  src/commands/           the command registry behind the palette and the shortcuts (sources/ has
                          the commands available on every page)
  src/components/         shared components, each with its own CSS file
  src/graph/              the topology map: icons and names per kind, how each edge reads, the layout
  src/pages/              one file per page
  src/styles/             design tokens (both themes) and page-wide base styles
  src/kit/                the component kit at /kit (development only)
  src/format.js           ages, durations, sizes
  src/volumeUsage.js      how full a claim's volume is, from the volume usage endpoint
  src/sort.js             how table rows sort when a column header is clicked
  src/kubectl.js          read-only kubectl commands for one object, for copying
  src/theme.js            light, dark or system theme, remembered in the browser
  src/toast.js            short confirmations ("Copied …")
deploy/kubernetes/        manifests for running Opscope in a cluster
docs/                     deployment guide, API reference, design records
test/scenarios/           manifests that set up cases to check in a throwaway kind cluster
Dockerfile                the single image (multi-platform)
Makefile                  common commands
.github/                  CI and release workflows, issue forms, Dependabot
```

## Tests and checks

```bash
make test
```

runs the Go tests and the frontend tests. Before opening a pull request, also check what CI checks:

| Check                      | Command                                     |
| -------------------------- | ------------------------------------------- |
| Go vet                     | `cd backend && go vet ./...`                |
| Go formatting              | `cd backend && gofmt -l .` (prints nothing) |
| Go tests                   | `cd backend && go test ./...`               |
| Frontend tests             | `cd frontend && npm test`                   |
| Frontend build             | `cd frontend && npm run build`              |
| Image                      | `make docker-build`                         |

- **Go tests** use client-go's fake clients, so they need no cluster. A new lister or detail section
  gets a test next to it.
- **Frontend tests** use [Vitest](https://vitest.dev) and cover plain functions: matching and
  ranking, the command registry, shortcuts, kubectl lines. Test files sit next to the code they
  test (`match.test.js`).
- **In the browser:** check a UI change in light and dark, with the keyboard only, at 375 px wide and
  on a wide screen, against a cluster with and without metrics-server and Gateway API where it
  matters. `test/scenarios/` has manifests for cases a healthy cluster doesn't have, such as claims
  that can't bind; its README says how to run them.

## Code style

**Go**

- `gofmt`, and the standard library before a new dependency.
- Comments explain why, and what isn't obvious from the code.
- Errors from a cluster go through `clusters.Explain`, so the UI can show a readable message.

**Frontend**

- Plain JavaScript and React function components.
- Plain CSS: one file per component, next to it, built on the tokens in `src/styles/tokens.css`
  (colours for both themes, type, spacing, radius, motion). Use the colour tokens, so both themes
  work, and the other tokens wherever one fits.
- Icons come from `src/components/icons.jsx`, a small set copied from Lucide. Add one there when
  needed rather than adding an icon package.
- Accessibility is part of done: keyboard access, visible focus, labels for screen readers, WCAG 2.1
  AA contrast in both themes, and reduced motion respected.

## Common changes

### Adding a resource type

1. **Backend:** a file in `internal/resources/` that lists it from a `Source` (`ListOf`) and
   flattens each object into a row (rows embed `Meta`), one line in `Listers` in `resources.go`,
   and one in `typedLists` in `source.go` for reading it straight from the cluster (not needed for
   Gateway API kinds, which use the dynamic client). The type is then in
   `GET /api/clusters/{id}/{resource}` and in the search index, and the collector watches it.
2. **Detail page:** an entry in `kinds` in `detail.go`, and kind-specific sections in
   `detail_sections.go` if it needs any.
3. **Permissions:** the resource in the ClusterRole in `deploy/kubernetes/opscope.yaml`, with only
   `get`, `list` and `watch`.
4. **Frontend:** an entry in `src/sections.js` (with `aliases` for kubectl's short names) and its
   columns in `src/columns.jsx`. The sidebar, the route, the palette's "Go to" and object search
   follow from these.
5. **Topology:** if the graph should hold it, its name in `NodeKinds` in `internal/graph/graph.go`,
   its icon and kind name in `src/graph/kinds.js`, and a builder for what it refers to (see
   [Adding a connection to the topology](#adding-a-connection-to-the-topology)).
6. **Docs:** the resource list in the README, the permissions table in
   [`docs/deployment.md`](docs/deployment.md) and the resource table in [`docs/api.md`](docs/api.md).

A kind can have a detail page and no list (EndpointSlices: a Service shows its endpoints), or a
list and no sidebar entry (ReplicaSets: a Deployment shows them as revisions). Every kind in
`Listers` or `kinds` is collected and watched. In `src/sections.js`, such a page goes in
`hiddenPages` (with `noList` when it has no list), so routes, links and object search find it while
the sidebar and the palette's "Go to" leave it out.

### Adding a connection to the topology

The graph's edges come from builders: functions that read one kind of object and say what it
refers to. Every edge is read from a field of an object, never guessed from names or values, and
each one carries that field as evidence.

1. **The builder:** a function in the `build_*.go` file for its area, registered in that file's
   `init` with `Register(Builder{Name: "pods.spec", Resource: "pods", Refs: ...})`. `Name` is the
   kind and the part it reads; `Resource` is the kind (`""` reads every kind, as `owners` does).
   For each reference, `Refs` adds a `Target` (one named object) or a `Match` (every object a
   label selector picks), with the edge kind, the field path and a short note ("env
   DB_PASSWORD"). Set `Optional` when Kubernetes allows the target to be absent, so it isn't shown
   as missing.
2. **The edge kind:** use one of the kinds in `model.go` (`owns`, `references`, `binds`, `runs-on`,
   `selects`, `endpoints`, `routes`, `attaches`) when it fits. A new kind also needs a line in
   `RELATIONS` (how it reads from either end) and `LINE_STYLES` in `src/graph/kinds.js`, and a row
   in the edge kind table in [`docs/api.md`](docs/api.md).
3. **Tests:** a case in `TestEveryEdgeKind` in `graph_test.go` with the evidence it gives, and in
   `TestGaps` if the target can be missing. `TestNodeKindsAreKnown` fails if a builder reads a kind
   the graph doesn't hold.

A new edge shows on the Topology page, in the panel of both ends, without more work. Detail pages
ask the graph only for what `resources.AddRelations` asks (links to missing objects, a claim's pods,
"Used by" and the like); add to it there if a detail page should show the new connection.

### Adding a detector

The Issues feed's signals come from detectors: pure functions that read one object, and what its
`Context` gives (its events, other objects, volume usage, log findings), and say which problems it
has. A signal is raised on the object that shows the symptom; working out that one problem causes
another is left to diagnosis.

1. **The detector:** a function in the `detect_*.go` file for its area, registered in that file's
   `init` with `Default.Register(Detector{Name: "pods.containers", Kinds: []string{"pods"}, Types:
   []string{"crash_loop"}, Detect: ...})`. It returns a `Found` per type: a message in plain words,
   `Since` when the object says when it started, and `Evidence` for every field, event or count it
   read (never a Secret's value or a log line). Use `Timed` when the answer changes with time alone
   (an event growing old, a certificate nearing expiry), `Reads` for kinds it only looks up, and
   `Triggers` when another kind's change bears on it (a pod's labels on the Services that select
   it).
2. **Missing references** are read with `graph.RefsOf`, the topology's own builders, so the Issues
   feed and the map agree on what's missing. A kind the world can't read (`c.Readable`) is never
   reported missing.
3. **Tests:** cases in `detectors_test.go` that raise each type and look-alikes that don't.
   `TestEveryTypeIsDetected` fails if a type in the vocabulary has no detector, and `Register`
   panics on a type that isn't in it. If a kind cluster can show the problem, add it to
   `test/scenarios/issues.yaml`, its row to the README there, and its line to `issuesScenario` in
   `live_test.go`.

### Adding a signal type

Signal types are an API: rules match on them, so a type is added, never renamed, and one that's no
longer raised stays in the vocabulary, `Reserved`.

1. A line in `Vocabulary` in `internal/signals/vocabulary.go`: its name, a title of a few words
   ("Crash loop"), its default severity (a detector may raise it, never lower it), a `Wait` when a
   normal change would raise it briefly (a rollout, a provisioner), and what it means.
2. A detector that raises it (see above), and its row in the vocabulary table in
   [`docs/design/issues.md`](docs/design/issues.md).
3. If the overview counts it, its type in `attentionTypes` in `internal/resources/overview.go`.

### Adding a noise rule, a field manager or a risk tag

The Change log's tables are data, in `internal/changes/`: adding to one is adding an entry, and a
test.

- **A noise rule** (a field that changes without anyone setting it, such as a counter a controller
  keeps): an entry in `noise` in `normalize.go`, with the kind it applies to (or every kind), the
  field's path from the top of the object, and why. Check it against the noise test on the
  scenario cluster: `test/scenarios/changes.sh` and `docs/design/change-log.md`, phase notes C3.
- **A field manager:** a row in `managers` in `actor.go`, with its class: `person`, `automation`,
  `controller`. Exact names go before patterns (`kubectl-*`, `*-controller`); the first that
  matches wins. A manager no row knows is shown by name, as `unknown`.
- **A risk tag:** tags are an API (diagnosis scores suspects by them), so they're added, never
  renamed. Add the constant and its place in `Tags`, then rules in `tagRules` (`risk.go`): a kind
  filter and a path pattern, where `[]` is any list element, `*` any one step and `**` any number.
  Add it to `TAGS` in `frontend/src/pages/changesRequest.js` too, for the Changes page's filter,
  and to the list in `docs/design/change-log.md` ("Risk tags").

New recorded cases for the diff, actors and tags come from a kind cluster:
`internal/changes/testdata/record.sh` makes each change the way its tool makes it and saves the
object before and after.

### Making a kind appear on the map in the past

The time machine rebuilds a namespace at a moment from the versions the Change log keeps, and the
graph's builders run on them as they do on the live copy. A kind in `NodeKinds` that the collector
watches is recorded and comes back by itself; what to check:

- **It's recorded.** The ledger skips the kinds in `notRecorded` in `internal/changes/ledger.go`
  (Events, Endpoints, EndpointSlices, Leases). A kind the graph holds but history doesn't keep
  goes in `notRecorded` in `internal/graph/past.go` too, with the reason the map shows for it.
- **Its changes are real.** History keeps a version for each change of an object's spec or
  metadata; a field that moves by itself needs a noise rule (above), or the bar fills with changes
  nobody made.
- **It decodes.** `state.Decode` turns a version back into the type the live cache holds: typed
  through client-go's scheme for built-in kinds, unstructured for custom ones (`Custom` in
  `resources`). A kind whose `data` the ledger replaces with hashes goes in `withData` there.
- **Its builder reads spec and metadata.** History drops `status`, so an edge read from status
  would be on the live map and missing in the past.
- **It refers across namespaces?** Then it goes in `crossNamespace` in `past.go`, so a namespace's
  past reads it from every namespace, as the live graph does.

Then `TestHistoryMatchesLive` in `internal/state` (add the kind to the scenarios it reads, or to its
hand-made objects) checks that the past equals the live map of the same objects, and
`TestTimeMachineAgainstCluster` in `backend/` checks it against a running Opscope and a kind
cluster (its comment says how to run it).

### Adding commands

Every command comes from one registry (`src/commands/`), which feeds the command palette, the
keyboard shortcuts and the `?` help. A command is a plain object: an `id`, a `title`, a `group`, an
optional `icon`, and one of a link (`to`), an action (`run`) or a sub-list (`items`), plus optional
`shortcut` and search words. The full shapes of commands and sources are documented at the top of
`src/commands/registry.jsx`.

| To add                                          | Do this                                                         |
| ----------------------------------------------- | --------------------------------------------------------------- |
| A page                                          | An entry in `sections.js`; "Go to" and object search follow. Add `aliases` for short names and `shortcut` for a key |
| A resource the backend lists                    | Nothing more: it's in `/names`, so its objects can be found once it has a page |
| A command available on every page               | A file in `src/commands/sources/` and one line in `src/commands/index.js` |
| A command that belongs to one page or component | `useCommands("id", [...commands], [deps])` in that component    |
| A keyboard shortcut                             | `shortcut: "g x"` (or a single key) on the command              |

`ctx`, what every command can read and do (the cluster, the namespace, `navigate`, …), is built in
`src/commands/context.js`. Commands that copy kubectl lines offer read-only commands only (`get`,
`describe`, `logs`).

## Documentation

Update the documentation in the same pull request as the change it describes:

| Document                                    | Audience and contents                                      |
| ------------------------------------------- | ---------------------------------------------------------- |
| [`README.md`](README.md)                    | Everyone: what Opscope does, and where to start            |
| [`docs/local.md`](docs/local.md)            | People trying Opscope on their machine, with Docker        |
| [`docs/deployment.md`](docs/deployment.md)  | Admins running it for a team: install, permissions, access |
| [`docs/api.md`](docs/api.md)                | The HTTP API                                               |
| [`docs/design/`](docs/design/)              | Design records for larger features                         |
| `CONTRIBUTING.md`                           | Contributors: this guide                                   |

Write plainly and precisely: short sentences, the reader addressed directly, the behaviour first and
then the reason. Avoid marketing language.

## Releases

Releases are made by the maintainer. Each version tag publishes the image to
`ghcr.io/unnikrishnannam/opscope` for amd64 and arm64, tagged `vX.Y.Z`, `X.Y` and `latest`; a
pre-release such as `v1.3.0-rc.1` gets only its own tag.

1. Change the image tag in `deploy/kubernetes/opscope.yaml` to the new version, and the version in
   the manifest URLs in `README.md` and `docs/deployment.md`. Merge that into `main`.
2. Tag the merged commit and push the tag:

   ```bash
   git tag -a v1.3.0 -m "Release v1.3.0"
   ```

   ```bash
   git push origin v1.3.0
   ```

3. When the "Release image" workflow has finished, publish the release notes on GitHub. GitHub
   Releases are Opscope's changelog.

The release workflow (`.github/workflows/release.yml`) runs the tag's tests and checks that the
manifest uses the image being released (`.github/scripts/check-manifest-tag.sh`) before anything is
pushed; if either fails, nothing is published. It can also be run by hand from the Actions tab for
an existing tag.

CI (`.github/workflows/ci.yml`) runs on every pull request and every push to `main`. GitHub Actions
are pinned to commits, and Dependabot proposes updates weekly.

## License

Opscope is licensed under the [Apache License 2.0](LICENSE). Contributions are accepted under the
same licence, as section 5 of the licence describes.
