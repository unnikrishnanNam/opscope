package signals

import (
	"encoding/json"
	"testing"
	"time"

	"opscope/internal/bus"
)

// restoredWorld is a world after a restart: what history said was open
// when Opscope stopped, and each object's health then.
func restoredWorld(open []Signal, health map[string]Health, stopped time.Time) *world {
	w := testWorld()
	w.restored = map[string]Signal{}
	for _, s := range open {
		w.restored[s.ID] = s
	}
	for uid, h := range health {
		w.health[uid] = h
	}
	w.stoppedAt = stopped
	return w
}

func raised(events []bus.Event) []Signal {
	var out []Signal
	for _, e := range events {
		if r, ok := e.(bus.SignalRaised); ok {
			var s Signal
			json.Unmarshal(r.Signal, &s)
			out = append(out, s)
		}
	}
	return out
}

func TestAnOpenSignalContinuesAfterARestart(t *testing.T) {
	opened := t0.Add(-2 * time.Hour)
	id := SignalID("lab", "uid-api-1", "crash_loop")
	before := Signal{ID: id, Type: "crash_loop", Severity: Critical, Cluster: "lab",
		Resource:  Ref{UID: "uid-api-1", Resource: "pods", Kind: "Pod", Namespace: "shop", Name: "api-1"},
		FirstSeen: opened, LastSeen: t0.Add(-10 * time.Minute), Count: 40, State: Open}
	w := restoredWorld([]Signal{before}, map[string]Health{"uid-api-1": {State: Failing, Since: opened, Signals: []string{id}}},
		t0.Add(-10*time.Minute))

	w.upsert("pods", crashing("api-1", 52), t0)
	events := w.drain()
	r := raised(events)
	if len(r) != 1 || !r[0].FirstSeen.Equal(opened) {
		t.Fatalf("the same occurrence carries on, opened when it was: %+v", r)
	}
	for _, e := range events {
		if _, ok := e.(bus.HealthChanged); ok {
			t.Errorf("still failing, as before the restart: no transition: %+v", e)
		}
	}
	if s, _ := w.signal(id); !s.FirstSeen.Equal(opened) || s.State != Open {
		t.Errorf("%+v", s)
	}
	if len(w.restored) != 0 {
		t.Error("continued, so no longer waiting")
	}
}

func TestASignalGoneAfterARestartClosesBetween(t *testing.T) {
	stopped := t0.Add(-10 * time.Minute)
	id := SignalID("lab", "uid-api-1", "crash_loop")
	before := Signal{ID: id, Type: "crash_loop", Severity: Critical, Cluster: "lab",
		Resource:  Ref{UID: "uid-api-1", Resource: "pods", Kind: "Pod", Namespace: "shop", Name: "api-1"},
		FirstSeen: t0.Add(-time.Hour), LastSeen: t0.Add(-11 * time.Minute), Count: 9, State: Open}
	w := restoredWorld([]Signal{before}, map[string]Health{"uid-api-1": {State: Failing, Since: t0.Add(-time.Hour), Signals: []string{id}}}, stopped)

	w.upsert("pods", running("api-1"), t0)
	events := w.drain()
	var health []bus.HealthChanged
	for _, e := range events {
		if h, ok := e.(bus.HealthChanged); ok {
			health = append(health, h)
		}
	}
	if len(health) != 1 || health[0].From != Failing || health[0].To != Healthy {
		t.Errorf("failing before the stop, healthy now: one transition: %+v", health)
	}

	// Nothing is closed before the world has had every kind for a while:
	// a detector may still find it.
	w.tick(t0.Add(30 * time.Second))
	if len(w.drain()) != 0 {
		t.Fatal("closed too early: the world isn't complete yet")
	}
	w.completeAt = t0
	now := t0.Add(resolveAfter)
	w.tick(now)
	var resolved []bus.SignalResolved
	for _, e := range w.drain() {
		if r, ok := e.(bus.SignalResolved); ok {
			resolved = append(resolved, r)
		}
	}
	if len(resolved) != 1 || !resolved[0].From.Equal(stopped) || !resolved[0].At.Equal(now) {
		t.Fatalf("resolved between the stop and now: %+v", resolved)
	}
	var s Signal
	json.Unmarshal(resolved[0].Signal, &s)
	if !s.FirstSeen.Equal(before.FirstSeen) || s.State != Resolved || s.ResolvedFrom == nil || !s.ResolvedFrom.Equal(stopped) {
		t.Errorf("the occurrence that was open, closed: %+v", s)
	}
	if got, ok := w.signal(id); !ok || got.State != Resolved {
		t.Errorf("kept as resolved for the Issues page: %+v", got)
	}
}
