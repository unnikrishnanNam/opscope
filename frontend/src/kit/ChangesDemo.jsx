import { EmptyState } from "../components/Callout.jsx";
import ChangeList, { DiffFields } from "../components/ChangeList.jsx";
import ChangesChart from "../components/ChangesChart.jsx";
import { ChangesIcon } from "../components/icons.jsx";
import { changeGaps, changeRows, diffSample, loadChange, timelineSample } from "./changeSamples.js";

// The Change log's parts on /kit, on sample answers, before the page uses them.

export const changeSections = [
  {
    id: "changes-chart",
    title: "When things changed",
    about:
      "The chart above the Change log: changes in each stretch of the range, stacked by who made them in the same colours as the rows' icons, the issues that opened in a red lane under them, and hatched where Opscope wasn't watching. Each bar's tooltip has its counts.",
    render: () => <ChangesChart timeline={timelineSample()} range="in the last 24 hours" />,
  },
  {
    id: "changes",
    title: "Changes",
    about:
      "The Change log's rows, newest first: one sentence each, who did what to which object, with an icon for who (a person, automation, a controller, or not known) and the change under it. A row whose object got worse after it says so. A row opens to what happened next, what changed, what it caused (a rollout's ReplicaSet and pods), who made it, and links (the first is open, as a link to it, ?change=, opens it). Two changes made while Opscope wasn't running come after the gap line, with when they could have happened.",
    render: () => <ChangeList rows={changeRows()} gaps={changeGaps()} clusterId="kit" showNamespace open="image" loadChange={loadChange} />,
  },
  {
    id: "changes-diff",
    title: "A diff",
    about: "Each changed field: what it was and became, in words for screen readers and not by colour alone. A ConfigMap's or Secret's key says only that it changed.",
    render: () => <DiffFields fields={diffSample} />,
  },
  {
    id: "changes-empty",
    title: "No changes",
    about: "What the page says when nothing changed in the range picked.",
    render: () => (
      <EmptyState icon={ChangesIcon} title="Nothing changed in shop in the last 24 hours">
        Pick a longer range, or clear the filters.
      </EmptyState>
    ),
  },
];
