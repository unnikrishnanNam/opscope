package changes

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"opscope/internal/bus"
	"opscope/internal/collector"
	"opscope/internal/signals"
	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

// fakeFeed is a collector set with caches the test fills.
type fakeFeed struct {
	bus *bus.Bus
	mu  sync.Mutex
	// caches by cluster and resource; a resource that's missing isn't
	// cached (still listing).
	caches map[string]map[string][]runtime.Object
	// listed, when set, is the kinds the collector has got to so far: one
	// that has only just started lists none.
	listed []string
}

func newFeed() *fakeFeed {
	return &fakeFeed{bus: bus.New(), caches: map[string]map[string][]runtime.Object{}}
}

func (f *fakeFeed) Subscribe(n int) *bus.Subscription { return f.bus.Subscribe(n) }
func (f *fakeFeed) Publish(e bus.Event)               { f.bus.Publish(e) }

func (f *fakeFeed) Modes(cluster string) (collector.Status, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	kinds, ok := f.caches[cluster]
	if !ok {
		return collector.Status{}, false
	}
	s := collector.Status{Enabled: true}
	for _, r := range []string{"namespaces", "deployments", "replicasets", "pods", "configmaps", "secrets", "events"} {
		if f.listed != nil && !slices.Contains(f.listed, r) {
			continue
		}
		_, cached := kinds[r]
		mode := collector.ModeWatch
		if r == "secrets" && !cached {
			mode = collector.ModeForbidden
		}
		s.Kinds = append(s.Kinds, collector.KindStatus{Resource: r, Mode: mode, Synced: cached})
	}
	return s, true
}

func (f *fakeFeed) Cached(cluster, resource string) ([]runtime.Object, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	objs, ok := f.caches[cluster][resource]
	return slices.Clone(objs), ok
}

// set replaces one kind's cache.
func (f *fakeFeed) set(cluster, resource string, objs ...runtime.Object) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.caches[cluster] == nil {
		f.caches[cluster] = map[string][]runtime.Object{}
	}
	for _, o := range objs {
		collector.Trim(o)
	}
	f.caches[cluster][resource] = objs
}

// changed publishes an event as the collector would: with its own copies,
// trimmed, which nothing changes afterwards.
func (f *fakeFeed) changed(cluster, resource string, typ bus.ChangeType, old, new runtime.Object) {
	if old != nil {
		old = old.DeepCopyObject()
	}
	if new != nil {
		new = new.DeepCopyObject()
	}
	subject := new
	if subject == nil {
		subject = old
	}
	if old != nil {
		collector.Trim(old)
	}
	if new != nil {
		collector.Trim(new)
	}
	ref := refOf(resource, subject)
	f.bus.Publish(bus.ObjectChanged{Cluster: cluster, Resource: resource, Type: typ, UID: ref.UID,
		Namespace: ref.Namespace, Name: ref.Name, ResourceVersion: resourceVersionOf(subject), Old: old, New: new, Seen: time.Now()})
}

func namespace(name, uid string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)}}
}

func dep(uid, image, rv string, replicas int32) *appsv1.Deployment {
	t := metav1.NewTime(time.Now().Truncate(time.Second))
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop", UID: types.UID(uid), ResourceVersion: rv,
			ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "kubectl-set", Operation: "Update", Time: &t}}},
		Spec: appsv1.DeploymentSpec{Replicas: &replicas, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "web", Image: image}}}}},
	}
}

type harness struct {
	t      *testing.T
	feed   *fakeFeed
	db     store.Store
	dir    string
	log    *bytes.Buffer
	cancel context.CancelFunc
	done   chan struct{}
}

