package changes

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"opscope/internal/signals"
	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

var lkgT0 = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

func lkgStore(t *testing.T, dir string) store.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func mins(n int) time.Time { return lkgT0.Add(time.Duration(n) * time.Minute) }

func webVersion(n int, at time.Time, owner string) store.Version {
	obj := `{"metadata":{"name":"web"}}`
	if owner != "" {
		obj = `{"metadata":{"name":"web","ownerReferences":[{"uid":"` + owner + `","controller":true}]}}`
	}
	return store.Version{Cluster: "c1", Resource: store.Ref{UID: "d1", Resource: "deployments", Kind: "Deployment", Namespace: "shop", Name: "web"},
		Version: n, ResourceVersion: "1", Seen: at, Object: json.RawMessage(obj)}
}

func health(at time.Time, from, to string) store.Transition {
	return store.Transition{Cluster: "c1", UID: "d1", From: from, To: to, At: at}
}

func TestLastKnownGood(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		versions []store.Version
		health   []store.Transition
		gaps     []store.Gap
		at       time.Time
		want     int // 0: none
	}{
		{"healthy since v1", []store.Version{webVersion(1, mins(0), "")}, nil, nil, mins(10), 1},
		{"v1 not current for five minutes yet", []store.Version{webVersion(1, mins(0), "")}, nil, nil, mins(4), 0},
		// A rollout that breaks after three minutes isn't the last known good.
		{"v2 broke after three minutes", []store.Version{webVersion(1, mins(0), ""), webVersion(2, mins(30), "")},
			[]store.Transition{health(mins(33), signals.Healthy, signals.Failing)}, nil, mins(60), 1},
		{"v2 healthy for ten, then broke", []store.Version{webVersion(1, mins(0), ""), webVersion(2, mins(30), "")},
			[]store.Transition{health(mins(40), signals.Healthy, signals.Failing)}, nil, mins(60), 2},
		{"v2 failing, recovered, healthy six minutes", []store.Version{webVersion(1, mins(0), ""), webVersion(2, mins(30), "")},
			[]store.Transition{health(mins(31), signals.Healthy, signals.Failing), health(mins(50), signals.Failing, signals.Healthy)}, nil, mins(56), 2},
		{"never healthy", []store.Version{webVersion(1, mins(0), "")},
			[]store.Transition{health(mins(0), signals.Healthy, signals.Failing)}, nil, mins(60), 0},
		// Time Opscope wasn't watching is unknown, not healthy.
		{"a gap isn't healthy", []store.Version{webVersion(1, mins(0), ""), webVersion(2, mins(30), "")},
			[]store.Transition{health(mins(38), signals.Healthy, signals.Failing)},
			[]store.Gap{{Cluster: "c1", From: mins(32), To: mins(37), Reason: store.GapOpscopeStopped}}, mins(60), 1},
		{"asked about the past", []store.Version{webVersion(1, mins(0), ""), webVersion(2, mins(30), "")}, nil, nil, mins(20), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := lkgStore(t, t.TempDir())
			if err := s.Write(ctx, store.Batch{Versions: c.versions, Transitions: c.health, Gaps: c.gaps}); err != nil {
				t.Fatal(err)
			}
			v, err := LastKnownGood(ctx, s, "c1", "d1", c.at)
			switch {
			case c.want == 0 && !errors.Is(err, ErrNoLastKnownGood):
				t.Errorf("want none, got version %d, %v", v.Version, err)
			case c.want != 0 && (err != nil || v.Version != c.want):
				t.Errorf("want version %d, got %d, %v", c.want, v.Version, err)
			}
			if c.want != 0 && len(v.Object) == 0 {
				t.Error("the version comes with its object")
			}
		})
	}
}

// Worked out from what's stored, so a restart (a reopened store) gives the
// same answer.
func TestLastKnownGoodIsTheSameAfterARestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := sqlite.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Write(ctx, store.Batch{Versions: []store.Version{webVersion(1, mins(0), ""), webVersion(2, mins(30), "")},
		Transitions: []store.Transition{health(mins(33), signals.Healthy, signals.Failing)}})
	before, err := LastKnownGood(ctx, s, "c1", "d1", mins(60))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened := lkgStore(t, dir)
	reopened.Write(ctx, store.Batch{Gaps: []store.Gap{{Cluster: "c1", From: mins(60), To: mins(70), Reason: store.GapOpscopeStopped}}})
	after, err := LastKnownGood(ctx, reopened, "c1", "d1", mins(60))
	if err != nil || after.Version != before.Version {
		t.Errorf("before %d, after %d, %v", before.Version, after.Version, err)
	}
}

