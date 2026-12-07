package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"

	"opscope/internal/collector"
	"opscope/internal/resources"
)

// fakePast serves one set of objects for every moment, filtered as a
// PastQuery asks, and counts what it's asked.
type fakePast struct {
	mu        sync.Mutex
	objects   []Object
	moment    Moment
	momentErr error
	health    map[string]*Health
	moments   int // Moment calls
}

func (p *fakePast) Moment(_ context.Context, _ string, _ time.Time) (Moment, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.moments++
	return p.moment, p.momentErr
}

func (p *fakePast) Objects(_ context.Context, _ string, q PastQuery, fn func(Object) error) error {
	for _, o := range p.objects {
		m, _ := meta.Accessor(o.Object)
		if len(q.Namespaces) > 0 && !slices.Contains(q.Namespaces, m.GetNamespace()) {
			continue
		}
		if len(q.Resources) > 0 && !slices.Contains(q.Resources, o.Resource) {
			continue
		}
		if err := fn(o); err != nil {
			return err
		}
	}
	return nil
}

func (p *fakePast) Health(context.Context, string, time.Time) (func(resource, uid string) *Health, error) {
	return func(_, uid string) *Health { return p.health[uid] }, nil
}

func TestReadAt(t *testing.T) {
	f := newFakeFeed()
	objects := shop()
	f.cluster("c1", objects, nil)
	e := startEngine(t, f)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)

	if err := e.ReadAt(ctx, "c1", "shop", at, nil); !errors.Is(err, resources.ErrNoHistory) {
		t.Errorf("without a Past: %v, want ErrNoHistory", err)
	}
	api := string(uidOf("deployments", "api"))
	p := &fakePast{objects: objects, health: map[string]*Health{api: {State: "failing"}}}
	e.SetPast(p)
	if err := e.ReadAt(ctx, "c1", "shop", time.Time{}, nil); !errors.Is(err, ErrPastNeedsAt) {
		t.Errorf("no moment: %v", err)
	}

	var past Snapshot
	var info Info
	err := e.ReadAt(ctx, "c1", "shop", at, func(g *Graph, i Info) error {
		sub, err := g.Namespace("shop", Query{})
		past, info = Snapshot{Nodes: sub.Nodes, Edges: sub.Edges}, i
		if err != nil {
			return err
		}
		if !g.At().Equal(at) {
			t.Errorf("the graph's moment: %v, want %v", g.At(), at)
		}
		if _, err := g.Namespace("shop", Query{At: at}); err != nil {
			t.Errorf("a query for the graph's moment: %v", err)
		}
		if _, err := g.Namespace("shop", Query{At: at.Add(time.Second)}); !errors.Is(err, resources.ErrNoHistory) {
			t.Errorf("a query for another moment: %v, want ErrNoHistory", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if info.Built != BuiltHistory || !info.At.Equal(at) || info.Uncertain != nil {
		t.Errorf("info: %+v", info)
	}
	if !slices.ContainsFunc(info.Partial, func(pk PartialKind) bool {
		return pk.Resource == "endpointslices" && pk.Code == PartialNotRecorded
	}) {
		t.Errorf("EndpointSlices aren't named as not recorded: %+v", info.Partial)
	}

	// The same namespace as the live graph has it, but for what history
	// doesn't keep: no EndpointSlices or their edges, no status text, and
	// health from the Past.
	var live Snapshot
	if err := e.Read(ctx, "c1", nil, "", func(g *Graph, _ Info) error {
		sub, err := g.Namespace("shop", Query{})
		live = Snapshot{Nodes: sub.Nodes, Edges: sub.Edges}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sliceIDs := map[string]bool{}
	want := Snapshot{}
	for _, n := range live.Nodes {
		if n.Resource == "endpointslices" {
			sliceIDs[n.ID] = true
			continue
		}
		n.Status, n.Health = "", nil
		if n.ID == api {
			n.Health = &Health{State: "failing"}
		}
		want.Nodes = append(want.Nodes, n)
	}
	for _, e := range live.Edges {
		if e.Kind != Endpoints && !sliceIDs[e.From] && !sliceIDs[e.To] {
			for j := range e.Evidence {
				e.Evidence[j].Seen = seen
			}
			want.Edges = append(want.Edges, e)
		}
	}
	got := Snapshot{Nodes: past.Nodes}
	for _, e := range past.Edges {
		for j := range e.Evidence {
			e.Evidence[j].Seen = seen
		}
		got.Edges = append(got.Edges, e)
	}
	if d := diffSnapshots(got, want); d != "" {
		t.Errorf("the past differs from the live graph:\n%s", d)
	}

	// It's cached: the same moment again doesn't ask the Past.
	before := p.moments
	e.ReadAt(ctx, "c1", "shop", at, func(*Graph, Info) error { return nil })
	if p.moments != before {
		t.Error("the same moment was rebuilt")
	}
	// A moment of the last few seconds isn't kept.
	recent := time.Now().Add(-time.Second)
	e.ReadAt(ctx, "c1", "shop", recent, func(*Graph, Info) error { return nil })
	e.ReadAt(ctx, "c1", "shop", recent, func(*Graph, Info) error { return nil })
	if p.moments != before+2 {
		t.Errorf("a recent moment: %d rebuilds, want 2", p.moments-before)
	}

	// Errors from the Past are returned, and not kept.
	p.momentErr = errors.New("before history")
	other := at.Add(-time.Hour)
	if err := e.ReadAt(ctx, "c1", "shop", other, nil); err == nil || err.Error() != "before history" {
		t.Errorf("Moment's error: %v", err)
	}
	p.momentErr = nil
	if err := e.ReadAt(ctx, "c1", "shop", other, func(*Graph, Info) error { return nil }); err != nil {
		t.Errorf("after the error went away: %v", err)
	}
}

func TestReadAtPartialAndElsewhere(t *testing.T) {
	f := newFakeFeed()
	gwClass := gatewayObject("gatewayclasses", "", "nginx", map[string]any{"controllerName": "nginx.org/gateway"})
	gw := gatewayObject("gateways", "infra", "edge", map[string]any{"gatewayClassName": "nginx"})
	// A route in shop attached to infra's Gateway, sending to a Service in
	// payments; and one in blog attached to the same Gateway.
	route := gatewayObject("httproutes", "shop", "store", map[string]any{
		"parentRefs": []any{map[string]any{"name": "edge", "namespace": "infra"}},
		"rules":      []any{map[string]any{"backendRefs": []any{map[string]any{"name": "pay", "namespace": "payments", "port": int64(80)}}}},
	})
	blog := gatewayObject("httproutes", "blog", "posts", map[string]any{
		"parentRefs": []any{map[string]any{"name": "edge", "namespace": "infra"}},
	})
	objects := []Object{gwClass, gw, route, blog, service("payments", "pay", nil), service("payments", "unrelated", nil),
		pod("shop", "web-1", nil, corev1PodSpec())}
	f.cluster("c1", objects, map[string]string{"secrets": collector.ModeForbidden})
	e := startEngine(t, f)
	p := &fakePast{objects: objects, moment: Moment{
		Partial:   []PartialKind{{Resource: "pods", Code: PartialNotKept, Reason: "kept 3 days"}},
		Uncertain: &Uncertain{From: time.Unix(1, 0), To: time.Unix(2, 0), Reason: "opscope_stopped"},
	}}
	e.SetPast(p)
	at := time.Now().Add(-time.Hour)

	names := func(namespace string) (map[string]string, Info) {
		var s Snapshot
		var info Info
		if err := e.ReadAt(context.Background(), "c1", namespace, at, func(g *Graph, i Info) error {
			sub, err := g.Namespace(namespace, Query{})
			s, info = Snapshot{Nodes: sub.Nodes, Edges: sub.Edges}, i
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return named(s), info
	}
	got, info := names("infra")
	// The Gateway's routes from other namespaces are there, as live.
	for _, want := range []string{"httproutes/shop/store", "httproutes/blog/posts", "gatewayclasses/nginx"} {
		if _, ok := got[want]; !ok {
			t.Errorf("infra at T is missing %s: %v", want, got)
		}
	}
	if info.Uncertain == nil || info.Uncertain.Reason != "opscope_stopped" {
		t.Errorf("uncertain: %+v", info.Uncertain)
	}
	codes := map[string]string{}
	for _, pk := range info.Partial {
		codes[pk.Resource] = pk.Code
	}
	if codes["pods"] != PartialNotKept || codes["secrets"] != PartialForbidden || codes["endpointslices"] != PartialNotRecorded {
		t.Errorf("partial: %+v", info.Partial)
	}

	got, _ = names("shop")
	// The backend in payments is read, as one object; its neighbour isn't.
	if _, ok := got["services/payments/pay"]; !ok {
		t.Errorf("shop's route's backend elsewhere: %v", got)
	}
	if _, ok := got["services/payments/unrelated"]; ok {
		t.Error("an unrelated object in another namespace was read")
	}
	// Pods aren't kept this far back: none, even though history has one.
	for k := range got {
		if len(k) > 5 && k[:5] == "pods/" {
			t.Errorf("a pod at a moment pods aren't kept: %s", k)
		}
	}

	// The cap: with room for one graph, the older one goes.
	e.pastCache.mu.Lock()
	e.pastCache.cap = 1
	e.pastCache.mu.Unlock()
	before := p.moments
	at = at.Add(-time.Minute) // moments not cached yet
	names("infra")
	names("shop")
	names("infra")
	if p.moments-before != 3 {
		t.Errorf("with room for one graph: %d rebuilds of 3 reads, want 3", p.moments-before)
	}
}

func corev1PodSpec() corev1.PodSpec {
	return corev1.PodSpec{Containers: []corev1.Container{{Name: "web"}}}
}

// diffSnapshots lists the nodes and edges that differ between two
// snapshots, as JSON, or "" when they're the same.
func diffSnapshots(got, want Snapshot) string {
	index := func(s Snapshot) map[string]string {
		out := map[string]string{}
		for _, n := range s.Nodes {
			b, _ := json.Marshal(n)
			out["node "+n.ID] = string(b)
		}
		for _, e := range s.Edges {
			b, _ := json.Marshal(e)
			out["edge "+e.ID] = string(b)
		}
		return out
	}
	g, w := index(got), index(want)
	var lines []string
	for k, v := range g {
		if w[k] != v {
			lines = append(lines, fmt.Sprintf("%s\n   got %s\n  want %s", k, v, w[k]))
		}
	}
	for k, v := range w {
		if _, ok := g[k]; !ok {
			lines = append(lines, fmt.Sprintf("%s\n   got nothing\n  want %s", k, v))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}