func start(t *testing.T, feed *fakeFeed, dir string) *harness {
	t.Helper()
	db, err := sqlite.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, feed: feed, db: db, dir: dir, log: &bytes.Buffer{}, done: make(chan struct{})}
	l := NewLedger(db, feed, slog.New(slog.NewTextHandler(&syncWriter{w: h.log}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	l.every, l.settle = 50*time.Millisecond, 100*time.Millisecond
	l.cluster("c1")
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { l.Run(ctx); close(h.done) }()
	return h
}

// stop ends the ledger once it has written everything, and closes the
// store.
func (h *harness) stop() {
	h.cancel()
	<-h.done
	h.db.Close()
}

type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// waitFor polls the store until ok says so, for up to five seconds.
func (h *harness) waitFor(what string, ok func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (h *harness) changes() []store.Change {
	page, err := h.db.Changes(context.Background(), store.ChangeQuery{Cluster: "c1", Limit: store.MaxLimit})
	if err != nil {
		h.t.Fatal(err)
	}
	return page.Items
}

func (h *harness) versions(uid string) []store.Version {
	vs, _ := h.db.Versions(context.Background(), "c1", uid)
	return vs
}

func TestLedgerRecordsChangesAfterAFirstList(t *testing.T) {
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 2))
	feed.set("c1", "replicasets")
	feed.set("c1", "pods")
	feed.set("c1", "configmaps")
	h := start(t, feed, t.TempDir())
	defer h.stop()

	// The first list is history's starting point: a version, no change.
	h.waitFor("the first version", func() bool { return len(h.versions("d1")) == 1 })
	if cs := h.changes(); len(cs) != 0 {
		t.Fatalf("a first list isn't changes: %+v", cs)
	}
	// Once every kind's first list is recorded, history is whole from then:
	// not before the first version.
	h.waitFor("history to be whole", func() bool {
		cs, err := h.db.CompleteSince(context.Background(), "c1")
		return err == nil && !cs[store.ClassChanges].Before(h.versions("d1")[0].Seen)
	})

	before, after := dep("d1", "web:1", "10", 2), dep("d1", "web:2", "11", 2)
	feed.set("c1", "deployments", after.DeepCopy())
	feed.changed("c1", "deployments", bus.Updated, before, after)
	h.waitFor("the change", func() bool { return len(h.changes()) == 1 })
	c := h.changes()[0]
	if c.Op != store.OpUpdated || c.Version != 2 || c.Summary != "image web:1 → web:2" || c.Between != nil ||
		c.Actor.Class != ClassPerson || !slices.Equal(c.Risk, []string{"image"}) {
		t.Errorf("got %+v", c)
	}
	if vs := h.versions("d1"); len(vs) != 2 {
		t.Errorf("versions %+v", vs)
	}

	// The same update again (a relist) changes nothing.
	feed.changed("c1", "deployments", bus.Updated, before, after)
	feed.changed("c1", "deployments", bus.Deleted, after, nil)
	h.waitFor("the deletion", func() bool { return len(h.changes()) == 2 })
	if c := h.changes()[0]; c.Op != store.OpDeleted || c.Version != 3 {
		t.Errorf("got %+v", c)
	}
	if vs := h.versions("d1"); len(vs) != 3 || !vs[2].Deleted {
		t.Errorf("the deletion keeps the last state as a version: %+v", vs)
	}
	h.waitFor("the clusters' record", func() bool {
		rec, err := h.db.Cluster(context.Background(), "c1")
		return err == nil && rec.Fingerprint == "ks-1"
	})
}

// A new history is whole only once every kind has its first list: not
// while one is still listing.
func TestLedgerMarksHistoryWholeAfterTheFirstLists(t *testing.T) {
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "configmaps")
	feed.listed = []string{"namespaces", "configmaps", "deployments"} // deployments still on its first list
	h := start(t, feed, t.TempDir())
	defer h.stop()
	whole := func() time.Time {
		cs, err := h.db.CompleteSince(context.Background(), "c1")
		rec, _ := h.db.Cluster(context.Background(), "c1")
		if err != nil || !cs[store.ClassChanges].After(rec.Since) {
			return time.Time{}
		}
		return cs[store.ClassChanges]
	}
	h.waitFor("the history to begin", func() bool { _, err := h.db.Cluster(context.Background(), "c1"); return err == nil })
	time.Sleep(300 * time.Millisecond)
	if !whole().IsZero() {
		t.Fatal("history was whole while a kind was still on its first list")
	}
	listed := time.Now()
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 2))
	h.waitFor("history to be whole, and d1's first version", func() bool { return !whole().IsZero() && len(h.versions("d1")) == 1 })
	if w := whole(); w.Before(listed) || w.Before(h.versions("d1")[0].Seen) {
		t.Errorf("whole from %v, before the last first list (%v)", w, listed)
	}
}

