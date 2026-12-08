package storetest

// The time machine's part of the suite (docs/design/time-machine.md, M1):
// the state at a moment, and retention that keeps every moment of its
// window whole.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"opscope/internal/store"
)

// objectsAt collects ObjectsAt's answer as UID → version, checking the
// order and that every version comes with its object.
func objectsAt(t *testing.T, s store.Store, q store.ObjectsQuery) map[string]int {
	t.Helper()
	got := map[string]int{}
	var order []string
	err := s.ObjectsAt(context.Background(), q, func(v store.Version) error {
		if len(v.Object) == 0 {
			t.Errorf("%s/%d without its object", v.Resource.UID, v.Version)
		}
		if v.Deleted {
			t.Errorf("%s/%d is a deletion", v.Resource.UID, v.Version)
		}
		got[v.Resource.UID] = v.Version
		order = append(order, v.Resource.UID)
		return nil
	})
	if err != nil {
		t.Fatalf("ObjectsAt(%+v): %v", q, err)
	}
	if !slices.IsSorted(order) {
		t.Errorf("ObjectsAt(%+v) not in UID order: %v", q, order)
	}
	return got
}

func objectsAtMoments(t *testing.T, s store.Store) {
	ctx := context.Background()
	v := func(uid, resource, ns string, n int, seen time.Time) store.Version {
		return store.Version{Cluster: "c1", Resource: ref(uid, resource, ns, uid), Version: n,
			ResourceVersion: fmt.Sprint(n), Seen: seen, Object: json.RawMessage(fmt.Sprintf(`{"v":%d}`, n))}
	}
	gone := v("a", "deployments", "shop", 3, at(2*time.Hour))
	gone.Deleted = true
	other := v("x", "deployments", "shop", 1, at(0))
	other.Cluster = "c2"
	write(t, s, store.Batch{Versions: []store.Version{
		v("a", "deployments", "shop", 1, at(0)), v("a", "deployments", "shop", 2, at(time.Hour)), gone,
		v("b", "pods", "shop", 1, at(30*time.Minute)),
		v("n", "nodes", "", 1, at(0)),
		v("o", "deployments", "other", 1, at(0)),
		other,
	}})
	for _, tc := range []struct {
		name string
		q    store.ObjectsQuery
		want map[string]int
	}{
		{"before anything", store.ObjectsQuery{At: at(-time.Minute)}, map[string]int{}},
		{"at a version's exact time", store.ObjectsQuery{At: at(0)}, map[string]int{"a": 1, "n": 1, "o": 1}},
		{"between versions", store.ObjectsQuery{At: at(45 * time.Minute)}, map[string]int{"a": 1, "b": 1, "n": 1, "o": 1}},
		{"after a change", store.ObjectsQuery{At: at(time.Hour)}, map[string]int{"a": 2, "b": 1, "n": 1, "o": 1}},
		{"at its deletion", store.ObjectsQuery{At: at(2 * time.Hour)}, map[string]int{"b": 1, "n": 1, "o": 1}},
		{"now", store.ObjectsQuery{}, map[string]int{"b": 1, "n": 1, "o": 1}},
		{"one namespace", store.ObjectsQuery{Namespaces: []string{"shop"}, At: at(time.Hour)}, map[string]int{"a": 2, "b": 1}},
		{"a namespace and cluster-wide", store.ObjectsQuery{Namespaces: []string{"", "shop"}, At: at(time.Hour)},
			map[string]int{"a": 2, "b": 1, "n": 1}},
		{"kinds", store.ObjectsQuery{Resources: []string{"pods", "nodes"}, At: at(time.Hour)}, map[string]int{"b": 1, "n": 1}},
		{"empty lists don't filter", store.ObjectsQuery{Namespaces: []string{}, Resources: []string{}, At: at(time.Hour)},
			map[string]int{"a": 2, "b": 1, "n": 1, "o": 1}},
	} {
		tc.q.Cluster = "c1"
		if got := objectsAt(t, s, tc.q); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	// Without objects: the same objects and versions, and no bodies.
	n := 0
	s.ObjectsAt(ctx, store.ObjectsQuery{Cluster: "c1", At: at(time.Hour), WithoutObjects: true}, func(v store.Version) error {
		n++
		if v.Object != nil || v.Version == 0 {
			t.Errorf("without objects: %+v", v)
		}
		return nil
	})
	if n != 4 {
		t.Errorf("without objects: %d objects, want 4", n)
	}
	var obj string
	s.ObjectsAt(ctx, store.ObjectsQuery{Cluster: "c1", Namespaces: []string{"shop"}, At: at(90 * time.Minute)},
		func(v store.Version) error {
			if v.Resource.UID == "a" {
				obj = string(v.Object)
			}
			return nil
		})
	if obj != `{"v":2}` {
		t.Errorf("a's object at 90m: %s", obj)
	}
	stop := errors.New("stop")
	if err := s.ObjectsAt(ctx, store.ObjectsQuery{Cluster: "c1"}, func(store.Version) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("fn's error: %v", err)
	}
}

func completeSince(t *testing.T, s store.Store) {
	ctx := context.Background()
	if _, err := s.CompleteSince(ctx, "c1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown cluster: %v, want ErrNotFound", err)
	}
	day := 24 * time.Hour
	now := at(100 * day)
	s.SetCluster(ctx, store.Cluster{ID: "c1", Since: at(0)})
	s.SetCluster(ctx, store.Cluster{ID: "young", Since: now.Add(-day)})
	all := func(t0 time.Time) map[string]time.Time {
		return map[string]time.Time{store.ClassChanges: t0, store.ClassPods: t0, store.ClassHealth: t0}
	}
	if got, err := s.CompleteSince(ctx, "c1"); err != nil || !reflect.DeepEqual(got, all(at(0))) {
		t.Errorf("before retention: %v, %v; want when history began", got, err)
	}
	if _, err := s.Retain(ctx, store.DefaultPolicy, now); err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Time{store.ClassChanges: now.Add(-14 * day), store.ClassPods: now.Add(-3 * day),
		store.ClassHealth: now.Add(-30 * day)}
	if got, _ := s.CompleteSince(ctx, "c1"); !reflect.DeepEqual(got, want) {
		t.Errorf("after retention:\n got %v\nwant %v", got, want)
	}
	// MarkComplete raises it, never lowers it.
	s.MarkComplete(ctx, "young", now.Add(-day+time.Minute))
	s.MarkComplete(ctx, "young", now.Add(-2*day))
	if got, _ := s.CompleteSince(ctx, "young"); !reflect.DeepEqual(got, all(now.Add(-day+time.Minute))) {
		t.Errorf("after MarkComplete: %v", got)
	}
	s.MarkComplete(ctx, "young", now.Add(-day))
	// A cluster whose history is younger than the window is whole since it
	// began, or since its first lists were recorded.
	if got, _ := s.CompleteSince(ctx, "young"); !reflect.DeepEqual(got, all(now.Add(-day+time.Minute))) {
		t.Errorf("young cluster: %v", got)
	}
	// A run with an earlier clock, or a longer policy, never moves it back.
	if _, err := s.Retain(ctx, store.Policy{Changes: 60 * day}, now.Add(-day)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.CompleteSince(ctx, "c1"); !reflect.DeepEqual(got, want) {
		t.Errorf("after a longer policy: %v, want %v", got, want)
	}
	// Removing a cluster removes what retention recorded about it.
	s.DeleteCluster(ctx, "c1")
	s.SetCluster(ctx, store.Cluster{ID: "c1", Since: at(0)})
	if got, _ := s.CompleteSince(ctx, "c1"); !reflect.DeepEqual(got, all(at(0))) {
		t.Errorf("after removing the cluster: %v", got)
	}
}

// history is a generated month of a cluster's history: objects in both
// retention classes, changed every few hours to days, some deleted, with
// health transitions. Objects are random text, so they don't compress and
// size caps bite.
type history struct {
	now     time.Time
	batch   store.Batch
	moments []time.Time
}

func generate(objects int) history {
	day := 24 * time.Hour
	h := history{now: at(30 * day)}
	x := uint32(7)
	rnd := func(n int) int {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		return int(x % uint32(n))
	}
	blob := func() json.RawMessage {
		b := []byte(`"`)
		for len(b) < 600 {
			b = append(b, "abcdefghijklmnopqrstuvwxyz0123456789"[rnd(36)])
		}
		return append(b, '"')
	}
	for i := range objects {
		resource := "deployments"
		if i%3 == 0 {
			resource = "pods"
		}
		uid := fmt.Sprintf("u%03d", i)
		r := ref(uid, resource, "shop", uid)
		seen := at(time.Duration(rnd(5*24)) * time.Hour) // the first ones exist from the start
		health := "healthy"
		for n := 1; seen.Before(h.now); n++ {
			v := store.Version{Cluster: "c1", Resource: r, Version: n, ResourceVersion: fmt.Sprint(n), Seen: seen, Object: blob()}
			if n > 1 && rnd(12) == 0 {
				v.Deleted = true
			}
			h.batch.Versions = append(h.batch.Versions, v)
			if rnd(3) == 0 {
				next := []string{"healthy", "degraded", "failing"}[rnd(3)]
				if next != health {
					h.batch.Transitions = append(h.batch.Transitions, store.Transition{Cluster: "c1", UID: uid,
						From: health, To: next, At: seen.Add(time.Minute)})
					health = next
				}
			}
			if v.Deleted {
				break
			}
			seen = seen.Add(time.Duration(1+rnd(5*24)) * time.Hour)
		}
	}
	for m := at(0); !m.After(h.now); m = m.Add(5 * time.Hour) {
		h.moments = append(h.moments, m)
	}
	return h
}

// moment is what a store says about one moment: each object's version and,
// for those objects, their health.
type moment struct {
	objects map[string]int
	health  map[string]string
}

func read(t *testing.T, s store.Store, m time.Time, resources []string) moment {
	t.Helper()
	got := moment{objects: objectsAt(t, s, store.ObjectsQuery{Cluster: "c1", Resources: resources, At: m}), health: map[string]string{}}
	ts, err := s.Transitions(context.Background(), store.TransitionQuery{Cluster: "c1", Until: m})
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range ts { // oldest first: the last one per object wins
		if _, ok := got.objects[tr.UID]; ok {
			got.health[tr.UID] = tr.To
		}
	}
	return got
}

// windowStaysWhole: after retention, every moment CompleteSince covers
// reads exactly as it did before.
func windowStaysWhole(t *testing.T, s store.Store, p store.Policy, bySize bool) {
	ctx := context.Background()
	h := generate(120)
	write(t, s, h.batch)
	s.SetCluster(ctx, store.Cluster{ID: "c1", Since: at(0)})
	classes := map[string][]string{store.ClassPods: {"pods"}, store.ClassChanges: {"deployments"}}
	before := map[string][]moment{}
	for class, resources := range classes {
		for _, m := range h.moments {
			before[class] = append(before[class], read(t, s, m, resources))
		}
	}
	if bySize {
		p.MaxBytes = s.Status(ctx).Size / 2
	}
	r, err := s.Retain(ctx, p, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if (bySize && r.BySize == 0) || (!bySize && r.ByAge == 0) {
		t.Fatalf("retention removed nothing (%+v), so this tests nothing", r)
	}
	complete, err := s.CompleteSince(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, class := range slices.Sorted(maps.Keys(classes)) {
		for i, m := range h.moments {
			if m.Before(complete[class]) {
				continue
			}
			after := read(t, s, m, classes[class])
			if !reflect.DeepEqual(after.objects, before[class][i].objects) {
				t.Errorf("%s at %v: objects\n got %v\nwant %v", class, m, after.objects, before[class][i].objects)
			}
			if !m.Before(complete[store.ClassHealth]) && !reflect.DeepEqual(after.health, before[class][i].health) {
				t.Errorf("%s at %v: health\n got %v\nwant %v", class, m, after.health, before[class][i].health)
			}
			checked++
		}
	}
	if checked < 10 {
		t.Errorf("only %d moments were still covered (%v)", checked, complete)
	}
}

func windowStaysWholeByAge(t *testing.T, s store.Store) {
	day := 24 * time.Hour
	windowStaysWhole(t, s, store.Policy{Changes: 14 * day, Pods: 3 * day, Health: 10 * day}, false)
}

func windowStaysWholeBySize(t *testing.T, s store.Store) {
	windowStaysWhole(t, s, store.Policy{}, true)
}

func bookmarks(t *testing.T, s store.Store) {
	ctx := context.Background()
	if list, err := s.Bookmarks(ctx, "c1"); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("no bookmarks: %v, %v; want an empty list", list, err)
	}
	before := store.Bookmark{Cluster: "c1", ID: "b1", Namespace: "shop", Name: "before the 14:00 deploy", At: at(2 * time.Hour), Created: at(5 * time.Hour)}
	whole := store.Bookmark{Cluster: "c1", ID: "b2", Name: "night of the outage", At: at(time.Hour), Created: at(5 * time.Hour)}
	other := store.Bookmark{Cluster: "c2", ID: "b1", Name: "another cluster's", At: at(0), Created: at(0)}
	for _, b := range []store.Bookmark{before, whole, other} {
		if err := s.SetBookmark(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := s.Bookmarks(ctx, "c1")
	if !reflect.DeepEqual(list, []store.Bookmark{whole, before}) {
		t.Errorf("c1's bookmarks, oldest moment first:\n got %+v\nwant %+v", list, []store.Bookmark{whole, before})
	}
	// Renamed: the same ID replaces it.
	before.Name = "before the deploy"
	s.SetBookmark(ctx, before)
	if list, _ := s.Bookmarks(ctx, "c1"); len(list) != 2 || list[1].Name != "before the deploy" {
		t.Errorf("after renaming: %+v", list)
	}
	if err := s.DeleteBookmark(ctx, "c1", "b1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBookmark(ctx, "c1", "b1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleting it again: %v, want ErrNotFound", err)
	}
	if list, _ := s.Bookmarks(ctx, "c2"); len(list) != 1 {
		t.Errorf("another cluster's bookmarks: %+v", list)
	}
	// Removing a cluster removes its bookmarks.
	s.SetCluster(ctx, store.Cluster{ID: "c2", Since: at(0)})
	s.DeleteCluster(ctx, "c2")
	if list, _ := s.Bookmarks(ctx, "c2"); len(list) != 0 {
		t.Errorf("a removed cluster's bookmarks: %+v", list)
	}
}
