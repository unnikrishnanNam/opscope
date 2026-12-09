package changes

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"opscope/internal/store"
)

func TestHealthCounts(t *testing.T) {
	ctx := context.Background()
	s := lkgStore(t, t.TempDir())
	ref := func(uid, ns string) store.Ref {
		return store.Ref{UID: uid, Resource: "pods", Kind: "Pod", Namespace: ns, Name: uid}
	}
	v := func(uid, ns string, n int, at time.Time, deleted bool) store.Version {
		return store.Version{Cluster: "c1", Resource: ref(uid, ns), Version: n, Seen: at, Deleted: deleted, Object: json.RawMessage(`{}`)}
	}
	tr := func(uid, ns, from, to string, at time.Time) store.Transition {
		return store.Transition{Cluster: "c1", UID: uid, Namespace: ns, From: from, To: to, At: at}
	}
	// In shop: a fails before the range and is deleted at 25m; b degrades at
	// 12m and fails at 14m, then recovers at 32m; c failed and was deleted
	// before the range, so it never counts. In blog, d fails at 5m.
	s.Write(ctx, store.Batch{
		Versions: []store.Version{
			v("a", "shop", 1, mins(-60), false), v("a", "shop", 2, mins(25), true),
			v("b", "shop", 1, mins(-60), false),
			v("c", "shop", 1, mins(-60), false), v("c", "shop", 2, mins(-5), true),
			v("d", "blog", 1, mins(-60), false),
		},
		Changes: []store.Change{
			{ID: "del-a", Cluster: "c1", Resource: ref("a", "shop"), Op: store.OpDeleted, Version: 2, Seen: mins(25)},
			{ID: "del-c", Cluster: "c1", Resource: ref("c", "shop"), Op: store.OpDeleted, Version: 2, Seen: mins(-5)},
		},
		Transitions: []store.Transition{
			tr("a", "shop", "healthy", "failing", mins(-30)),
			tr("c", "shop", "healthy", "failing", mins(-30)),
			tr("b", "shop", "healthy", "degraded", mins(12)),
			tr("b", "shop", "degraded", "failing", mins(14)),
			tr("b", "shop", "failing", "healthy", mins(32)),
			tr("d", "blog", "healthy", "failing", mins(5)),
		},
	})
	got, steps, err := HealthCounts(ctx, s, "c1", "shop", mins(0), mins(40), 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := []HealthCount{
		{From: mins(0), Failing: 1},               // a
		{From: mins(10), Failing: 2, Degraded: 1}, // a, then b degraded, then b failing too
		{From: mins(20), Failing: 2},              // a and b, until a is deleted at 25m
		{From: mins(30), Failing: 1},              // b, until 32m
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("shop:\n got %+v\nwant %+v", got, want)
	}
	// Moment by moment: what a bucket can't say. At 12m one is failing and
	// one degraded, though the bucket from 10m says 2 failing.
	wantSteps := []HealthStep{
		{At: mins(0), Failing: 1},
		{At: mins(12), Failing: 1, Degraded: 1},
		{At: mins(14), Failing: 2},
		{At: mins(25), Failing: 1},
		{At: mins(32)},
	}
	if !reflect.DeepEqual(steps, wantSteps) {
		t.Errorf("shop's steps:\n got %+v\nwant %+v", steps, wantSteps)
	}
	all, _, _ := HealthCounts(ctx, s, "c1", "", mins(0), mins(40), 10*time.Minute)
	if all[0].Failing != 2 || all[1].Failing != 3 {
		t.Errorf("every namespace: %+v", all)
	}
	if none, _, _ := HealthCounts(ctx, s, "c1", "shop", mins(10), mins(10), time.Minute); len(none) != 0 {
		t.Errorf("an empty range: %+v", none)
	}

	// At one moment e recovers and f fails: never two at once, and a
	// transition at a bucket's start replaces what the bucket carried in.
	s.Write(ctx, store.Batch{
		Versions: []store.Version{v("e", "swap", 1, mins(-60), false), v("f", "swap", 1, mins(-60), false)},
		Transitions: []store.Transition{
			tr("e", "swap", "healthy", "failing", mins(-10)),
			tr("e", "swap", "failing", "healthy", mins(10)),
			tr("f", "swap", "healthy", "failing", mins(10)),
		},
	})
	swap, swapSteps, _ := HealthCounts(ctx, s, "c1", "swap", mins(0), mins(20), 10*time.Minute)
	if want := []HealthCount{{From: mins(0), Failing: 1}, {From: mins(10), Failing: 1}}; !reflect.DeepEqual(swap, want) {
		t.Errorf("a swap at a bucket's start: %+v, want %+v", swap, want)
	}
	// The counts didn't change at the swap, so there's no step for it.
	if want := []HealthStep{{At: mins(0), Failing: 1}}; !reflect.DeepEqual(swapSteps, want) {
		t.Errorf("a swap's steps: %+v, want %+v", swapSteps, want)
	}
}

func TestMoments(t *testing.T) {
	ctx := context.Background()
	s := lkgStore(t, t.TempDir())
	ref := store.Ref{UID: "p", Resource: "pods", Kind: "Pod", Namespace: "shop", Name: "p"}
	other := store.Ref{UID: "q", Resource: "pods", Kind: "Pod", Namespace: "blog", Name: "q"}
	s.Write(ctx, store.Batch{
		Changes: []store.Change{
			{ID: "1", Cluster: "c1", Resource: ref, Op: store.OpUpdated, Seen: mins(3)},
			{ID: "2", Cluster: "c1", Resource: ref, Op: store.OpUpdated, Seen: mins(8)},
			{ID: "3", Cluster: "c1", Resource: other, Op: store.OpUpdated, Seen: mins(4)},
			{ID: "4", Cluster: "c1", Resource: ref, Op: store.OpUpdated, Seen: mins(30)}, // after the range
		},
		Transitions: []store.Transition{
			{Cluster: "c1", UID: "p", Namespace: "shop", From: "healthy", To: "failing", At: mins(5)},
			{Cluster: "c1", UID: "p", Namespace: "shop", From: "failing", To: "healthy", At: mins(8)}, // with a change
		},
		Gaps: []store.Gap{{Cluster: "c1", From: mins(10), To: mins(12), Reason: store.GapOpscopeStopped}},
	})
	got, cut, err := Moments(ctx, s, "c1", "shop", mins(0), mins(20))
	if err != nil || cut {
		t.Fatal(err, cut)
	}
	want := []time.Time{mins(3), mins(5), mins(8), mins(10), mins(12)}
	if len(got) != len(want) {
		t.Fatalf("moments %v, want %v", got, want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Errorf("moment %d: %v, want %v", i, got[i], want[i])
		}
	}
	if all, _, _ := Moments(ctx, s, "c1", "", mins(0), mins(20)); len(all) != 6 {
		t.Errorf("every namespace: %v", all)
	}
}