func TestLedgerReconcilesAfterARestart(t *testing.T) {
	dir := t.TempDir()
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 2), dep("d2", "api:1", "20", 1))
	feed.set("c1", "replicasets")
	feed.set("c1", "pods")
	h := start(t, feed, dir)
	h.waitFor("the first versions", func() bool { return len(h.versions("d1")) == 1 && len(h.versions("d2")) == 1 })
	h.stop()
	stopped := time.Now()

	// While Opscope was stopped: d1 scaled, d2 deleted, d3 created.
	d3 := dep("d3", "jobs:1", "30", 1)
	d3.Name = "jobs"
	feed.set("c1", "deployments", dep("d1", "web:1", "12", 5), d3)
	h = start(t, feed, dir)
	defer h.stop()
	h.waitFor("three changes", func() bool { return len(h.changes()) == 3 })
	byUID := map[string]store.Change{}
	for _, c := range h.changes() {
		byUID[c.Resource.UID] = c
		if c.Between == nil || c.Between.From.After(stopped) {
			t.Errorf("%s happened between the stop and the restart: %+v", c.Resource.Name, c.Between)
		}
	}
	if c := byUID["d1"]; c.Op != store.OpUpdated || c.Summary != "replicas 2 → 5" {
		t.Errorf("d1: %+v", c)
	}
	if c := byUID["d2"]; c.Op != store.OpDeleted || c.Actor.Class != ClassUnknown {
		t.Errorf("d2: %+v", c)
	}
	if c := byUID["d3"]; c.Op != store.OpCreated {
		t.Errorf("d3: %+v", c)
	}
	gaps, _ := h.db.Gaps(context.Background(), "c1", time.Time{}, time.Time{})
	if len(gaps) != 1 || gaps[0].Reason != store.GapOpscopeStopped {
		t.Errorf("the stop should be a gap: %+v", gaps)
	}
}

// A gap in a kind the history doesn't keep reconciles nothing: an Event
// that expires isn't "deleted between".
func TestLedgerKeepsNoEventsAfterAGap(t *testing.T) {
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 2))
	feed.set("c1", "replicasets")
	feed.set("c1", "pods")
	ev := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "web.1", Namespace: "shop", UID: "ev1", ResourceVersion: "5"}, Reason: "Pulled"}
	feed.set("c1", "events", ev)
	h := start(t, feed, t.TempDir())
	defer h.stop()
	h.waitFor("the first version", func() bool { return len(h.versions("d1")) == 1 })

	gap := func() {
		feed.bus.Publish(bus.CollectorGap{Cluster: "c1", Resource: "events", From: time.Now().Add(-time.Minute), To: time.Now(), Reason: bus.GapRelist})
	}
	gap()
	time.Sleep(300 * time.Millisecond) // two ticks: the gap is reconciled
	feed.set("c1", "events")           // it expired
	gap()
	// A change after both, so the gaps have been handled when it's written.
	after := dep("d1", "web:2", "11", 2)
	feed.set("c1", "deployments", after.DeepCopy())
	feed.changed("c1", "deployments", bus.Updated, dep("d1", "web:1", "10", 2), after)
	h.waitFor("the change", func() bool { return len(h.changes()) == 1 })
	time.Sleep(300 * time.Millisecond) // two ticks and a settle: a reconcile would have run
	if cs := h.changes(); len(cs) != 1 || len(h.versions("ev1")) != 0 {
		t.Errorf("events aren't kept: changes %+v, versions %+v", cs, h.versions("ev1"))
	}
}

func TestLedgerMarksARelistsChangesBetween(t *testing.T) {
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 2))
	feed.set("c1", "replicasets")
	feed.set("c1", "pods")
	h := start(t, feed, t.TempDir())
	defer h.stop()
	h.waitFor("the first version", func() bool { return len(h.versions("d1")) == 1 })

	// A relist brings the change; the collector says so once it's over.
	from := time.Now().Add(-time.Minute)
	after := dep("d1", "web:1", "11", 3)
	feed.set("c1", "deployments", after.DeepCopy())
	feed.changed("c1", "deployments", bus.Updated, dep("d1", "web:1", "10", 2), after)
	feed.bus.Publish(bus.CollectorGap{Cluster: "c1", Resource: "deployments", From: from, To: time.Now(), Reason: bus.GapRelist})
	h.waitFor("the change", func() bool { return len(h.changes()) == 1 })
	if c := h.changes()[0]; c.Between == nil || !c.Between.From.Equal(from.Truncate(time.Millisecond)) {
		t.Errorf("between: %+v", c.Between)
	}
}

