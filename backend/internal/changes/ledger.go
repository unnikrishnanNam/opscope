package changes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/bus"
	"opscope/internal/clusters"
	"opscope/internal/collector"
	"opscope/internal/resources"
	"opscope/internal/store"
)

// Feed is where the ledger reads clusters from: the collectors
// (collector.Set). Tests use a fake.
type Feed interface {
	Subscribe(buffer int) *bus.Subscription
	Publish(e bus.Event)
	Modes(cluster string) (status collector.Status, ok bool)
	Cached(cluster, resource string) (objects []runtime.Object, ok bool)
}

// Kinds the ledger doesn't record: Events are observations, not changes
// (v1.6 reads them as evidence), and EndpointSlices change with every pod
// that starts or stops.
var notRecorded = map[string]bool{"events": true, "endpointslices": true, "endpoints": true, "leases": true}

const (
	// subscriptionBuffer holds a large cluster's first list, which arrives
	// at once. The ledger ignores it (it reconciles from the cache), but it
	// mustn't push later events out.
	subscriptionBuffer = 1 << 16
	// settle is how long a change waits before it's written, so a relist's
	// gap, which the collector publishes once the relist is over, can still
	// mark the changes the relist brought as "between".
	settle = 2 * time.Second
	// writerQueue is how many batches wait for the store; past that, the
	// ledger records a gap rather than block.
	writerQueue = 256
	// chunk is the most rows the ledger hands the writer at once.
	chunk = 500
)

// Gap reasons the ledger adds to the collector's.
const (
	GapStoreBehind     = "store_behind"     // the store couldn't keep up, and some history wasn't written
	GapClusterReplaced = "cluster_replaced" // the cluster ID now points at another cluster
)

// Ledger records every change Opscope sees, per cluster, in the store:
// each change with its diff, actor and tags, each object's versions, the
// gaps in what it saw, and what containers started with. One goroutine
// (Run) does all of it, so its state needs no locks; the clusters
// manager's callbacks are queued for it.
type Ledger struct {
	store  store.Store
	writer *store.Writer
	feed   Feed
	sub    *bus.Subscription
	logger *slog.Logger
	now    func() time.Time
	every  time.Duration // how often it reconciles and flushes
	settle time.Duration // see settle

	clusters map[string]*ledgerCluster
	// stoppedFrom is when Opscope last stopped (its last heartbeat), for
	// the clusters whose history goes back before it. Zero on a first start.
	stoppedFrom time.Time

	mu       sync.Mutex
	commands []func() // from the clusters manager, run by Run
	wake     chan struct{}
}

// ledgerCluster is one cluster's state.
type ledgerCluster struct {
	id    string
	ready bool // its history is checked and loaded; events are recorded
	// deleting is set while its history is being removed: a cluster added
	// again under the same ID waits for that.
	deleting bool
	known    bool // the store had its history before this run
	index    map[string]*entry
	// lost says which kinds need reconciling from the cache, and since
	// when changes may have been missed. "" is every kind.
	lost     map[string]time.Time
	pending  []pending
	started  map[string]containerStart // see effective.go
	digests  map[string]string         // see effective.go
	notified bool                      // fingerprint skipped: said once
	swept    time.Time                 // when kept versions were last let go
	// stopped is set when the cluster's collector stopped while Opscope
	// ran; the gap until it's back is recorded with that reason.
	stopped bool
	// health is each object's last health change, for pinning last known
	// good versions (lkg.go); an object without one has been healthy
	// since readyAt.
	health  map[string]store.Transition
	readyAt time.Time
	pinned  time.Time // when last known good versions were last checked
	// baseline is set while a new history is taking its first lists:
	// until every kind is recorded, what was already in the cluster is only
	// partly there. Once it is, the store is told history is whole from
	// then (MarkComplete), so the time machine doesn't start before.
	baseline bool
}

// entry is what the ledger keeps in memory about one object: enough to
// number its next version and to tell whether a fresh copy differs from
// the stored one without reading it.
type entry struct {
	ref     store.Ref
	version int
	hash    [16]byte
	rv      string
	owner   string // the controlling owner's UID
	deleted bool
	seen    time.Time // when its newest version was seen
	lkg     int       // the version pinned as its last known good; 0 for none, -1 not known yet
	// lkgChecked is when its last known good was last worked out without
	// a new answer: it's asked again only every recheckLKG.
	lkgChecked time.Time
	// last is the newest version, kept for a while after a change, when it
	// may not have reached the store yet.
	last   []byte
	lastAt time.Time
}

