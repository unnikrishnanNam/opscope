import { useLayoutEffect, useRef, useState } from "react";
import { ACTOR_CLASSES } from "../pages/changesRequest.js";
import { SCRUB_RANGES, healthAt, momentText, momentsOf, nextMoment, pairText, previousMoment, rangeCovers, snap, stepsOf } from "../pages/scrubberRequest.js";
import Button from "./Button.jsx";
import { FlagIcon } from "./icons.jsx";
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
//   onChange   called with a moment, or null for now, and how it got there:
//              "scrub" (dragged, or stepped with the keys) or "jump" (Back
//              to now, a bookmark's flag), so the page can keep a history
//              entry for a jump and not for every step
//   range      one of SCRUB_RANGES' values, and onRange to pick another
//   subject    what the map is of, for the slider's name: "shop"
//   handleId   the handle's id, so a command can focus it
//   bookmarks  flags above the bar, each a button that goes to its moment:
//              [{ id, name, ms }] (bookmarksFor)
//   footer     what goes under the bar: the page's bookmark and export tools
//   compareFrom  comparing: the earlier moment (null: not comparing), and
//              onCompare to move it or stop (null), with how as onChange's;
//              without onCompare there's
//              no Compare button (only a namespace's map can compare)
//
// The handle snaps to moments when something changed (a change, a health
// transition, a gap's edge): between two of them the map is the same. A
// burst of them, one command's or one rollout's, is one step, at its end.
// The arrow keys step from one to the next; with Shift, a bucket at a time.

const BLIND = new Set(["opscope_stopped", "stopped", "unreachable"]);