func TestLedgerDeletesARemovedClustersHistory(t *testing.T) {
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 2))
	h := start(t, feed, t.TempDir())
	defer h.stop()
	h.waitFor("the first version", func() bool { return len(h.versions("d1")) == 1 })
	// Ledger.remove is what the clusters manager's callback queues.
	h.feed.mu.Lock()
	delete(h.feed.caches, "c1")
	h.feed.mu.Unlock()
	l := ledgerOf(t, h)
	l.queue(func() { l.remove("c1") })
	h.waitFor("the history to go", func() bool {
		_, err := h.db.Cluster(context.Background(), "c1")
		return len(h.versions("d1")) == 0 && err != nil
	})
}

// ledgerOf can't reach the ledger from the harness; the test that needs
// it keeps one by starting its own.
func ledgerOf(t *testing.T, h *harness) *Ledger {
	t.Helper()
	h.stop()
	db, err := sqlite.Open(context.Background(), h.dir)
	if err != nil {
		t.Fatal(err)
	}
	l := NewLedger(db, h.feed, slog.New(slog.DiscardHandler))
	l.every, l.settle = 50*time.Millisecond, 100*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	h.db, h.done, h.cancel = db, make(chan struct{}), cancel
	go func() { l.Run(ctx); close(h.done) }()
	return l
}

func TestLedgerStartsAfreshForARebuiltCluster(t *testing.T) {
	dir := t.TempDir()
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 2))
	h := start(t, feed, dir)
	h.waitFor("the first version", func() bool { return len(h.versions("d1")) == 1 })
	h.stop()

	feed.set("c1", "namespaces", namespace("kube-system", "ks-2"))
	feed.set("c1", "deployments", dep("d9", "web:1", "10", 2))
	h = start(t, feed, dir)
	defer h.stop()
	h.waitFor("the new history", func() bool { return len(h.versions("d9")) == 1 })
	if len(h.versions("d1")) != 0 || len(h.changes()) != 0 {
		t.Error("the other cluster's history shouldn't be mixed in")
	}
	gaps, _ := h.db.Gaps(context.Background(), "c1", time.Time{}, time.Time{})
	if len(gaps) != 1 || gaps[0].Reason != GapClusterReplaced {
		t.Errorf("gaps %+v", gaps)
	}
}

func pod(uid, rsUID, cmName string, started time.Time, imageID string) *corev1.Pod {
	ctrl := true
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-" + uid, Namespace: "shop", UID: types.UID(uid), ResourceVersion: started.Format("150405"),
			OwnerReferences: []metav1.OwnerReference{{UID: types.UID(rsUID), Controller: &ctrl, Kind: "ReplicaSet", Name: "web-1"}}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "web:latest",
			EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: cmName}}}}}}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "web", ImageID: imageID,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(started)}}}}},
	}
}

func configMap(name, value string) *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop", UID: types.UID("cm-" + name)},
		Data: map[string]string{"LOG_LEVEL": value}}
}

// At a start-up catch-up a pod can come before its ReplicaSet: the pod's
// change still belongs to the Deployment, so it's grouped under its
// rollout.
func TestLedgerFindsAnOwnerThatCameLater(t *testing.T) {
	feed := newFeed()
	ctrl := true
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", dep("d1", "web:1", "10", 1))
	feed.set("c1", "replicasets")
	feed.set("c1", "pods")
	feed.set("c1", "configmaps")
	h := start(t, feed, t.TempDir())
	defer h.stop()
	h.waitFor("the first version", func() bool { return len(h.versions("d1")) == 1 })

	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "shop", UID: "rs1", ResourceVersion: "20",
		OwnerReferences: []metav1.OwnerReference{{UID: "d1", Controller: &ctrl, Kind: "Deployment", Name: "web"}}}}
	p := pod("p1", "rs1", "web-config", time.Now().Truncate(time.Second), "web@sha256:aaaaaaaaaaaaaaaa")
	p.ResourceVersion = "21"
	feed.changed("c1", "pods", bus.Added, nil, p)
	feed.changed("c1", "replicasets", bus.Added, nil, rs)
	h.waitFor("both changes", func() bool { return len(h.changes()) == 2 })
	for _, c := range h.changes() {
		if c.Owner == nil || c.Owner.UID != "d1" {
			t.Errorf("%s %s belongs to the Deployment: owner %+v", c.Resource.Kind, c.Resource.Name, c.Owner)
		}
	}
}