func TestWorkloadOfAPod(t *testing.T) {
	ctx := context.Background()
	s := lkgStore(t, t.TempDir())
	ref := func(uid, resource string) store.Ref {
		return store.Ref{UID: uid, Resource: resource, Namespace: "shop", Name: uid}
	}
	obj := func(owner string) json.RawMessage {
		return json.RawMessage(`{"metadata":{"ownerReferences":[{"uid":"` + owner + `","controller":true}]}}`)
	}
	s.Write(ctx, store.Batch{Versions: []store.Version{
		{Cluster: "c1", Resource: ref("d1", "deployments"), Version: 1, Seen: mins(0), Object: json.RawMessage(`{}`)},
		{Cluster: "c1", Resource: ref("rs1", "replicasets"), Version: 1, Seen: mins(0), Object: obj("d1")},
		{Cluster: "c1", Resource: ref("p1", "pods"), Version: 1, Seen: mins(0), Object: obj("rs1")},
		{Cluster: "c1", Resource: ref("p2", "pods"), Version: 1, Seen: mins(0), Object: json.RawMessage(`{}`)},
	}})
	if w, ok, err := WorkloadOf(ctx, s, "c1", "p1"); err != nil || !ok || w.UID != "d1" {
		t.Errorf("pod → ReplicaSet → Deployment: %+v %v %v", w, ok, err)
	}
	if _, ok, _ := WorkloadOf(ctx, s, "c1", "p2"); ok {
		t.Error("a pod of its own has no workload")
	}
}

func TestKeysChangedSince(t *testing.T) {
	ctx := context.Background()
	s := lkgStore(t, t.TempDir())
	cm := func(n int, at time.Time, data string) store.Version {
		return store.Version{Cluster: "c1", Resource: store.Ref{UID: "cm1", Resource: "configmaps", Kind: "ConfigMap", Name: "web-config"},
			Version: n, Seen: at, Object: json.RawMessage(`{"data":` + data + `}`)}
	}
	s.Write(ctx, store.Batch{Versions: []store.Version{
		cm(1, mins(0), `{"A":"h1","B":"h1"}`),
		cm(2, mins(20), `{"A":"h2","B":"h1"}`),
		cm(3, mins(40), `{"A":"h2","B":"h1","C":"h1"}`),
	}})
	fields, err := KeysChangedSince(ctx, s, "c1", "cm1", mins(10))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range fields {
		paths = append(paths, f.Op+" "+f.Path)
		if f.Old != nil || f.New != nil {
			t.Errorf("%s: no hashes", f.Path)
		}
	}
	if !slices.Equal(paths, []string{"change data.A", "add data.C"}) {
		t.Errorf("%v", paths)
	}
}

// A rollout stuck on a bad image: the Deployment stays healthy (its old
// pods serve) until rollout_stuck at the progress deadline, but its new
// pod fails at once. That version isn't the last known good.
func TestLastKnownGoodWaitsForThePods(t *testing.T) {
	ctx := context.Background()
	s := lkgStore(t, t.TempDir())
	owner := &store.Ref{UID: "d1", Resource: "deployments", Name: "web"}
	pod := store.Ref{UID: "p2", Resource: "pods", Namespace: "shop", Name: "web-2"}
	s.Write(ctx, store.Batch{
		Versions: []store.Version{webVersion(1, mins(0), ""), webVersion(2, mins(30), "")},
		Changes: []store.Change{
			{ID: "c1", Cluster: "c1", Resource: pod, Owner: owner, Op: store.OpCreated, Version: 1, Seen: mins(30)},
			{ID: "c2", Cluster: "c1", Resource: pod, Owner: owner, Op: store.OpDeleted, Version: 2, Seen: mins(45)},
		},
		Transitions: []store.Transition{{Cluster: "c1", UID: "p2", From: signals.Healthy, To: signals.Failing, At: mins(30)}},
	})
	if v, err := LastKnownGood(ctx, s, "c1", "d1", mins(44)); err != nil || v.Version != 1 {
		t.Errorf("while its pod fails: v1, got %d %v", v.Version, err)
	}
	// The pod's gone (rolled back, or replaced by a good one) at 45: from
	// then on v2 can be healthy.
	if v, err := LastKnownGood(ctx, s, "c1", "d1", mins(51)); err != nil || v.Version != 2 {
		t.Errorf("five minutes after its failing pod went: v2, got %d %v", v.Version, err)
	}
}
