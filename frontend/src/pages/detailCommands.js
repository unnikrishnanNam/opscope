import { copyText } from "../clipboard.js";
import { ChangesIcon, CopyIcon, EventsIcon, FileTextIcon, InfoIcon, LogsIcon, NodesIcon, TopologyIcon } from "../components/icons.jsx";
import { kubectlDescribe, kubectlGet, kubectlLogs } from "../kubectl.js";
import { allPages, detailPath } from "../sections.js";
import { objectParam } from "./topologyRequest.js";

const GROUP = "This page";
const TAB_ICONS = { summary: InfoIcon, yaml: FileTextIcon, events: EventsIcon, logs: LogsIcon, history: ChangesIcon };

// detailCommands lists what the command palette offers on one object's
// page (registered by ResourceDetail with useCommands): its other tabs,
// copying its name, YAML or a kubectl line, and the pages it links to (its
// namespace's list, its owners, a pod's node).
//
//   d        the object, from the detail endpoint
//   page     its page in sections.js
//   tab      the open tab; `tabs` all of them (with their `shortcut` keys),
//            and openTab(value) opens one
//   search   "?ns=..." to keep on links
//   lkgLink  where "Diff vs last known good" goes, on an unhealthy workload
//            or its pod; none otherwise
export function detailCommands({ d, page, clusterId, tab, tabs, openTab, search, lkgLink }) {
  const { namespace, name } = d;
  const commands = [];

  // Every tab, the open one too, so its number key is always listed.
  for (const t of tabs) {
    commands.push({
      id: `detail.tab.${t.value}`,
      title: `Show ${t.value === "yaml" ? "YAML" : t.label.toLowerCase()}`,
      detail: t.value === tab ? "open" : undefined,
      group: GROUP,
      icon: TAB_ICONS[t.value],
      keywords: ["tab"],
      shortcut: t.shortcut,
      run: () => openTab(t.value),
    });
  }

  if (lkgLink) {
    commands.push({
      id: "detail.lkg",
      title: "Diff vs last known good",
      detail: "what changed since it last worked",
      group: GROUP,
      icon: ChangesIcon,
      keywords: ["history", "what changed", "compare", "lkg"],
      to: lkgLink,
    });
  }

  commands.push(
    { id: "detail.copy.name", title: "Copy name", detail: name, group: GROUP, icon: CopyIcon, run: () => copyText(name, "the name") },
    { id: "detail.copy.yaml", title: "Copy YAML", group: GROUP, icon: CopyIcon, run: () => copyText(d.yaml, "the YAML") },
    kubectl("get", kubectlGet(page, namespace, name)),
    kubectl("describe", kubectlDescribe(page, namespace, name)),
  );
  // On the Logs tab, the log viewer offers its own, for the container shown.
  if (page.resource === "pods" && tab !== "logs") commands.push(kubectl("logs", kubectlLogs(namespace, name)));

  // Its map: the object and what's around it, on the Topology page.
  const map = new URLSearchParams();
  if (namespace) map.set("ns", namespace);
  map.set("object", objectParam(page.resource, namespace, name));
  commands.push({
    id: "detail.topology",
    title: "Show in topology",
    detail: "what it needs, and what needs it",
    group: GROUP,
    icon: TopologyIcon,
    keywords: ["map", "graph", "uses", "used by"],
    to: `/c/${clusterId}/topology?${map}`,
  });

  if (namespace && !page.noList) {
    commands.push({
      id: "detail.namespace-list",
      title: `${page.label} in ${namespace}`,
      group: GROUP,
      icon: page.icon,
      to: `/c/${clusterId}/${page.path}?ns=${encodeURIComponent(namespace)}`,
    });
  }

  for (const owner of d.owners) {
    const link = owner.resource && detailPath(clusterId, owner.resource, namespace, owner.name);
    if (!link) continue;
    commands.push({
      id: `detail.owner.${owner.resource}.${owner.name}`,
      title: `Go to ${owner.kind} ${owner.name}`,
      group: GROUP,
      icon: allPages.find((p) => p.resource === owner.resource)?.icon,
      keywords: ["owner"],
      to: link + search,
    });
  }

  const node = page.resource === "pods" && d.fields.find((f) => f.label === "Node")?.value;
  if (node) {
    commands.push({
      id: "detail.node",
      title: `Go to node ${node}`,
      group: GROUP,
      icon: NodesIcon,
      to: detailPath(clusterId, "nodes", "", node) + search,
    });
  }

  return commands;
}

function kubectl(verb, line) {
  return {
    id: `detail.kubectl.${verb}`,
    title: `Copy kubectl ${verb}`,
    detail: line,
    group: GROUP,
    icon: CopyIcon,
    keywords: ["command"],
    run: () => copyText(line, "the kubectl command"),
  };
}
