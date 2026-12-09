package changes

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"opscope/internal/bus"
	"opscope/internal/signals"
	"opscope/internal/store"
)

// transitionsLimit bounds how many transitions are read back at once: more
// than a month of a busy cluster's.
const transitionsLimit = 100_000

// occurrence keeps a signal's occurrence as the bus carries it: opened, and
// later resolved (resolved set), possibly somewhere after from.
func (l *Ledger) occurrence(cluster string, raw json.RawMessage, resolved, from time.Time) {
	c := l.clusters[cluster]
	if c == nil || c.deleting || len(raw) == 0 {
		return
	}
	var s signals.Signal
	if err := json.Unmarshal(raw, &s); err != nil {
		l.logger.Debug("couldn't read a signal from the bus", "error", err)
		return
	}
	o := store.Occurrence{
		Cluster:  cluster,
		Signal:   s.ID,
		Resource: store.Ref(s.Resource),
		Type:     s.Type,
		Severity: s.Severity,
		Opened:   s.FirstSeen,
		Count:    s.Count,
		Message:  s.Message,
		LastSeen: s.LastSeen,
	}
	if o.Opened.IsZero() {
		o.Opened = s.LastSeen
	}
	if s.Owner != nil {
		owner := store.Ref(*s.Owner)
		o.Owner = &owner
	}
	if !resolved.IsZero() {
		o.Resolved, o.ResolvedFrom = resolved, from
	}
	if ev, err := json.Marshal(s.Evidence); err == nil {
		o.Evidence = ev
	}
	l.add(store.Batch{Occurrences: []store.Occurrence{o}})
}

// transition keeps a health change, and remembers it for pinning last
// known good versions.
func (l *Ledger) transition(h bus.HealthChanged) {
	c := l.clusters[h.Cluster]
	if c == nil || c.deleting {
		return
	}
	t := store.Transition{Cluster: h.Cluster, UID: h.UID, Namespace: h.Namespace, From: h.From, To: h.To, At: h.At, Signals: h.Signals}
	if c.health != nil {
		c.health[h.UID] = t
	}
	l.add(store.Batch{Transitions: []store.Transition{t}})
}

// History is what the Signal engine reads back from the store
// (signals.History).
func (l *Ledger) History() signals.History {
	return history{store: l.store, stopped: l.stoppedFrom}
}

type history struct {
	store   store.Store
	stopped time.Time
}

func (h history) Stopped() time.Time { return h.stopped }

func (h history) Since(ctx context.Context, cluster string) time.Time {
	rec, err := h.store.Cluster(ctx, cluster)
	if err != nil {
		return time.Time{}
	}
	return rec.Since
}

func (h history) Open(ctx context.Context, cluster string) ([]signals.Signal, error) {
	occ, err := h.store.Occurrences(ctx, store.OccurrenceQuery{Cluster: cluster, Open: true, Limit: transitionsLimit})
	if err != nil {
		return nil, err
	}
	out := make([]signals.Signal, 0, len(occ))
	seen := map[string]bool{}
	for _, o := range occ { // newest opened first: one per signal
		if !seen[o.Signal] {
			seen[o.Signal] = true
			out = append(out, signalOf(o))
		}
	}
	return out, nil
}

func (h history) Health(ctx context.Context, cluster string) (map[string]signals.Health, error) {
	ts, err := h.store.Transitions(ctx, store.TransitionQuery{Cluster: cluster, Limit: transitionsLimit})
	if err != nil {
		return nil, err
	}
	out := map[string]signals.Health{}
	for _, t := range ts { // oldest first: the last one stays
		out[t.UID] = signals.Health{State: t.To, Since: t.At, Signals: slices.Clone(t.Signals)}
	}
	return out, nil
}

func (h history) Transitions(ctx context.Context, cluster, uid string) ([]signals.Transition, error) {
	ts, err := h.store.Transitions(ctx, store.TransitionQuery{Cluster: cluster, UID: uid, Limit: transitionsLimit})
	if err != nil {
		return nil, err
	}
	out := make([]signals.Transition, 0, len(ts))
	for _, t := range ts {
		out = append(out, signals.Transition{UID: t.UID, From: t.From, To: t.To, At: t.At, Signals: t.Signals})
	}
	return out, nil
}

// resolvedLimit is the most resolved signals the Issues page lists.
const resolvedLimit = 1000

func (h history) Resolved(ctx context.Context, cluster string) ([]signals.Signal, error) {
	// Since the Unix epoch leaves out the open ones: resolved >= 1 ms.
	occ, err := h.store.Occurrences(ctx, store.OccurrenceQuery{Cluster: cluster, Since: time.UnixMilli(1), Limit: resolvedLimit * 2})
	if err != nil {
		return nil, err
	}
	var out []signals.Signal
	for _, o := range occ {
		if !o.Resolved.IsZero() && len(out) < resolvedLimit {
			out = append(out, signalOf(o))
		}
	}
	return out, nil
}

func (h history) Signal(ctx context.Context, cluster, id string) (signals.Signal, bool, error) {
	occ, err := h.store.Occurrences(ctx, store.OccurrenceQuery{Cluster: cluster, Signal: id, Limit: 1})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return signals.Signal{}, false, nil
		}
		return signals.Signal{}, false, err
	}
	if len(occ) == 0 {
		return signals.Signal{}, false, nil
	}
	return signalOf(occ[0]), true, nil
}

// signalOf is an occurrence as the engine and the pages show a signal.
func signalOf(o store.Occurrence) signals.Signal {
	s := signals.Signal{
		ID:        o.Signal,
		Type:      o.Type,
		Severity:  o.Severity,
		Cluster:   o.Cluster,
		Resource:  signals.Ref(o.Resource),
		Message:   o.Message,
		FirstSeen: o.Opened,
		LastSeen:  o.LastSeen,
		Count:     o.Count,
		State:     signals.Open,
		Evidence:  []signals.Evidence{},
	}
	if t, ok := signals.TypeOf(o.Type); ok {
		s.Title = t.Title
	}
	if s.LastSeen.IsZero() {
		s.LastSeen = o.Opened
	}
	if o.Owner != nil {
		owner := signals.Ref(*o.Owner)
		s.Owner = &owner
	}
	if !o.Resolved.IsZero() {
		resolved := o.Resolved
		s.State, s.Resolved = signals.Resolved, &resolved
		if !o.ResolvedFrom.IsZero() {
			from := o.ResolvedFrom
			s.ResolvedFrom = &from
		}
	}
	if len(o.Evidence) > 0 {
		_ = json.Unmarshal(o.Evidence, &s.Evidence)
	}
	return s
}

func (h history) HealthAt(ctx context.Context, cluster string, at time.Time) (map[string]signals.Health, error) {
	ts, err := h.store.Transitions(ctx, store.TransitionQuery{Cluster: cluster, Until: at, Limit: transitionsLimit})
	if err != nil {
		return nil, err
	}
	out := map[string]signals.Health{}
	for _, t := range ts { // oldest first: the last one by then stays
		out[t.UID] = signals.Health{State: t.To, Since: t.At, Signals: slices.Clone(t.Signals)}
	}
	return out, nil
}

func (h history) OpenAt(ctx context.Context, cluster string, at time.Time) ([]signals.Signal, error) {
	occ, err := h.store.Occurrences(ctx, store.OccurrenceQuery{Cluster: cluster, OpenAt: at, Limit: transitionsLimit})
	if err != nil {
		return nil, err
	}
	out := make([]signals.Signal, 0, len(occ))
	for _, o := range occ {
		out = append(out, signalOf(o))
	}
	return out, nil
}
