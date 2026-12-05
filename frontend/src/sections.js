// Every page in the sidebar, in one list. The sidebar and the router both
// read from here, so adding a page means adding one entry.
//
// `path` is relative to the selected cluster: "workloads/pods" becomes
// /c/<cluster-id>/workloads/pods in the address bar.
// `resource` is the API name for pages that show a table (see columns.jsx).
// `clusterScoped` marks resources that don't live in a namespace (like nodes).
// `metrics` marks pages that also show live usage from metrics-server.
// `icon` is the page's icon in the sidebar.
// `aliases` are other names that find the page in the command palette:
// kubectl's short names and the singular ("po", "pod" for Pods).
// `shortcut` jumps to the page from anywhere ("g p": g, then p), and shows
// in the command palette and the shortcuts help (press ?).
// `kubectl` is the name kubectl knows the resource by, when it isn't
// `resource`: Gateway API kinds need their group, since other projects have
// a kind called Gateway too.
//
// `hiddenPages` are kinds with detail pages but no sidebar entry (see
// below); `noList` marks one that has no list either.

import * as icons from "./components/icons.jsx";
import { GRAPH_KINDS } from "./pages/topologyRequest.js";

export const sections = [
  {
    group: "Cluster",
    items: [
      { path: "overview", shortcut: "g o", icon: icons.OverviewIcon, label: "Overview", about: "Counts, node health and recent warnings at a glance." },
      { path: "topology", shortcut: "g t", icon: icons.TopologyIcon, aliases: ["map", "graph", "uses", "using"], label: "Topology", about: "How objects connect: what each one needs, and what needs it." },
      { path: "issues", shortcut: "g i", icon: icons.IssuesIcon, aliases: ["problems", "health", "signals", "alerts"], label: "Issues", about: "What's wrong right now, worst first: each problem in plain words, with what it was read from." },
      { path: "changes", shortcut: "g h", icon: icons.ChangesIcon, aliases: ["history", "log", "changelog", "audit", "what changed", "who changed"], label: "Changes", about: "What changed in the cluster, who changed it and what kind of change it was, newest first." },
      { path: "nodes", shortcut: "g n", icon: icons.NodesIcon, resource: "nodes", aliases: ["no", "node"], clusterScoped: true, metrics: "nodes", label: "Nodes", about: "Machines in the cluster, their status, capacity and usage." },
    ],
  },
  {
    group: "Workloads",
    items: [
      { path: "workloads/pods", shortcut: "g p", icon: icons.PodsIcon, resource: "pods", aliases: ["po", "pod"], metrics: "pods", label: "Pods", about: "Running containers, their status, restarts and the node they run on." },
      { path: "workloads/deployments", shortcut: "g d", icon: icons.DeploymentsIcon, resource: "deployments", aliases: ["deploy", "deployment"], label: "Deployments", about: "Stateless apps and how many of their replicas are ready." },
      { path: "workloads/statefulsets", icon: icons.StatefulSetsIcon, resource: "statefulsets", aliases: ["sts", "statefulset"], label: "StatefulSets", about: "Apps with stable names and storage, such as databases." },
      { path: "workloads/daemonsets", icon: icons.DaemonSetsIcon, resource: "daemonsets", aliases: ["ds", "daemonset"], label: "DaemonSets", about: "Pods that run on every node (or a chosen set of nodes)." },
      { path: "workloads/jobs", icon: icons.JobsIcon, resource: "jobs", aliases: ["job"], label: "Jobs", about: "One-off tasks that run until they finish." },
      { path: "workloads/cronjobs", icon: icons.CronJobsIcon, resource: "cronjobs", aliases: ["cj", "cronjob"], label: "CronJobs", about: "Jobs that run on a schedule." },
    ],
  },
  {
    group: "Config",
    items: [
      { path: "config/configmaps", icon: icons.ConfigMapsIcon, resource: "configmaps", aliases: ["cm", "configmap"], label: "ConfigMaps", about: "Plain configuration values used by pods." },
      { path: "config/secrets", icon: icons.SecretsIcon, resource: "secrets", aliases: ["secret"], label: "Secrets", about: "Sensitive values. Click a name to see its keys; each value stays hidden until you reveal it." },
      { path: "config/serviceaccounts", icon: icons.ServiceAccountsIcon, resource: "serviceaccounts", aliases: ["sa", "serviceaccount"], label: "ServiceAccounts", about: "Identities pods run as, and what uses each one." },
    ],
  },
  {
    group: "Network",
    items: [
      { path: "network/services", shortcut: "g s", icon: icons.ServicesIcon, resource: "services", aliases: ["svc", "service"], label: "Services", about: "Stable addresses in front of a set of pods." },
      { path: "network/ingresses", icon: icons.IngressesIcon, resource: "ingresses", aliases: ["ing", "ingress"], label: "Ingresses", about: "HTTP routes from outside the cluster to services." },
      { path: "network/gateways", icon: icons.GatewaysIcon, resource: "gateways", kubectl: "gateways.gateway.networking.k8s.io", aliases: ["gtw", "gateway"], label: "Gateways", about: "Gateway API entry points: where traffic comes in, on which ports." },
      { path: "network/httproutes", icon: icons.HTTPRoutesIcon, resource: "httproutes", kubectl: "httproutes.gateway.networking.k8s.io", aliases: ["httproute", "route"], label: "HTTPRoutes", about: "Gateway API rules that send HTTP traffic from a gateway to services." },
      { path: "network/gatewayclasses", icon: icons.GatewayClassesIcon, resource: "gatewayclasses", kubectl: "gatewayclasses.gateway.networking.k8s.io", aliases: ["gc", "gatewayclass"], clusterScoped: true, label: "GatewayClasses", about: "The controllers that run gateways, such as nginx or Envoy." },
    ],
  },
  {
    group: "Storage",
    items: [
      { path: "storage/persistentvolumeclaims", icon: icons.PersistentVolumeClaimsIcon, resource: "persistentvolumeclaims", aliases: ["pvc", "persistentvolumeclaim", "claim"], metrics: "volumes", label: "PersistentVolumeClaims", about: "Requests for storage made by apps, and the volume each one is bound to." },
      { path: "storage/persistentvolumes", icon: icons.PersistentVolumesIcon, resource: "persistentvolumes", aliases: ["pv", "persistentvolume", "volume"], clusterScoped: true, label: "PersistentVolumes", about: "Pieces of storage in the cluster, and the claim each one belongs to." },
      { path: "storage/storageclasses", icon: icons.StorageClassesIcon, resource: "storageclasses", aliases: ["sc", "storageclass"], clusterScoped: true, label: "StorageClasses", about: "Kinds of storage that claims can ask for, and who provisions them." },
    ],
  },
];

