import { useState } from "react";
import HistoryTimeline from "../components/HistoryTimeline.jsx";
import SideBySide from "../components/SideBySide.jsx";
import { historySample, sideBySideRows } from "./historySamples.js";

// The History tab's parts on /kit, on sample answers, before a page uses them.

function Timeline() {
  const [picked, setPicked] = useState([3, 4]);
  return (
    <div className="kit-stack">
      <HistoryTimeline history={historySample()} picked={picked} onPick={setPicked} />
      <p className="kit-row-label">Picked: {picked.length ? picked.map((v) => `version ${v}`).join(" and ") : "none"}</p>
    </div>
  );
}

export const historySections = [
  {
    id: "history",
    title: "History",
    about:
      "One object's history, newest first: each version with the change that made it, its health changes as dots alongside, what its containers started with, and the gaps. Two versions are ticked to compare; ticking a third lets go of the one ticked first. The last known good is marked.",
    render: () => <Timeline />,
  },
  {
    id: "history-diff",
    title: "Two versions side by side",
    about:
      "The older on the left, as YAML, with only the changed lines and three around them; the rest is folded. Changed lines are said as \"was\" and \"now\" to screen readers. On a narrow screen, the old line sits above the new.",
    render: () => <SideBySide rows={sideBySideRows()} left="Version 3 · last known good" right="Version 4 · now" />,
  },
];
