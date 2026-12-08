package signals

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	"opscope/internal/resources"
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
	// HealthAt is each object's newest recorded health at or before at
	// (docs/design/time-machine.md).
	HealthAt(ctx context.Context, cluster string, at time.Time) (map[string]Health, error)
	// OpenAt lists the signals open at at: opened by then and not resolved.
	OpenAt(ctx context.Context, cluster string, at time.Time) ([]Signal, error)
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
	// By millisecond, which is what the store keeps: a time.Time also
	// carries its zone, and the store's are UTC while memory's are local.
	seen := map[int64]bool{}
	for _, t := range stored {
		seen[t.At.UnixMilli()] = true
	}
	for _, t := range live {
		if !seen[t.At.UnixMilli()] {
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
	key := func(s Signal) string { return s.ID + "\x00" + strconv.FormatInt(s.FirstSeen.UnixMilli(), 10) }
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

// HealthAt is health as it was at a moment, from history: a lookup by kind
// and UID that answers as HealthOf does for now. An object with no
// transition by then had been healthy since Opscope first saw it, and a
// kind no detector reads has no health. nil without history.
func (e *Engine) HealthAt(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *Health, error) {
	if e.history == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	recorded, err := e.history.HealthAt(ctx, cluster, at)
	if err != nil {
		return nil, err
	}
	return func(resource, uid string) *Health {
		if len(e.reg.For(resource)) == 0 {
			return nil
		}
		if h, ok := recorded[uid]; ok {
			h.Signals = slices.Clone(h.Signals)
			return &h
		}
		return &Health{State: Healthy}
	}, nil
}

// OpenAt lists the signals open at a moment in namespace ("" for every
// one), from history, as they were then: open, whatever happened after.
// Their counts and last-seen times are their last recorded ones.
func (e *Engine) OpenAt(ctx context.Context, cluster, namespace string, at time.Time) ([]Signal, error) {
	if e.history == nil {
		return nil, resources.ErrNoHistory
	}
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	open, err := e.history.OpenAt(ctx, cluster, at)
	if err != nil {
		return nil, err
	}
	out := open[:0]
	for _, s := range open {
		if namespace != "" && s.Resource.Namespace != namespace {
			continue
		}
		s.State, s.Resolved, s.ResolvedFrom = Open, nil, nil
		out = append(out, s)
	}
	return out, nil
}
