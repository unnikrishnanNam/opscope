import { EmptyState } from "../components/Callout.jsx";
import ChangeList, { DiffFields } from "../components/ChangeList.jsx";
import { ChangesIcon } from "../components/icons.jsx";
import { changeGaps, changeRows, diffSample, loadChange } from "./changeSamples.js";

// The Change log's parts on /kit, on sample answers, before the page uses them.

export const changeSections = [
  {
    id: "changes",
    title: "Changes",
    about:
      "The Change log's rows, newest first: what changed, on which object, who did it and the tags. A rollout is one row that opens to its diff and what it caused (the first is open, as a link to it, ?change=, opens it). Two changes made while Opscope wasn't running come after the gap line, with when they could have happened.",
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