// keepLast is how long an entry keeps its newest version in memory.
const keepLast = time.Minute

// pending is a change or version waiting out settle.
type pending struct {
	change  *store.Change
	version *store.Version
	at      time.Time
	// owner is the object's controlling owner's UID. The workload it
	// belongs to is looked up again when the change is written: at a
	// start-up catch-up a pod can come before its ReplicaSet.
	owner string
}

// NewLedger subscribes to the feed at once, so call it before collectors
// start.
func NewLedger(s store.Store, feed Feed, logger *slog.Logger) *Ledger {
	// The last heartbeat is when Opscope last stopped. It's read now, before
	// anything starts, so the Signal engine can ask for it (History).
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	prev, err := s.Heartbeat(ctx, time.Now())
	if err != nil {
		logger.Warn("couldn't read the store's heartbeat", "error", err)
	}
	l := &Ledger{
		stoppedFrom: prev,
		store:       s,
		writer:      store.NewWriter(s, writerQueue, logger),
		feed:        feed,
		sub:         feed.Subscribe(subscriptionBuffer),
		logger:      logger,
		now:         time.Now,
		every:       time.Second,
		settle:      settle,
		clusters:    map[string]*ledgerCluster{},
		wake:        make(chan struct{}, 1),
	}
	l.writer.OnWritten = l.written
	return l
}

// written tells the pages that changes are in the store: once per cluster,
// with the namespaces they're in.
func (l *Ledger) written(b store.Batch) {
	byCluster := map[string]map[string]bool{}
	for _, c := range b.Changes {
		if byCluster[c.Cluster] == nil {
			byCluster[c.Cluster] = map[string]bool{}
		}
		byCluster[c.Cluster][c.Resource.Namespace] = true
	}
	for cluster, namespaces := range byCluster {
		l.feed.Publish(bus.HistoryWritten{Cluster: cluster, Namespaces: slices.Sorted(maps.Keys(namespaces))})
	}
}

// Follow keeps the ledger in step with the clusters manager: a cluster
// removed in the UI has its history deleted.
func (l *Ledger) Follow(manager *clusters.Manager) {
	manager.Watch(func(c *clusters.Cluster) {
		id := c.ID
		l.queue(func() { l.cluster(id) })
	}, func(id string) {
		l.queue(func() { l.remove(id) })
	})
}

func (l *Ledger) queue(fn func()) {
	l.mu.Lock()
	l.commands = append(l.commands, fn)
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Run records until ctx ends, then writes what's waiting and returns once
// the store has it.
func (l *Ledger) Run(ctx context.Context) {
	defer l.sub.Close()
	go l.writer.Run(ctx)

	tick := time.NewTicker(l.every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			l.flush(time.Time{})
			<-l.writer.Done()
			return
		case ev, ok := <-l.sub.C:
			if !ok {
				return
			}
			l.handle(ctx, ev)
		case <-l.wake:
			l.runCommands()
		case <-tick.C:
			l.runCommands()
			for _, c := range l.clusters {
				l.tick(ctx, c)
			}
			l.flush(l.now().Add(-l.settle))
		}
	}
}

func (l *Ledger) runCommands() {
	l.mu.Lock()
	cmds := l.commands
	l.commands = nil
	l.mu.Unlock()
	for _, fn := range cmds {
		fn()
	}
}

// cluster returns a cluster's state, making it the first time.
func (l *Ledger) cluster(id string) *ledgerCluster {
	c, ok := l.clusters[id]
	if !ok {
		c = &ledgerCluster{id: id, lost: map[string]time.Time{}}
		l.clusters[id] = c
	}
	return c
}

// remove deletes a removed cluster's history, once what's waiting for the
// store has been written, so nothing of it lands after.
func (l *Ledger) remove(id string) {
	c := l.cluster(id)
	c.ready, c.deleting = false, true
	c.pending, c.index = nil, nil
	time.AfterFunc(3*l.settle, func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err := l.store.DeleteCluster(ctx, id)
		l.queue(func() {
			if err != nil {
				l.logger.Warn("couldn't delete a removed cluster's history", "cluster", id, "error", err)
			} else {
				l.logger.Info("deleted a removed cluster's history", "cluster", id)
			}
			delete(l.clusters, id)
		})
	})
}

