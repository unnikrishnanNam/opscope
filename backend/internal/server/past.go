package server

// The time machine's side of the API (docs/design/time-machine.md, M3):
// ?at= on the graph endpoints, comparing two moments, and what an answer
// says about a moment history can't give.

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"opscope/internal/clusters"
	"opscope/internal/graph"
	"opscope/internal/resources"
	"opscope/internal/state"
)

// settleBack is how far back "now" is read from history when it's compared
// with another moment: the ledger writes once a second.
const settleBack = 2 * time.Second

// parseAt reads a moment from ?name=: RFC 3339 (with or without
// fractions of a second), or "now" or nothing for now (zero).
func parseAt(r *http.Request, name string) (time.Time, error) {
	v := r.URL.Query().Get(name)
	if v == "" || v == "now" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s %q: a moment in RFC 3339, such as 2026-12-07T14:02:00Z, or now", name, v)
	}
	return t, nil
}

// pastError is the answer for a moment history can't give.
type pastError struct {
	Error string `json:"error"`
	// Code says why, for a program: before_history (Since says from when
	// it can), no_history (Opscope keeps none here), not_yet.
	Code  string    `json:"code"`
	Since time.Time `json:"historySince,omitzero"`
}

// writePastError answers for an error from a graph of the past: 409 when
// history can't give that moment, 400 for a moment after now, 500 for the
// store failing.
func writePastError(w http.ResponseWriter, err error) {
	var before *state.BeforeHistoryError
	switch {
	case errors.As(err, &before):
		writeJSON(w, http.StatusConflict, pastError{Error: before.Error(), Code: "before_history", Since: before.Since})
	case errors.Is(err, resources.ErrNoHistory):
		writeJSON(w, http.StatusConflict, pastError{
			Error: "Opscope keeps no history here, so only now can be shown", Code: "no_history"})
	case errors.Is(err, state.ErrNotYet):
		writeJSON(w, http.StatusBadRequest, pastError{Error: err.Error(), Code: "not_yet"})
	default:
		writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
	}
}

// comparison is /graph/compare's answer: both moments' info, and the two
// graphs together with each node and edge marked.
type comparison struct {
	From   graph.Info     `json:"from"`
	To     graph.Info     `json:"to"`
	Nodes  []comparedNode `json:"nodes"`
	Edges  []comparedEdge `json:"edges"`
	Counts map[string]int `json:"counts"` // nodes added, removed and changed
}

type comparedNode struct {
	graph.Node
	Compare string   `json:"compare"`           // added, removed, changed, same
	Changed []string `json:"changed,omitempty"` // for a changed node: version, presence, health, edges
}

type comparedEdge struct {
	graph.Edge
	Compare string `json:"compare"`
}

// compareMoments answers /graph/compare?namespace=&from=&to=: how the
// namespace (or the whole cluster) changed from one moment to another.
// Both are read from history, "now" too, so they're alike in what they
// hold: history keeps a version per change, not per status write.
func compareMoments(manager *clusters.Manager, graphs graphReader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		from, err := parseAt(r, "from")
		if err == nil && from.IsZero() {
			err = errors.New("?from= is needed: the earlier moment")
		}
		var to time.Time
		if err == nil {
			to, err = parseAt(r, "to")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if to.IsZero() {
			to = time.Now().Add(-settleBack)
		}
		if !from.Before(to) {
			writeError(w, http.StatusBadRequest, "from must be before to")
			return
		}
		namespace := r.URL.Query().Get("namespace")
		var snaps [2]graph.Snapshot
		var infos [2]graph.Info
		for i, at := range []time.Time{from, to} {
			err := graphs.ReadAt(r.Context(), cluster.ID, namespace, at, func(g *graph.Graph, info graph.Info) error {
				infos[i] = info
				if namespace == "" {
					snaps[i] = g.Snapshot()
					return nil
				}
				sub, err := g.Namespace(namespace, graph.Query{})
				snaps[i] = graph.Snapshot{Nodes: sub.Nodes, Edges: sub.Edges}
				return err
			})
			if err != nil {
				writePastError(w, err)
				return
			}
		}
		c := graph.Compare(snaps[0], snaps[1])
		u := graph.Union(snaps[0], snaps[1])
		out := comparison{From: infos[0], To: infos[1], Nodes: []comparedNode{}, Edges: []comparedEdge{},
			Counts: map[string]int{graph.Added: 0, graph.Removed: 0, graph.Changed: 0}}
		for _, info := range []*graph.Info{&out.From, &out.To} {
			if info.Partial == nil {
				info.Partial = []graph.PartialKind{}
			}
		}
		for _, n := range u.Nodes {
			how := c.Nodes[n.ID]
			out.Nodes = append(out.Nodes, comparedNode{Node: n, Compare: how, Changed: c.Changed[n.ID]})
			if how != graph.Same {
				out.Counts[how]++
			}
		}
		for _, e := range u.Edges {
			out.Edges = append(out.Edges, comparedEdge{Edge: e, Compare: c.Edges[e.ID]})
		}
		writeJSON(w, http.StatusOK, out)
	}
}
