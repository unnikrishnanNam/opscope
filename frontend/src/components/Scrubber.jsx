import { useRef } from "react";
import { ACTOR_CLASSES } from "../pages/changesRequest.js";
import { SCRUB_RANGES, healthAt, momentText, momentsOf, nextMoment, previousMoment, snap } from "../pages/scrubberRequest.js";
import Button from "./Button.jsx";
import { SegmentedControl } from "./Toggle.jsx";
import "./Scrubber.css";

// Scrubber: the time machine's time bar (docs/design/time-machine.md, M4).
// Changes coloured by who made them, a health strip that turns red while
// something is failing and amber while something is degraded, and the
// times Opscope wasn't watching, hatched. The handle is the moment the map
// shows; at the right end, now.
//
//   timeline   GET /changes/timeline?health=1's answer
//   at         the moment shown, in milliseconds; null is now
//   onChange   called with a moment, or null for now
//   range      one of SCRUB_RANGES' values, and onRange to pick another
//   subject    what the map is of, for the slider's name: "shop"
//   handleId   the handle's id, so a command can focus it
//
// The handle snaps to moments when something changed (a change, a health
// transition, a gap's edge): between two of them the map is the same.
// The arrow keys step from one to the next; with Shift, a bucket at a time.

const BLIND = new Set(["opscope_stopped", "stopped", "unreachable"]);

