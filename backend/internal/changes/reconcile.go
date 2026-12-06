package changes

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/collector"
	"opscope/internal/store"
)

// reconcile compares a kind's cache with what the history last had, after
// a gap: anything different changed "between" from and now, anything new
// was created then, and anything gone was deleted then. resource "" is
// every kind. A kind whose cache isn't ready yet stays to be reconciled;
// one that can't be cached at all (forbidden, not installed, read per
// namespace) is left as the history has it.
func (l *Ledger) reconcile(ctx context.Context, c *ledgerCluster, resource string, from time.Time) {
	if resource != "" {
		// A gap in a kind the history doesn't keep (events) has nothing to
		// reconcile.
		if notRecorded[resource] || l.reconcileKind(ctx, c, resource, from) {
			delete(c.lost, resource)
		}
		return
	}
	status, ok := l.feed.Modes(c.id)
	if !ok {
		return
	}
	delete(c.lost, "")
	for _, k := range status.Kinds {
		if notRecorded[k.Resource] {
			continue
		}
		if prev, ok := c.lost[k.Resource]; ok && prev.Before(from) {
			continue // already waiting, since earlier
		}
		c.lost[k.Resource] = from
		if l.reconcileKind(ctx, c, k.Resource, from) {
			delete(c.lost, k.Resource)
		}
	}
}

// reconcileKind reports whether the kind is done: reconciled, or not
// something the cache holds.
func (l *Ledger) reconcileKind(ctx context.Context, c *ledgerCluster, resource string, from time.Time) bool {
	objs, ok := l.feed.Cached(c.id, resource)
	if !ok {
		status, found := l.feed.Modes(c.id)
		if !found {
			return false
		}
		for _, k := range status.Kinds {
			if k.Resource == resource {
				waiting := k.Mode == collector.ModePending || k.Mode == collector.ModeWatch || k.Mode == collector.ModePoll
				return !waiting
			}
		}
		return true // not a kind the collector reads
	}
	now := l.now()
	between := &store.Range{From: from, To: now}

	// A kind the history has no objects of starts from this list without
	// changes: on a first start, or a kind just made readable, its objects
	// were there before Opscope saw them.
	baseline := !c.known
	if !baseline {
		baseline = true
		for _, e := range c.index {
			if e.ref.Resource == resource {
				baseline = false
				break
			}
		}
	}

	listed := make(map[string]bool, len(objs))
	for _, obj := range objs {
		ref := refOf(resource, obj)
		if ref.UID == "" {
			continue
		}
		listed[ref.UID] = true
		tree, err := Normalize(resource, obj)
		if err != nil {
			continue
		}
		raw, _ := json.Marshal(tree)
		rv := resourceVersionOf(obj)
		e := c.index[ref.UID]
		switch {
		case e != nil && !e.deleted && hashOf(raw) == e.hash:
			continue
		case e != nil && !e.deleted:
			old, err := l.stored(ctx, c, e)
			if err != nil {
				l.logger.Debug("couldn't read a stored version to compare", "resource", resource, "error", err)
				continue
			}
			fields := diffTrees(old, tree)
			d := Description{Op: store.OpUpdated, Object: tree, Diff: storeFields(resource, fields),
				Actor: actorSince(obj, from, replicasOnly(fields)), Risk: tagsOf(resource, store.OpUpdated, fields),
				Summary: summarize(resource, store.OpUpdated, fields)}
			l.keep(c, resource, ref, store.OpUpdated, d, rv, now, between, false)
		case baseline:
			l.keepVersion(c, ref, rv, now, raw)
		default:
			d, _, err := Describe(resource, nil, obj)
			if err != nil {
				continue
			}
			l.keep(c, resource, ref, store.OpCreated, d, rv, now, between, false)
		}
	}
	if !baseline {
		for uid, e := range c.index {
			if e.ref.Resource != resource || e.deleted || listed[uid] {
				continue
			}
			old, err := l.stored(ctx, c, e)
			if err != nil {
				l.logger.Debug("couldn't read a stored version for a deletion", "resource", resource, "error", err)
				continue
			}
			last := &unstructured.Unstructured{Object: old}
			actor := store.Actor{Class: ClassUnknown, Evidence: []string{"deleted while Opscope wasn't watching"}}
			if src, ev := sourceOf(last); src != nil {
				actor.Source, actor.Evidence = src, append(actor.Evidence, ev)
			}
			d := Description{Op: store.OpDeleted, Object: old, Actor: actor, Risk: []string{TagLifecycle}, Summary: "deleted"}
			l.keep(c, resource, e.ref, store.OpDeleted, d, e.rv, now, between, true)
			e.deleted = true
		}
	}
	if resource == "pods" {
		l.seedStarts(c, objs)
	}
	return true
}

// keepVersion queues a version with no change: an object as the history
// first saw it.
func (l *Ledger) keepVersion(c *ledgerCluster, ref store.Ref, rv string, seen time.Time, raw []byte) {
	e := c.index[ref.UID]
	if e == nil {
		e = &entry{}
		c.index[ref.UID] = e
	}
	e.version++
	e.ref, e.rv, e.hash, e.owner, e.deleted, e.seen = ref, rv, hashOf(raw), ownerUID(raw), false, seen
	c.pending = append(c.pending, pending{version: &store.Version{Cluster: c.id, Resource: ref, Version: e.version,
		ResourceVersion: rv, Seen: seen, Object: raw}, at: seen})
}

// stored is an object's newest version as a tree: from memory while it
// may not have reached the store yet, else from the store.
func (l *Ledger) stored(ctx context.Context, c *ledgerCluster, e *entry) (map[string]any, error) {
	raw := e.last
	if raw == nil {
		v, err := l.store.Version(ctx, c.id, e.ref.UID, e.version)
		if err != nil {
			return nil, err
		}
		raw = v.Object
	}
	return decodeTree(raw)
}

// decodeTree reads a stored, already normalized object.
func decodeTree(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree map[string]any
	return tree, dec.Decode(&tree)
}

func resourceVersionOf(obj runtime.Object) string {
	if m, err := meta.Accessor(obj); err == nil {
		return m.GetResourceVersion()
	}
	return ""
}
