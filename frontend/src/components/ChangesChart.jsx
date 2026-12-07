import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { ACTOR_ABOUT, ACTOR_CLASSES, actorName, changeVerb, passiveVerb, stretchSummary } from "../pages/changesRequest.js";
import ActorIcon from "./ActorIcon.jsx";
import Tooltip from "./Tooltip.jsx";
import "./ChangesChart.css";

// ChangesChart: how many changes each kind of actor made over the range,
// as stacked bars, with the issues that opened in a lane under them and
// the times Opscope wasn't watching hatched. It answers "when did things
// change, and did something break after?" before the list is read.
// Pointing at a stretch (or focusing the chart and using the arrow keys)
// shows a card of what happened in it: who changed what, and what broke.
//
//   timeline  GET /changes/timeline's answer
//   range     the range's words: "in the last 24 hours"

const CLASS_WORDS = { person: "People", automation: "Automation", controller: "Controllers", unknown: "Unknown" };
const BY_WORDS = { person: "by people", automation: "by automation", controller: "by controllers", unknown: "by unknown actors" };

// Gaps in which nothing at all was seen; a kind that may have missed a
// change or two isn't drawn.
const BLIND = new Set(["opscope_stopped", "stopped", "unreachable"]);

// How many issues the hover card lists before "and N more".
const CARD_ISSUES = 3;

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
    // gapWhole: Opscope saw none of the stretch, not just a few seconds of it.
    const gapWhole = !!gap && new Date(gap.from).getTime() <= from && new Date(gap.to).getTime() >= to;
    return { ...b, from, to, total, issues, gap, gapWhole };
  });
  const max = Math.max(1, ...buckets.map((b) => b.total));
  const byClass = Object.fromEntries(ACTOR_CLASSES.map((c) => [c, buckets.reduce((n, b) => n + b[c], 0)]));
  const blind = buckets.some((b) => b.gap);
  const span = buckets.length ? buckets.at(-1).to - buckets[0].from : 0;
  // A range that reaches back before history began starts when it did.
  if (timeline.historySince && timeline.from === timeline.historySince && !range.startsWith("since")) {
    range = `${range}, since history began ${when(new Date(timeline.from), 2 * 24 * 3600_000)}`;
  }
  const said = [
    `${timeline.total} ${timeline.total === 1 ? "change" : "changes"} ${range}`,
    ...ACTOR_CLASSES.filter((c) => byClass[c]).map((c) => `${byClass[c]} ${BY_WORDS[c]}`),
    `${timeline.issues.length} ${timeline.issues.length === 1 ? "issue" : "issues"} opened`,
  ].join(", ");

  // The stretch the card is about: pointed at, tapped, or picked with
  // the arrow keys. null for none.
  const [active, setActive] = useState(null);
  const plotRef = useRef(null);
  const barsRef = useRef(null);
  const liveId = useId();
  const current = active !== null && active < buckets.length ? buckets[active] : null;

  const at = (clientX) => {
    const box = barsRef.current.getBoundingClientRect();
    const i = Math.floor(((clientX - box.left) / box.width) * buckets.length);
    return Math.min(Math.max(i, 0), buckets.length - 1);
  };
  const onKeyDown = (e) => {
    const last = buckets.length - 1;
    const moves = {
      ArrowLeft: Math.max((active ?? last + 1) - 1, 0),
      ArrowRight: Math.min((active ?? -1) + 1, last),
      Home: 0,
      End: last,
    };
    if (e.key in moves) {
      e.preventDefault();
      setActive(moves[e.key]);
    } else if (e.key === "Escape") {
      setActive(null);
    }
  };

  // A tap keeps the card up until a tap somewhere else.
  useEffect(() => {
    if (active === null) return;
    const away = (e) => !plotRef.current?.contains(e.target) && setActive(null);
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [active]);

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
            <LegendItem key={c} about={ACTOR_ABOUT[c]} none={!byClass[c]}>
              <ActorIcon cls={c} size={15} decorative />
              {CLASS_WORDS[c]} <span className="changes-chart-count">{byClass[c]}</span>
            </LegendItem>
          ))}
          <LegendItem
            about="Warning and critical issues that opened in this range, in a lane under the bars. Point at a bar to see which."
            none={!timeline.issues.length}
          >
            <span className="changes-chart-key-issue" aria-hidden="true" />
            Issues opened <span className="changes-chart-count">{timeline.issues.length}</span>
          </LegendItem>
          {blind && (
            <LegendItem about="Opscope wasn't running or couldn't reach the cluster. Changes made then show once, when it started again.">
              <span className="changes-chart-key-gap" aria-hidden="true" />
              Not watching
            </LegendItem>
          )}
        </ul>
      </div>

      <div
        ref={plotRef}
        className="changes-chart-plot"
        role="group"
        tabIndex={0}
        aria-label={`${said}. Use the arrow keys to go through it.`}
        aria-describedby={liveId}
        onKeyDown={onKeyDown}
        onBlur={() => setActive(null)}
        onPointerMove={(e) => e.pointerType === "mouse" && setActive(at(e.clientX))}
        onPointerDown={(e) => setActive(at(e.clientX))}
        onPointerLeave={(e) => e.pointerType === "mouse" && setActive(null)}
      >
        <div ref={barsRef} className="changes-chart-bars">
          {buckets.map((b, i) => (
            <div key={b.from} className={["changes-chart-bar", b.gap && "changes-chart-gap", i === active && "changes-chart-active"].filter(Boolean).join(" ")}>
              {ACTOR_CLASSES.map(
                (c) => b[c] > 0 && <span key={c} className={`changes-chart-seg changes-chart-${c}`} style={{ height: `max(3px, ${(b[c] / max) * 100}%)` }} />,
              )}
            </div>
          ))}
        </div>
        <div className="changes-chart-issues">
          {buckets.map((b, i) => (
            <span key={b.from} className={[b.issues.length && "changes-chart-issue", i === active && "changes-chart-active"].filter(Boolean).join(" ")} />
          ))}
        </div>
        <div className="changes-chart-axis">
          {axisLabels(buckets).map((l) => (
            <span key={l.at} style={{ left: `${l.at}%` }} className={l.className}>
              {l.text}
            </span>
          ))}
        </div>
        {current && <StretchCard b={current} index={active} count={buckets.length} span={span} step={step} plotRef={plotRef} />}
        <p id={liveId} className="visually-hidden" aria-live="polite">
          {current ? `${stretchLabel(current, span, step)}: ${stretchSummary(current)}` : ""}
        </p>
      </div>
    </section>
  );
}

