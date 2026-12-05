package signals

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// History is what the engine reads back from the history store: the
// ledger keeps signals and health as they happen, and provides this. The
// engine itself never imports the store.
type History interface {
	// Stopped is when Opscope last stopped before this run; zero on a
	// first start.
	Stopped() time.Time
	// Since is when a cluster's history began; zero when there is none.
	Since(ctx context.Context, cluster string) time.Time
	// Open lists the signals that were open when Opscope stopped, as they
	// were last recorded.
	Open(ctx context.Context, cluster string) ([]Signal, error)
	// Health is each object's last recorded health.
	Health(ctx context.Context, cluster string) (map[string]Health, error)
	// Transitions lists an object's health changes, oldest first.
	Transitions(ctx context.Context, cluster, uid string) ([]Transition, error)
	// Resolved lists resolved signals, newest first: as far back as
	// retention keeps them.
	Resolved(ctx context.Context, cluster string) ([]Signal, error)
	// Signal is a signal's newest occurrence.
	Signal(ctx context.Context, cluster, id string) (Signal, bool, error)
}

// historyTimeout bounds each read of history.
const historyTimeout = 5 * time.Second

// SetHistory gives the engine the history store to read back after a
// restart, and to answer from beyond what it keeps in memory. Call it
// before Run.
func (e *Engine) SetHistory(h History) {
	e.history = h
}

// restore seeds a new live world with what history says was going on when
// Opscope stopped: the signals that were open, and each object's health,
// so a failing object that's still failing isn't recorded as a new
// transition, and an open signal that's still open stays one occurrence.
func (e *Engine) restore(cluster string, w *world) {
	if e.history == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), historyTimeout)
	defer cancel()
	open, err := e.history.Open(ctx, cluster)
	if err != nil {
		e.logger.Warn("couldn't read open signals from history", "cluster", cluster, "error", err)
	}
	health, err := e.history.Health(ctx, cluster)
	if err != nil {
		e.logger.Warn("couldn't read health from history", "cluster", cluster, "error", err)
	}
	w.restored = map[string]Signal{}
	for _, s := range open {
		w.restored[s.ID] = s
	}
	for uid, h := range health {
		w.health[uid] = h
	}
	w.stoppedAt = e.history.Stopped()
	if since := e.history.Since(ctx, cluster); !since.IsZero() && since.Before(w.started) {
		w.started = since
	}
}

// Transitions is an object's health changes, oldest first: from history
// when there is one, with those the store doesn't have yet from memory.
func (e *Engine) Transitions(ctx context.Context, cluster, uid string, live []Transition) []Transition {
	if e.history == nil {
		return live
	}
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	stored, err := e.history.Transitions(ctx, cluster, uid)
	if err != nil {
		e.logger.Debug("couldn't read transitions from history", "cluster", cluster, "error", err)
		return live
	}
	seen := map[time.Time]bool{}
	for _, t := range stored {
		seen[t.At.Truncate(time.Millisecond)] = true
	}
	for _, t := range live {
		if !seen[t.At.Truncate(time.Millisecond)] {
			stored = append(stored, t)
		}
	}
	slices.SortFunc(stored, func(a, b Transition) int { return a.At.Compare(b.At) })
	return stored
}

// Resolved is the resolved signals that match f, newest first: from
// history when there is one, as far back as retention keeps them, with
// those the store doesn't have yet from memory.
func (e *Engine) Resolved(ctx context.Context, cluster string, f Filter, live []Signal) []Signal {
	if e.history == nil {
		return live
	}
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	stored, err := e.history.Resolved(ctx, cluster)
	if err != nil {
		e.logger.Debug("couldn't read resolved signals from history", "cluster", cluster, "error", err)
		return live
	}
	key := func(s Signal) string { return s.ID + "\x00" + s.FirstSeen.Truncate(time.Millisecond).String() }
	out := slices.Clone(live)
	have := map[string]bool{}
	for _, s := range live {
		have[key(s)] = true
	}
	f.State = Resolved
	for _, s := range stored {
		if !have[key(s)] && f.match(&s) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Signal) int {
		return cmp.Or(b.Resolved.Compare(*a.Resolved), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// StoredSignal is a signal's newest occurrence from history, for one
// that's no longer in memory.
func (e *Engine) StoredSignal(ctx context.Context, cluster, id string) (Signal, bool) {
	if e.history == nil {
		return Signal{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	s, ok, err := e.history.Signal(ctx, cluster, id)
	if err != nil {
		return Signal{}, false
	}
	return s, ok
}
