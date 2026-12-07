package changes

import (
	"context"
	"errors"
	"slices"
	"time"

	"opscope/internal/signals"
	"opscope/internal/store"
)

// HealthyFor is how long a version has to be healthy, in a row, while it's
// current, to be a workload's last known good: a rollout that's briefly
// healthy before it starts crash-looping doesn't count.
const HealthyFor = 5 * time.Minute

// pinEvery is how often the ledger pins last known good versions, and
// recheckLKG how long a workload whose answer didn't change waits to be
// asked again (its pods may still be failing).
const (
	pinEvery   = 30 * time.Second
	recheckLKG = 5 * time.Minute
)

// Workloads are the kinds that have a last known good: their health comes
// from their own signals (replicas_unavailable, rollout_stuck, …).
var Workloads = []string{"deployments", "statefulsets", "daemonsets"}

// ErrNoLastKnownGood: the workload has no version that was healthy for
// HealthyFor while it was current, as far back as history goes.
var ErrNoLastKnownGood = errors.New("no version was healthy for five minutes in a row")

// LastKnownGood is a workload's last known good version as of at: the
// newest one that was healthy for HealthyFor in a row while it was
// current, and so were its pods. It's worked out from stored versions, health transitions and
// gaps, so it's the same after a restart, and can be asked for any time
// (contract 2). Time Opscope wasn't watching (a gap) counts as unknown,
// not healthy. A zero at means now.
func LastKnownGood(ctx context.Context, s store.Store, cluster, uid string, at time.Time) (store.Version, error) {
	if at.IsZero() {
		at = time.Now()
	}
	versions, err := s.Versions(ctx, cluster, uid)
	if err != nil {
		return store.Version{}, err
	}
	versions = slices.DeleteFunc(versions, func(v store.Version) bool { return v.Seen.After(at) })
	if len(versions) == 0 {
		return store.Version{}, store.ErrNotFound
	}
	transitions, err := s.Transitions(ctx, store.TransitionQuery{Cluster: cluster, UID: uid, Until: at, Limit: transitionsLimit})
	if err != nil {
		return store.Version{}, err
	}
	gaps, err := s.Gaps(ctx, cluster, versions[0].Seen, at)
	if err != nil {
		return store.Version{}, err
	}
	healthy := healthyStretches(versions[0].Seen, at, transitions, gaps)
	unwell, err := podsUnwell(ctx, s, cluster, uid, versions[0].Seen, at)
	if err != nil {
		return store.Version{}, err
	}
	healthy = subtract(healthy, unwell)
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.Deleted {
			continue
		}
		end := at
		if i+1 < len(versions) {
			end = versions[i+1].Seen
		}
		for _, h := range healthy {
			from, to := later(h.From, v.Seen), earlier(h.To, end)
			if to.Sub(from) >= HealthyFor {
				return s.Version(ctx, cluster, uid, v.Version)
			}
		}
	}
	return store.Version{}, ErrNoLastKnownGood
}

// healthyStretches are the spans of [from, to] in which an object was
// healthy, by its transitions, minus the gaps. Before its first transition
// it was healthy: an object that's failing when Opscope first sees it gets
// a transition then.
func healthyStretches(from, to time.Time, transitions []store.Transition, gaps []store.Gap) []store.Range {
	var out []store.Range
	start, healthy := from, true
	for _, t := range transitions {
		if t.At.Before(from) {
			healthy = t.To == signals.Healthy
			continue
		}
		if healthy && t.To != signals.Healthy {
			out = append(out, store.Range{From: start, To: t.At})
		}
		if !healthy && t.To == signals.Healthy {
			start = t.At
		}
		healthy = t.To == signals.Healthy
	}
	if healthy {
		out = append(out, store.Range{From: start, To: to})
	}
	var holes []store.Range
	for _, g := range gaps {
		holes = append(holes, store.Range{From: g.From, To: g.To})
	}
	return subtract(out, holes)
}

// subtract takes the holes out of the spans.
func subtract(spans, holes []store.Range) []store.Range {
	for _, h := range holes {
		var cut []store.Range
		for _, r := range spans {
			if !h.From.Before(r.To) || !h.To.After(r.From) {
				cut = append(cut, r)
				continue
			}
			if h.From.After(r.From) {
				cut = append(cut, store.Range{From: r.From, To: h.From})
			}
			if h.To.Before(r.To) {
				cut = append(cut, store.Range{From: h.To, To: r.To})
			}
		}
		spans = cut
	}
	return spans
}

// ownedPages bounds how many pages of a workload's pods' changes
// LastKnownGood reads.
const ownedPages = 20

