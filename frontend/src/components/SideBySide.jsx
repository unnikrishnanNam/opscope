import "./SideBySide.css";

// SideBySide: two versions of an object as YAML, the older on the left, only
// the changed lines and a few around them; the rest folded into one line.
// On a narrow screen each changed line shows as the old above the new.
//
//   rows    from GET /history/diff: { op, left, right, leftLine, rightLine, count }
//   left    the left column's heading, e.g. "Version 3 · last known good"
//   right   the right column's heading

export default function SideBySide({ rows, left, right }) {
  if (rows.length === 0) return <p className="sbs-empty">The two versions are the same.</p>;
  return (
    <div className="sbs" role="table" aria-label={`${left} beside ${right}`}>
      <div className="sbs-row sbs-heading" role="row">
        <span role="columnheader" className="sbs-side">
          {left}
        </span>
        <span role="columnheader" className="sbs-side">
          {right}
        </span>
      </div>
      {rows.map((r, i) =>
        r.op === "skip" ? (
          <div key={i} className="sbs-row sbs-skip" role="row">
            <span role="cell" className="sbs-skip-text">
              {r.count} unchanged {r.count === 1 ? "line" : "lines"}
            </span>
          </div>
        ) : (
          <div key={i} className={`sbs-row sbs-${r.op}`} role="row">
            <Side n={r.leftLine} text={r.left} tone={r.op === "same" ? "" : "old"} />
            <Side n={r.rightLine} text={r.right} tone={r.op === "same" ? "" : "new"} />
          </div>
        ),
      )}
    </div>
  );
}

// Side: one side's line. A missing line is an empty cell. Screen readers
// hear "was" and "now" for the lines that differ: never colour alone.
function Side({ n, text, tone }) {
  if (!n) return <span role="cell" className="sbs-side sbs-none" aria-label="no line" />;
  return (
    <span role="cell" className={`sbs-side ${tone ? `sbs-${tone}` : ""}`}>
      <span className="sbs-n" aria-hidden="true">
        {n}
      </span>
      <code className="sbs-text">
        {tone && <span className="visually-hidden">{tone === "old" ? "was: " : "now: "}</span>}
        {text}
      </code>
    </span>
  );
}
