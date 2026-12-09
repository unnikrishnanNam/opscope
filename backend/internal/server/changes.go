package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"opscope/internal/changes"
	"opscope/internal/clusters"
	"opscope/internal/collector"
	"opscope/internal/store"
)

// changesAnswer is what GET /changes returns.
type changesAnswer struct {
	// Stored says there's a history store to read; Recording, that the
	// ledger records this cluster's changes now. Reason says why not.
	Stored    bool   `json:"stored"`
	Recording bool   `json:"recording"`
	Reason    string `json:"reason,omitempty"`
	// HistorySince is when this cluster's history began.
	HistorySince time.Time `json:"historySince,omitzero"`
	// Partial lists the kinds whose changes aren't recorded: the cache
	// can't hold them (forbidden, or read per namespace).
	Partial []changesPartial `json:"partial"`
	Rows    []changeRow      `json:"rows"`
	// Gaps are the times in this page's span when Opscope wasn't watching,
	// or missed changes.
	Gaps []store.Gap `json:"gaps"`
	Next string      `json:"next,omitempty"`
}

type changesPartial struct {
	Resource string `json:"resource"`
	Reason   string `json:"reason"`
}

// changeRow is one row: a change, with what it caused grouped under it.
type changeRow struct {
	store.Change
	// Children are the changes to the workload's ReplicaSets and pods (and
	// what its containers started with) after this change, up to the
	// workload's next change: a rollout is one row, not thirty.
	Children     []store.Change `json:"children,omitempty"`
	MoreChildren bool           `json:"moreChildren,omitempty"`
	// After is how the object's health got worse soon after this change,
	// before its next one: what the change may have caused.
	After *afterChange `json:"after,omitempty"`
}

// afterChange is an object's health getting worse after one of its
// changes, with the signal that made it so.
type afterChange struct {
	To     string       `json:"to"` // degraded or failing
	At     time.Time    `json:"at"`
	Signal *afterSignal `json:"signal,omitempty"`
}

type afterSignal struct {
	ID       string    `json:"id"`
	Type     string    `json:"type"`
	Severity string    `json:"severity"`
	Message  string    `json:"message,omitempty"`
	Resource store.Ref `json:"resource"`
	Resolved time.Time `json:"resolved,omitzero"`
}

// Grouping: how long after a workload's change its ReplicaSets' and pods'
// changes count as caused by it, at most, and how many are listed.
const (
	groupWindow  = 15 * time.Minute
	groupBefore  = 2 * time.Second // a ReplicaSet can be seen a moment before its Deployment's change is
	maxChildren  = 100
	maxPageLimit = 200
)

// kinds whose changes have others grouped under them.
var parents = []string{"deployments", "statefulsets", "daemonsets", "cronjobs", "jobs"}

