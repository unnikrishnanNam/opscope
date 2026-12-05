package changes

import (
	"slices"

	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/store"
)

// Description is what Describe works out about one change.
type Description struct {
	Op      string // store.OpCreated, OpUpdated or OpDeleted
	Actor   store.Actor
	Risk    []string
	Summary string
	Diff    []store.Field // none for a creation or deletion: the version holds the object
	// Object is the normalized object after the change, or before it for a
	// deletion: what the ledger stores as the version.
	Object map[string]any
}

// Describe works out what changed between two versions of an object as the
// cache keeps them, who changed it and what kind of change it was. old is
// nil for a creation and new nil for a deletion. ok is false when nothing
// the ledger records changed: a status update, or only noise.
func Describe(resource string, old, new runtime.Object) (d Description, ok bool, err error) {
	var a, b map[string]any
	if old != nil {
		if a, err = Normalize(resource, old); err != nil {
			return d, false, err
		}
	}
	if new != nil {
		if b, err = Normalize(resource, new); err != nil {
			return d, false, err
		}
	}
	var fields []field
	switch {
	case old == nil:
		d.Op, d.Object = store.OpCreated, b
	case new == nil:
		d.Op, d.Object = store.OpDeleted, a
	default:
		fields = dropDeletionMoves(diffTrees(a, b))
		if len(fields) == 0 {
			return d, false, nil
		}
		d.Op, d.Object = store.OpUpdated, b
		d.Diff = storeFields(resource, fields)
	}
	d.Actor = actorOf(old, new, replicasOnly(fields))
	d.Risk = tagsOf(resource, d.Op, fields)
	d.Summary = summarize(resource, d.Op, fields)
	return d, true, nil
}

// dropDeletionMoves leaves out a deletion time or grace period that moves
// once deletion has started: the kubelet shortens it when the pod's
// containers have stopped, which says nothing new. Deletion starting (the
// fields appearing) stays.
func dropDeletionMoves(fields []field) []field {
	return slices.DeleteFunc(fields, func(f field) bool {
		g := generic(f.path)
		return f.op == OpChange && len(g) == 2 && g[0] == "metadata" &&
			(g[1] == "deletionTimestamp" || g[1] == "deletionGracePeriodSeconds")
	})
}
