// Package storetest is the conformance suite every store backend runs, so
// the embedded store and Postgres (v1.9) can't drift apart. A backend's
// tests call Run with a function that opens a fresh, empty store.
package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"opscope/internal/store"
)

// Open returns a fresh, empty store, closed by the test's cleanup.
type Open func(t *testing.T) store.Store

// Run runs the whole suite.
func Run(t *testing.T, open Open) {
	tests := []struct {
		name string
		fn   func(*testing.T, store.Store)
	}{
		{"ChangeRoundTrip", changeRoundTrip},
		{"WritesAreIdempotent", writesAreIdempotent},
		{"ChangesPageNewestFirst", changesPageNewestFirst},
		{"ChangeFilters", changeFilters},
		{"CountChanges", countChanges},
		{"BadCursor", badCursor},
		{"Versions", versions},
		{"Named", named},
		{"Latest", latest},
		{"Pin", pin},
		{"ObjectsAt", objectsAtMoments},
		{"CompleteSince", completeSince},
		{"Bookmarks", bookmarks},
		{"WindowStaysWholeByAge", windowStaysWholeByAge},
		{"WindowStaysWholeBySize", windowStaysWholeBySize},
		{"Gaps", gaps},
		{"Transitions", transitions},
		{"Occurrences", occurrences},
		{"Clusters", clusters},
		{"Heartbeat", heartbeat},
		{"RetainByAge", retainByAge},
		{"RetainBySize", retainBySize},
		{"BatchIsAtomic", batchIsAtomic},
		{"Status", status},
		{"Closed", closed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.fn(t, open(t)) })
	}
}

// t0 is a fixed time, so tests don't depend on the clock. Stores keep
// milliseconds.
var t0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func at(d time.Duration) time.Time { return t0.Add(d) }

func ref(uid, resource, ns, name string) store.Ref {
	kinds := map[string]string{"deployments": "Deployment", "pods": "Pod", "configmaps": "ConfigMap", "nodes": "Node"}
	return store.Ref{UID: uid, Resource: resource, Kind: kinds[resource], Namespace: ns, Name: name}
}

func change(id, uid, resource string, seen time.Time) store.Change {
	return store.Change{
		ID: id, Cluster: "c1", Resource: ref(uid, resource, "shop", "web-"+uid), Op: store.OpUpdated, Version: 2,
		ResourceVersion: "100", Seen: seen, Actor: store.Actor{Class: "person", Managers: []string{"kubectl-edit"}},
		Risk: []string{"image"}, Summary: "image web:1 → web:2",
	}
}

func write(t *testing.T, s store.Store, b store.Batch) {
	t.Helper()
	if err := s.Write(context.Background(), b); err != nil {
		t.Fatalf("Write: %v", err)
	}
}

func ids(cs []store.Change) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func changeRoundTrip(t *testing.T, s store.Store) {
	ctx := context.Background()
	owner := ref("d1", "deployments", "shop", "web")
	c := store.Change{
		ID: "ch1", Cluster: "c1", Resource: ref("p1", "pods", "shop", "web-1"), Owner: &owner, Op: store.OpUpdated,
		Version: 3, ResourceVersion: "4711", Seen: at(1500 * time.Microsecond),
		Between: &store.Range{From: at(-time.Hour), To: at(-time.Minute)},
		Actor: store.Actor{Class: "automation", Managers: []string{"helm"}, Source: &store.Source{Tool: "helm", Name: "shop"},
			Evidence: []string{"managedFields[helm] 09:59:01"}},
		Risk:    []string{"resources", "image"},
		Summary: "memory limit 512Mi → 256Mi",
		Diff: []store.Field{{Path: "spec.containers[web].resources.limits.memory", Op: "change",
			Old: json.RawMessage(`"512Mi"`), New: json.RawMessage(`"256Mi"`)}},
	}
	write(t, s, store.Batch{Changes: []store.Change{c}})

	got, err := s.Change(ctx, "c1", "ch1")
	if err != nil {
		t.Fatal(err)
	}
	want := c
	want.Seen = at(time.Millisecond) // stores keep milliseconds
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Change:\n got %+v\nwant %+v", got, want)
	}

	page, err := s.Changes(ctx, store.ChangeQuery{Cluster: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Next != "" {
		t.Fatalf("Changes: %+v", page)
	}
	if page.Items[0].Diff != nil {
		t.Error("lists leave the diff out")
	}
	want.Diff = nil
	if !reflect.DeepEqual(page.Items[0], want) {
		t.Errorf("listed change:\n got %+v\nwant %+v", page.Items[0], want)
	}

	if _, err := s.Change(ctx, "c1", "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing change: %v, want ErrNotFound", err)
	}
	if _, err := s.Change(ctx, "c2", "ch1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another cluster's change: %v, want ErrNotFound", err)
	}
	// A change with nothing optional set comes back with an empty risk list.
	bare := store.Change{ID: "ch2", Cluster: "c1", Resource: ref("x", "nodes", "", "n1"), Op: store.OpCreated,
		Version: 1, Seen: at(0), Actor: store.Actor{Class: "unknown"}}
	write(t, s, store.Batch{Changes: []store.Change{bare}})
	got, err = s.Change(ctx, "c1", "ch2")
	if err != nil {
		t.Fatal(err)
	}
	if got.Owner != nil || got.Between != nil || got.Diff != nil || got.Risk == nil || len(got.Risk) != 0 {
		t.Errorf("bare change: %+v", got)
	}
}