// tick makes a cluster ready once its namespaces can be read (for the
// fingerprint), then reconciles the kinds that need it.
func (l *Ledger) tick(ctx context.Context, c *ledgerCluster) {
	if c.deleting {
		return
	}
	if !c.ready {
		l.prepare(ctx, c)
		if !c.ready {
			return
		}
	}
	for resource, from := range c.lost {
		l.reconcile(ctx, c, resource, from)
	}
	if c.baseline && len(c.lost) == 0 && l.firstListsDone(c.id) {
		if err := l.store.MarkComplete(ctx, c.id, l.now()); err != nil {
			l.logger.Warn("couldn't record when a cluster's history became whole", "cluster", c.id, "error", err)
		} else {
			c.baseline = false
		}
	}
	if now := l.now(); now.Sub(c.pinned) >= pinEvery {
		l.pinLastKnownGood(ctx, c, now)
		c.pinned = now
	}
	if now := l.now(); now.Sub(c.swept) > keepLast {
		for _, e := range c.index {
			if e.last != nil && now.Sub(e.lastAt) > keepLast {
				e.last = nil
			}
		}
		c.swept = now
	}
}

// prepare checks the cluster is the one its history is about and loads
// that history, then asks for every kind to be reconciled.
func (l *Ledger) prepare(ctx context.Context, c *ledgerCluster) {
	status, ok := l.feed.Modes(c.id)
	if !ok || !status.Enabled {
		return
	}
	fingerprint, decided := l.fingerprint(c, status)
	if !decided {
		return // namespaces are still being listed
	}
	now := l.now()
	rec, err := l.store.Cluster(ctx, c.id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		rec = store.Cluster{ID: c.id, Fingerprint: fingerprint, Since: now}
		if err := l.store.SetCluster(ctx, rec); err != nil {
			l.logger.Warn("couldn't record a cluster's history", "cluster", c.id, "error", err)
			return
		}
	case err != nil:
		l.logger.Warn("couldn't read a cluster's history", "cluster", c.id, "error", err)
		return
	case rec.Fingerprint != "" && fingerprint != "" && rec.Fingerprint != fingerprint:
		// The ID now points at a different cluster (a context reused for a
		// rebuilt one): its old history would be mixed in.
		l.logger.Warn("this cluster ID now points at a different cluster; its earlier history is removed",
			"cluster", c.id, "was", rec.Fingerprint, "now", fingerprint)
		if err := l.store.DeleteCluster(ctx, c.id); err != nil {
			l.logger.Warn("couldn't remove the earlier history", "cluster", c.id, "error", err)
			return
		}
		rec = store.Cluster{ID: c.id, Fingerprint: fingerprint, Since: now}
		if err := l.store.SetCluster(ctx, rec); err != nil {
			return
		}
		l.writer.Add(store.Batch{Gaps: []store.Gap{{Cluster: c.id, From: now, To: now, Reason: GapClusterReplaced}}})
	case rec.Fingerprint == "" && fingerprint != "":
		rec.Fingerprint = fingerprint
		_ = l.store.SetCluster(ctx, rec)
	}

	c.index = map[string]*entry{}
	err = l.store.Latest(ctx, c.id, func(v store.Version) error {
		lkg := -1
		if v.Pinned {
			lkg = v.Version
		}
		c.index[v.Resource.UID] = &entry{ref: v.Resource, version: v.Version, hash: hashOf(v.Object),
			rv: v.ResourceVersion, owner: ownerUID(v.Object), seen: v.Seen, lkg: lkg}
		return nil
	})
	if err != nil {
		l.logger.Warn("couldn't load a cluster's history", "cluster", c.id, "error", err)
		return
	}
	c.known = rec.Since.Before(now)
	c.baseline = !c.known
	c.started, c.digests = map[string]containerStart{}, map[string]string{}
	c.health = map[string]store.Transition{}
	transitions, err := l.store.Transitions(ctx, store.TransitionQuery{Cluster: c.id, Limit: transitionsLimit})
	if err != nil {
		l.logger.Warn("couldn't load a cluster's health history", "cluster", c.id, "error", err)
	}
	for _, t := range transitions {
		c.health[t.UID] = t // oldest first: the last one stays
	}
	c.readyAt = now
	c.ready = true
	from := now
	if c.known {
		from = rec.Since
		if !l.stoppedFrom.IsZero() && l.stoppedFrom.After(from) {
			from = l.stoppedFrom
		}
	}
	reason := store.GapOpscopeStopped
	if stopped, ok := c.lost[""]; ok && c.stopped && stopped.After(from) {
		from, reason = stopped, bus.GapStopped // the collector stopped and started again
	}
	c.stopped = false
	c.lost = map[string]time.Time{"": from}
	if c.known {
		l.writer.Add(store.Batch{Gaps: []store.Gap{{Cluster: c.id, From: from, To: now, Reason: reason}}})
	}
}

