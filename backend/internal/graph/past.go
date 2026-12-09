package graph

// Graphs of the past (docs/design/time-machine.md, M2): the engine builds a
// cluster's graph as it was at a moment from history, through the same
// builders as the live graph, and keeps a few of them within a memory cap.
// The graph package doesn't read history itself: it's given a Past, which
// main wires to internal/state and the Signal engine.

import (
	"container/list"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"opscope/internal/collector"
	"opscope/internal/resources"
)

// Past is where graphs of the past come from.
type Past interface {
	// Moment says what history knows about a moment: the kinds it can't
	// rebuild then, and whether Opscope was watching. An error means it
	// can't rebuild that moment at all (before history began, say).
	Moment(ctx context.Context, cluster string, at time.Time) (Moment, error)
	// Objects calls fn with every object q picks as it was at q.At, each
	// read from history (Object.Recorded).
	Objects(ctx context.Context, cluster string, q PastQuery, fn func(Object) error) error
	// Health is the health lookup for the moment; nil when history has no
	// word on health then.
	Health(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *Health, error)
}

// PastQuery picks objects at a moment. Zero fields don't filter; "" in
// Namespaces picks the cluster-wide objects.
type PastQuery struct {
	Namespaces []string
	Resources  []string
	At         time.Time
}

// Moment is what history knows about a moment.
type Moment struct {
	// Partial names the kinds history can't rebuild at this moment, and
	// why (PartialNotKept: older than their retention).
	Partial []PartialKind
	// Uncertain is the gap the moment falls in, if any: changes made then
	// were recorded when Opscope noticed them, at the gap's end.
	Uncertain *Uncertain
}

// Uncertain is a time Opscope wasn't watching.
type Uncertain struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Reason string    `json:"reason"`
}

// More PartialKind codes, for graphs of the past.
const (
	PartialNotRecorded = "not_recorded" // history doesn't keep this kind (EndpointSlices)
	PartialNotKept     = "not_kept"     // history no longer keeps it this far back (pods)
)

// BuiltHistory: a graph of the past, rebuilt from history.
const BuiltHistory = "history"

// notRecorded are the kinds the graph holds that history doesn't keep.
var notRecorded = map[string]string{
	"endpointslices": "history doesn't keep EndpointSlices; Services show the pods their selectors pick",
}

// crossNamespace are kinds whose objects refer to objects in other
// namespaces. For a namespace's graph of the past they're read from every
// namespace, so a route attached from elsewhere is there, as in the live
// graph. There are few of them.
var crossNamespace = []string{"gateways", "httproutes"}

// pastCap is how much memory graphs of the past may keep, for every
// cluster together; objectBytes is what one object costs in a graph,
// measured in M2 (see the phase notes).
const (
	settled     = 10 * time.Second
	pastCap     = 32 << 20
	objectBytes = 3 << 10
)

// pastGraph is one graph of the past, in the cache.
type pastGraph struct {
	key  string
	elem *list.Element // its place in pastLRU, newest first

	mu    sync.Mutex // held while it's built
	g     *Graph
	info  Info
	err   error
	bytes int64
}

// pastGraphs is the cache of graphs of the past.
type pastGraphs struct {
	mu    sync.Mutex
	byKey map[string]*pastGraph
	lru   *list.List // of *pastGraph, most recently used first
	bytes int64
	cap   int64
}

// SetPast gives the engine where graphs of the past come from. Until it's
// set, ReadAt answers resources.ErrNoHistory.
func (e *Engine) SetPast(p Past) {
	e.past.Store(&p)
}

// ErrPastNeedsAt: ReadAt was asked for "now", which is Read's.
var ErrPastNeedsAt = errors.New("a graph of the past needs a moment")

// ReadAt runs fn on a cluster's graph as it was at at: namespace and the
// cluster-wide kinds, or the whole cluster when namespace is "". fn may
// keep nothing: the graph can be dropped from the cache once fn returns.
// Errors from Past.Moment (before history began, say) are returned as
// they are.
func (e *Engine) ReadAt(ctx context.Context, cluster, namespace string, at time.Time, fn func(*Graph, Info) error) error {
	if at.IsZero() {
		return ErrPastNeedsAt
	}
	pp := e.past.Load()
	if pp == nil {
		return resources.ErrNoHistory
	}
	at = at.UTC().Truncate(time.Millisecond)
	key := cluster + "\x00" + namespace + "\x00" + at.Format(time.RFC3339Nano)
	pg := e.pastEntry(key)

	pg.mu.Lock()
	if pg.g == nil && pg.err == nil {
		pg.g, pg.info, pg.err = e.buildAt(ctx, *pp, cluster, namespace, at)
		if pg.err == nil {
			e.pastSized(pg, int64(len(pg.g.objects))*objectBytes)
		}
	}
	g, info, err := pg.g, pg.info, pg.err
	// A moment of the last few seconds may not all be written yet (the
	// ledger writes once a second), so it isn't kept.
	if err != nil || ctx.Err() != nil || e.now().Sub(at) < settled {
		pg.g, pg.err = nil, nil // not kept: the next ask tries again
		e.pastForget(pg)
	}
	pg.mu.Unlock()
	if err != nil {
		return err
	}
	info.Partial = slices.Clone(info.Partial)
	return fn(g, info)
}

// pastEntry finds or makes a cache entry, marking it used.
func (e *Engine) pastEntry(key string) *pastGraph {
	c := &e.pastCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey == nil {
		c.byKey, c.lru = map[string]*pastGraph{}, list.New()
		if c.cap == 0 {
			c.cap = pastCap
		}
	}
	if pg, ok := c.byKey[key]; ok {
		c.lru.MoveToFront(pg.elem)
		return pg
	}
	pg := &pastGraph{key: key}
	pg.elem = c.lru.PushFront(pg)
	c.byKey[key] = pg
	return pg
}