// GET /api/clusters/{id}/changes?namespace=&kind=&actor=&risk=&op=&since=&until=&pods=&q=&limit=&cursor=
//
// The Change log, newest first, a page at a time: each change with what it
// caused grouped under it, and the gaps in the page's span. kind, actor,
// risk and op take several, comma-separated; since and until are RFC 3339
// times, or a span back from now ("1h", "7d"); pods=true lists the changes
// to objects others control (pods, ReplicaSets, a CronJob's Jobs) as rows
// too, rather than only under the change that caused them. q picks changes
// whose object, summary or actor contains it. A row whose object's health
// got worse soon after says so (After).
func listChanges(manager *clusters.Manager, live *collector.Set, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		q := r.URL.Query()
		out := changesAnswer{Partial: []changesPartial{}, Rows: []changeRow{}, Gaps: []store.Gap{}}
		out.Stored, out.Recording, out.Reason = historyState(r, cfg, live, cluster.ID)
		out.Partial = unrecorded(live, cluster.ID)
		if !out.Stored {
			writeJSON(w, http.StatusOK, out)
			return
		}
		cq, err := changeQuery(cluster.ID, q)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		cq.Cursor = q.Get("cursor")
		if n, ok := limitOf(q.Get("limit")); ok {
			cq.Limit = n
		}
		ctx := r.Context()
		if rec, err := cfg.History.Cluster(ctx, cluster.ID); err == nil {
			out.HistorySince = rec.Since
		}
		page, err := cfg.History.Changes(ctx, cq)
		if errors.Is(err, store.ErrBadCursor) {
			writeError(w, http.StatusBadRequest, "that cursor isn't one this list gave out")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		out.Next = page.Next
		out.Rows, err = grouped(r, cfg.History, cluster.ID, page.Items)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		// The gaps in this page's span: from its oldest change (or the start
		// of the range, on the last page) to its newest (or now, on the
		// first).
		from, to := cq.Since, cq.Until
		if out.Next != "" && len(page.Items) > 0 {
			from = page.Items[len(page.Items)-1].Seen
		}
		if cq.Cursor != "" && len(page.Items) > 0 {
			to = page.Items[0].Seen
		}
		if gaps, err := cfg.History.Gaps(ctx, cluster.ID, from, to); err == nil {
			out.Gaps = gaps
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// changeQuery reads the filters /changes and /changes/timeline share.
func changeQuery(cluster string, q url.Values) (store.ChangeQuery, error) {
	cq := store.ChangeQuery{
		Cluster:   cluster,
		Namespace: q.Get("namespace"),
		Resources: list(q.Get("kind")),
		Actors:    list(q.Get("actor")),
		Risk:      list(q.Get("risk")),
		Ops:       list(q.Get("op")),
		NoOwned:   q.Get("pods") != "true",
		Text:      strings.TrimSpace(q.Get("q")),
	}
	var err error
	if cq.Since, err = optionalTime(q.Get("since")); err != nil {
		return cq, errors.New("since must be an RFC 3339 time, or a span like 1h or 7d")
	}
	if cq.Until, err = optionalTime(q.Get("until")); err != nil {
		return cq, errors.New("until must be an RFC 3339 time, or a span like 1h or 7d")
	}
	return cq, nil
}

// grouped makes rows of a page of changes: a workload's change gets the
// changes to its ReplicaSets and pods that followed it, until its next
// change or groupWindow, and those aren't rows of their own.
func grouped(r *http.Request, s store.Store, cluster string, items []store.Change) ([]changeRow, error) {
	grouped := map[string]bool{} // change IDs shown under a parent
	rows := make([]changeRow, 0, len(items))
	for _, c := range items {
		row := changeRow{Change: c}
		parent := slices.Contains(parents, c.Resource.Resource) && c.Op != store.OpEffective
		after := c.Op == store.OpUpdated || c.Op == store.OpCreated
		if !parent && !after {
			rows = append(rows, row)
			continue
		}
		since, until, err := window(r.Context(), s, cluster, c)
		if err != nil {
			return nil, err
		}
		if parent {
			page, err := s.Changes(r.Context(), store.ChangeQuery{Cluster: cluster, Owner: c.Resource.UID,
				Since: since, Until: until, Limit: maxChildren})
			if err != nil {
				return nil, err
			}
			for _, child := range page.Items {
				// Oldest first under the parent: the order a rollout happens in.
				row.Children = append([]store.Change{child}, row.Children...)
				grouped[child.ID] = true
			}
			row.MoreChildren = page.Next != ""
		}
		if after {
			if row.After, err = worseAfter(r.Context(), s, cluster, c.Resource.UID, c.Seen, until); err != nil {
				return nil, err
			}
		}
		rows = append(rows, row)
	}
	return slices.DeleteFunc(rows, func(row changeRow) bool { return grouped[row.ID] }), nil
}

// window is the stretch a change's children and health are read from:
// up to the object's next change or groupWindow, and back groupBefore,
// but not into the window of the change before. Each child belongs to
// one row: a Job's "deletion started" and "deleted" come milliseconds
// apart, and its pods' changes would otherwise be under both. The
// neighbours are read from the store, not the page: they may be on
// another page, or left out by a filter.
func window(ctx context.Context, s store.Store, cluster string, c store.Change) (since, until time.Time, err error) {
	ms := time.Millisecond // since and until are inclusive
	until = c.Seen.Add(groupWindow)
	later, err := s.Changes(ctx, store.ChangeQuery{Cluster: cluster, UID: c.Resource.UID,
		Since: c.Seen.Add(ms), Until: until, Limit: store.MaxLimit})
	if err != nil {
		return since, until, err
	}
	if n := len(later.Items); n > 0 { // newest first: the last is the next
		until = later.Items[n-1].Seen.Add(-ms)
	}
	since = c.Seen.Add(-groupBefore)
	before, err := s.Changes(ctx, store.ChangeQuery{Cluster: cluster, UID: c.Resource.UID,
		Since: since.Add(-groupWindow), Until: c.Seen.Add(-ms), Limit: 1})
	if err != nil {
		return since, until, err
	}
	if len(before.Items) == 1 {
		// The change before's window ends at this one, or groupWindow
		// after it, whichever is first.
		end := before.Items[0].Seen.Add(groupWindow)
		if end.After(c.Seen.Add(-ms)) {
			end = c.Seen.Add(-ms)
		}
		if !end.Before(since) {
			since = end.Add(ms)
		}
	}
	return since, until, nil
}

// worseAfter is the first time an object's health got worse in (from,
// until], with the signal that made it so; nil if it didn't.
func worseAfter(ctx context.Context, s store.Store, cluster, uid string, from, until time.Time) (*afterChange, error) {
	ts, err := s.Transitions(ctx, store.TransitionQuery{Cluster: cluster, UID: uid, Since: from, Until: until, Limit: 50})
	if err != nil {
		return nil, err
	}
	rank := map[string]int{"healthy": 0, "unknown": 0, "degraded": 1, "failing": 2}
	for _, t := range ts {
		if rank[t.To] <= rank[t.From] || rank[t.To] == 0 {
			continue
		}
		after := &afterChange{To: t.To, At: t.At}
		for _, id := range t.Signals {
			occ, err := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: cluster, Signal: id, Limit: 1})
			if err != nil {
				return nil, err
			}
			if len(occ) == 0 {
				continue
			}
			o := occ[0]
			sig := &afterSignal{ID: o.Signal, Type: o.Type, Severity: o.Severity, Message: o.Message, Resource: o.Resource, Resolved: o.Resolved}
			// The worst signal names it: a critical one over a warning.
			if after.Signal == nil || (sig.Severity == "critical" && after.Signal.Severity != "critical") {
				after.Signal = sig
			}
		}
		return after, nil
	}
	return nil, nil
}

// timelineAnswer is what GET /changes/timeline returns: how many changes
// each kind of actor made in each stretch of the range, and the issues
// that opened and the gaps in it.
type timelineAnswer struct {
	Stored bool `json:"stored"`
	// From is the range's start, or when history began if that's later.
	From         time.Time        `json:"from"`
	HistorySince time.Time        `json:"historySince,omitzero"`
	To           time.Time        `json:"to"`
	Step         int64            `json:"step"` // a bucket's length, in seconds
	Buckets      []timelineBucket `json:"buckets"`
	Total        int              `json:"total"`
	Issues       []timelineIssue  `json:"issues"`
	Gaps         []store.Gap      `json:"gaps"`
	// Health is the health strip, with ?health=1: for each bucket, the most
	// objects failing and degraded at once (docs/design/time-machine.md).
	Health []changes.HealthCount `json:"health,omitempty"`
	// HealthSteps, with ?health=1, is the same moment by moment: the
	// health at the range's start, then each time it changed. The words for
	// a moment are read from it, since a bucket is its stretch's worst.
	HealthSteps []changes.HealthStep `json:"healthSteps,omitempty"`
	// Moments, with ?health=1, are the times something in the namespace
	// changed: changes, health transitions, the ends of gaps. The
	// time machine's scrubber snaps to them. MomentsCut says there were
	// more than changes.MaxMoments and only the newest are listed.
	Moments    []time.Time `json:"moments,omitempty"`
	MomentsCut bool        `json:"momentsCut,omitempty"`
	// CompleteSince, with ?health=1, is the oldest moment the time machine
	// can rebuild: once history's first lists were all recorded, and no
	// older than retention keeps whole.
	CompleteSince time.Time `json:"completeSince,omitzero"`
}

type timelineBucket struct {
	From       time.Time `json:"from"`
	Person     int       `json:"person"`
	Automation int       `json:"automation"`
	Controller int       `json:"controller"`
	Unknown    int       `json:"unknown"`
	// Top is up to topPerBucket of its changes, for the chart's hover card:
	// people's and tools' first, then the newest. Empty when the stretch
	// is older than the newest maxTop changes of the range.
	Top []store.Change `json:"top,omitempty"`
}

// The changes a timeline answer names: so many a bucket, from the newest
// so many of the range.
const (
	topPerBucket = 3
	maxTop       = 1000
)

// topRank orders a bucket's changes for its hover card: why something
// happened (a person, a tool) before a controller following it.
var topRank = map[string]int{"person": 0, "automation": 1, "unknown": 2, "controller": 3}

type timelineIssue struct {
	Signal   string    `json:"signal"`
	Type     string    `json:"type"`
	Severity string    `json:"severity"`
	Opened   time.Time `json:"opened"`
	Resolved time.Time `json:"resolved,omitzero"`
	Resource store.Ref `json:"resource"`
	Message  string    `json:"message,omitempty"`
}

// timelineBuckets: about this many bars, each a round length.
const timelineBuckets = 48

var timelineSteps = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute,
	30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 4 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// timelineStep is the shortest round step that splits span into at most
// timelineBuckets.
func timelineStep(span time.Duration) time.Duration {
	for _, s := range timelineSteps {
		if span/s <= timelineBuckets {
			return s
		}
	}
	return span / timelineBuckets
}

// GET /api/clusters/{id}/changes/timeline?since=&until=&namespace=&kind=&actor=&risk=&pods=&q=
//
// The Changes page's chart: the changes /changes would list, counted by
// actor class in about 48 buckets, with the issues that opened and the
// gaps in the range. It starts when history began if since is earlier, or
// with no since.
func changesTimeline(manager *clusters.Manager, live *collector.Set, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		out := timelineAnswer{Buckets: []timelineBucket{}, Issues: []timelineIssue{}, Gaps: []store.Gap{}}
		out.Stored, _, _ = historyState(r, cfg, live, cluster.ID)
		if !out.Stored {
			writeJSON(w, http.StatusOK, out)
			return
		}
		cq, err := changeQuery(cluster.ID, r.URL.Query())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx := r.Context()
		out.From, out.To = cq.Since, cq.Until
		if out.To.IsZero() {
			out.To = time.Now()
		}
		// The chart starts when history began, if that's later: a week's
		// range over an hour of history would be one bar.
		if rec, err := cfg.History.Cluster(ctx, cluster.ID); err == nil && !rec.Since.IsZero() {
			out.HistorySince = rec.Since
			if out.From.IsZero() || out.From.Before(rec.Since) {
				out.From = rec.Since
			}
		}
		if out.From.IsZero() {
			out.From = out.To.Add(-24 * time.Hour)
		}
		if !out.From.Before(out.To) {
			writeError(w, http.StatusBadRequest, "since must be before until")
			return
		}
		out.From, out.To = out.From.UTC().Truncate(time.Millisecond), out.To.UTC().Truncate(time.Millisecond)
		step := timelineStep(out.To.Sub(out.From))
		out.Step = int64(step / time.Second)
		// Buckets start on a round time (14:30, not 14:31:07), so a stretch
		// reads as what it is; the first one reaches back to its start.
		start := out.From.Truncate(step)
		cq.Since, cq.Until = start, out.To
		counts, err := cfg.History.CountChanges(ctx, cq, step)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		for t := start; t.Before(out.To); t = t.Add(step) {
			out.Buckets = append(out.Buckets, timelineBucket{From: t})
		}
		if r.URL.Query().Get("health") == "1" {
			if out.Health, out.HealthSteps, err = changes.HealthCounts(ctx, cfg.History, cluster.ID, cq.Namespace, start, out.To, step); err == nil {
				out.Moments, out.MomentsCut, err = changes.Moments(ctx, cfg.History, cluster.ID, cq.Namespace, out.From, out.To)
			}
			if err == nil {
				var complete map[string]time.Time
				if complete, err = cfg.History.CompleteSince(ctx, cluster.ID); errors.Is(err, store.ErrNotFound) {
					err = nil
				}
				out.CompleteSince = complete[store.ClassChanges]
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
				return
			}
		}
		for _, c := range counts {
			i := int(c.From.Sub(start) / step)
			if i < 0 || i >= len(out.Buckets) {
				continue
			}
			b := &out.Buckets[i]
			switch c.Class {
			case "person":
				b.Person += c.N
			case "automation":
				b.Automation += c.N
			case "controller":
				b.Controller += c.N
			default:
				b.Unknown += c.N
			}
			out.Total += c.N
		}
		if out.Total > 0 {
			q := cq
			q.Limit = maxTop
			page, err := cfg.History.Changes(ctx, q)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
				return
			}
			// Newest first, so a stable sort by class keeps each class newest first.
			slices.SortStableFunc(page.Items, func(a, b store.Change) int { return topRank[a.Actor.Class] - topRank[b.Actor.Class] })
			for _, c := range page.Items {
				i := int(c.Seen.Sub(start) / step)
				if i < 0 || i >= len(out.Buckets) || len(out.Buckets[i].Top) >= topPerBucket {
					continue
				}
				c.Diff = nil
				out.Buckets[i].Top = append(out.Buckets[i].Top, c)
			}
			if page.Next != "" {
				// The oldest buckets may have changes this page didn't reach:
				// name none there rather than the wrong ones.
				oldest := page.Items[0].Seen
				for _, c := range page.Items {
					if c.Seen.Before(oldest) {
						oldest = c.Seen
					}
				}
				for i := range out.Buckets {
					if out.Buckets[i].From.Add(step).After(oldest) {
						break
					}
					out.Buckets[i].Top = nil
				}
				// The bucket the page ends in is partly read too.
				if i := int(oldest.Sub(start) / step); i >= 0 && i < len(out.Buckets) {
					out.Buckets[i].Top = nil
				}
			}
		}
		occ, err := cfg.History.Occurrences(ctx, store.OccurrenceQuery{Cluster: cluster.ID, Since: start, Limit: 1000})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		for _, o := range occ {
			if o.Opened.Before(start) || o.Opened.After(out.To) || o.Severity == "info" {
				continue
			}
			if cq.Namespace != "" && o.Resource.Namespace != cq.Namespace {
				continue
			}
			out.Issues = append(out.Issues, timelineIssue{Signal: o.Signal, Type: o.Type, Severity: o.Severity,
				Opened: o.Opened, Resolved: o.Resolved, Resource: o.Resource, Message: o.Message})
		}
		if gaps, err := cfg.History.Gaps(ctx, cluster.ID, start, out.To); err == nil {
			out.Gaps = gaps
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// historyState says whether there's history to read and whether this
// cluster's changes are being recorded, and why not.
func historyState(r *http.Request, cfg Config, live *collector.Set, cluster string) (stored, recording bool, reason string) {
	if cfg.History == nil {
		reason = "there's no history store"
		if cfg.Store != nil {
			if st := cfg.Store(r.Context()); st.Reason != "" {
				reason = st.Reason
			}
		}
		return false, false, reason
	}
	if !live.Enabled() {
		return true, false, "live data is off (OPSCOPE_LIVE=false), so changes aren't recorded; history from before is shown"
	}
	if status, ok := live.Modes(cluster); !ok || !status.Enabled {
		return true, false, "Opscope isn't watching this cluster yet"
	}
	return true, true, ""
}

// unrecorded lists the kinds whose changes the ledger can't see: the
// collector doesn't cache them. Kinds a cluster doesn't have aren't listed.
func unrecorded(live *collector.Set, cluster string) []changesPartial {
	out := []changesPartial{}
	status, ok := live.Modes(cluster)
	if !ok {
		return out
	}
	for _, k := range status.Kinds {
		if k.Resource == "events" || k.Resource == "endpointslices" {
			continue
		}
		switch k.Mode {
		case collector.ModeForbidden, collector.ModeDirect:
			reason := k.Reason
			if reason == "" {
				reason = "not allowed"
			}
			out = append(out, changesPartial{Resource: k.Resource, Reason: reason})
		}
	}
	return out
}

// GET /api/clusters/{id}/changes/{change}
//
// One change, with its diff.
func getChange(manager *clusters.Manager, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		if cfg.History == nil {
			writeError(w, http.StatusNotFound, "there's no history store")
			return
		}
		c, err := cfg.History.Change(r.Context(), cluster.ID, r.PathValue("change"))
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "no such change in history")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
		default:
			writeJSON(w, http.StatusOK, c)
		}
	}
}

func list(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// optionalTime reads an RFC 3339 time, or a span back from now: "1h",
// "24h", "7d". A page that asks for the last day keeps one address, and
// its live reloads see what's new.
func optionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, ok := limitOfDays(days); ok {
			return time.Now().Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return time.Now().Add(-d), nil
	}
	return time.Parse(time.RFC3339, s)
}

func limitOfDays(s string) (int, bool) {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n > 0 && n <= 366
}

func limitOf(s string) (int, bool) {
	var n int
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
		if n > maxPageLimit {
			return maxPageLimit, true
		}
	}
	return n, n > 0
}