// fingerprint is the UID of the cluster's kube-system namespace, from the
// cache. decided is false while namespaces are still being listed; an
// empty fingerprint with decided set means they can't be listed, and the
// check is skipped.
func (l *Ledger) fingerprint(c *ledgerCluster, status collector.Status) (string, bool) {
	if objs, ok := l.feed.Cached(c.id, "namespaces"); ok {
		for _, o := range objs {
			if m, err := meta.Accessor(o); err == nil && m.GetName() == "kube-system" {
				return string(m.GetUID()), true
			}
		}
		return "", true
	}
	for _, k := range status.Kinds {
		if k.Resource == "namespaces" && k.Mode != collector.ModePending && k.Mode != collector.ModeWatch && k.Mode != collector.ModePoll {
			if !c.notified {
				l.logger.Info("namespaces can't be listed, so a rebuilt cluster under the same ID isn't noticed", "cluster", c.id)
				c.notified = true
			}
			return "", true
		}
	}
	return "", false
}

func (l *Ledger) handle(ctx context.Context, ev bus.Event) {
	switch v := ev.(type) {
	case bus.ObjectChanged:
		c := l.clusters[v.Cluster]
		if c == nil || !c.ready || v.Initial || notRecorded[v.Resource] {
			return // a first list: the reconcile reads it from the cache
		}
		if from, ok := c.lostSince(v.Resource); ok {
			// The kind's cache has its list by now (this event came after
			// it): reconcile first, so this change is told apart from what
			// was missed.
			l.reconcile(ctx, c, v.Resource, from)
		}
		l.record(c, v)
	case bus.CollectorGap:
		l.gap(v)
	case bus.SignalRaised:
		l.occurrence(v.Cluster, v.Signal, time.Time{}, time.Time{})
	case bus.SignalResolved:
		l.occurrence(v.Cluster, v.Signal, v.At, v.From)
	case bus.HealthChanged:
		l.transition(v)
	}
}

func (c *ledgerCluster) lostSince(resource string) (time.Time, bool) {
	if t, ok := c.lost[resource]; ok {
		return t, true
	}
	t, ok := c.lost[""]
	return t, ok
}

// gap records a gap and marks what it covers to be reconciled. Changes
// still waiting out settle that it covers happened "between".
func (l *Ledger) gap(g bus.CollectorGap) {
	for id, c := range l.clusters {
		if g.Cluster != "" && g.Cluster != id {
			continue
		}
		if g.Reason == bus.GapStopped {
			// The collector stopped; one that starts again lists everything
			// afresh. The gap is written when it's back, with its end.
			if c.ready {
				c.ready, c.stopped = false, true
				c.lost = map[string]time.Time{"": g.From}
			}
			continue
		}
		if !c.ready {
			continue
		}
		for i := range c.pending {
			ch := c.pending[i].change
			if ch == nil || (g.Resource != "" && ch.Resource.Resource != g.Resource) || ch.Seen.Before(g.From) {
				continue
			}
			ch.Between = &store.Range{From: g.From, To: ch.Seen}
		}
		key := g.Resource
		if prev, ok := c.lostSince(key); !ok || g.From.Before(prev) {
			c.lost[key] = g.From
		}
		to := g.To
		if to.IsZero() {
			to = l.now()
		}
		l.add(store.Batch{Gaps: []store.Gap{{Cluster: id, Resource: g.Resource, From: g.From, To: to, Reason: g.Reason}}})
	}
}