// podsUnwell is when any of a workload's pods (or its ReplicaSets') wasn't
// healthy, from their own transitions, until each recovered or was
// deleted. A Deployment stays healthy through a rollout stuck on a bad
// image, its old pods still serving, until rollout_stuck opens at the
// progress deadline (ten minutes by default); its new pods fail at once.
func podsUnwell(ctx context.Context, s store.Store, cluster, workload string, from, to time.Time) ([]store.Range, error) {
	members := map[string]bool{}
	deleted := map[string]time.Time{}
	q := store.ChangeQuery{Cluster: cluster, Owner: workload, Since: from, Until: to, Limit: store.MaxLimit}
	for range ownedPages {
		page, err := s.Changes(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, c := range page.Items {
			members[c.Resource.UID] = true
			if c.Op == store.OpDeleted {
				deleted[c.Resource.UID] = c.Seen
			}
		}
		if page.Next == "" {
			break
		}
		q.Cursor = page.Next
	}
	if len(members) == 0 {
		return nil, nil
	}
	ts, err := s.Transitions(ctx, store.TransitionQuery{Cluster: cluster, Since: from, Until: to, Limit: transitionsLimit})
	if err != nil {
		return nil, err
	}
	var out []store.Range
	since := map[string]time.Time{} // a member's start of being unwell
	for _, t := range ts {          // oldest first
		if !members[t.UID] {
			continue
		}
		start, unwell := since[t.UID]
		switch {
		case !unwell && t.To != signals.Healthy:
			since[t.UID] = t.At
		case unwell && t.To == signals.Healthy:
			out = append(out, store.Range{From: start, To: t.At})
			delete(since, t.UID)
		}
	}
	for uid, start := range since {
		end := to
		if d, ok := deleted[uid]; ok && d.After(start) {
			end = d
		}
		out = append(out, store.Range{From: start, To: end})
	}
	return out, nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// WorkloadOf follows an object to the workload whose last known good
// stands for it: a pod to its ReplicaSet's Deployment, its StatefulSet or
// DaemonSet. ok is false for anything else.
func WorkloadOf(ctx context.Context, s store.Store, cluster, uid string) (store.Ref, bool, error) {
	for range 3 { // pod → ReplicaSet → Deployment
		v, err := s.VersionAt(ctx, cluster, uid, time.Time{})
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return store.Ref{}, false, nil
			}
			return store.Ref{}, false, err
		}
		if slices.Contains(Workloads, v.Resource.Resource) {
			return v.Resource, true, nil
		}
		owner := ownerUID(v.Object)
		if owner == "" {
			return store.Ref{}, false, nil
		}
		uid = owner
	}
	return store.Ref{}, false, nil
}

// KeysChangedSince lists the keys of a ConfigMap or Secret that changed
// since a time, such as a workload's last known good: which ones, never
// their values or hashes.
func KeysChangedSince(ctx context.Context, s store.Store, cluster, uid string, since time.Time) ([]store.Field, error) {
	then, err := s.VersionAt(ctx, cluster, uid, since)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil // made after it: everything is new, and the creation says so
	}
	if err != nil {
		return nil, err
	}
	now, err := s.VersionAt(ctx, cluster, uid, time.Time{})
	if err != nil {
		return nil, err
	}
	a, err := decodeTree(then.Object)
	if err != nil {
		return nil, err
	}
	b, err := decodeTree(now.Object)
	if err != nil {
		return nil, err
	}
	return Diff(now.Resource.Resource, a, b), nil
}

// pinLastKnownGood keeps each workload's last known good through
// retention. A workload whose newest version has been healthy for
// HealthyFor, and isn't pinned yet, has its last known good worked out
// again; when that's a new version, it's pinned and the one before let go.
func (l *Ledger) pinLastKnownGood(ctx context.Context, c *ledgerCluster, now time.Time) {
	for uid, e := range c.index {
		if e.deleted || e.lkg == e.version || !slices.Contains(Workloads, e.ref.Resource) {
			continue
		}
		since := later(e.seen, c.readyAt)
		if t, ok := c.health[uid]; ok {
			if t.To != signals.Healthy {
				continue
			}
			since = later(since, t.At)
		}
		if now.Sub(since) < HealthyFor || now.Sub(e.lkgChecked) < recheckLKG {
			continue
		}
		e.lkgChecked = now
		v, err := LastKnownGood(ctx, l.store, c.id, uid, now)
		if err != nil {
			if !errors.Is(err, ErrNoLastKnownGood) && !errors.Is(err, store.ErrNotFound) {
				l.logger.Debug("couldn't work out a last known good", "uid", uid, "error", err)
			}
			continue
		}
		if v.Version == e.lkg {
			continue
		}
		if err := l.store.Pin(ctx, c.id, uid, v.Version, true); err != nil {
			l.logger.Debug("couldn't pin a last known good", "uid", uid, "error", err)
			continue
		}
		// Let go of any other pinned version: only the current one is kept
		// past retention.
		versions, err := l.store.Versions(ctx, c.id, uid)
		if err == nil {
			for _, old := range versions {
				if old.Pinned && old.Version != v.Version {
					_ = l.store.Pin(ctx, c.id, uid, old.Version, false)
				}
			}
		}
		e.lkg = v.Version
	}
}
