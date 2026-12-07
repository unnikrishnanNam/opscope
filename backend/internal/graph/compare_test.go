package graph

import (
	"reflect"
	"slices"
	"testing"
)

func TestCompare(t *testing.T) {
	edge := func(from, to, kind string) Edge {
		return Edge{ID: EdgeID(from, to, kind), From: from, To: to, Kind: kind}
	}
	node := func(id, rv, health string) Node {
		n := Node{ID: id, Presence: Present, ResourceVersion: rv}
		if health != "" {
			n.Health = &Health{State: health}
		}
		return n
	}
	a := Snapshot{
		Nodes: []Node{node("dep", "1", "healthy"), node("pod-a", "5", "healthy"), node("cm", "9", ""), node("svc", "3", ""),
			{ID: "missing:secrets/shop/key", Presence: Missing}},
		Edges: []Edge{edge("pod-a", "dep", Owns), edge("pod-a", "cm", References), edge("svc", "pod-a", Selects),
			edge("pod-a", "missing:secrets/shop/key", References)},
	}
	b := Snapshot{
		Nodes: []Node{node("dep", "2", "failing"), node("pod-b", "7", "failing"), node("cm", "9", ""), node("svc", "3", ""),
			{ID: "missing:secrets/shop/key", Presence: Missing}},
		Edges: []Edge{edge("pod-b", "dep", Owns), edge("pod-b", "cm", References), edge("svc", "pod-b", Selects),
			edge("pod-b", "missing:secrets/shop/key", References)},
	}
	c := Compare(a, b)
	wantNodes := map[string]string{"dep": Changed, "pod-a": Removed, "pod-b": Added, "cm": Changed, "svc": Changed,
		"missing:secrets/shop/key": Changed}
	if !reflect.DeepEqual(c.Nodes, wantNodes) {
		t.Errorf("nodes:\n got %v\nwant %v", c.Nodes, wantNodes)
	}
	wantChanged := map[string][]string{"dep": {DiffVersion, DiffHealth, DiffEdges}, "cm": {DiffEdges}, "svc": {DiffEdges},
		"missing:secrets/shop/key": {DiffEdges}}
	if !reflect.DeepEqual(c.Changed, wantChanged) {
		t.Errorf("what changed:\n got %v\nwant %v", c.Changed, wantChanged)
	}
	for _, e := range a.Edges {
		if c.Edges[e.ID] != Removed {
			t.Errorf("edge %s→%s: %s, want removed", e.From, e.To, c.Edges[e.ID])
		}
	}
	for _, e := range b.Edges {
		if c.Edges[e.ID] != Added {
			t.Errorf("edge %s→%s: %s, want added", e.From, e.To, c.Edges[e.ID])
		}
	}

	// A moment compared with itself is the same throughout.
	self := Compare(a, a)
	for id, s := range self.Nodes {
		if s != Same {
			t.Errorf("a with a: node %s is %s", id, s)
		}
	}
	for id, s := range self.Edges {
		if s != Same {
			t.Errorf("a with a: edge %s is %s", id, s)
		}
	}
	if len(self.Changed) != 0 {
		t.Errorf("a with a changed: %v", self.Changed)
	}
	// Swapping them swaps added and removed.
	back := Compare(b, a)
	if back.Nodes["pod-a"] != Added || back.Nodes["pod-b"] != Removed {
		t.Errorf("b with a: %v", back.Nodes)
	}

	// The union has every node and edge once, sorted, each as b has it.
	u := Union(a, b)
	var ids []string
	for _, n := range u.Nodes {
		ids = append(ids, n.ID)
		if n.ID == "dep" && n.ResourceVersion != "2" {
			t.Errorf("union's dep is a's: %+v", n)
		}
	}
	if !slices.IsSorted(ids) || len(ids) != 6 || len(u.Edges) != 8 {
		t.Errorf("union: %v nodes, %d edges", ids, len(u.Edges))
	}
}