export default function Scrubber({ timeline, at, onChange, range, onRange, subject, handleId }) {
  const trackRef = useRef(null);
  const dragging = useRef(false);
  const to = Date.parse(timeline.to);
  const step = timeline.step * 1000;
  // The bar spans the buckets, which start on a round time; the moments
  // that can be shown start at the range's start, or later, once history
  // was whole (completeSince).
  const barFrom = timeline.buckets.length ? Date.parse(timeline.buckets[0].from) : Date.parse(timeline.from);
  const barTo = Math.max(to, timeline.buckets.length ? Date.parse(timeline.buckets.at(-1).from) + step : to);
  const span = Math.max(barTo - barFrom, 1);
  const from = Math.max(Date.parse(timeline.from), timeline.completeSince ? Date.parse(timeline.completeSince) : 0);
  const moments = momentsOf(timeline).filter((m) => m >= from);
  const pos = (ms) => Math.min(100, Math.max(0, ((ms - barFrom) / span) * 100));

  const buckets = timeline.buckets.map((b, i) => {
    const start = Date.parse(b.from);
    const total = ACTOR_CLASSES.reduce((n, c) => n + b[c], 0);
    return { ...b, start, total, health: timeline.health?.[i] };
  });
  const max = Math.max(1, ...buckets.map((b) => b.total));
  const gaps = (timeline.gaps ?? []).filter((g) => BLIND.has(g.reason));

  const go = (ms) => {
    if (ms === undefined) return;
    onChange(ms === null || ms >= to ? null : ms);
  };
  const timeAt = (clientX) => {
    const box = trackRef.current.getBoundingClientRect();
    const t = barFrom + ((clientX - box.left - 7) / (box.width - 14)) * span;
    if (t >= to - span / 200) return null; // the right end is now
    return snap(Math.max(t, from), moments, from);
  };
  const onPointerDown = (e) => {
    if (e.button !== 0) return;
    dragging.current = true;
    e.currentTarget.setPointerCapture(e.pointerId);
    document.getElementById(handleId)?.focus({ preventScroll: true });
    go(timeAt(e.clientX));
  };
  const onPointerMove = (e) => {
    if (!dragging.current) return;
    const t = timeAt(e.clientX);
    if (t !== at) go(t);
  };
  const onPointerUp = () => {
    dragging.current = false;
  };
  const onKeyDown = (e) => {
    const shown = at ?? to;
    let next;
    switch (e.key) {
      case "ArrowLeft":
      case "ArrowDown":
        next = e.shiftKey ? Math.max(from, shown - step) : previousMoment(at, moments, from);
        break;
      case "ArrowRight":
      case "ArrowUp":
        next = e.shiftKey ? (at === null ? undefined : shown + step) : nextMoment(at, moments);
        break;
      case "Home":
        next = from;
        break;
      case "End":
        next = null;
        break;
      default:
        return;
    }
    e.preventDefault();
    go(next);
  };

  const health = at === null ? timeline.health?.at(-1) : healthAt(timeline, at);
  const valueText = `${at === null ? "Now" : momentText(at)}${healthWords(health)}`;

  return (
    <section className="scrubber" aria-label="History">
      <div className="scrubber-head">
        <span className="scrubber-title">History</span>
        <SegmentedControl
          label="How much history the bar shows"
          size="sm"
          value={range}
          onChange={onRange}
          options={SCRUB_RANGES.map((r) => ({
            value: r.value,
            // Short on screen; in words for a screen reader.
            label: (
              <>
                <span aria-hidden="true">{r.label}</span>
                <span className="visually-hidden">{r.about}</span>
              </>
            ),
          }))}
        />
        <span className="scrubber-when" aria-hidden="true">
          {at === null ? "Now" : momentText(at)}
        </span>
        {at !== null && (
          <Button size="sm" onClick={() => onChange(null)}>
            Back to now
          </Button>
        )}
      </div>

      <div
        ref={trackRef}
        className="scrubber-track"
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={onPointerUp}
      >
        <div className="scrubber-bars" aria-hidden="true">
          {buckets.map((b) => (
            <div key={b.from} className="scrubber-bar">
              {ACTOR_CLASSES.map(
                (c) => b[c] > 0 && <span key={c} className={`scrubber-seg scrubber-${c}`} style={{ height: `max(2px, ${(b[c] / max) * 100}%)` }} />,
              )}
            </div>
          ))}
        </div>
        <div className="scrubber-health" aria-hidden="true">
          {buckets.map((b) => (
            <span
              key={b.from}
              className={b.health?.failing ? "scrubber-failing" : b.health?.degraded ? "scrubber-degraded" : undefined}
            />
          ))}
        </div>
        {from > barFrom && (
          <span className="scrubber-before" style={{ left: inside(0, 7), width: inside(pos(from), 0) }} aria-hidden="true" />
        )}
        {gaps.map((g) => {
          const left = pos(Date.parse(g.from));
          const width = pos(Date.parse(g.to)) - left;
          return (
            width > 0 && (
              <span key={g.from + g.reason} className="scrubber-gap" style={{ left: inside(left, 7), width: inside(width, 0) }} aria-hidden="true" />
            )
          );
        })}
        <div
          id={handleId}
          className={`scrubber-handle${at === null ? " scrubber-handle-now" : ""}`}
          style={{ left: inside(pos(at ?? to), 0) }}
          role="slider"
          tabIndex={0}
          aria-label={subject ? `Moment the map of ${subject} shows` : "Moment the map shows"}
          aria-valuemin={from}
          aria-valuemax={to}
          aria-valuenow={at ?? to}
          aria-valuetext={valueText}
          aria-keyshortcuts="ArrowLeft ArrowRight Shift+ArrowLeft Shift+ArrowRight Home End"
          onKeyDown={onKeyDown}
        />
      </div>

      <div className="scrubber-axis" aria-hidden="true">
        <span>{axisWhen(barFrom, span)}</span>
        <span>{axisWhen(barFrom + span / 2, span)}</span>
        <span>now</span>
      </div>
      <p className="scrubber-hint">
        Drag, or use ← and → to step from one change to the next; Shift moves further. End comes back to now.
      </p>
    </section>
  );
}

// inside is a position along the track's inside (it has 7px of padding
// each side, room for the handle's knob), plus offset pixels: the handle,
// 14px wide, is centred on it with an offset of 0.
function inside(percent, offset) {
  return `calc(${offset}px + (100% - 14px) * ${percent / 100})`;
}

function healthWords(h) {
  if (!h || (!h.failing && !h.degraded)) return "";
  const parts = [];
  if (h.failing) parts.push(`${h.failing} failing`);
  if (h.degraded) parts.push(`${h.degraded} degraded`);
  return `; ${parts.join(", ")}`;
}

function axisWhen(ms, span) {
  const d = new Date(ms);
  if (span > 8 * 24 * 3600_000) return d.toLocaleDateString([], { day: "numeric", month: "short" });
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false });
  return span > 1.1 * 24 * 3600_000 ? `${d.toLocaleDateString([], { weekday: "short" })} ${time}` : time;
}