func writesAreIdempotent(t *testing.T, s store.Store) {
	ctx := context.Background()
	b := store.Batch{
		Changes:     []store.Change{change("a", "u1", "deployments", at(0))},
		Versions:    []store.Version{{Cluster: "c1", Resource: ref("u1", "deployments", "shop", "web"), Version: 1, Seen: at(0), Object: json.RawMessage(`{"a":1}`)}},
		Gaps:        []store.Gap{{Cluster: "c1", From: at(0), To: at(time.Minute), Reason: "relist"}},
		Transitions: []store.Transition{{Cluster: "c1", UID: "u1", From: "healthy", To: "failing", At: at(0)}},
	}
	write(t, s, b)
	write(t, s, b)
	page, _ := s.Changes(ctx, store.ChangeQuery{Cluster: "c1"})
	vs, _ := s.Versions(ctx, "c1", "u1")
	gs, _ := s.Gaps(ctx, "c1", time.Time{}, time.Time{})
	ts, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1"})
	if len(page.Items) != 1 || len(vs) != 1 || len(gs) != 1 || len(ts) != 1 {
		t.Errorf("after writing twice: %d changes, %d versions, %d gaps, %d transitions; want one each",
			len(page.Items), len(vs), len(gs), len(ts))
	}
}

func changesPageNewestFirst(t *testing.T, s store.Store) {
	ctx := context.Background()
	var b store.Batch
	var want []string
	for i := range 250 {
		// Pairs share a time, so the order within a millisecond is tested too.
		id := fmt.Sprintf("c%03d", i)
		b.Changes = append(b.Changes, change(id, "u", "deployments", at(time.Duration(i/2)*time.Second)))
		want = append(want, id)
	}
	write(t, s, b)
	slices.Reverse(want)
	var got []string
	q := store.ChangeQuery{Cluster: "c1", Limit: 100}
	for pages := 0; ; pages++ {
		page, err := s.Changes(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ids(page.Items)...)
		if page.Next == "" {
			if pages != 2 {
				t.Errorf("%d pages, want 3", pages+1)
			}
			break
		}
		q.Cursor = page.Next
	}
	if !slices.Equal(got, want) {
		t.Errorf("paged changes not newest first, or with gaps or repeats:\n got %v\nwant %v", got, want)
	}
	page, _ := s.Changes(ctx, store.ChangeQuery{Cluster: "c1"})
	if len(page.Items) != store.DefaultLimit {
		t.Errorf("default page: %d, want %d", len(page.Items), store.DefaultLimit)
	}
}