// record turns one event into a change and a version.
func (l *Ledger) record(c *ledgerCluster, v bus.ObjectChanged) {
	e := c.index[v.UID]
	switch v.Type {
	case bus.Deleted:
		if e == nil || e.deleted || v.Old == nil {
			return
		}
		d, _, err := Describe(v.Resource, v.Old, nil)
		if err != nil {
			l.logger.Debug("couldn't describe a deletion", "resource", v.Resource, "error", err)
			return
		}
		l.keep(c, v.Resource, e.ref, store.OpDeleted, d, v.ResourceVersion, v.Seen, nil, true)
		e.deleted = true
	default:
		if v.New == nil {
			return
		}
		if v.Resource == "pods" && v.Type == bus.Updated {
			l.effective(c, v) // what containers started with, see effective.go
		}
		if (e == nil || e.deleted) && v.Type == bus.Updated {
			// Not in the history, yet not new: missed by a reconcile that
			// couldn't read it. Kept as it is now, without a change.
			if tree, err := Normalize(v.Resource, v.New); err == nil {
				raw, _ := json.Marshal(tree)
				l.keepVersion(c, refOf(v.Resource, v.New), v.ResourceVersion, v.Seen, raw)
			}
			return
		}
		var d Description
		var ok bool
		var err error
		switch {
		case e == nil || e.deleted:
			d, ok, err = Describe(v.Resource, nil, v.New)
		default:
			d, ok, err = Describe(v.Resource, v.Old, v.New)
		}
		if err != nil {
			l.logger.Debug("couldn't describe a change", "resource", v.Resource, "error", err)
			return
		}
		if !ok {
			return
		}
		obj, _ := json.Marshal(d.Object)
		if e != nil && !e.deleted && hashOf(obj) == e.hash {
			return // already recorded: a reconcile read it from the cache
		}
		l.keep(c, v.Resource, refOf(v.Resource, v.New), d.Op, d, v.ResourceVersion, v.Seen, nil, false)
	}
}

// keep queues a change and its version, and updates the index.
func (l *Ledger) keep(c *ledgerCluster, resource string, ref store.Ref, op string, d Description,
	rv string, seen time.Time, between *store.Range, deleted bool) {
	e := c.index[ref.UID]
	if e == nil || (e.deleted && op == store.OpCreated) {
		e = &entry{ref: ref}
		if old := c.index[ref.UID]; old != nil {
			e.version = old.version
		}
		c.index[ref.UID] = e
	}
	e.version++
	e.ref = ref
	e.rv = rv
	obj, _ := json.Marshal(d.Object)
	e.hash = hashOf(obj)
	e.owner = ownerUID(obj)
	e.last, e.lastAt = obj, seen
	e.seen = seen
	version := &store.Version{Cluster: c.id, Resource: ref, Version: e.version, ResourceVersion: rv, Seen: seen,
		Deleted: deleted, Object: obj}
	change := &store.Change{
		ID:              changeID(c.id, ref.UID, rv, op),
		Cluster:         c.id,
		Resource:        ref,
		Owner:           c.ownerRef(e),
		Op:              op,
		Version:         e.version,
		ResourceVersion: rv,
		Seen:            seen,
		Between:         between,
		Actor:           d.Actor,
		Risk:            d.Risk,
		Summary:         d.Summary,
		Diff:            d.Diff,
	}
	c.pending = append(c.pending, pending{change: change, version: version, at: seen, owner: e.owner})
}

// ownerRef is the workload an object belongs to, for grouping a rollout:
// a pod's ReplicaSet's Deployment, a Job's CronJob, or else its own
// controlling owner.
func (c *ledgerCluster) ownerRef(e *entry) *store.Ref {
	owner := c.index[e.owner]
	if owner == nil {
		return nil
	}
	if up := c.index[owner.owner]; up != nil && (owner.ref.Resource == "replicasets" || owner.ref.Resource == "jobs") {
		owner = up
	}
	ref := owner.ref
	return &ref
}