// Kinds with detail pages and no sidebar entry. A Deployment shows its
// ReplicaSets as revisions, so a list of every ReplicaSet in the sidebar
// would be mostly old ones; their list still exists, for the breadcrumb and
// anyone who opens it. EndpointSlices have no list at all: a Service shows
// its endpoints. Both pages are where links from Topology, events and owner
// fields land. They're left out of "Go to" in the palette.
export const hiddenPages = [
  { group: "Workloads", path: "workloads/replicasets", icon: icons.ReplicaSetsIcon, resource: "replicasets", aliases: ["rs", "replicaset"], label: "ReplicaSets", about: "The pods a Deployment runs for one revision; a Deployment's page lists its own." },
  { group: "Network", path: "network/endpointslices", icon: icons.EndpointSlicesIcon, resource: "endpointslices", noList: true, label: "EndpointSlices", about: "The addresses behind a Service, and whether each is ready; a Service's page lists its own." },
].map((page) => ({ ...page, hidden: true }));

// Every page as a flat list, hidden ones too, handy for building routes.
export const allPages = [
  ...sections.flatMap((section) => section.items.map((item) => ({ ...item, group: section.group }))),
  ...hiddenPages,
];

// The kinds GET /overview counts (backend/internal/resources/overview.go).
export const overviewKinds = [
  "namespaces",
  "nodes",
  "pods",
  "deployments",
  "statefulsets",
  "daemonsets",
  "jobs",
  "cronjobs",
  "gateways",
  "httproutes",
  "persistentvolumeclaims",
  "persistentvolumes",
];

// kindsOn lists the kinds a page updates live, for the top bar's live
// status: a list page its own, the overview its counts and recent warnings.
// A detail page none: it's read on a timer (`detail` is true there).
export function kindsOn(page, detail) {
  if (detail) return [];
  if (page?.resource) return [page.resource];
  if (page?.path === "overview") return [...overviewKinds, "events"];
  if (page?.path === "issues") return undefined; // signals come from every kind
  if (page?.path === "changes") return undefined; // changes to every kind
  if (page?.path === "topology") return GRAPH_KINDS;
  return undefined;
}

// pageFor finds the page a URL belongs to, from the part after /c/<id>/:
// "workloads/pods" itself, or a detail page under it like
// "workloads/pods/web/api-1". Undefined for anything else.
export function pageFor(pagePath) {
  return allPages.find((p) => pagePath === p.path || pagePath?.startsWith(p.path + "/"));
}

// detailPath builds the URL of one object's detail page, e.g.
// detailPath("lab", "pods", "web", "api-1") -> "/c/lab/workloads/pods/web/api-1".
// Cluster-wide kinds (like nodes) have no namespace in the URL.
// Returns null for kinds without a page.
export function detailPath(clusterId, resource, namespace, name) {
  const page = allPages.find((p) => p.resource === resource);
  if (!page) return null;
  const parts = page.clusterScoped ? [name] : [namespace, name];
  return `/c/${clusterId}/${page.path}/${parts.map(encodeURIComponent).join("/")}`;
}

// nsQuery keeps only the namespace from a query string, for links that
// should remember the selected namespace but nothing page-specific:
// nsQuery("?ns=web&tab=logs") -> "?ns=web".
export function nsQuery(search) {
  const ns = new URLSearchParams(search).get("ns");
  return ns ? `?ns=${encodeURIComponent(ns)}` : "";
}
