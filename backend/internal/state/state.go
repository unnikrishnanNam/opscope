// Package state rebuilds a cluster as it was at a moment, from the versions
// the change log keeps (docs/design/time-machine.md). It's the graph
// engine's Past: it says what history knows about a moment, and reads
// objects back as typed objects, so the graph's builders take them as they
// take live ones. It never reads a cluster.
package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"

	"opscope/internal/graph"
	"opscope/internal/resources"
	"opscope/internal/store"
)

// ErrNotYet: a moment after now.
var ErrNotYet = errors.New("that moment hasn't happened yet")

// BeforeHistoryError is a moment history can't rebuild: before it began, or
// older than what retention still keeps whole. Since is the oldest moment
// it can; zero when the cluster has no history at all.
type BeforeHistoryError struct {
	At, Since time.Time
}

func (e *BeforeHistoryError) Error() string {
	if e.Since.IsZero() {
		return "Opscope has no history of this cluster"
	}
	return fmt.Sprintf("history of this cluster goes back to %s", e.Since.Format(time.RFC3339))
}

// Is lets errors.Is(err, resources.ErrNoHistory) match.
func (e *BeforeHistoryError) Is(target error) bool { return target == resources.ErrNoHistory }

// HealthFunc is health at a moment, from the Signal engine: a lookup by
// kind and UID, or nil when it has no word on health then.
type HealthFunc func(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *graph.Health, error)

// States reads moments from a store.
type States struct {
	store  store.Store
	now    func() time.Time
	health HealthFunc
}

var _ graph.Past = (*States)(nil)

// New reads moments from s.
func New(s store.Store) *States {
	return &States{store: s, now: time.Now}
}

// SetHealth gives States where health at a moment comes from. Until it's
// set, graphs of the past have no health.
func (s *States) SetHealth(fn HealthFunc) { s.health = fn }

// Moment says what history knows about a moment: pods it no longer keeps
// that far back, and the gap the moment falls in.
func (s *States) Moment(ctx context.Context, cluster string, at time.Time) (graph.Moment, error) {
	var m graph.Moment
	if at.After(s.now()) {
		return m, ErrNotYet
	}
	complete, err := s.store.CompleteSince(ctx, cluster)
	if errors.Is(err, store.ErrNotFound) {
		return m, &BeforeHistoryError{At: at}
	}
	if err != nil {
		return m, err
	}
	if since := complete[store.ClassChanges]; at.Before(since) {
		return m, &BeforeHistoryError{At: at, Since: since}
	}
	if since := complete[store.ClassPods]; at.Before(since) {
		m.Partial = append(m.Partial, graph.PartialKind{Resource: "pods", Code: graph.PartialNotKept,
			Reason: "history keeps pods for a shorter time; it has them from " + since.Format(time.RFC3339)})
	}
	gaps, err := s.store.Gaps(ctx, cluster, at, at)
	if err != nil {
		return m, err
	}
	for _, g := range gaps {
		// Strictly inside: at its start Opscope was still watching, and at
		// its end what it missed was recorded (the reconcile). A gap whose
		// ends are the same moment (a relist) hides nothing.
		if at.After(g.From) && at.Before(g.To) {
			m.Uncertain = &graph.Uncertain{From: g.From, To: g.To, Reason: g.Reason}
			break
		}
	}
	return m, nil
}

// Objects calls fn with every object q picks as it was at q.At, decoded
// into the type the live cache holds. Versions of kinds Opscope no longer
// knows are skipped.
func (s *States) Objects(ctx context.Context, cluster string, q graph.PastQuery, fn func(graph.Object) error) error {
	return s.store.ObjectsAt(ctx, store.ObjectsQuery{Cluster: cluster, Namespaces: q.Namespaces, Resources: q.Resources, At: q.At},
		func(v store.Version) error {
			obj, err := Decode(v)
			if errors.Is(err, errUnknownKind) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("%s %s/%s version %d: %w", v.Resource.Resource, v.Resource.Namespace, v.Resource.Name, v.Version, err)
			}
			return fn(graph.Object{Resource: v.Resource.Resource, Object: obj, Seen: v.Seen, Recorded: true})
		})
}

// Health is health at a moment, when history keeps health that far back.
func (s *States) Health(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *graph.Health, error) {
	if s.health == nil {
		return nil, nil
	}
	complete, err := s.store.CompleteSince(ctx, cluster)
	if err != nil {
		return nil, err
	}
	if at.Before(complete[store.ClassHealth]) {
		return nil, nil
	}
	return s.health(ctx, cluster, at)
}

var errUnknownKind = errors.New("a kind Opscope doesn't know")

// withData are kinds whose data the ledger replaces with per-key hashes:
// they're dropped on the way back, since nothing reads them from a graph.
var withData = map[string]bool{"configmaps": true, "secrets": true}

// Decode turns a version back into an object of the type the live cache
// holds: typed for built-in kinds, unstructured for custom ones (Gateway
// API). History drops status, apiVersion, kind and resourceVersion; the
// resourceVersion comes back from the version's record, so evidence names
// the same one the live graph did.
func Decode(v store.Version) (runtime.Object, error) {
	k, ok := resources.Lookup(v.Resource.Resource)
	if !ok {
		return nil, errUnknownKind
	}
	gvk := schema.GroupVersionKind{Group: k.GVR.Group, Version: k.GVR.Version, Kind: k.KindName}
	var obj runtime.Object
	switch {
	case k.Custom:
		var m map[string]any
		if err := json.Unmarshal(v.Object, &m); err != nil {
			return nil, err
		}
		u := &unstructured.Unstructured{Object: m}
		u.SetGroupVersionKind(gvk)
		obj = u
	default:
		typed, err := scheme.Scheme.New(gvk)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errUnknownKind, err)
		}
		if withData[v.Resource.Resource] {
			var m map[string]any
			if err := json.Unmarshal(v.Object, &m); err != nil {
				return nil, err
			}
			delete(m, "data")
			delete(m, "binaryData")
			delete(m, "stringData")
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, typed); err != nil {
				return nil, err
			}
		} else if err := json.Unmarshal(v.Object, typed); err != nil {
			return nil, err
		}
		obj = typed
	}
	m, err := meta.Accessor(obj)
	if err != nil {
		return nil, err
	}
	m.SetResourceVersion(v.ResourceVersion)
	return obj, nil
}
