package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"opscope/internal/changes"
	"opscope/internal/collector"
	"opscope/internal/graph"
	"opscope/internal/resources"
	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

var t0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

// scenarios reads every object in test/scenarios as the live cache would
// hold it: decoded, given a UID and resourceVersion, and trimmed by the
// collector's transform.
func scenarios(t *testing.T) []graph.Object {
	t.Helper()
	files, err := filepath.Glob("../../../test/scenarios/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenarios: %v", err)
	}
	var out []graph.Object
	n := 0
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for doc := range strings.SplitSeq(string(raw), "\n---") {
			if strings.TrimSpace(doc) == "" {
				continue
			}
			js, err := yaml.YAMLToJSON([]byte(doc))
			if err != nil || string(js) == "null" {
				continue
			}
			var u unstructured.Unstructured
			if err := json.Unmarshal(js, &u.Object); err != nil || u.GetKind() == "" {
				continue
			}
			gvk := u.GroupVersionKind()
			k, ok := resources.LookupKind(gvk.Group, gvk.Kind)
			if !ok || !slices.Contains(graph.NodeKinds, k.Resource) {
				continue
			}
			n++
			if k.Namespaced && u.GetNamespace() == "" {
				u.SetNamespace("default")
			}
			u.SetUID(types.UID(fmt.Sprintf("uid-%04d", n)))
			u.SetResourceVersion(fmt.Sprint(1000 + n))
			var obj runtime.Object = &u
			if !k.Custom {
				typed, err := scheme.Scheme.New(gvk)
				if err != nil {
					t.Fatalf("%s: %v", gvk, err)
				}
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, typed); err != nil {
					t.Fatalf("%s %s: %v", gvk.Kind, u.GetName(), err)
				}
				obj = typed
			}
			trimmed, err := collector.Trim(obj)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, graph.Object{Resource: k.Resource, Object: trimmed.(runtime.Object), Seen: t0})
		}
	}
	return append(out, rollout()...)
}

// rollout is what controllers add on a real cluster, which the scenario
// files can't say: a Deployment's ReplicaSet and its pod, scheduled on a
// node, and the EndpointSlice behind a Service.
func rollout() []graph.Object {
	yes := true
	om := func(name, uid string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: "tm", UID: types.UID(uid), ResourceVersion: "9" + uid[len(uid)-1:],
			Labels: map[string]string{"app": "web"}}
	}
	owner := func(apiVersion, kind, name, uid string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: name, UID: types.UID(uid), Controller: &yes}}
	}
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "web:1"}}}
	dep := &appsv1.Deployment{ObjectMeta: om("web", "tm-1"), Spec: appsv1.DeploymentSpec{
		Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}}, Spec: spec}}}
	rs := &appsv1.ReplicaSet{ObjectMeta: om("web-5d8c", "tm-2")}
	rs.OwnerReferences = owner("apps/v1", "Deployment", "web", "tm-1")
	pod := &corev1.Pod{ObjectMeta: om("web-5d8c-x1", "tm-3"), Spec: spec}
	pod.OwnerReferences = owner("apps/v1", "ReplicaSet", "web-5d8c", "tm-2")
	pod.Spec.NodeName = "worker-1"
	pod.Status.Phase = corev1.PodRunning
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-1", UID: "tm-4", ResourceVersion: "94"}}
	svc := &corev1.Service{ObjectMeta: om("web", "tm-5"), Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "web"}}}
	slice := &discoveryv1.EndpointSlice{ObjectMeta: om("web-abc", "tm-6"), Endpoints: []discoveryv1.Endpoint{
		{TargetRef: &corev1.ObjectReference{Kind: "Pod", Name: "web-5d8c-x1", Namespace: "tm", UID: "tm-3"}}}}
	slice.OwnerReferences = owner("v1", "Service", "web", "tm-5")
	var out []graph.Object
	for _, o := range []struct {
		resource string
		obj      runtime.Object
	}{{"deployments", dep}, {"replicasets", rs}, {"pods", pod}, {"nodes", node}, {"services", svc}, {"endpointslices", slice}} {
		trimmed, _ := collector.Trim(o.obj)
		out = append(out, graph.Object{Resource: o.resource, Object: trimmed.(runtime.Object), Seen: t0})
	}
	return out
}