export default function Scrubber({
  timeline,
  at,
  onChange,
  range,
  onRange,
  subject,
  handleId,
  compareFrom = null,
  onCompare,
  bookmarks = [],
  footer,
}) {
  const trackRef = useRef(null);
  const dragging = useRef(null); // "at" or "from" while a handle is dragged
  // The track's width, to keep two handles apart on screen.
  const [trackWidth, setTrackWidth] = useState(0);
  useLayoutEffect(() => {
    const el = trackRef.current;
    if (!el) return undefined;
    const measure = () => setTrackWidth(el.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  const to = Date.parse(timeline.to);
  const step = timeline.step * 1000;
  // The bar spans the buckets, which start on a round time; the moments
  // that can be shown start at the range's start, or later, once history
  // was whole (completeSince).
  const barFrom = timeline.buckets.length ? Date.parse(timeline.buckets[0].from) : Date.parse(timeline.from);
  const barTo = Math.max(to, timeline.buckets.length ? Date.parse(timeline.buckets.at(-1).from) + step : to);
  const span = Math.max(barTo - barFrom, 1);
  const from = Math.max(Date.parse(timeline.from), timeline.completeSince ? Date.parse(timeline.completeSince) : 0);
  // What the handle steps and snaps to: each burst of changes once it's
  // all in (stepsOf), not each millisecond of it.
  const moments = stepsOf(momentsOf(timeline).filter((m) => m >= from));
  const pos = (ms) => Math.min(100, Math.max(0, ((ms - barFrom) / span) * 100));
  const comparing = compareFrom !== null;

  const buckets = timeline.buckets.map((b, i) => {
    const start = Date.parse(b.from);
    const total = ACTOR_CLASSES.reduce((n, c) => n + b[c], 0);
    return { ...b, start, total, health: timeline.health?.[i] };
  });
  const max = Math.max(1, ...buckets.map((b) => b.total));
  const gaps = (timeline.gaps ?? []).filter((g) => BLIND.has(g.reason));

  // The later handle ("at") can go anywhere after the earlier one, now
  // included; the earlier one ("from") anywhere before the later one.
  const later = at ?? to;
  const goAt = (ms, how = "scrub") => {
    if (ms === undefined) return;
    const next = ms === null || ms >= to ? null : ms;
    if (comparing && (next ?? to) <= compareFrom) return;
    onChange(next, how);
  };
  const goFrom = (ms) => {
    if (ms === undefined || ms === null || ms >= later) return;
    onCompare(Math.max(ms, from), "scrub");
  };
  const timeAt = (clientX) => {
    const box = trackRef.current.getBoundingClientRect();
    const t = barFrom + ((clientX - box.left - 7) / (box.width - 14)) * span;
    if (t >= to - span / 200) return null; // the right end is now
    return snap(Math.max(t, from), moments, from);
  };
  // centreOf is where a handle is on screen.
  const centreOf = (id) => {
    const box = document.getElementById(id)?.getBoundingClientRect();
    return box ? box.left + box.width / 2 : Infinity;
  };
  const onPointerDown = (e) => {
    if (e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    const t = timeAt(e.clientX);
    // Comparing, the handle nearer the pointer on screen moves: two close
    // in time are drawn apart, so it's where they're drawn that counts.
    const atX = centreOf(handleId);
    const fromX = comparing ? centreOf(`${handleId}-from`) : Infinity;
    const which = Math.abs(e.clientX - fromX) < Math.abs(e.clientX - atX) ? "from" : "at";
    dragging.current = which;
    document.getElementById(which === "from" ? `${handleId}-from` : handleId)?.focus({ preventScroll: true });
    // Pressing on a handle picks it up without moving it.
    if (Math.abs(e.clientX - (which === "from" ? fromX : atX)) > 8) (which === "from" ? goFrom : goAt)(t);
  };
  const onPointerMove = (e) => {
    if (!dragging.current) return;
    const t = timeAt(e.clientX);
    if (dragging.current === "from") {
      if (t !== compareFrom) goFrom(t);
    } else if (t !== at) goAt(t);
  };
  const onPointerUp = () => {
    dragging.current = null;
  };
  // keys moves a handle that shows value (null: now) by the arrow keys,
  // Home and End, and hands where to to go.
  const keys = (value, go, canBeNow) => (e) => {
    const shown = value ?? to;
    let next;
    switch (e.key) {
      case "ArrowLeft":
      case "ArrowDown":
        next = e.shiftKey ? Math.max(from, shown - step) : previousMoment(value, moments, from);
        break;
      case "ArrowRight":
      case "ArrowUp":
        next = e.shiftKey ? (value === null ? undefined : shown + step) : nextMoment(value, moments);
        if (next === null && !canBeNow) next = undefined;
        break;
      case "Home":
        next = from;
        break;
      case "End":
        next = canBeNow ? null : undefined;
        break;
      default:
        return;
    }
    e.preventDefault();
    go(next);
  };
  const startComparing = () => {
    const earlier = previousMoment(at, moments, from) ?? Math.max(from, later - step);
    if (earlier < later) onCompare(earlier, "jump");
    setTimeout(() => document.getElementById(`${handleId}-from`)?.focus(), 0);
  };

  // Two compared moments closer than a knob's width apart on screen (a
  // change before and after) are drawn apart, the earlier to the left, so
  // both can be seen and picked up. At the bar's end, only the earlier
  // moves.
  const KNOB = 18;
  const apart = comparing && trackWidth ? ((pos(later) - pos(compareFrom)) / 100) * (trackWidth - 14) : Infinity;
  const nudge = apart < KNOB ? KNOB - apart : 0;
  const atEnd = pos(later) > 99;
  const fromOffset = atEnd ? -nudge : -nudge / 2;
  const atOffset = atEnd ? 0 : nudge / 2;
  const health = healthAt(timeline, at);
  // The oldest moment shown, which the range must reach back to.
  const earliest = [at, compareFrom].some((m) => m !== null) ? Math.min(...[at, compareFrom].filter((m) => m !== null)) : null;
  const valueText = `${comparing ? "Later: " : ""}${at === null ? "Now" : momentText(at)}${healthWords(health)}`;
  const fromText = comparing ? `Earlier: ${momentText(compareFrom)}${healthWords(healthAt(timeline, compareFrom))}` : "";

  return (
    <section className="scrubber" aria-label="History">
      <div className="scrubber-head">
        <span className="scrubber-title">History</span>
        <SegmentedControl
          label="How much history the bar shows"
          size="sm"
          value={range}
          onChange={onRange}
          options={SCRUB_RANGES.map((r) => {
            // A range that doesn't reach back to the moment shown can't
            // show it: it's offered once the moment is back to now.
            const short = !rangeCovers(r.value, earliest);
            return {
              value: r.value,
              disabled: short,
              // Short on screen; in words for a screen reader.
              label: (
                <>
                  <span aria-hidden="true">{r.label}</span>
                  <span className="visually-hidden">
                    {r.about}
                    {short && ", too short for the moment shown"}
                  </span>
                </>
              ),
            };
          })}
        />
        <span className="scrubber-when" aria-hidden="true">
          {comparing ? pairText(compareFrom, at) : at === null ? "Now" : momentText(at)}
        </span>
        {onCompare &&
          (comparing ? (
            <Button size="sm" onClick={() => onCompare(null, "jump")}>
              Stop comparing
            </Button>
          ) : (
            <Button size="sm" onClick={startComparing}>
              Compare
            </Button>
          ))}
        {at !== null && !comparing && (
          <Button size="sm" onClick={() => onChange(null, "jump")}>
            Back to now
          </Button>
        )}
      </div>

      {bookmarks.some((b) => b.ms >= from && b.ms <= to) && (
        <ul className="scrubber-flags" aria-label="Bookmarks">
          {bookmarks
            .filter((b) => b.ms >= from && b.ms <= to)
            .map((b) => (
              <li key={b.id} style={{ left: inside(pos(b.ms), 0) }}>
                <button
                  type="button"
                  className={`scrubber-flag${b.ms === at ? " scrubber-flag-here" : ""}`}
                  title={`${b.name}: ${momentText(b.ms)}`}
                  onClick={() => goAt(b.ms, "jump")}
                >
                  <FlagIcon size={12} />
                  <span className="visually-hidden">
                    Go to bookmark {b.name}, {momentText(b.ms)}
                  </span>
                </button>
              </li>
            ))}
        </ul>
      )}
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
        {comparing && (
          <span
            className="scrubber-between"
            style={{ left: inside(pos(compareFrom), 7), width: inside(pos(later) - pos(compareFrom), 0) }}
            aria-hidden="true"
          />
        )}
        {comparing && (
          <div
            id={`${handleId}-from`}
            className="scrubber-handle scrubber-handle-from"
            style={{ left: inside(pos(compareFrom), fromOffset) }}
            role="slider"
            tabIndex={0}
            aria-label={subject ? `Earlier moment the map of ${subject} is compared from` : "Earlier moment compared from"}
            aria-valuemin={from}
            aria-valuemax={later}
            aria-valuenow={compareFrom}
            aria-valuetext={fromText}
            aria-keyshortcuts="ArrowLeft ArrowRight Shift+ArrowLeft Shift+ArrowRight Home"
            onKeyDown={keys(compareFrom, goFrom, false)}
          />
        )}
        <div
          id={handleId}
          className={`scrubber-handle${at === null && !comparing ? " scrubber-handle-now" : ""}`}
          style={{ left: inside(pos(at ?? to), comparing ? atOffset : 0) }}
          role="slider"
          tabIndex={0}
          aria-label={
            comparing
              ? subject
                ? `Later moment the map of ${subject} is compared to`
                : "Later moment compared to"
              : subject
                ? `Moment the map of ${subject} shows`
                : "Moment the map shows"
          }
          aria-valuemin={comparing ? compareFrom : from}
          aria-valuemax={to}
          aria-valuenow={at ?? to}
          aria-valuetext={valueText}
          aria-keyshortcuts="ArrowLeft ArrowRight Shift+ArrowLeft Shift+ArrowRight Home End"
          onKeyDown={keys(at, goAt, true)}
        />
      </div>

      <div className="scrubber-axis" aria-hidden="true">
        <span>{axisWhen(barFrom, span)}</span>
        <span>{axisWhen(barFrom + span / 2, span)}</span>
        <span>now</span>
      </div>
      {footer}
      <p className="scrubber-hint">
        {comparing
          ? "Drag either handle, or use ← and → on it: the map shows what's different from the earlier moment to the later one."
          : "Drag, or use ← and → to step from one change to the next; Shift moves further. End comes back to now."}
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