// pastSized records a built graph's size and drops the least recently
// used graphs until the cache is under its cap. The newest stays even if
// it alone is over.
func (e *Engine) pastSized(pg *pastGraph, bytes int64) {
	c := &e.pastCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.byKey[pg.key]; !ok {
		return
	}
	c.bytes += bytes - pg.bytes
	pg.bytes = bytes
	for c.bytes > c.cap && c.lru.Len() > 1 {
		old := c.lru.Back().Value.(*pastGraph)
		if old == pg {
			break
		}
		c.remove(old)
	}
}

func (e *Engine) pastForget(pg *pastGraph) {
	c := &e.pastCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey[pg.key] == pg {
		c.remove(pg)
	}
}

// dropPast forgets a cluster's graphs of the past.
func (e *Engine) dropPast(cluster string) {
	c := &e.pastCache
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, pg := range c.byKey {
		if strings.HasPrefix(key, cluster+"\x00") {
			c.remove(pg)
		}
	}
}

// remove takes an entry out of the cache; with c.mu held. Whoever is
// reading its graph keeps it until they're done.
func (c *pastGraphs) remove(pg *pastGraph) {
	delete(c.byKey, pg.key)
	c.lru.Remove(pg.elem)
	c.bytes -= pg.bytes
}

// buildAt builds a cluster's graph at a moment from p.
func (e *Engine) buildAt(ctx context.Context, p Past, cluster, namespace string, at time.Time) (*Graph, Info, error) {
	m, err := p.Moment(ctx, cluster, at)
	if err != nil {
		return nil, Info{}, err
	}
	readable, partial := e.readableAt(cluster, m)
	g := New(readable)
	g.at = at
	add := func(o Object) error {
		o.Recorded = true
		g.Upsert(o)
		return ctx.Err()
	}
	if namespace == "" {
		err = p.Objects(ctx, cluster, PastQuery{Resources: readable, At: at}, add)
	} else {
		err = p.Objects(ctx, cluster, PastQuery{Namespaces: []string{namespace, ""}, Resources: readable, At: at}, add)
		if cross := slices.DeleteFunc(slices.Clone(crossNamespace), func(r string) bool { return !slices.Contains(readable, r) }); err == nil && len(cross) > 0 {
			err = p.Objects(ctx, cluster, PastQuery{Resources: cross, At: at}, add)
		}
		if err == nil {
			err = e.resolveElsewhere(ctx, p, cluster, namespace, at, g, add)
		}
	}
	if err != nil {
		return nil, Info{}, err
	}
	if g.healthOf, err = p.Health(ctx, cluster, at); err != nil {
		return nil, Info{}, err
	}
	return g, Info{Built: BuiltHistory, Partial: partial, At: at, Uncertain: m.Uncertain}, nil
}

// resolveElsewhere reads the objects a namespace's objects refer to in
// other namespaces, which a graph of one namespace has as missing: a
// route's backend or a Gateway's certificate elsewhere.
func (e *Engine) resolveElsewhere(ctx context.Context, p Past, cluster, namespace string, at time.Time, g *Graph, add func(Object) error) error {
	wanted := map[string]map[string]bool{} // namespace → resources
	keys := map[string]bool{}
	for id, n := range g.nodes {
		if n.Presence != Missing || n.Namespace == "" || n.Namespace == namespace || n.Resource == "" {
			continue
		}
		if wanted[n.Namespace] == nil {
			wanted[n.Namespace] = map[string]bool{}
		}
		wanted[n.Namespace][n.Resource] = true
		keys[strings.TrimPrefix(id, Missing+":")] = true
	}
	for _, ns := range slicesSorted(wanted) {
		q := PastQuery{Namespaces: []string{ns}, Resources: slicesSorted(wanted[ns]), At: at}
		err := p.Objects(ctx, cluster, q, func(o Object) error {
			if m, ok := o.Object.(interface {
				GetNamespace() string
				GetName() string
			}); ok && keys[objectKey(o.Resource, m.GetNamespace(), m.GetName())] {
				return add(o)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// readableAt is the kinds a graph of the past can hold, and what it says
// about the rest: kinds history doesn't keep, kinds it no longer keeps
// this far back, and kinds Opscope can't read in this cluster now, which
// it couldn't have recorded either.
func (e *Engine) readableAt(cluster string, m Moment) ([]string, []PartialKind) {
	modes := map[string]collector.KindStatus{}
	if status, ok := e.feed.Modes(cluster); ok {
		for _, k := range status.Kinds {
			modes[k.Resource] = k
		}
	}
	notKept := map[string]PartialKind{}
	for _, pk := range m.Partial {
		notKept[pk.Resource] = pk
	}
	readable := []string{}
	var partial []PartialKind
	for _, resource := range NodeKinds {
		k, known := modes[resource]
		switch {
		case notRecorded[resource] != "":
			partial = append(partial, PartialKind{Resource: resource, Code: PartialNotRecorded, Reason: notRecorded[resource]})
		case notKept[resource].Resource != "":
			partial = append(partial, notKept[resource])
		case known && (k.Mode == collector.ModeForbidden || k.Mode == collector.ModeNotInstalled ||
			k.Mode == collector.ModeDirect && resource != "pods"):
			partial = append(partial, PartialKind{Resource: resource, Code: codeOf(k), Reason: reasonOf(k)})
		default:
			readable = append(readable, resource)
		}
	}
	return readable, partial
}

func slicesSorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