// record stores objects as the ledger would: each one's description, as
// its first version, seen at t0.
func record(t *testing.T, s store.Store, objects []graph.Object) {
	t.Helper()
	var b store.Batch
	for _, o := range objects {
		d, ok, err := changes.Describe(o.Resource, nil, o.Object)
		if err != nil || !ok {
			t.Fatalf("describing %s: %v", o.Resource, err)
		}
		raw, _ := json.Marshal(d.Object)
		m, _ := meta.Accessor(o.Object)
		k, _ := resources.Lookup(o.Resource)
		b.Versions = append(b.Versions, store.Version{Cluster: "c1", Version: 1, ResourceVersion: m.GetResourceVersion(), Seen: t0,
			Resource: store.Ref{UID: string(m.GetUID()), Resource: o.Resource, Kind: k.KindName, Namespace: m.GetNamespace(), Name: m.GetName()},
			Object:   raw})
	}
	if err := s.Write(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCluster(context.Background(), store.Cluster{ID: "c1", Since: t0}); err != nil {
		t.Fatal(err)
	}
}

// rebuild builds the graph of every recorded object at a moment, as the
// engine does for a graph of the past.
func rebuild(t *testing.T, st *States, at time.Time) graph.Snapshot {
	t.Helper()
	readable := slices.DeleteFunc(slices.Clone(graph.NodeKinds), func(r string) bool { return r == "endpointslices" })
	var objects []graph.Object
	if err := st.Objects(context.Background(), "c1", graph.PastQuery{Resources: readable, At: at}, func(o graph.Object) error {
		objects = append(objects, o)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return graph.Build(readable, objects).Snapshot()
}

func open(t *testing.T, dir string) store.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// The map at a moment, rebuilt from history, is the live map of the same
// objects, but for what history doesn't keep: EndpointSlices and their
// edges, and status text. Every scenario, every edge kind.
func TestHistoryMatchesLive(t *testing.T) {
	objects := scenarios(t)
	db := open(t, t.TempDir())
	record(t, db, objects)
	st := New(db)

	live := graph.Build(nil, objects).Snapshot()
	sliceIDs := map[string]bool{}
	want := graph.Snapshot{}
	for _, n := range live.Nodes {
		if n.Resource == "endpointslices" {
			sliceIDs[n.ID] = true
			continue
		}
		n.Status = ""
		want.Nodes = append(want.Nodes, n)
	}
	for _, e := range live.Edges {
		if !sliceIDs[e.From] && !sliceIDs[e.To] {
			want.Edges = append(want.Edges, e)
		}
	}
	got := rebuild(t, st, t0)
	if d := diff(got, want); d != "" {
		t.Errorf("rebuilt from history, the map differs from the live one:\n%s", d)
	}
	kinds := map[string]bool{}
	for _, e := range got.Edges {
		kinds[e.Kind] = true
	}
	for _, k := range []string{graph.Owns, graph.References, graph.Binds, graph.RunsOn, graph.Selects, graph.Routes, graph.Attaches} {
		if !kinds[k] {
			t.Errorf("no %s edge in the scenarios, so it isn't checked", k)
		}
	}
	if len(got.Nodes) < 50 {
		t.Errorf("only %d nodes: the scenarios weren't all read", len(got.Nodes))
	}
}

// The same moment gives the same graph: twice, and after the store is
// opened again.
func TestRebuildIsDeterministic(t *testing.T) {
	objects := scenarios(t)
	dir := t.TempDir()
	db := open(t, dir)
	record(t, db, objects)
	first := hash(rebuild(t, New(db), t0.Add(time.Hour)))
	if again := hash(rebuild(t, New(db), t0.Add(time.Hour))); again != first {
		t.Error("the same moment rebuilt twice differs")
	}
	db.Close()
	if reopened := hash(rebuild(t, New(open(t, dir)), t0.Add(time.Hour))); reopened != first {
		t.Error("the same moment differs after reopening the store")
	}
}

func hash(s graph.Snapshot) string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestMoment(t *testing.T) {
	ctx := context.Background()
	db := open(t, t.TempDir())
	st := New(db)
	st.now = func() time.Time { return t0.Add(30 * 24 * time.Hour) }
	var before *BeforeHistoryError
	if _, err := st.Moment(ctx, "c1", t0); !errors.As(err, &before) || !before.Since.IsZero() || !errors.Is(err, resources.ErrNoHistory) {
		t.Errorf("a cluster without history: %v", err)
	}
	db.SetCluster(ctx, store.Cluster{ID: "c1", Since: t0})
	db.Write(ctx, store.Batch{Gaps: []store.Gap{
		{Cluster: "c1", From: t0.Add(time.Hour), To: t0.Add(2 * time.Hour), Reason: store.GapOpscopeStopped},
		{Cluster: "c1", From: t0.Add(3 * time.Hour), To: t0.Add(3 * time.Hour), Reason: "relist"},
	}})
	if _, err := st.Moment(ctx, "c1", t0.Add(-time.Second)); !errors.As(err, &before) || !before.Since.Equal(t0) {
		t.Errorf("before history began: %v", err)
	}
	if _, err := st.Moment(ctx, "c1", t0.Add(31*24*time.Hour)); !errors.Is(err, ErrNotYet) {
		t.Errorf("after now: %v", err)
	}
	m, err := st.Moment(ctx, "c1", t0.Add(90*time.Minute))
	if err != nil || m.Uncertain == nil || m.Uncertain.Reason != store.GapOpscopeStopped || len(m.Partial) != 0 {
		t.Errorf("inside a gap: %+v, %v", m, err)
	}
	if m, _ := st.Moment(ctx, "c1", t0.Add(3*time.Hour)); m.Uncertain != nil {
		t.Errorf("at a relist, which hides nothing: %+v", m.Uncertain)
	}
	for _, edge := range []time.Duration{time.Hour, 2 * time.Hour} {
		if m, _ := st.Moment(ctx, "c1", t0.Add(edge)); m.Uncertain != nil {
			t.Errorf("at a gap's edge, %v: %+v", edge, m.Uncertain)
		}
	}
	// After retention, pods are kept for less time than the rest.
	if _, err := db.Retain(ctx, store.DefaultPolicy, t0.Add(30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	m, err = st.Moment(ctx, "c1", t0.Add(20*24*time.Hour))
	if err != nil || len(m.Partial) != 1 || m.Partial[0].Resource != "pods" || m.Partial[0].Code != graph.PartialNotKept {
		t.Errorf("older than pods are kept: %+v, %v", m, err)
	}
	if _, err := st.Moment(ctx, "c1", t0.Add(10*24*time.Hour)); !errors.As(err, &before) {
		t.Errorf("older than retention keeps: %v", err)
	}
}

func TestDecode(t *testing.T) {
	// A ConfigMap's data holds per-key hashes in history; a Secret's
	// keyed hashes. Neither comes back.
	cm, err := Decode(store.Version{Resource: store.Ref{Resource: "configmaps"}, ResourceVersion: "7",
		Object: json.RawMessage(`{"metadata":{"name":"app","namespace":"shop","uid":"u1"},"data":{"a":"h1"},"binaryData":{"b":"h2"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	m, _ := meta.Accessor(cm)
	if m.GetName() != "app" || m.GetResourceVersion() != "7" || bytes.Contains(must(json.Marshal(cm)), []byte("h1")) {
		t.Errorf("ConfigMap: %+v", cm)
	}
	if _, err := Decode(store.Version{Resource: store.Ref{Resource: "secrets"},
		Object: json.RawMessage(`{"metadata":{"name":"s"},"data":{"password":"not base64!"}}`)}); err != nil {
		t.Errorf("Secret with hashes in data: %v", err)
	}
	route, err := Decode(store.Version{Resource: store.Ref{Resource: "httproutes"}, ResourceVersion: "3",
		Object: json.RawMessage(`{"metadata":{"name":"r","namespace":"shop"},"spec":{"parentRefs":[{"name":"gw"}]}}`)})
	if err != nil {
		t.Fatal(err)
	}
	u, ok := route.(*unstructured.Unstructured)
	if !ok || u.GetKind() != "HTTPRoute" || u.GetAPIVersion() == "" || u.GetResourceVersion() != "3" {
		t.Errorf("HTTPRoute: %#v", route)
	}
	if _, err := Decode(store.Version{Resource: store.Ref{Resource: "widgets"}, Object: json.RawMessage(`{}`)}); !errors.Is(err, errUnknownKind) {
		t.Errorf("an unknown kind: %v", err)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// diff lists the nodes and edges that differ, as JSON, or "".
func diff(got, want graph.Snapshot) string {
	index := func(s graph.Snapshot) map[string]string {
		out := map[string]string{}
		for _, n := range s.Nodes {
			out["node "+n.Kind+" "+n.Namespace+"/"+n.Name] = string(must(json.Marshal(n)))
		}
		for _, e := range s.Edges {
			out["edge "+e.Kind+" "+e.From+" → "+e.To] = string(must(json.Marshal(e)))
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