// flush hands the writer what has waited out settle (everything, with a
// zero before), in chunks.
func (l *Ledger) flush(before time.Time) {
	for _, c := range l.clusters {
		n := 0
		for n < len(c.pending) && (before.IsZero() || !c.pending[n].at.After(before)) {
			n++
		}
		if n == 0 {
			continue
		}
		var b store.Batch
		for _, p := range c.pending[:n] {
			if p.change != nil && p.owner != "" {
				if o := c.ownerRef(&entry{owner: p.owner}); o != nil {
					p.change.Owner = o
				}
			}
			if p.change != nil {
				b.Changes = append(b.Changes, *p.change)
			}
			if p.version != nil {
				b.Versions = append(b.Versions, *p.version)
			}
			if b.Len() >= chunk {
				l.add(b)
				b = store.Batch{}
			}
		}
		l.add(b)
		c.pending = slices.Delete(c.pending, 0, n)
	}
}

// add hands a batch to the writer. When its queue is full, the batch is
// lost and the time it covers is recorded as a gap, and reconciled.
func (l *Ledger) add(b store.Batch) {
	if l.writer.Add(b) {
		return
	}
	from, to := spanOf(b)
	l.logger.Warn("the history store is behind; some changes weren't written", "rows", b.Len())
	for _, cluster := range clustersOf(b) {
		if c := l.clusters[cluster]; c != nil && c.ready {
			c.lost[""] = from
		}
		// Retried on the next one that fits; a gap row is small.
		l.writer.Add(store.Batch{Gaps: []store.Gap{{Cluster: cluster, From: from, To: to, Reason: GapStoreBehind}}})
	}
}

func spanOf(b store.Batch) (from, to time.Time) {
	see := func(t time.Time) {
		if from.IsZero() || t.Before(from) {
			from = t
		}
		if t.After(to) {
			to = t
		}
	}
	for _, c := range b.Changes {
		see(c.Seen)
	}
	for _, v := range b.Versions {
		see(v.Seen)
	}
	for _, g := range b.Gaps {
		see(g.From)
		see(g.To)
	}
	return from, to
}

func clustersOf(b store.Batch) []string {
	var out []string
	add := func(id string) {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	for _, c := range b.Changes {
		add(c.Cluster)
	}
	for _, v := range b.Versions {
		add(v.Cluster)
	}
	for _, g := range b.Gaps {
		add(g.Cluster)
	}
	return out
}

// changeID is a change's ID: the same change seen twice (a reconcile and
// an event) has the same one (contract 3).
func changeID(cluster, uid, rv, op string) string {
	h := sha256.Sum256([]byte(cluster + "\x00" + uid + "\x00" + rv + "\x00" + op))
	return hex.EncodeToString(h[:16])
}

func hashOf(b []byte) [16]byte {
	h := sha256.Sum256(b)
	return [16]byte(h[:16])
}

// refOf names an object.
func refOf(resource string, obj runtime.Object) store.Ref {
	ref := store.Ref{Resource: resource}
	if k, ok := resources.Lookup(resource); ok {
		ref.Kind = k.KindName
	}
	if m, err := meta.Accessor(obj); err == nil {
		ref.UID, ref.Namespace, ref.Name = string(m.GetUID()), m.GetNamespace(), m.GetName()
	}
	return ref
}

// ownerUID reads a normalized object's controlling owner.
func ownerUID(obj []byte) string {
	var o struct {
		Metadata struct {
			OwnerReferences []struct {
				UID        string `json:"uid"`
				Controller bool   `json:"controller"`
			} `json:"ownerReferences"`
		} `json:"metadata"`
	}
	if json.Unmarshal(obj, &o) != nil {
		return ""
	}
	for _, r := range o.Metadata.OwnerReferences {
		if r.Controller {
			return r.UID
		}
	}
	return ""
}

// firstListsDone says every kind the ledger records has been read once:
// cached with its first list, or settled as one that can't be cached
// (forbidden, not installed, read per namespace). Until then, a new
// history isn't whole. A collector that has only just started lists no
// kinds at all, and then there's nothing left to reconcile without
// anything having been read, so that isn't done either.
func (l *Ledger) firstListsDone(cluster string) bool {
	status, ok := l.feed.Modes(cluster)
	if !ok || len(status.Kinds) == 0 {
		return false
	}
	for _, k := range status.Kinds {
		if notRecorded[k.Resource] {
			continue
		}
		if k.Mode == collector.ModePending || (k.Mode == collector.ModeWatch || k.Mode == collector.ModePoll) && !k.Synced {
			return false
		}
	}
	return true
}
