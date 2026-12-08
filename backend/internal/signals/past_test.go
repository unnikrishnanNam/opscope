package signals

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/bus"
	"opscope/internal/collector"
	"opscope/internal/resources"
)

// pastHistory is a History with only health and open signals at a moment.
type pastHistory struct {
	History // the rest isn't called
	health  map[string]Health
	open    []Signal
	asked   time.Time
}

func (h *pastHistory) HealthAt(_ context.Context, _ string, at time.Time) (map[string]Health, error) {
	h.asked = at
	return h.health, nil
}

func (h *pastHistory) OpenAt(_ context.Context, _ string, at time.Time) ([]Signal, error) {
	h.asked = at
	return h.open, nil
}

func TestHealthAt(t *testing.T) {
	e := NewEngine(newFakeFeed(), Default, quiet)
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if fn, err := e.HealthAt(context.Background(), "c1", at); fn != nil || err != nil {
		t.Fatalf("without history: a lookup (%t), %v; want nothing", fn != nil, err)
	}
	h := &pastHistory{health: map[string]Health{"dep": {State: Failing, Since: at.Add(-time.Minute), Signals: []string{"s1"}}}}
	e.SetHistory(h)
	fn, err := e.HealthAt(context.Background(), "c1", at)
	if err != nil {
		t.Fatal(err)
	}
	if !h.asked.Equal(at) {
		t.Errorf("history was asked about %v", h.asked)
	}
	if got := fn("deployments", "dep"); got == nil || got.State != Failing || got.Signals[0] != "s1" {
		t.Errorf("a recorded transition: %+v", got)
	}
	// No transition by then: healthy since Opscope first saw it, as HealthOf says now.
	if got := fn("deployments", "other"); got == nil || got.State != Healthy {
		t.Errorf("no transition: %+v, want healthy", got)
	}
	// A kind no detector reads has no health, recorded or not.
	if got := fn("configmaps", "dep"); got != nil {
		t.Errorf("a kind without detectors: %+v, want nil", got)
	}
	// The lookup hands out copies.
	fn("deployments", "dep").Signals[0] = "changed"
	if got := fn("deployments", "dep"); got.Signals[0] != "s1" {
		t.Error("changing an answer changed the lookup")
	}
}

func TestOpenAt(t *testing.T) {
	e := NewEngine(newFakeFeed(), Default, quiet)
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if _, err := e.OpenAt(context.Background(), "c1", "", at); !errors.Is(err, resources.ErrNoHistory) {
		t.Errorf("without history: %v, want ErrNoHistory", err)
	}
	resolved := at.Add(time.Hour)
	e.SetHistory(&pastHistory{open: []Signal{
		{ID: "a", Resource: Ref{Namespace: "shop"}, State: Resolved, Resolved: &resolved},
		{ID: "b", Resource: Ref{Namespace: "other"}, State: Open},
	}})
	got, err := e.OpenAt(context.Background(), "c1", "shop", at)
	if err != nil {
		t.Fatal(err)
	}
	// It was open then, whatever happened after.
	if len(got) != 1 || got[0].ID != "a" || got[0].State != Open || got[0].Resolved != nil {
		t.Errorf("open at, in shop: %+v", got)
	}
	if all, _ := e.OpenAt(context.Background(), "c1", "", at); len(all) != 2 {
		t.Errorf("every namespace: %+v", all)
	}
}

// restartHistory is what history says after a stop: some signals open and
// some objects unhealthy.
type restartHistory struct {
	pastHistory
	stopped time.Time
	open    []Signal
	health  map[string]Health
}

func (h *restartHistory) Stopped() time.Time                             { return h.stopped }
func (h *restartHistory) Since(context.Context, string) time.Time        { return h.stopped.Add(-time.Hour) }
func (h *restartHistory) Open(context.Context, string) ([]Signal, error) { return h.open, nil }
func (h *restartHistory) Health(context.Context, string) (map[string]Health, error) {
	return h.health, nil
}