func changeFilters(t *testing.T, s store.Store) {
	ctx := context.Background()
	owner := ref("d1", "deployments", "shop", "web")
	mk := func(id, uid, resource, ns, actor, op string, risk []string, seen time.Time, own bool) store.Change {
		c := change(id, uid, resource, seen)
		c.Resource.Namespace, c.Actor.Class, c.Op, c.Risk = ns, actor, op, risk
		if own {
			c.Owner = &owner
		}
		return c
	}
	write(t, s, store.Batch{Changes: []store.Change{
		mk("1", "d1", "deployments", "shop", "automation", "updated", []string{"image", "env"}, at(0), false),
		mk("2", "p1", "pods", "shop", "controller", "created", []string{"lifecycle"}, at(time.Minute), true),
		mk("3", "p1", "pods", "shop", "unknown", "effective", []string{"config"}, at(2*time.Minute), true),
		mk("4", "cm1", "configmaps", "shop", "person", "updated", []string{"config"}, at(3*time.Minute), false),
		mk("5", "cm2", "configmaps", "other", "person", "updated", []string{"metadata"}, at(4*time.Minute), false),
		mk("6", "n1", "nodes", "", "person", "updated", []string{"scheduling"}, at(5*time.Minute), false),
	}})
	// A change in another cluster is never listed.
	other := mk("7", "d1", "deployments", "shop", "person", "updated", []string{"image"}, at(0), false)
	other.Cluster = "c2"
	write(t, s, store.Batch{Changes: []store.Change{other}})

	for _, tc := range []struct {
		name string
		q    store.ChangeQuery
		want []string
	}{
		{"all", store.ChangeQuery{}, []string{"6", "5", "4", "3", "2", "1"}},
		{"uid", store.ChangeQuery{UID: "p1"}, []string{"3", "2"}},
		{"owner", store.ChangeQuery{Owner: "d1"}, []string{"3", "2"}},
		{"namespace", store.ChangeQuery{Namespace: "shop"}, []string{"4", "3", "2", "1"}},
		{"resources", store.ChangeQuery{Resources: []string{"configmaps", "nodes"}}, []string{"6", "5", "4"}},
		{"actors", store.ChangeQuery{Actors: []string{"person", "automation"}}, []string{"6", "5", "4", "1"}},
		{"risk, any of", store.ChangeQuery{Risk: []string{"config", "env"}}, []string{"4", "3", "1"}},
		{"risk, whole tags only", store.ChangeQuery{Risk: []string{"conf"}}, []string{}},
		{"ops", store.ChangeQuery{Ops: []string{"created", "effective"}}, []string{"3", "2"}},
		{"since and until", store.ChangeQuery{Since: at(time.Minute), Until: at(3 * time.Minute)}, []string{"4", "3", "2"}},
		{"no pods", store.ChangeQuery{NoPods: true}, []string{"6", "5", "4", "1"}},
		{"no owned", store.ChangeQuery{NoOwned: true}, []string{"6", "5", "4", "1"}},
		{"combined", store.ChangeQuery{Namespace: "shop", NoPods: true, Actors: []string{"person"}}, []string{"4"}},
		{"text in the name, any case", store.ChangeQuery{Text: "CM"}, []string{"5", "4"}},
		{"text in the namespace", store.ChangeQuery{Text: "othe"}, []string{"5"}},
		{"text in the kind", store.ChangeQuery{Text: "node"}, []string{"6"}},
		{"text in the summary", store.ChangeQuery{Text: "web:2", NoOwned: true}, []string{"6", "5", "4", "1"}},
		{"text in the actor", store.ChangeQuery{Text: "kubectl-edit", UID: "d1"}, []string{"1"}},
		{"text is not a pattern", store.ChangeQuery{Text: "web_%"}, []string{}},
	} {
		tc.q.Cluster = "c1"
		page, err := s.Changes(ctx, tc.q)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := ids(page.Items); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func countChanges(t *testing.T, s store.Store) {
	ctx := context.Background()
	mk := func(id, actor string, seen time.Time) store.Change {
		c := change(id, "u"+id, "deployments", seen)
		c.Actor.Class = actor
		return c
	}
	write(t, s, store.Batch{Changes: []store.Change{
		mk("1", "person", at(0)),
		mk("2", "person", at(9*time.Minute)),
		mk("3", "controller", at(5*time.Minute)),
		mk("4", "automation", at(25*time.Minute)),
		mk("5", "person", at(-time.Minute)), // before the start
	}})
	got, err := s.CountChanges(ctx, store.ChangeQuery{Cluster: "c1", Since: at(0)}, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.Count{{From: at(0), Class: "controller", N: 1}, {From: at(0), Class: "person", N: 2},
		{From: at(20 * time.Minute), Class: "automation", N: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("counts:\n got %+v\nwant %+v", got, want)
	}
	// The same filters as Changes.
	got, err = s.CountChanges(ctx, store.ChangeQuery{Cluster: "c1", Since: at(0), Actors: []string{"person"}}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if want := []store.Count{{From: at(0), Class: "person", N: 2}}; !reflect.DeepEqual(got, want) {
		t.Errorf("filtered counts: %+v, want %+v", got, want)
	}
	if _, err := s.CountChanges(ctx, store.ChangeQuery{Cluster: "c1"}, time.Hour); err == nil {
		t.Error("counting with no start should fail")
	}
}

func badCursor(t *testing.T, s store.Store) {
	_, err := s.Changes(context.Background(), store.ChangeQuery{Cluster: "c1", Cursor: "not-a-cursor!"})
	if !errors.Is(err, store.ErrBadCursor) {
		t.Errorf("bad cursor: %v, want ErrBadCursor", err)
	}
}

func version(uid string, n int, seen time.Time, obj string) store.Version {
	return store.Version{Cluster: "c1", Resource: ref(uid, "deployments", "shop", "web"), Version: n,
		ResourceVersion: fmt.Sprint(100 + n), Seen: seen, Object: json.RawMessage(obj)}
}

func versions(t *testing.T, s store.Store) {
	ctx := context.Background()
	write(t, s, store.Batch{Versions: []store.Version{
		version("u1", 1, at(0), `{"spec":{"replicas":1}}`),
		version("u1", 2, at(time.Hour), `{"spec":{"replicas":2}}`),
		version("u1", 3, at(2*time.Hour), `{"spec":{"replicas":3}}`),
	}})
	list, err := s.Versions(ctx, "c1", "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].Version != 1 || list[2].Version != 3 {
		t.Fatalf("Versions: %+v", list)
	}
	for _, v := range list {
		if v.Object != nil {
			t.Error("Versions leaves objects out")
		}
	}
	if list[1].ResourceVersion != "102" || !list[1].Seen.Equal(at(time.Hour)) || list[1].Resource.Name != "web" {
		t.Errorf("version 2: %+v", list[1])
	}

	v, err := s.Version(ctx, "c1", "u1", 2)
	if err != nil || string(v.Object) != `{"spec":{"replicas":2}}` {
		t.Errorf("Version 2: %s, %v", v.Object, err)
	}
	for _, tc := range []struct {
		at   time.Time
		want int
	}{
		{time.Time{}, 3},
		{at(90 * time.Minute), 2},
		{at(time.Hour), 2}, // at or before
		{at(10 * time.Hour), 3},
	} {
		v, err := s.VersionAt(ctx, "c1", "u1", tc.at)
		if err != nil || v.Version != tc.want || len(v.Object) == 0 {
			t.Errorf("VersionAt(%v): version %d, %v; want %d with its object", tc.at, v.Version, err, tc.want)
		}
	}
	if _, err := s.VersionAt(ctx, "c1", "u1", at(-time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("before the first version: %v, want ErrNotFound", err)
	}
	if _, err := s.Version(ctx, "c1", "u1", 9); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing version: %v, want ErrNotFound", err)
	}
	if list, err := s.Versions(ctx, "c1", "nope"); err != nil || len(list) != 0 || list == nil {
		t.Errorf("unknown object: %v, %v; want an empty list", list, err)
	}
}

func named(t *testing.T, s store.Store) {
	ctx := context.Background()
	old := version("old", 2, at(0), `{}`)
	old.Deleted = true
	write(t, s, store.Batch{Versions: []store.Version{
		version("old", 1, at(-time.Hour), `{}`), old,
		version("new", 1, at(time.Hour), `{}`),
		{Cluster: "c1", Resource: ref("x", "deployments", "shop", "api"), Version: 1, Seen: at(0), Object: json.RawMessage(`{}`)},
	}})
	list, err := s.Named(ctx, "c1", "deployments", "shop", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Resource.UID != "new" || list[1].Resource.UID != "old" || !list[1].Deleted || list[1].Version != 2 {
		t.Errorf("Named: %+v", list)
	}
}

func latest(t *testing.T, s store.Store) {
	ctx := context.Background()
	gone := version("gone", 2, at(time.Hour), `{"v":"last"}`)
	gone.Deleted = true
	write(t, s, store.Batch{Versions: []store.Version{
		version("a", 1, at(0), `{"v":1}`), version("a", 2, at(time.Hour), `{"v":2}`),
		version("b", 1, at(0), `{"v":"b"}`),
		version("gone", 1, at(0), `{}`), gone,
	}})
	other := version("c", 1, at(0), `{}`)
	other.Cluster = "c2"
	write(t, s, store.Batch{Versions: []store.Version{other}})
	got := map[string]string{}
	err := s.Latest(ctx, "c1", func(v store.Version) error {
		got[v.Resource.UID] = fmt.Sprintf("%d %s", v.Version, v.Object)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": `2 {"v":2}`, "b": `1 {"v":"b"}`}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Latest: %v, want %v", got, want)
	}
	stop := errors.New("stop")
	if err := s.Latest(ctx, "c1", func(store.Version) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("fn's error: %v", err)
	}
}

func pin(t *testing.T, s store.Store) {
	ctx := context.Background()
	write(t, s, store.Batch{Versions: []store.Version{version("u", 1, at(0), `{}`)}})
	if err := s.Pin(ctx, "c1", "u", 1, true); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Version(ctx, "c1", "u", 1); !v.Pinned {
		t.Error("not pinned")
	}
	if err := s.Pin(ctx, "c1", "u", 1, false); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Version(ctx, "c1", "u", 1); v.Pinned {
		t.Error("still pinned")
	}
	if err := s.Pin(ctx, "c1", "u", 2, true); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("pinning a missing version: %v, want ErrNotFound", err)
	}
}

func gaps(t *testing.T, s store.Store) {
	ctx := context.Background()
	write(t, s, store.Batch{Gaps: []store.Gap{
		{Cluster: "c1", Resource: "pods", From: at(0), To: at(time.Minute), Reason: "relist"},
		{Cluster: "c1", From: at(time.Hour), To: at(2 * time.Hour), Reason: store.GapOpscopeStopped},
		{Cluster: "c2", From: at(0), To: at(time.Hour), Reason: "unreachable"},
	}})
	all, _ := s.Gaps(ctx, "c1", time.Time{}, time.Time{})
	if len(all) != 2 || all[0].Resource != "pods" || all[1].Reason != store.GapOpscopeStopped || !all[1].To.Equal(at(2*time.Hour)) {
		t.Errorf("all gaps: %+v", all)
	}
	// Overlapping [30s, 90m]: both. [2m, 59m]: neither. Ends touching count.
	if got, _ := s.Gaps(ctx, "c1", at(30*time.Second), at(90*time.Minute)); len(got) != 2 {
		t.Errorf("overlapping: %+v", got)
	}
	if got, _ := s.Gaps(ctx, "c1", at(2*time.Minute), at(59*time.Minute)); len(got) != 0 || got == nil {
		t.Errorf("between gaps: %+v, want an empty list", got)
	}
	if got, _ := s.Gaps(ctx, "c1", at(time.Minute), at(time.Hour)); len(got) != 2 {
		t.Errorf("touching ends: %+v", got)
	}
}

func transitions(t *testing.T, s store.Store) {
	ctx := context.Background()
	write(t, s, store.Batch{Transitions: []store.Transition{
		{Cluster: "c1", UID: "u1", From: "healthy", To: "failing", At: at(0), Signals: []string{"s1", "s2"}},
		{Cluster: "c1", UID: "u1", From: "failing", To: "healthy", At: at(time.Hour)},
		{Cluster: "c1", UID: "u2", Namespace: "shop", From: "healthy", To: "degraded", At: at(30 * time.Minute), Signals: []string{"s3"}},
	}})
	if shop, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1", Namespace: "shop"}); len(shop) != 1 || shop[0].UID != "u2" || shop[0].Namespace != "shop" {
		t.Errorf("in shop: %+v", shop)
	}
	all, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1"})
	if len(all) != 3 || all[1].UID != "u2" || !slices.Equal(all[0].Signals, []string{"s1", "s2"}) || all[2].Signals != nil {
		t.Errorf("all: %+v", all)
	}
	one, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1", UID: "u1", Since: at(time.Minute)})
	if len(one) != 1 || one[0].To != "healthy" {
		t.Errorf("u1 since 1m: %+v", one)
	}
	until, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1", Until: at(30 * time.Minute)})
	if len(until) != 2 {
		t.Errorf("until 30m: %+v", until)
	}
	// Two transitions of one object in one millisecond: the second moves
	// the first on, and back where it started there was none.
	write(t, s, store.Batch{Transitions: []store.Transition{
		{Cluster: "c1", UID: "u3", From: "failing", To: "healthy", At: at(2 * time.Hour)},
		{Cluster: "c1", UID: "u3", From: "healthy", To: "failing", At: at(2 * time.Hour)},
		{Cluster: "c1", UID: "u4", From: "failing", To: "healthy", At: at(2 * time.Hour)},
	}})
	write(t, s, store.Batch{Transitions: []store.Transition{
		{Cluster: "c1", UID: "u4", From: "healthy", To: "degraded", At: at(2 * time.Hour), Signals: []string{"s4"}},
	}})
	same, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1", Since: at(2 * time.Hour)})
	if len(same) != 1 || same[0].UID != "u4" || same[0].From != "failing" || same[0].To != "degraded" || same[0].Signals[0] != "s4" {
		t.Errorf("two in one millisecond: %+v", same)
	}
	limited, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1", Limit: 1})
	if len(limited) != 1 || limited[0].UID != "u1" {
		t.Errorf("limit 1: %+v", limited)
	}
}

func occurrences(t *testing.T, s store.Store) {
	ctx := context.Background()
	o := store.Occurrence{Cluster: "c1", Signal: "sig1", Resource: ref("p1", "pods", "shop", "web-1"), Type: "crash_loop",
		Severity: "critical", Opened: at(0), Count: 1, Evidence: json.RawMessage(`[{"source":"field"}]`),
		Message: "Restarted 3 times", Owner: &store.Ref{UID: "d1", Resource: "deployments", Kind: "Deployment", Namespace: "shop", Name: "web"},
		LastSeen: at(time.Minute)}
	write(t, s, store.Batch{Occurrences: []store.Occurrence{o}})
	open, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1", Open: true})
	if len(open) != 1 || !open[0].Resolved.IsZero() || string(open[0].Evidence) != `[{"source":"field"}]` {
		t.Fatalf("open: %+v", open)
	}
	if !reflect.DeepEqual(open[0], o) {
		t.Errorf("round trip:\n got %+v\nwant %+v", open[0], o)
	}
	// The same occurrence again moves on: resolved, between a stop and a
	// restart, a higher count, a new message.
	o.Resolved, o.ResolvedFrom, o.Count, o.Message, o.LastSeen = at(time.Hour), at(50*time.Minute), 14, "Restarted 14 times", at(time.Hour)
	write(t, s, store.Batch{Occurrences: []store.Occurrence{o}})
	if all, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1"}); len(all) != 1 || !reflect.DeepEqual(all[0], o) {
		t.Errorf("updated round trip:\n got %+v\nwant %+v", all, o)
	}
	if open, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1", Open: true}); len(open) != 0 {
		t.Errorf("still open after resolving: %+v", open)
	}
	all, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1"})
	if len(all) != 1 || all[0].Count != 14 || !all[0].Resolved.Equal(at(time.Hour)) {
		t.Errorf("after update: %+v", all)
	}
	// It comes back: a second occurrence of the same signal.
	again := o
	again.Opened, again.Resolved, again.Count = at(2*time.Hour), time.Time{}, 1
	write(t, s, store.Batch{Occurrences: []store.Occurrence{again}})
	all, _ = s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1", Signal: "sig1"})
	if len(all) != 2 || !all[0].Opened.Equal(at(2*time.Hour)) {
		t.Errorf("two occurrences, newest first: %+v", all)
	}
	since, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1", Since: at(90 * time.Minute)})
	if len(since) != 1 || !since[0].Resolved.IsZero() {
		t.Errorf("resolved since 90m or open: %+v", since)
	}
	// Open at a moment: the first occurrence ran from 0 to 1h, the second
	// from 2h on.
	for _, tc := range []struct {
		at   time.Time
		want []time.Time // when the ones open then opened
	}{
		{at(-time.Minute), nil},
		{at(0), []time.Time{at(0)}},
		{at(30 * time.Minute), []time.Time{at(0)}},
		{at(time.Hour), nil}, // resolved at that moment
		{at(90 * time.Minute), nil},
		{at(3 * time.Hour), []time.Time{at(2 * time.Hour)}},
	} {
		got, err := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1", OpenAt: tc.at})
		if err != nil {
			t.Fatal(err)
		}
		var opened []time.Time
		for _, o := range got {
			opened = append(opened, o.Opened)
		}
		if !reflect.DeepEqual(opened, tc.want) {
			t.Errorf("open at %v: %v, want %v", tc.at, opened, tc.want)
		}
	}
	byUID, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1", UID: "p1", Limit: 1})
	if len(byUID) != 1 {
		t.Errorf("by UID, limit 1: %+v", byUID)
	}
}

func clusters(t *testing.T, s store.Store) {
	ctx := context.Background()
	if _, err := s.Cluster(ctx, "c1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown cluster: %v", err)
	}
	c := store.Cluster{ID: "c1", Fingerprint: "ks-uid", Since: at(0)}
	if err := s.SetCluster(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Cluster(ctx, "c1"); err != nil || got != c {
		t.Errorf("Cluster: %+v, %v", got, err)
	}
	c.Fingerprint, c.Since = "other", at(time.Hour)
	if err := s.SetCluster(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Cluster(ctx, "c1"); got != c {
		t.Errorf("replaced: %+v", got)
	}

	// Deleting a cluster removes all of its history and nothing else.
	for _, id := range []string{"c1", "c2"} {
		ch := change("x", "u", "deployments", at(0))
		ch.Cluster = id
		v := version("u", 1, at(0), `{}`)
		v.Cluster = id
		write(t, s, store.Batch{Changes: []store.Change{ch}, Versions: []store.Version{v},
			Gaps:        []store.Gap{{Cluster: id, From: at(0), To: at(1), Reason: "relist"}},
			Transitions: []store.Transition{{Cluster: id, UID: "u", From: "healthy", To: "failing", At: at(0)}},
			Occurrences: []store.Occurrence{{Cluster: id, Signal: "s", Resource: ref("u", "pods", "ns", "p"), Type: "crash_loop",
				Severity: "critical", Opened: at(0), Count: 1}}})
		s.SetCluster(ctx, store.Cluster{ID: id, Since: at(0)})
	}
	if err := s.DeleteCluster(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	count := func(id string) int {
		page, _ := s.Changes(ctx, store.ChangeQuery{Cluster: id})
		vs, _ := s.Versions(ctx, id, "u")
		gs, _ := s.Gaps(ctx, id, time.Time{}, time.Time{})
		ts, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: id})
		os, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: id})
		return len(page.Items) + len(vs) + len(gs) + len(ts) + len(os)
	}
	if n := count("c1"); n != 0 {
		t.Errorf("c1 still has %d rows", n)
	}
	if _, err := s.Cluster(ctx, "c1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("c1's record: %v", err)
	}
	if n := count("c2"); n != 5 {
		t.Errorf("c2 has %d rows, want 5", n)
	}
}

