import { ACTOR_CLASSES } from "../pages/changesRequest.js";
import ActorIcon from "./ActorIcon.jsx";
import "./ChangesChart.css";

// ChangesChart: how many changes each kind of actor made over the range,
// as stacked bars, with the issues that opened in a lane under them and
// the times Opscope wasn't watching hatched. It answers "when did things
// change, and did something break after?" before the list is read.
//
//   timeline  GET /changes/timeline's answer
//   range     the range's words: "in the last 24 hours"

const CLASS_WORDS = { person: "People", automation: "Automation", controller: "Controllers", unknown: "Unknown" };
const BY_WORDS = { person: "by people", automation: "by automation", controller: "by controllers", unknown: "by unknown actors" };

// Gaps in which nothing at all was seen; a kind that may have missed a
// change or two isn't drawn.
const BLIND = new Set(["opscope_stopped", "stopped", "unreachable"]);

export default function ChangesChart({ timeline, range }) {
  const step = timeline.step * 1000;
  const buckets = timeline.buckets.map((b) => {
    const from = new Date(b.from).getTime();
    const to = from + step;
    const total = ACTOR_CLASSES.reduce((n, c) => n + b[c], 0);
    const issues = timeline.issues.filter((i) => {
      const t = new Date(i.opened).getTime();
      return t >= from && t < to;
    });
    const gap = timeline.gaps.find((g) => BLIND.has(g.reason) && new Date(g.from).getTime() < to && new Date(g.to).getTime() > from);
    return { ...b, from, to, total, issues, gap };
  });
  const max = Math.max(1, ...buckets.map((b) => b.total));
  const byClass = Object.fromEntries(ACTOR_CLASSES.map((c) => [c, buckets.reduce((n, b) => n + b[c], 0)]));
  const blind = buckets.some((b) => b.gap);
  // A range that reaches back before history began starts when it did.
  if (timeline.historySince && timeline.from === timeline.historySince && !range.startsWith("since")) {
    range = `${range}, since history began ${when(new Date(timeline.from), 2 * 24 * 3600_000)}`;
  }
  const said = [
    `${timeline.total} ${timeline.total === 1 ? "change" : "changes"} ${range}`,
    ...ACTOR_CLASSES.filter((c) => byClass[c]).map((c) => `${byClass[c]} ${BY_WORDS[c]}`),
    `${timeline.issues.length} ${timeline.issues.length === 1 ? "issue" : "issues"} opened`,
  ].join(", ");

  return (
    <section className="changes-chart" aria-label="Changes over time">
      <div className="changes-chart-head">
        <p className="changes-chart-total">
          <strong>
            {timeline.total} {timeline.total === 1 ? "change" : "changes"}
          </strong>{" "}
          {range}
        </p>
        <ul className="changes-chart-legend">
          {ACTOR_CLASSES.map((c) => (
            <li key={c} className={byClass[c] ? "" : "changes-chart-none"}>
              <ActorIcon cls={c} size={15} decorative />
              {CLASS_WORDS[c]} <span className="changes-chart-count">{byClass[c]}</span>
            </li>
          ))}
          <li className={timeline.issues.length ? "" : "changes-chart-none"}>
            <span className="changes-chart-key-issue" aria-hidden="true" />
            Issues opened <span className="changes-chart-count">{timeline.issues.length}</span>
          </li>
          {blind && (
            <li>
              <span className="changes-chart-key-gap" aria-hidden="true" />
              Not watching
            </li>
          )}
        </ul>
      </div>

      <div className="changes-chart-plot" role="img" aria-label={said}>
        <div className="changes-chart-bars">
          {buckets.map((b) => (
            <div key={b.from} className={`changes-chart-bar ${b.gap ? "changes-chart-gap" : ""}`} title={barTitle(b)}>
              {ACTOR_CLASSES.map(
                (c) => b[c] > 0 && <span key={c} className={`changes-chart-seg changes-chart-${c}`} style={{ height: `max(3px, ${(b[c] / max) * 100}%)` }} />,
              )}
            </div>
          ))}
        </div>
        <div className="changes-chart-issues">
          {buckets.map((b) => (
            <span key={b.from} className={b.issues.length ? "changes-chart-issue" : ""} title={b.issues.length ? issuesTitle(b) : undefined} />
          ))}
        </div>
        <div className="changes-chart-axis">
          {axisLabels(buckets).map((l) => (
            <span key={l.at} style={{ left: `${l.at}%` }} className={l.className}>
              {l.text}
            </span>
          ))}
        </div>
      </div>
    </section>
  );
}

function barTitle(b) {
  const span = `${clock(new Date(b.from))}–${clock(new Date(b.to))}`;
  if (b.gap && b.total === 0) return `${span}: Opscope wasn't watching`;
  if (b.total === 0) return `${span}: no changes`;
  const parts = ACTOR_CLASSES.filter((c) => b[c]).map((c) => `${b[c]} ${BY_WORDS[c]}`);
  return `${span}: ${b.total} ${b.total === 1 ? "change" : "changes"} (${parts.join(", ")})${b.gap ? "; Opscope wasn't watching for part of it" : ""}`;
}

function issuesTitle(b) {
  return b.issues
    .map((i) => `${clock(new Date(i.opened))} ${i.resource.kind} ${i.resource.namespace ? i.resource.namespace + "/" : ""}${i.resource.name}: ${i.message || i.type}`)
    .join("\n");
}

// axisLabels: five times along the bottom, the last "now" when the range
// runs to now.
function axisLabels(buckets) {
  if (buckets.length === 0) return [];
  const from = buckets[0].from;
  const to = buckets.at(-1).to;
  const out = [];
  for (let i = 0; i < 4; i++) {
    const t = from + ((to - from) * i) / 4;
    out.push({ at: i * 25, text: when(new Date(t), to - from), className: i === 0 ? "changes-chart-first" : "" });
  }
  const live = Date.now() - to < 5 * 60_000;
  out.push({ at: 100, text: live ? "now" : when(new Date(to), to - from), className: "changes-chart-last" });
  return out;
}

// when: "14:30" over a day or less, "Mon 14:30" over a week, "5 Dec" over more.
function when(d, span) {
  const day = 24 * 3600_000;
  if (span > 8 * day) return d.toLocaleDateString([], { day: "numeric", month: "short" });
  if (span > 1.1 * day) return `${d.toLocaleDateString([], { weekday: "short" })} ${clock(d)}`;
  return clock(d);
}

function clock(d) {
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
}
