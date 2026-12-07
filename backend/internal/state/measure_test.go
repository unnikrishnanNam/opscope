package state

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"opscope/internal/bus"
	"opscope/internal/changes"
	"opscope/internal/collector"
	"opscope/internal/graph"
	"opscope/internal/store"
)

// TestGraphAtCost measures a whole rebuild of a graph of the past through
// the engine (docs/design/time-machine.md, M2): reading versions, decoding
// them and building the graph, for a namespace and for the whole cluster,
// cached and not, and the memory a cached graph holds.
//
//	OPSCOPE_STATE_AT_OBJECTS=10000 go test ./internal/state -run GraphAtCost -v
//
// The cluster has namespaces of about 1,000 objects: Deployments with a
// ReplicaSet and four pods each, a Service, a ConfigMap and a Secret,
// each written as the ledger writes them, with a few versions over a day.
// It's skipped unless OPSCOPE_STATE_AT_OBJECTS is set.
func TestGraphAtCost(t *testing.T) {
	objects, _ := strconv.Atoi(os.Getenv("OPSCOPE_STATE_AT_OBJECTS"))
	if objects <= 0 {
		t.Skip("set OPSCOPE_STATE_AT_OBJECTS to measure")
	}
	ctx := context.Background()
	db := open(t, t.TempDir())
	start := time.Now()
	apps := objects / 8 // 8 objects an app
	namespaces := max(1, objects/1000)
	var b store.Batch
	n := 0
	write := func(resource string, versions int, obj k8sruntime.Object) {
		n++
		d, _, err := changes.Describe(resource, nil, obj)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(d.Object)
		m := obj.(metav1.Object)
		for v := 1; v <= versions; v++ {
			b.Versions = append(b.Versions, store.Version{Cluster: "c1", Version: v, ResourceVersion: strconv.Itoa(n*10 + v),
				Seen:     t0.Add(time.Duration(v*6) * time.Hour).Add(time.Duration(n) * time.Millisecond),
				Resource: store.Ref{UID: string(m.GetUID()), Resource: resource, Namespace: m.GetNamespace(), Name: m.GetName()},
				Object:   raw})
		}
		if len(b.Versions) >= 1000 {
			if err := db.Write(ctx, b); err != nil {
				t.Fatal(err)
			}
			b = store.Batch{}
		}
	}
	yes := true
	for i := range apps {
		ns := fmt.Sprintf("ns-%02d", i%namespaces)
		name := fmt.Sprintf("app-%05d", i)
		uid := func(kind string, j int) types.UID { return types.UID(fmt.Sprintf("%s-%s-%d", kind, name, j)) }
		meta := func(kind, n string, j int) metav1.ObjectMeta {
			return metav1.ObjectMeta{Name: n, Namespace: ns, UID: uid(kind, j), Labels: map[string]string{"app": name}}
		}
		owned := func(apiVersion, kind, n string, u types.UID) []metav1.OwnerReference {
			return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: n, UID: u, Controller: &yes}}
		}
		spec := corev1.PodSpec{ServiceAccountName: "default", Containers: []corev1.Container{{Name: "web", Image: "web:1",
			EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}},
			Env: []corev1.EnvVar{{Name: "PW", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "pw"}}}}}}}
		write("configmaps", 2, &corev1.ConfigMap{ObjectMeta: meta("cm", name, 0), Data: map[string]string{"A": "1"}})
		write("secrets", 1, &corev1.Secret{ObjectMeta: meta("secret", name, 0)})
		write("services", 1, &corev1.Service{ObjectMeta: meta("svc", name, 0), Spec: corev1.ServiceSpec{Selector: map[string]string{"app": name}}})
		write("deployments", 3, &appsv1.Deployment{ObjectMeta: meta("dep", name, 0), Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{Spec: spec}}})
		rs := meta("rs", name+"-5d8c", 0)
		rs.OwnerReferences = owned("apps/v1", "Deployment", name, uid("dep", 0))
		write("replicasets", 1, &appsv1.ReplicaSet{ObjectMeta: rs})
		for p := range 3 {
			pm := meta("pod", fmt.Sprintf("%s-5d8c-%d", name, p), p)
			pm.OwnerReferences = owned("apps/v1", "ReplicaSet", name+"-5d8c", uid("rs", 0))
			ps := *spec.DeepCopy()
			ps.NodeName = fmt.Sprintf("node-%d", p)
			write("pods", 2, &corev1.Pod{ObjectMeta: pm, Spec: ps})
		}
	}
	for i := range 3 {
		write("nodes", 1, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("node-%d", i), UID: types.UID(fmt.Sprint("node", i))}})
	}
	if err := db.Write(ctx, b); err != nil {
		t.Fatal(err)
	}
	db.SetCluster(ctx, store.Cluster{ID: "c1", Since: t0})
	t.Logf("history: %d objects in %d namespaces, written in %v", n, namespaces, time.Since(start).Round(time.Millisecond))

	st := New(db)
	st.now = func() time.Time { return t0.Add(48 * time.Hour) }
	e := graph.NewEngine(emptyFeed{bus.New()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.SetPast(st)
	at := t0.Add(13 * time.Hour)
	for _, c := range []struct{ label, namespace string }{{"one namespace", "ns-00"}, {"whole cluster", ""}} {
		runtime.GC()
		var before runtime.MemStats
		runtime.ReadMemStats(&before)
		var nodes, edges int
		read := func() time.Duration {
			s := time.Now()
			if err := e.ReadAt(ctx, "c1", c.namespace, at, func(g *graph.Graph, _ graph.Info) error {
				snap := g.Snapshot()
				nodes, edges = len(snap.Nodes), len(snap.Edges)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			return time.Since(s)
		}
		uncached := read()
		var cached []time.Duration
		for range 5 {
			cached = append(cached, read())
		}
		slices.Sort(cached)
		runtime.GC()
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		held := int64(after.HeapAlloc) - int64(before.HeapAlloc)
		t.Logf("%-14s %5d nodes, %5d edges: uncached %6v, cached %6v (snapshot included); the cached graph holds %.1f MiB, %.2f KiB a node",
			c.label, nodes, edges, uncached.Round(time.Millisecond), cached[2].Round(time.Millisecond),
			float64(held)/(1<<20), float64(held)/1024/float64(nodes))
		at = at.Add(time.Minute) // the next one isn't cached
	}
	t.Logf("peak heap in use: %.1f MiB", float64(maxHeap())/(1<<20))
}

func maxHeap() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapSys - m.HeapReleased
}

// emptyFeed is a feed with no clusters: the engine reads history only.
type emptyFeed struct{ b *bus.Bus }

func (f emptyFeed) Subscribe(buffer int) *bus.Subscription          { return f.b.Subscribe(buffer) }
func (emptyFeed) Modes(string) (collector.Status, bool)             { return collector.Status{}, false }
func (emptyFeed) Cached(string, string) ([]k8sruntime.Object, bool) { return nil, false }
