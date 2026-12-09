package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/bus"
	"opscope/internal/changes"
	"opscope/internal/collector"
	"opscope/internal/graph"
	"opscope/internal/signals"
	"opscope/internal/state"
	"opscope/internal/store/sqlite"
)

// TestTimeMachineAgainstCluster checks the time machine against a real
// cluster (docs/design/time-machine.md, M2): for each namespace, the map a
// running Opscope draws now, from its API, and the same namespace rebuilt
// from that Opscope's history a few seconds later must be the same, but
// for what history doesn't keep (EndpointSlices and status text).
//
//	OPSCOPE_CHECK_URL=http://127.0.0.1:8090 OPSCOPE_CHECK_DATA=/path/to/data \
//	OPSCOPE_CHECK_CLUSTER=tm OPSCOPE_CHECK_NAMESPACES=graph-test,workloads-test \
//	go test . -run TimeMachineAgainstCluster -v
//
// It reads the running Opscope's database alongside it. It's skipped
// unless OPSCOPE_CHECK_URL is set.
func TestTimeMachineAgainstCluster(t *testing.T) {
	base := os.Getenv("OPSCOPE_CHECK_URL")
	if base == "" {
		t.Skip("set OPSCOPE_CHECK_URL, OPSCOPE_CHECK_DATA, OPSCOPE_CHECK_CLUSTER and OPSCOPE_CHECK_NAMESPACES to check")
	}
	cluster := os.Getenv("OPSCOPE_CHECK_CLUSTER")
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	db, err := sqlite.Open(ctx, os.Getenv("OPSCOPE_CHECK_DATA"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	feed := noFeed{bus.New()}
	issues := signals.NewEngine(feed, signals.Default, logger)
	issues.SetHistory(changes.NewLedger(db, feed, logger).History())
	past := state.New(db)
	past.SetHealth(func(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *graph.Health, error) {
		fn, err := issues.HealthAt(ctx, cluster, at)
		if fn == nil || err != nil {
			return nil, err
		}
		return func(resource, uid string) *graph.Health {
			if h := fn(resource, uid); h != nil {
				return &graph.Health{State: h.State, Signals: h.Signals}
			}
			return nil
		}, nil
	})
	graphs := graph.NewEngine(feed, logger)
	graphs.SetPast(past)

	for ns := range strings.SplitSeq(os.Getenv("OPSCOPE_CHECK_NAMESPACES"), ",") {
		t.Run(ns, func(t *testing.T) {
			res, err := http.Get(fmt.Sprintf("%s/api/clusters/%s/graph/subgraph?namespace=%s", base, cluster, ns))
			if err != nil {
				t.Fatal(err)
			}
			var live struct {
				graph.Info
				graph.Subgraph
			}
			err = json.NewDecoder(res.Body).Decode(&live)
			res.Body.Close()
			if err != nil || live.Built != graph.BuiltLive {
				t.Fatalf("live answer: %v, built %q", err, live.Built)
			}
			at := time.Now()
			time.Sleep(3 * time.Second) // the ledger writes once a second

			start := time.Now()
			var got graph.Subgraph
			var info graph.Info
			if err := graphs.ReadAt(ctx, cluster, ns, at, func(g *graph.Graph, i graph.Info) error {
				got, info = mustNamespace(g, ns), i
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			took := time.Since(start)

			want := comparable(live.Nodes, live.Edges, true)
			have := comparable(got.Nodes, got.Edges, false)
			var diffs []string
			versionsOnly := 0
			for k, v := range want {
				if have[k] == v {
					continue
				}
				// History has a version per recorded change, not per status
				// write, so its resourceVersions may be older.
				if withoutVersions(have[k]) == withoutVersions(v) && have[k] != "" {
					versionsOnly++
					continue
				}
				diffs = append(diffs, fmt.Sprintf("%s\n    live    %s\n    history %s", k, v, have[k]))
			}
			for k, v := range have {
				if _, ok := want[k]; !ok {
					diffs = append(diffs, fmt.Sprintf("%s\n    live    (none)\n    history %s", k, v))
				}
			}
			slices.Sort(diffs)
			t.Logf("%s: %d nodes and %d edges live, rebuilt in %v; %d differ only in resourceVersion; uncertain %v",
				ns, len(live.Nodes), len(live.Edges), took.Round(time.Millisecond), versionsOnly, info.Uncertain)
			if len(diffs) > 0 {
				t.Errorf("%d differences:\n%s", len(diffs), strings.Join(diffs, "\n"))
			}

			// With OPSCOPE_CHECK_BEFORE, what changed since then, compared
			// the way the Topology page will: both moments from history.
			before, err := time.Parse(time.RFC3339, os.Getenv("OPSCOPE_CHECK_BEFORE"))
			if err != nil {
				return
			}
			var a, b graph.Snapshot
			for _, m := range []struct {
				at   time.Time
				into *graph.Snapshot
			}{{before, &a}, {at, &b}} {
				if err := graphs.ReadAt(ctx, cluster, ns, m.at, func(g *graph.Graph, _ graph.Info) error {
					sub := mustNamespace(g, ns)
					*m.into = graph.Snapshot{Nodes: sub.Nodes, Edges: sub.Edges}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			c := graph.Compare(a, b)
			names := map[string]string{}
			kinds := map[string]string{}
			for _, n := range graph.Union(a, b).Nodes {
				names[n.ID] = n.Kind + " " + n.Name
			}
			for _, e := range graph.Union(a, b).Edges {
				kinds[e.ID] = names[e.From] + " → " + names[e.To] + " (" + e.Kind + ")"
			}
			var lines []string
			for id, how := range c.Nodes {
				if how != graph.Same {
					lines = append(lines, fmt.Sprintf("  node %-8s %s %v", how, names[id], c.Changed[id]))
				}
			}
			for id, how := range c.Edges {
				if how != graph.Same {
					lines = append(lines, fmt.Sprintf("  edge %-8s %s", how, kinds[id]))
				}
			}
			slices.Sort(lines)
			t.Logf("%s since %s: %d nodes then, %d now\n%s", ns, before.Format(time.TimeOnly), len(a.Nodes), len(b.Nodes),
				strings.Join(lines, "\n"))
		})
	}
}

var versions = regexp.MustCompile(`(rv=|@)[0-9]+`)

func withoutVersions(s string) string { return versions.ReplaceAllString(s, "$1") }

func mustNamespace(g *graph.Graph, ns string) graph.Subgraph {
	s, err := g.Namespace(ns, graph.Query{})
	if err != nil {
		panic(err)
	}
	return s
}

// comparable is a graph keyed by what can be compared across the two: a
// node's identity, presence, version, dangling selectors and health state;
// an edge's ends, kind and fields. EndpointSlices and their edges are left
// out of the live one, and so is status text.
func comparable(nodes []graph.Node, edges []graph.Edge, live bool) map[string]string {
	out := map[string]string{}
	sliceIDs := map[string]bool{}
	names := map[string]string{}
	for _, n := range nodes {
		names[n.ID] = n.Kind + " " + n.Namespace + "/" + n.Name
		if live && n.Resource == "endpointslices" {
			sliceIDs[n.ID] = true
			continue
		}
		health := ""
		if n.Health != nil {
			health = n.Health.State
		}
		out["node "+names[n.ID]] = fmt.Sprintf("%s rv=%s health=%s dangling=%v", n.Presence, n.ResourceVersion, health, n.Dangling)
	}
	for _, e := range edges {
		if sliceIDs[e.From] || sliceIDs[e.To] {
			continue
		}
		var fields []string
		for _, ev := range e.Evidence {
			fields = append(fields, ev.Builder+":"+ev.Field+"@"+ev.ResourceVersion)
		}
		out[fmt.Sprintf("edge %s → %s (%s)", names[e.From], names[e.To], e.Kind)] = strings.Join(fields, ", ")
	}
	return out
}

// noFeed is a feed with no clusters: the check reads history only.
type noFeed struct{ b *bus.Bus }

func (f noFeed) Subscribe(buffer int) *bus.Subscription       { return f.b.Subscribe(buffer) }
func (f noFeed) Publish(e bus.Event)                          { f.b.Publish(e) }
func (noFeed) Modes(string) (collector.Status, bool)          { return collector.Status{}, false }
func (noFeed) Cached(string, string) ([]runtime.Object, bool) { return nil, false }