func heartbeat(t *testing.T, s store.Store) {
	ctx := context.Background()
	prev, err := s.Heartbeat(ctx, at(0))
	if err != nil || !prev.IsZero() {
		t.Fatalf("first heartbeat: %v, %v", prev, err)
	}
	prev, err = s.Heartbeat(ctx, at(time.Minute))
	if err != nil || !prev.Equal(at(0)) {
		t.Errorf("second heartbeat: %v, %v; want %v", prev, err, at(0))
	}
}

func retainByAge(t *testing.T, s store.Store) {
	ctx := context.Background()
	now := at(100 * 24 * time.Hour)
	day := 24 * time.Hour
	old, recent := now.Add(-20*day), now.Add(-time.Hour)
	pod := func(id string, seen time.Time) store.Change {
		c := change(id, "p", "pods", seen)
		return c
	}
	gone := version("gone", 2, old, `{}`)
	gone.Deleted = true
	pinned := version("lkg", 1, old, `{}`)
	pinned.Pinned = true
	write(t, s, store.Batch{
		Changes: []store.Change{
			change("old", "d", "deployments", old), change("recent", "d", "deployments", recent),
			pod("pod-5d", now.Add(-5*day)), pod("pod-1d", now.Add(-day)),
		},
		Versions: []store.Version{
			version("d", 1, old, `{}`), version("d", 2, old.Add(time.Hour), `{}`), // 2 is d's newest: kept
			version("e", 1, old, `{}`), version("e", 2, recent, `{}`), // 1 was current inside the window: kept
			version("gone", 1, old, `{}`), gone, // deleted long ago: both go
			pinned, version("lkg", 2, old.Add(time.Hour), `{}`), // 1 is pinned: kept
		},
		Gaps: []store.Gap{
			{Cluster: "c1", From: now.Add(-40 * day), To: now.Add(-40 * day), Reason: "relist"},
			{Cluster: "c1", From: old, To: old, Reason: "relist"},
		},
		Transitions: []store.Transition{
			{Cluster: "c1", UID: "u", From: "healthy", To: "failing", At: now.Add(-40 * day)},
			{Cluster: "c1", UID: "u", From: "failing", To: "healthy", At: old},
			// d's health last changed 40 days ago; d still exists, so it stays.
			{Cluster: "c1", UID: "d", From: "failing", To: "healthy", At: now.Add(-40 * day)},
		},
		Occurrences: []store.Occurrence{
			{Cluster: "c1", Signal: "resolved-long-ago", Resource: ref("p", "pods", "ns", "p"), Type: "t", Severity: "info",
				Opened: now.Add(-50 * day), Resolved: now.Add(-40 * day), Count: 1},
			{Cluster: "c1", Signal: "open-for-ever", Resource: ref("p", "pods", "ns", "p"), Type: "t", Severity: "info",
				Opened: now.Add(-50 * day), Count: 1},
		},
	})
	r, err := s.Retain(ctx, store.DefaultPolicy, now)
	if err != nil {
		t.Fatal(err)
	}
	page, _ := s.Changes(ctx, store.ChangeQuery{Cluster: "c1"})
	if got := ids(page.Items); !slices.Equal(got, []string{"recent", "pod-1d"}) {
		t.Errorf("changes kept: %v", got)
	}
	kept := map[string][]int{}
	for _, uid := range []string{"d", "e", "gone", "lkg"} {
		vs, _ := s.Versions(ctx, "c1", uid)
		for _, v := range vs {
			kept[uid] = append(kept[uid], v.Version)
		}
	}
	if want := map[string][]int{"d": {2}, "e": {1, 2}, "lkg": {1, 2}}; !reflect.DeepEqual(kept, want) {
		t.Errorf("versions kept: %v, want %v", kept, want)
	}
	if gs, _ := s.Gaps(ctx, "c1", time.Time{}, time.Time{}); len(gs) != 1 {
		t.Errorf("gaps kept: %+v", gs)
	}
	// u has no versions, so its transition from 40 days ago goes; the one
	// from 20 days ago is inside the 30-day window. d's only transition is
	// its health now, however old.
	if ts, _ := s.Transitions(ctx, store.TransitionQuery{Cluster: "c1"}); len(ts) != 2 || ts[0].UID != "d" || ts[1].UID != "u" {
		t.Errorf("transitions kept: %+v", ts)
	}
	if os, _ := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1"}); len(os) != 1 || os[0].Signal != "open-for-ever" {
		t.Errorf("occurrences kept: %+v", os)
	}
	// 2 changes, 3 versions, 1 gap, 1 transition, 1 occurrence.
	if r.ByAge != 8 || r.BySize != 0 {
		t.Errorf("Retained: %+v, want 8 by age", r)
	}
}