// LegendItem: a legend entry that says what it means on hover and on
// keyboard focus; screen readers get the same words with the entry.
function LegendItem({ about, none, children }) {
  return (
    <li className={none ? "changes-chart-none" : ""}>
      <Tooltip label={about}>
        <span className="changes-chart-key" tabIndex={0}>
          {children}
          <span className="visually-hidden">: {about}</span>
        </span>
      </Tooltip>
    </li>
  );
}

// StretchCard: what happened in one stretch of the chart. It sits under
// the plot, below the bar it's about, kept inside the chart sideways. The
// screen reader's words for it are in the chart's live region.
function StretchCard({ b, index, count, span, step, plotRef }) {
  const ref = useRef(null);
  const [left, setLeft] = useState(null);
  useLayoutEffect(() => {
    const plot = plotRef.current?.getBoundingClientRect();
    const card = ref.current?.getBoundingClientRect();
    if (!plot || !card) return;
    const centre = ((index + 0.5) / count) * plot.width;
    setLeft(Math.min(Math.max(centre - card.width / 2, 0), Math.max(plot.width - card.width, 0)));
  }, [index, count, plotRef, b]);

  const top = b.top ?? [];
  const unnamed = b.total - top.length;
  return (
    <div ref={ref} className="changes-chart-card" aria-hidden="true" style={left === null ? { visibility: "hidden" } : { left }}>
      <p className="changes-chart-card-when">{stretchLabel(b, span, step)}</p>
      {b.total > 0 ? (
        <p className="changes-chart-card-counts">
          <strong>
            {b.total} {b.total === 1 ? "change" : "changes"}
          </strong>
          {ACTOR_CLASSES.filter((c) => b[c]).map((c) => (
            <span key={c} className="changes-chart-card-count">
              <ActorIcon cls={c} size={13} decorative />
              {b[c]} {BY_WORDS[c]}
            </span>
          ))}
        </p>
      ) : (
        <p className="changes-chart-card-quiet">
          {b.gapWhole ? "Opscope wasn't watching." : b.gap ? "No changes; Opscope wasn't watching for part of it." : "No changes."}
        </p>
      )}

      {top.length > 0 && (
        <ul className="changes-chart-card-list">
          {top.map((c) => (
            <li key={c.id}>
              <ActorIcon cls={c.actor?.class} size={13} decorative />
              <span className="changes-chart-card-what">
                <Sentence row={c} />
              </span>
              <span className="changes-chart-card-time">{clock(new Date(c.seen))}</span>
            </li>
          ))}
        </ul>
      )}
      {top.length > 0 && unnamed > 0 && (
        <p className="changes-chart-card-more">
          and {unnamed} more {unnamed === 1 ? "change" : "changes"}
        </p>
      )}

      {b.issues.length > 0 && (
        <>
          <p className="changes-chart-card-title">
            {b.issues.length} {b.issues.length === 1 ? "issue" : "issues"} opened
          </p>
          <ul className="changes-chart-card-list">
            {b.issues.slice(0, CARD_ISSUES).map((i) => (
              <li key={i.signal + i.opened} className="changes-chart-card-issue">
                <span className={`changes-chart-card-dot changes-chart-card-dot-${i.severity}`} />
                <span className="changes-chart-card-what">
                  {i.resource.kind} <span className="changes-chart-card-name">{i.resource.name}</span>
                  {i.message && <span className="changes-chart-card-message">{i.message}</span>}
                </span>
                <span className="changes-chart-card-time">{clock(new Date(i.opened))}</span>
              </li>
            ))}
          </ul>
          {b.issues.length > CARD_ISSUES && <p className="changes-chart-card-more">and {b.issues.length - CARD_ISSUES} more</p>}
        </>
      )}

      {b.gap && b.total > 0 && (
        <p className="changes-chart-card-gap">
          Opscope wasn't watching from {clock(new Date(b.gap.from))} to {clock(new Date(b.gap.to))}: changes made then show when it started again.
        </p>
      )}
    </div>
  );
}

// Sentence: a change as the list says it, short: "kubectl-set changed the
// image of Deployment web", "Job certgen was deleted".
function Sentence({ row }) {
  const who = actorName(row.actor);
  const r = row.resource;
  const object = (
    <>
      {r.kind} <span className="changes-chart-card-name">{r.name}</span>
    </>
  );
  return who ? (
    <>
      <strong>{who}</strong> {changeVerb(row)} {object}
    </>
  ) : (
    <>
      {object} {passiveVerb(row)}
    </>
  );
}

// stretchLabel: "14:30–15:00" over a day, "Sun 5 Dec 14:30–15:00" over
// more, "Sun 5 Dec" for a day's stretch.
function stretchLabel(b, span, step) {
  const from = new Date(b.from);
  const day = from.toLocaleDateString([], { weekday: "short", day: "numeric", month: "short" });
  if (step >= 24 * 3600_000) return day;
  const times = `${clock(from)}–${clock(new Date(b.to))}`;
  return span > 1.1 * 24 * 3600_000 ? `${day} ${times}` : times;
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
