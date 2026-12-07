package signals

import (
	"context"
	"errors"
	"testing"
	"time"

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
