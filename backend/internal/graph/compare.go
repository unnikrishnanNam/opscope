package graph

import (
	"maps"
	"slices"
)

// How a node or edge compares between two moments.
const (
	Added   = "added"   // only in the later one
	Removed = "removed" // only in the earlier one
	Changed = "changed" // in both, and different (nodes only)
	Same    = "same"
)

// What can differ about a node that's in both moments.
const (
	DiffVersion  = "version"  // its object changed: another resourceVersion
	DiffPresence = "presence" // it exists in one and is missing or unknown in the other
	DiffHealth   = "health"   // another health state
	DiffEdges    = "edges"    // an edge to or from it was added or removed
)

// Comparison is how two snapshots of a graph differ (docs/design/time-machine.md,
// "Comparing two moments"). Node IDs are UIDs and edge IDs come from their
// content (contract 3), so it's worked out by ID alone.
type Comparison struct {
	Nodes map[string]string `json:"nodes"` // node ID → added, removed, changed or same
	Edges map[string]string `json:"edges"` // edge ID → added, removed or same
	// Changed says, for each changed node, what differs, in the order of
	// the Diff constants.
	Changed map[string][]string `json:"changed"`
}

// Compare says how b, the later moment, differs from a. It's a pure
// function: the same two snapshots always give the same comparison.
func Compare(a, b Snapshot) Comparison {
	c := Comparison{Nodes: map[string]string{}, Edges: map[string]string{}, Changed: map[string][]string{}}
	aNodes, bNodes := nodesByID(a.Nodes), nodesByID(b.Nodes)
	aEdges, bEdges := edgesByID(a.Edges), edgesByID(b.Edges)

	touched := map[string]bool{} // nodes at an edge that was added or removed
	for id, e := range aEdges {
		if _, ok := bEdges[id]; ok {
			c.Edges[id] = Same
		} else {
			c.Edges[id] = Removed
			touched[e.From], touched[e.To] = true, true
		}
	}
	for id, e := range bEdges {
		if _, ok := aEdges[id]; !ok {
			c.Edges[id] = Added
			touched[e.From], touched[e.To] = true, true
		}
	}

	for id, an := range aNodes {
		bn, ok := bNodes[id]
		if !ok {
			c.Nodes[id] = Removed
			continue
		}
		var diff []string
		if an.ResourceVersion != bn.ResourceVersion {
			diff = append(diff, DiffVersion)
		}
		if an.Presence != bn.Presence {
			diff = append(diff, DiffPresence)
		}
		if healthState(an.Health) != healthState(bn.Health) {
			diff = append(diff, DiffHealth)
		}
		if touched[id] {
			diff = append(diff, DiffEdges)
		}
		if diff == nil {
			c.Nodes[id] = Same
		} else {
			c.Nodes[id], c.Changed[id] = Changed, diff
		}
	}
	for id := range bNodes {
		if _, ok := aNodes[id]; !ok {
			c.Nodes[id] = Added
		}
	}
	return c
}

// Union is both snapshots' nodes and edges together, sorted by ID, each
// as it is in b where it's in both: what a map of the comparison draws.
func Union(a, b Snapshot) Snapshot {
	nodes, edges := nodesByID(a.Nodes), edgesByID(a.Edges)
	maps.Copy(nodes, nodesByID(b.Nodes))
	maps.Copy(edges, edgesByID(b.Edges))
	u := Snapshot{Nodes: make([]Node, 0, len(nodes)), Edges: make([]Edge, 0, len(edges))}
	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		u.Nodes = append(u.Nodes, nodes[id])
	}
	for _, id := range slices.Sorted(maps.Keys(edges)) {
		u.Edges = append(u.Edges, edges[id])
	}
	return u
}

func nodesByID(ns []Node) map[string]Node {
	out := make(map[string]Node, len(ns))
	for _, n := range ns {
		out[n.ID] = n
	}
	return out
}

func edgesByID(es []Edge) map[string]Edge {
	out := make(map[string]Edge, len(es))
	for _, e := range es {
		out[e.ID] = e
	}
	return out
}

func healthState(h *Health) string {
	if h == nil {
		return ""
	}
	return h.State
}