// After a restart, Services are listed before pods. A Service whose
// selector matches nothing was degraded when Opscope stopped; it must stay
// degraded, its signal must continue, and nothing may flip while the world
// can't see pods yet (docs/design/time-machine.md, M3 notes).
func TestRestartSettlesBeforeEvaluating(t *testing.T) {
	f := newFakeFeed()
	typo := service("typo", map[string]string{"app": "shpo"})
	web := labelled("web-1", map[string]string{"app": "shop"}, true)
	f.cluster("lab", map[string][]runtime.Object{"services": {typo}, "pods": {web}}, map[string]string{"pods": collector.ModePending})
	stopped := time.Now().Add(-time.Hour)
	id := SignalID("lab", "uid-typo", "selector_matches_nothing")
	first := stopped.Add(-2 * time.Hour)
	h := &restartHistory{stopped: stopped,
		open: []Signal{{ID: id, Type: "selector_matches_nothing", Severity: Warning, Cluster: "lab", State: Open,
			Resource:  Ref{UID: "uid-typo", Resource: "services", Kind: "Service", Namespace: "shop", Name: "typo"},
			FirstSeen: first, LastSeen: stopped}},
		health: map[string]Health{"uid-typo": {State: Degraded, Since: first, Signals: []string{id}}}}

	var mu sync.Mutex
	var published []bus.Event
	sub := f.bus.Subscribe(1024)
	go func() {
		for ev := range sub.C {
			mu.Lock()
			published = append(published, ev)
			mu.Unlock()
		}
	}()
	t.Cleanup(sub.Close)

	e := NewEngine(f, Default, quiet)
	e.SetHistory(h)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// A change starts the live world. While pods are pending, nothing is
	// evaluated: no transition.
	f.change("lab", "services", bus.Updated, typo)
	time.Sleep(1500 * time.Millisecond)
	if got := e.HealthOf("lab", "services", "uid-typo"); got != nil {
		t.Errorf("typo's health while pods are pending: %+v, want none yet", got)
	}
	f.mu.Lock()
	for i, k := range f.status["lab"].Kinds {
		if k.Resource == "pods" {
			f.status["lab"].Kinds[i] = collector.KindStatus{Resource: "pods", Mode: collector.ModeWatch, Synced: true}
		}
	}
	f.mu.Unlock()
	eventually(t, "the world to settle", func() bool { return e.HealthOf("lab", "services", "uid-typo") != nil })

	if got := e.HealthOf("lab", "services", "uid-typo"); got.State != Degraded {
		t.Errorf("typo after the restart: %+v, want degraded", got)
	}
	signals, _ := readSignals(t, e, "lab", nil)
	var continued bool
	for _, s := range signals {
		if s.ID == id {
			continued = s.State == Open && s.FirstSeen.Equal(first)
		}
	}
	if !continued {
		t.Errorf("typo's signal didn't continue from %v: %+v", first, signals)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, ev := range published {
		if hc, ok := ev.(bus.HealthChanged); ok && hc.UID == "uid-typo" {
			t.Errorf("typo's health flipped: %+v", hc)
		}
		if sr, ok := ev.(bus.SignalResolved); ok && sr.ID == id {
			t.Errorf("typo's signal was closed: %+v", sr)
		}
	}
}

// mergeHistory has one transition and one resolved signal, as the store
// gives them back: in UTC, to the millisecond.
type mergeHistory struct {
	pastHistory
	at time.Time
}

func (h *mergeHistory) Transitions(context.Context, string, string) ([]Transition, error) {
	return []Transition{{UID: "u", From: Healthy, To: Failing, At: h.at.UTC().Truncate(time.Millisecond)}}, nil
}

func (h *mergeHistory) Resolved(context.Context, string) ([]Signal, error) {
	at := h.at.UTC().Truncate(time.Millisecond)
	return []Signal{{ID: "s", State: Resolved, FirstSeen: at, Resolved: &at}}, nil
}

// What's both in memory (local time, to the nanosecond) and in the store
// (UTC, to the millisecond) is listed once.
func TestMergeWithHistoryAcrossZones(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	at := time.Date(2026, 12, 8, 18, 24, 8, 775465000, ist)
	e := NewEngine(newFakeFeed(), Default, quiet)
	e.SetHistory(&mergeHistory{at: at})
	got := e.Transitions(context.Background(), "lab", "u", []Transition{{UID: "u", From: Healthy, To: Failing, At: at}})
	if len(got) != 1 {
		t.Errorf("transitions: %+v, want one", got)
	}
	resolved := at
	signals := e.Resolved(context.Background(), "lab", Filter{}, []Signal{{ID: "s", State: Resolved, FirstSeen: at, Resolved: &resolved}})
	if len(signals) != 1 {
		t.Errorf("resolved signals: %+v, want one", signals)
	}
}