func TestLedgerRecordsWhatContainersStartWith(t *testing.T) {
	feed := newFeed()
	ctrl := true
	d := dep("d1", "web:latest", "10", 1)
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "shop", UID: "rs1",
		OwnerReferences: []metav1.OwnerReference{{UID: "d1", Controller: &ctrl, Kind: "Deployment", Name: "web"}}}}
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	p := pod("p1", "rs1", "web-config", t0, "web@sha256:aaaaaaaaaaaaaaaa")
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "deployments", d)
	feed.set("c1", "replicasets", rs)
	feed.set("c1", "configmaps", configMap("web-config", "info"))
	feed.set("c1", "pods", p.DeepCopy())
	h := start(t, feed, t.TempDir())
	defer h.stop()
	h.waitFor("the first versions", func() bool { return len(h.versions("p1")) == 1 })

	restart := func(old *corev1.Pod, at time.Time, imageID string) *corev1.Pod {
		n := pod("p1", "rs1", "web-config", at, imageID)
		feed.changed("c1", "pods", bus.Updated, old, n)
		return n
	}
	// A crash loop: the same image and config. Nothing.
	p2 := restart(p.DeepCopy(), t0.Add(time.Minute), "web@sha256:aaaaaaaaaaaaaaaa")
	// The ConfigMap is edited; the next start reads it.
	feed.set("c1", "configmaps", configMap("web-config", "debug"))
	p3 := restart(p2.DeepCopy(), t0.Add(2*time.Minute), "web@sha256:aaaaaaaaaaaaaaaa")
	// The tag moves in the registry.
	restart(p3.DeepCopy(), t0.Add(3*time.Minute), "web@sha256:bbbbbbbbbbbbbbbb")

	h.waitFor("three records", func() bool { return len(h.changes()) == 3 })
	var effective, digest []store.Change
	for _, c := range h.changes() {
		switch c.Op {
		case store.OpEffective:
			effective = append(effective, c)
		case store.OpUpdated:
			digest = append(digest, c)
		}
	}
	if len(effective) != 2 || len(digest) != 1 {
		t.Fatalf("effective %+v\ndigest %+v", effective, digest)
	}
	// Lists leave diffs out; one change has its own.
	slices.SortFunc(effective, func(a, b store.Change) int { return strings.Compare(a.ResourceVersion, b.ResourceVersion) })
	full, err := h.db.Change(context.Background(), "c1", effective[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if c := full; c.Summary != "web started with changed configmap/web-config" || !slices.Equal(c.Risk, []string{"config"}) ||
		c.Owner == nil || c.Owner.UID != "d1" || len(c.Diff) != 1 || c.Diff[0].Old != nil || c.Diff[0].New != nil {
		t.Errorf("config: %+v", c)
	}
	if c := effective[1]; c.Summary != "web started with image sha256:bbbbbbbbbbbb" {
		t.Errorf("image: %+v", c)
	}
	if c := digest[0]; c.Resource.UID != "d1" || c.Summary != "web:latest now resolves to sha256:bbbbbbbbbbbb (was sha256:aaaaaaaaaaaa)" ||
		c.Actor.Class != ClassUnknown {
		t.Errorf("digest: %+v", c)
	}
}

// No ConfigMap or Secret value reaches the database file or the log, run
// through the collector's transform and the ledger as Opscope runs them.
// (The answers that read history come in C5 and C6, and add to this.)
func TestNoValuesReachTheStore(t *testing.T) {
	values := []string{"hunter2-not-real", "s3cr3t-token-not-real", "db.internal.example", "debug-level-value"}
	secret := func(rv, token string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "shop", UID: "s1", ResourceVersion: rv},
			Data: map[string][]byte{"password": []byte(values[0]), "token": []byte(token)}}
	}
	cm := func(rv, level string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "shop", UID: "c1", ResourceVersion: rv},
			Data: map[string]string{"DB_HOST": values[2], "LOG_LEVEL": level}}
	}
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	feed.set("c1", "secrets", secret("1", "old"))
	feed.set("c1", "configmaps", cm("1", "info"))
	dir := t.TempDir()
	h := start(t, feed, dir)
	h.waitFor("the first versions", func() bool { return len(h.versions("s1")) == 1 && len(h.versions("c1")) == 1 })
	feed.changed("c1", "secrets", bus.Updated, secret("1", "old"), secret("2", values[1]))
	feed.changed("c1", "configmaps", bus.Updated, cm("1", "info"), cm("2", values[3]))
	feed.changed("c1", "secrets", bus.Deleted, secret("2", values[1]), nil)
	h.waitFor("three changes", func() bool { return len(h.changes()) == 3 })
	for _, c := range h.changes() {
		full, err := h.db.Change(context.Background(), "c1", c.ID)
		if err != nil || full.Op == store.OpUpdated && len(full.Diff) == 0 {
			t.Errorf("expected a described change: %+v %v", full, err)
		}
		for _, f := range full.Diff {
			if f.Old != nil || f.New != nil {
				t.Errorf("%s has a value in its diff", f.Path)
			}
		}
	}
	h.stop()

	var all []byte
	files, _ := filepath.Glob(filepath.Join(dir, "opscope.db*"))
	for _, f := range files {
		b, _ := os.ReadFile(f)
		all = append(all, b...)
	}
	all = append(all, h.log.Bytes()...)
	for _, v := range values {
		for _, form := range []string{v, base64.StdEncoding.EncodeToString([]byte(v))} {
			if bytes.Contains(all, []byte(form)) {
				t.Errorf("%q is in the database or the log", form)
			}
		}
	}
	if !bytes.Contains(all, []byte("SQLite format 3")) {
		t.Fatal("the database file wasn't read")
	}
}