func retainBySize(t *testing.T, s store.Store) {
	ctx := context.Background()
	// Objects that don't compress, so the database grows.
	blob := func(i int) json.RawMessage {
		b := make([]byte, 0, 4000)
		x := uint32(i*2654435761 + 1)
		b = append(b, '"')
		for len(b) < 3999 {
			x ^= x << 13
			x ^= x >> 17
			x ^= x << 5
			b = append(b, "abcdefghijklmnopqrstuvwxyz0123456789"[x%36])
		}
		return append(b, '"')
	}
	var b store.Batch
	for i := range 600 {
		uid := fmt.Sprintf("u%03d", i%50)
		b.Versions = append(b.Versions, version(uid, i/50+1, at(time.Duration(i)*time.Second), string(blob(i))))
		b.Changes = append(b.Changes, change(fmt.Sprintf("c%03d", i), uid, "deployments", at(time.Duration(i)*time.Second)))
	}
	write(t, s, b)
	before := s.Status(ctx).Size
	r, err := s.Retain(ctx, store.Policy{MaxBytes: before / 4}, at(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if r.BySize == 0 || r.ByAge != 0 {
		t.Errorf("Retained: %+v, want deletions by size only", r)
	}
	// The newest version of every object stays, however tight the cap.
	n := 0
	s.Latest(ctx, "c1", func(v store.Version) error {
		n++
		if v.Version != 12 {
			t.Errorf("%s kept version %d as its newest, want 12", v.Resource.UID, v.Version)
		}
		return nil
	})
	if n != 50 {
		t.Errorf("%d objects left, want 50", n)
	}
	// The oldest changes went first.
	page, _ := s.Changes(ctx, store.ChangeQuery{Cluster: "c1", Limit: store.MaxLimit})
	if len(page.Items) == 0 || len(page.Items) == 600 || page.Items[0].ID != "c599" {
		t.Errorf("%d changes left, newest %v", len(page.Items), ids(page.Items[:min(1, len(page.Items))]))
	}
	if st := s.Status(ctx); st.Retained.BySize != r.BySize {
		t.Errorf("Status.Retained: %+v, want %+v", st.Retained, r)
	}
}

func batchIsAtomic(t *testing.T, s store.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := s.Write(ctx, store.Batch{Changes: []store.Change{change("a", "u", "deployments", at(0))},
		Versions: []store.Version{version("u", 1, at(0), `{}`)}})
	if err == nil {
		t.Fatal("a write with a cancelled context succeeded")
	}
	page, _ := s.Changes(context.Background(), store.ChangeQuery{Cluster: "c1"})
	vs, _ := s.Versions(context.Background(), "c1", "u")
	if len(page.Items)+len(vs) != 0 {
		t.Errorf("a failed write left %d changes and %d versions", len(page.Items), len(vs))
	}
}

func status(t *testing.T, s store.Store) {
	st := s.Status(context.Background())
	if st.State != store.StateOK || st.Backend == "" || st.Schema < 1 || st.Since.IsZero() || st.Size <= 0 || st.Persistence == "" {
		t.Errorf("Status: %+v", st)
	}
}

func closed(t *testing.T, s store.Store) {
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(context.Background(), store.Batch{Gaps: []store.Gap{{Cluster: "c1", Reason: "x"}}}); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Write after Close: %v, want ErrClosed", err)
	}
	if _, err := s.Changes(context.Background(), store.ChangeQuery{Cluster: "c1"}); !errors.Is(err, store.ErrClosed) {
		t.Errorf("Changes after Close: %v, want ErrClosed", err)
	}
	if st := s.Status(context.Background()); st.State != store.StateUnavailable {
		t.Errorf("Status after Close: %+v", st)
	}
}
