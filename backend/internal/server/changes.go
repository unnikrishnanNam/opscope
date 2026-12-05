package server

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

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

// GET /api/clusters/{id}/changes?namespace=&kind=&actor=&risk=&op=&since=&until=&pods=&limit=&cursor=
//
// The Change log, newest first, a page at a time: each change with what it
// caused grouped under it, and the gaps in the page's span. kind, actor,
// risk and op take several, comma-separated; since and until are RFC 3339
// times, or a span back from now ("1h", "7d"); pods=true lists the changes
// to objects others control (pods, ReplicaSets, a CronJob's Jobs) as rows
// too, rather than only under the change that caused them.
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
		cq := store.ChangeQuery{
			Cluster:   cluster.ID,
			Namespace: q.Get("namespace"),
			Resources: list(q.Get("kind")),
			Actors:    list(q.Get("actor")),
			Risk:      list(q.Get("risk")),
			Ops:       list(q.Get("op")),
			NoOwned:   q.Get("pods") != "true",
			Cursor:    q.Get("cursor"),
		}
		var err error
		if cq.Since, err = optionalTime(q.Get("since")); err != nil {
			writeError(w, http.StatusBadRequest, "since must be an RFC 3339 time")
			return
		}
		if cq.Until, err = optionalTime(q.Get("until")); err != nil {
			writeError(w, http.StatusBadRequest, "until must be an RFC 3339 time")
			return
		}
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

// grouped makes rows of a page of changes: a workload's change gets the
// changes to its ReplicaSets and pods that followed it, until its next
// change or groupWindow, and those aren't rows of their own.
func grouped(r *http.Request, s store.Store, cluster string, items []store.Change) ([]changeRow, error) {
	// A workload's next change on this page (the list is newest first)
	// closes the window of the one before.
	next := map[string]time.Time{}
	until := make([]time.Time, len(items))
	for i, c := range items {
		until[i] = c.Seen.Add(groupWindow)
		if t, ok := next[c.Resource.UID]; ok && t.Before(until[i]) {
			until[i] = t
		}
		next[c.Resource.UID] = c.Seen
	}
	grouped := map[string]bool{} // change IDs shown under a parent
	rows := make([]changeRow, 0, len(items))
	for i, c := range items {
		row := changeRow{Change: c}
		if slices.Contains(parents, c.Resource.Resource) && c.Op != store.OpEffective {
			page, err := s.Changes(r.Context(), store.ChangeQuery{Cluster: cluster, Owner: c.Resource.UID,
				Since: c.Seen.Add(-groupBefore), Until: until[i], Limit: maxChildren})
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
		rows = append(rows, row)
	}
	return slices.DeleteFunc(rows, func(row changeRow) bool { return grouped[row.ID] }), nil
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