func signalJSON(t *testing.T, s signals.Signal) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Signals and health from the bus are kept; a signal still open after a
// restart, which the engine raises again with the same start, stays one
// occurrence.
func TestLedgerKeepsSignalsAndHealth(t *testing.T) {
	dir := t.TempDir()
	feed := newFeed()
	feed.set("c1", "namespaces", namespace("kube-system", "ks-1"))
	h := start(t, feed, dir)
	h.waitFor("the cluster's history", func() bool { _, err := h.db.Cluster(context.Background(), "c1"); return err == nil })

	opened := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	sig := signals.Signal{ID: "sig1", Type: "crash_loop", Severity: signals.Critical, Cluster: "c1",
		Resource: signals.Ref{UID: "p1", Resource: "pods", Kind: "Pod", Namespace: "shop", Name: "web-1"},
		Owner:    &signals.Ref{UID: "d1", Resource: "deployments", Kind: "Deployment", Namespace: "shop", Name: "web"},
		Message:  "Restarted 3 times", FirstSeen: opened, LastSeen: opened, Count: 3, State: signals.Open,
		Evidence: []signals.Evidence{{Source: "field", Field: "status.containerStatuses[app].restartCount", Value: "3"}}}
	feed.bus.Publish(bus.SignalRaised{Cluster: "c1", ID: "sig1", At: opened, Signal: signalJSON(t, sig)})
	feed.bus.Publish(bus.HealthChanged{Cluster: "c1", UID: "p1", From: signals.Healthy, To: signals.Failing, At: opened, Signals: []string{"sig1"}})
	occurrences := func() []store.Occurrence {
		o, _ := h.db.Occurrences(context.Background(), store.OccurrenceQuery{Cluster: "c1"})
		return o
	}
	h.waitFor("the occurrence", func() bool { return len(occurrences()) == 1 })
	if o := occurrences()[0]; o.Message != "Restarted 3 times" || o.Owner == nil || o.Owner.UID != "d1" || !o.Opened.Equal(opened) {
		t.Errorf("%+v", o)
	}
	ts, _ := h.db.Transitions(context.Background(), store.TransitionQuery{Cluster: "c1"})
	if len(ts) != 1 || ts[0].To != signals.Failing || !slices.Equal(ts[0].Signals, []string{"sig1"}) {
		t.Errorf("transitions %+v", ts)
	}
	h.stop()

	// After the restart, history says it was open; the engine finds it
	// still open, and raises it again as the same occurrence.
	h = start(t, feed, dir)
	defer h.stop()
	hist := NewLedger(h.db, feed, slog.New(slog.DiscardHandler)).History()
	open, err := hist.Open(context.Background(), "c1")
	if err != nil || len(open) != 1 || open[0].ID != "sig1" || !open[0].FirstSeen.Equal(opened) || open[0].Title == "" {
		t.Fatalf("open after the restart: %+v %v", open, err)
	}
	if hist.Stopped().IsZero() {
		t.Error("the restart knows when Opscope stopped")
	}
	h.waitFor("the restart's gap: the new ledger has the cluster", func() bool {
		gaps, _ := h.db.Gaps(context.Background(), "c1", time.Time{}, time.Time{})
		return len(gaps) == 1
	})
	sig.Count, sig.LastSeen = 9, time.Now().Truncate(time.Millisecond)
	feed.bus.Publish(bus.SignalRaised{Cluster: "c1", ID: "sig1", At: time.Now(), Signal: signalJSON(t, sig)})
	h.waitFor("the count to move on", func() bool { o := occurrences(); return len(o) == 1 && o[0].Count == 9 })

	// It resolves while Opscope is stopped: closed between.
	stopped := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	resolvedAt := time.Now().Truncate(time.Millisecond)
	sig.State, sig.Resolved, sig.ResolvedFrom = signals.Resolved, &resolvedAt, &stopped
	feed.bus.Publish(bus.SignalResolved{Cluster: "c1", ID: "sig1", At: resolvedAt, From: stopped, Signal: signalJSON(t, sig)})
	h.waitFor("the resolve", func() bool { o := occurrences(); return len(o) == 1 && !o[0].Resolved.IsZero() })
	if o := occurrences()[0]; !o.ResolvedFrom.Equal(stopped) {
		t.Errorf("resolved between: %+v", o)
	}
	resolved, _ := hist.Resolved(context.Background(), "c1")
	if len(resolved) != 1 || resolved[0].ResolvedFrom == nil || resolved[0].State != signals.Resolved {
		t.Errorf("the Issues page's Resolved tab: %+v", resolved)
	}
}

