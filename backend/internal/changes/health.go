package changes

import (
	"cmp"
	"context"
	"slices"
	"time"

	"opscope/internal/store"
)

// HealthCount is how unhealthy a namespace was over one stretch of time:
// the most objects failing, and the most degraded, at any one moment of it.
type HealthCount struct {
	From     time.Time `json:"from"`
	Failing  int       `json:"failing"`
	Degraded int       `json:"degraded"`
}

// HealthStep is how unhealthy a namespace was from At until the next
// step: the objects failing and degraded then, exactly.
type HealthStep struct {
	At       time.Time `json:"at"`
	Failing  int       `json:"failing"`
	Degraded int       `json:"degraded"`
}

// HealthCounts works out the health strip under a timeline
// (docs/design/time-machine.md): for buckets of step from start until
// until, the most objects failing and degraded at once, in namespace (""
// for every one). It reads health transitions and deletions: the Signal
// engine forgets a deleted object's health without a transition, so a
// failing pod that's deleted stops counting at its deletion.
//
// steps says the same moment by moment, for what a bucket can't: the
// health at start, then a step each time the counts changed. A bucket is
// the worst of its stretch; the health at a moment is the step at or
// before it.
func HealthCounts(ctx context.Context, s store.Store, cluster, namespace string, start, until time.Time, step time.Duration) (out []HealthCount, steps []HealthStep, err error) {
	for t := start; t.Before(until); t = t.Add(step) {
		out = append(out, HealthCount{From: t})
	}
	if len(out) == 0 {
		return out, nil, nil
	}

	// Health at the start: each object's newest transition by then, for
	// the objects that existed then.
	state := map[string]string{}
	before, err := s.Transitions(ctx, store.TransitionQuery{Cluster: cluster, Namespace: namespace, Until: start, Limit: transitionsLimit})
	if err != nil {
		return nil, nil, err
	}
	for _, t := range before { // oldest first
		state[t.UID] = t.To
	}
	existed := map[string]bool{}
	q := store.ObjectsQuery{Cluster: cluster, At: start, WithoutObjects: true}
	if namespace != "" {
		q.Namespaces = []string{namespace}
	}
	if err := s.ObjectsAt(ctx, q, func(v store.Version) error { existed[v.Resource.UID] = true; return nil }); err != nil {
		return nil, nil, err
	}
	for uid := range state {
		if !existed[uid] {
			delete(state, uid)
		}
	}

	// What happened after: transitions and deletions, in order.
	type event struct {
		at      time.Time
		uid, to string // to is "" for a deletion
	}
	var events []event
	after, err := s.Transitions(ctx, store.TransitionQuery{Cluster: cluster, Namespace: namespace,
		Since: start.Add(time.Millisecond), Until: until, Limit: transitionsLimit})
	if err != nil {
		return nil, nil, err
	}
	for _, t := range after {
		events = append(events, event{t.At, t.UID, t.To})
	}
	cq := store.ChangeQuery{Cluster: cluster, Namespace: namespace, Ops: []string{store.OpDeleted},
		Since: start.Add(time.Millisecond), Until: until, Limit: store.MaxLimit}
	for {
		page, err := s.Changes(ctx, cq)
		if err != nil {
			return nil, nil, err
		}
		for _, c := range page.Items {
			events = append(events, event{c.Seen, c.Resource.UID, ""})
		}
		if page.Next == "" {
			break
		}
		cq.Cursor = page.Next
	}
	// By time; at the same moment, a deletion last.
	deletion := func(e event) int {
		if e.to == "" {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(events, func(a, b event) int {
		return cmp.Or(a.at.Compare(b.at), cmp.Compare(deletion(a), deletion(b)))
	})

	failing, degraded := 0, 0
	for _, st := range state {
		failing, degraded = count(failing, degraded, st, 1)
	}
	steps = []HealthStep{{At: start, Failing: failing, Degraded: degraded}}
	// stepAt notes the counts at a moment, if they changed.
	stepAt := func(at time.Time) {
		last := &steps[len(steps)-1]
		switch {
		case last.Failing == failing && last.Degraded == degraded:
		case last.At.Equal(at):
			last.Failing, last.Degraded = failing, degraded
		default:
			steps = append(steps, HealthStep{At: at, Failing: failing, Degraded: degraded})
		}
	}
	// Counts are noted after every moment something happened, all of that
	// moment's events applied, and at each bucket's start with the state it
	// carried in, unless something happened at that very moment.
	i := 0
	note := func() {
		out[i].Failing = max(out[i].Failing, failing)
		out[i].Degraded = max(out[i].Degraded, degraded)
	}
	if len(events) == 0 || events[0].at.After(start) {
		note()
	}
	for j := 0; j < len(events); {
		at := events[j].at
		for i < len(out)-1 && !at.Before(out[i+1].From) {
			i++
			if out[i].From.Before(at) {
				note()
			}
		}
		for ; j < len(events) && events[j].at.Equal(at); j++ {
			e := events[j]
			failing, degraded = count(failing, degraded, state[e.uid], -1)
			if e.to == "" {
				delete(state, e.uid)
			} else {
				state[e.uid] = e.to
				failing, degraded = count(failing, degraded, e.to, 1)
			}
		}
		note()
		stepAt(at)
	}
	for i < len(out)-1 {
		i++
		note()
	}
	return out, steps, nil
}

// count adds by to the count a health state is in.
func count(failing, degraded int, state string, by int) (int, int) {
	switch state {
	case "failing":
		failing += by
	case "degraded":
		degraded += by
	}
	return failing, degraded
}

// MaxMoments is the most moments Moments lists: the newest ones.
const MaxMoments = 5000

// Moments lists the moments from from to until at which something in
// namespace ("" for every one) changed, oldest first: changes, health
// transitions, and the ends of gaps. Between two of them the cluster's
// state as history keeps it is the same, so the time machine's scrubber
// snaps to them (docs/design/time-machine.md, M4). cut is set when there
// were more than MaxMoments and only the newest are listed.
func Moments(ctx context.Context, s store.Store, cluster, namespace string, from, until time.Time) (moments []time.Time, cut bool, err error) {
	seen := map[int64]bool{}
	add := func(t time.Time) {
		if !t.Before(from) && !t.After(until) {
			seen[t.UnixMilli()] = true
		}
	}
	ts, err := s.Transitions(ctx, store.TransitionQuery{Cluster: cluster, Namespace: namespace, Since: from, Until: until, Limit: transitionsLimit})
	if err != nil {
		return nil, false, err
	}
	for _, t := range ts {
		add(t.At)
	}
	cq := store.ChangeQuery{Cluster: cluster, Namespace: namespace, Since: from, Until: until, Limit: store.MaxLimit}
	for read := 0; read < MaxMoments; {
		page, err := s.Changes(ctx, cq)
		if err != nil {
			return nil, false, err
		}
		for _, c := range page.Items {
			add(c.Seen)
		}
		read += len(page.Items)
		if page.Next == "" {
			break
		}
		cq.Cursor = page.Next
	}
	gaps, err := s.Gaps(ctx, cluster, from, until)
	if err != nil {
		return nil, false, err
	}
	for _, g := range gaps {
		add(g.From)
		add(g.To)
	}
	ms := make([]int64, 0, len(seen))
	for m := range seen {
		ms = append(ms, m)
	}
	slices.Sort(ms)
	if len(ms) > MaxMoments {
		ms, cut = ms[len(ms)-MaxMoments:], true
	}
	moments = make([]time.Time, len(ms))
	for i, m := range ms {
		moments[i] = time.UnixMilli(m).UTC()
	}
	return moments, cut, nil
}