func TestLedgerPinsLastKnownGood(t *testing.T) {
	ctx := context.Background()
	db := lkgStore(t, t.TempDir())
	l := NewLedger(db, newFeed(), slog.New(slog.DiscardHandler))
	db.Write(ctx, store.Batch{Versions: []store.Version{webVersion(1, mins(0), "")}})
	e := &entry{ref: webVersion(1, mins(0), "").Resource, version: 1, seen: mins(0), lkg: -1}
	c := &ledgerCluster{id: "c1", index: map[string]*entry{"d1": e}, health: map[string]store.Transition{}, readyAt: mins(0)}

	l.pinLastKnownGood(ctx, c, mins(3))
	if e.lkg != -1 {
		t.Fatal("not healthy for five minutes yet")
	}
	l.pinLastKnownGood(ctx, c, mins(6))
	pinned := func() []int {
		vs, _ := db.Versions(ctx, "c1", "d1")
		var out []int
		for _, v := range vs {
			if v.Pinned {
				out = append(out, v.Version)
			}
		}
		return out
	}
	if !slices.Equal(pinned(), []int{1}) || e.lkg != 1 {
		t.Fatalf("pinned %v", pinned())
	}
	// A new version, healthy for five minutes: it's pinned, the old one let go.
	db.Write(ctx, store.Batch{Versions: []store.Version{webVersion(2, mins(10), "")}})
	e.version, e.seen = 2, mins(10)
	l.pinLastKnownGood(ctx, c, mins(16))
	if !slices.Equal(pinned(), []int{2}) {
		t.Errorf("pinned %v", pinned())
	}
	// Failing now: nothing changes.
	db.Write(ctx, store.Batch{Versions: []store.Version{webVersion(3, mins(20), "")}})
	e.version, e.seen = 3, mins(20)
	c.health["d1"] = store.Transition{UID: "d1", To: signals.Failing, At: mins(21)}
	l.pinLastKnownGood(ctx, c, mins(40))
	if !slices.Equal(pinned(), []int{2}) {
		t.Errorf("pinned %v", pinned())
	}
}
