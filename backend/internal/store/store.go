// Package store keeps Opscope's history: the change ledger, object versions,
// gaps, health transitions and signal occurrences (docs/design/change-log.md).
//
// Engines talk to the Store interface, never to a database. Backends live in
// subpackages (store/sqlite now, Postgres in v1.8) and all run the same
// conformance suite, store/storetest, so they can't drift apart. Only the
// backends import database/sql.
//
// Times are stored to the millisecond, in UTC. Every query that reads state
// takes a time range or an "at", so it works the same once the time machine
// (v1.8) asks about the past.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Errors a Store returns. Wrap them; compare with errors.Is.
var (
	// ErrNotFound: no row with that key.
	ErrNotFound = errors.New("not found")
	// ErrSchemaNewer: the database was written by a newer Opscope. It is
	// left untouched, and Opscope runs without history.
	ErrSchemaNewer = errors.New("the database was written by a newer version of Opscope")
	// ErrClosed: the store was closed.
	ErrClosed = errors.New("store closed")
	// ErrBadCursor: a page cursor that this store didn't give out.
	ErrBadCursor = errors.New("bad cursor")
)

// Store is what the engines read and write history through.
type Store interface {
	// Write stores a batch in one transaction: all of it or none of it.
	// Writing a change, version or gap that's already there (same key) is
	// not an error and changes nothing. An occurrence with the same key is
	// updated: its resolve time, count and evidence move on. A transition
	// with the same key (an object, a millisecond) moves the stored one on:
	// it keeps its From and takes the new To; if that's back to From, there
	// was no transition and the row goes.
	Write(ctx context.Context, b Batch) error

	// Changes lists changes newest first, a page at a time.
	Changes(ctx context.Context, q ChangeQuery) (Page[Change], error)
	// CountChanges counts the changes q picks, by actor class, in buckets
	// of step from q.Since (which must be set), oldest first. Buckets with
	// none are left out; Cursor and Limit are ignored.
	CountChanges(ctx context.Context, q ChangeQuery, step time.Duration) ([]Count, error)
	// Change returns one change, with its diff.
	Change(ctx context.Context, cluster, id string) (Change, error)

	// Versions lists one object's versions, oldest first, without their
	// objects.
	Versions(ctx context.Context, cluster, uid string) ([]Version, error)
	// Version returns one version of an object, with the object.
	Version(ctx context.Context, cluster, uid string, n int) (Version, error)
	// VersionAt returns the newest version seen at or before at, with the
	// object; zero at means the newest.
	VersionAt(ctx context.Context, cluster, uid string, at time.Time) (Version, error)
	// Named lists the objects that had this kind, namespace and name, newest
	// first: one per UID, its newest version without the object. A
	// Deployment deleted and made again has two.
	Named(ctx context.Context, cluster, resource, namespace, name string) ([]Version, error)
	// Latest calls fn with the newest version of every object the cluster's
	// history knows and that isn't deleted, with the object: what the
	// ledger compares a fresh list with after a gap.
	Latest(ctx context.Context, cluster string, fn func(Version) error) error
	// ObjectsAt calls fn with every object that existed at q.At, each as
	// its newest version seen at or before then, with the object, in UID
	// order: the state the time machine rebuilds (docs/design/time-machine.md).
	// An object deleted at or before q.At isn't called. The answer is
	// complete for a q.At at or after CompleteSince's time for its class.
	ObjectsAt(ctx context.Context, q ObjectsQuery, fn func(Version) error) error
	// CompleteSince says, per class (ClassChanges, ClassPods, ClassHealth),
	// the oldest moment whose state the cluster's history still holds
	// completely: when its history began, or later where retention has
	// removed rows. ErrNotFound for a cluster the store has never seen.
	CompleteSince(ctx context.Context, cluster string) (map[string]time.Time, error)
	// MarkComplete says the cluster's history is whole from at on, for
	// every class: CompleteSince is at least at. The ledger calls it when a
	// new history's first lists are all recorded; before that, what was
	// already in the cluster is only partly there.
	MarkComplete(ctx context.Context, cluster string, at time.Time) error
	// Bookmarks lists a cluster's bookmarks, oldest moment first
	// (docs/design/time-machine.md, M6).
	Bookmarks(ctx context.Context, cluster string) ([]Bookmark, error)
	// SetBookmark adds a bookmark, or replaces the one with its ID.
	SetBookmark(ctx context.Context, b Bookmark) error
	// DeleteBookmark removes one; ErrNotFound when there's none.
	DeleteBookmark(ctx context.Context, cluster, id string) error
	// Pin keeps a version through retention (a workload's last known
	// good), or lets it go again.
	Pin(ctx context.Context, cluster, uid string, n int, pinned bool) error

	// Gaps lists the gaps that overlap [from, to], oldest first. Zero
	// times mean unbounded.
	Gaps(ctx context.Context, cluster string, from, to time.Time) ([]Gap, error)
	// Transitions lists health transitions, oldest first.
	Transitions(ctx context.Context, q TransitionQuery) ([]Transition, error)
	// Occurrences lists signal occurrences, newest opened first.
	Occurrences(ctx context.Context, q OccurrenceQuery) ([]Occurrence, error)

	// Cluster returns what the store knows about a cluster; ErrNotFound
	// for one it has never seen.
	Cluster(ctx context.Context, id string) (Cluster, error)
	// SetCluster records a cluster, or replaces its record.
	SetCluster(ctx context.Context, c Cluster) error
	// DeleteCluster removes a cluster's whole history.
	DeleteCluster(ctx context.Context, id string) error

	// Heartbeat records that Opscope is running at now, and returns the
	// previous heartbeat (zero the first time): on startup, the time in
	// between is a gap.
	Heartbeat(ctx context.Context, now time.Time) (time.Time, error)

	// Retain deletes what policy no longer keeps, as of now.
	Retain(ctx context.Context, p Policy, now time.Time) (Retained, error)
	// Status says what the store is and how big it is.
	Status(ctx context.Context) Status
	// Close finishes writing and closes the store.
	Close() error
}

// Batch is what Write stores in one transaction.
type Batch struct {
	Changes     []Change
	Versions    []Version
	Gaps        []Gap
	Transitions []Transition
	Occurrences []Occurrence
}

// Len is the number of rows in the batch.
func (b Batch) Len() int {
	return len(b.Changes) + len(b.Versions) + len(b.Gaps) + len(b.Transitions) + len(b.Occurrences)
}

// Ref names an object.
type Ref struct {
	UID       string `json:"uid"`
	Resource  string `json:"resource"` // the URL name, e.g. "deployments"
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// Range is a span of time: a change that happened somewhere in it.
type Range struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Operations a change records.
const (
	OpCreated   = "created"
	OpUpdated   = "updated"
	OpDeleted   = "deleted"
	OpEffective = "effective" // what a container started with
)

// Change is one entry in the ledger.
type Change struct {
	ID              string    `json:"id"` // from (cluster, uid, resourceVersion, op)
	Cluster         string    `json:"cluster"`
	Resource        Ref       `json:"resource"`
	Owner           *Ref      `json:"owner,omitempty"` // the controlling workload, for grouping
	Op              string    `json:"op"`
	Version         int       `json:"version,omitempty"` // the version it made; 0 for effective
	ResourceVersion string    `json:"resourceVersion"`
	Seen            time.Time `json:"seen"`              // when Opscope saw it
	Between         *Range    `json:"between,omitempty"` // it happened during a gap
	Actor           Actor     `json:"actor"`
	Risk            []string  `json:"risk"`
	Summary         string    `json:"summary"`
	Diff            []Field   `json:"diff,omitempty"`
}

// Actor is who, or what, made a change.
type Actor struct {
	Class    string   `json:"class"`    // person, automation, controller, unknown
	Managers []string `json:"managers"` // field managers, e.g. "helm"
	Source   *Source  `json:"source,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
}

// Source is the release or application a change came from.
type Source struct {
	Tool string `json:"tool"` // helm, argocd, flux
	Name string `json:"name"`
}

// Field is one changed field.
type Field struct {
	Path string          `json:"path"`
	Op   string          `json:"op"` // add, remove, change
	Old  json.RawMessage `json:"old,omitempty"`
	New  json.RawMessage `json:"new,omitempty"`
}

// Version is an object as it was after one change. Object is the
// normalized object as JSON; lists leave it out.
type Version struct {
	Cluster         string          `json:"cluster"`
	Resource        Ref             `json:"resource"`
	Version         int             `json:"version"`
	ResourceVersion string          `json:"resourceVersion"`
	Seen            time.Time       `json:"seen"`
	Deleted         bool            `json:"deleted,omitempty"` // the object was deleted; Object is its last state
	Pinned          bool            `json:"pinned,omitempty"`
	Object          json.RawMessage `json:"object,omitempty"`
}

// Reasons for a gap, beyond the collector's (see bus.CollectorGap).
const (
	GapOpscopeStopped = "opscope_stopped" // Opscope wasn't running
)

// Gap is a time in which changes may have been missed or collapsed.
type Gap struct {
	Cluster  string    `json:"cluster"`
	Resource string    `json:"resource,omitempty"` // "" for every kind
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Reason   string    `json:"reason"`
}

// Transition is one change of an object's health.
type Transition struct {
	Cluster   string    `json:"cluster"`
	UID       string    `json:"uid"`
	Namespace string    `json:"namespace,omitempty"` // the object's; "" for cluster-wide kinds
	From      string    `json:"from"`
	To        string    `json:"to"`
	At        time.Time `json:"at"`
	Signals   []string  `json:"signals,omitempty"`
}

// Occurrence is one stretch of time a signal was open. A signal that
// resolves and comes back is a new occurrence with the same signal ID.
type Occurrence struct {
	Cluster  string    `json:"cluster"`
	Signal   string    `json:"signal"` // the signal's ID
	Resource Ref       `json:"resource"`
	Type     string    `json:"type"`
	Severity string    `json:"severity"`
	Opened   time.Time `json:"opened"`
	Resolved time.Time `json:"resolved,omitzero"` // zero while open
	// ResolvedFrom is set when it went away while Opscope was stopped: it
	// resolved somewhere between ResolvedFrom and Resolved.
	ResolvedFrom time.Time       `json:"resolvedFrom,omitzero"`
	Count        int64           `json:"count"`
	Message      string          `json:"message,omitempty"`
	Owner        *Ref            `json:"owner,omitempty"` // the workload it's grouped under
	LastSeen     time.Time       `json:"lastSeen,omitzero"`
	Evidence     json.RawMessage `json:"evidence,omitempty"`
}

// Cluster is what the store records about a cluster.
type Cluster struct {
	ID string `json:"id"`
	// Fingerprint is the UID of its kube-system namespace: a cluster ID
	// that later points at another cluster has a different one.
	Fingerprint string    `json:"fingerprint,omitempty"`
	Since       time.Time `json:"since"` // when its history began
}

// ChangeQuery picks changes. Zero fields don't filter.
type ChangeQuery struct {
	Cluster   string
	UID       string
	Owner     string // the owner's UID: what a workload's changes caused
	Namespace string
	Resources []string
	Actors    []string // actor classes
	Risk      []string // any of these tags
	Ops       []string
	Since     time.Time
	Until     time.Time
	// NoPods leaves out changes to pods themselves (their effective
	// records too); a workload's own changes stay.
	NoPods bool
	// NoOwned leaves out changes to objects another object controls (an
	// owner is set): pods, ReplicaSets, a CronJob's Jobs. What a workload's
	// change causes is listed under it instead.
	NoOwned bool
	// Text picks changes whose object's name, namespace or kind, summary or
	// actor contains it, in any case.
	Text   string
	Limit  int    // 0 means DefaultLimit; at most MaxLimit
	Cursor string // from the previous page's Next
}

// Bookmark is a name for a moment in a cluster's history, for a
// namespace or ("") the whole cluster. Retention keeps it; it says the
// moment is gone once history no longer reaches it.
type Bookmark struct {
	Cluster   string    `json:"cluster"`
	ID        string    `json:"id"`
	Namespace string    `json:"namespace,omitempty"`
	Name      string    `json:"name"`
	At        time.Time `json:"at"`
	Created   time.Time `json:"created"`
}

// ObjectsQuery picks the objects ObjectsAt returns. Zero fields don't
// filter.
type ObjectsQuery struct {
	Cluster string
	// Namespaces picks objects in these namespaces; "" among them picks
	// the cluster-wide objects (nodes, PersistentVolumes, …).
	Namespaces []string
	Resources  []string
	At         time.Time // zero means now: every object's newest version
	// WithoutObjects leaves the objects out: only which objects existed,
	// and their versions.
	WithoutObjects bool
}

// Count is how many changes one class of actor made in one bucket of
// time, from From.
type Count struct {
	From  time.Time `json:"from"`
	Class string    `json:"class"`
	N     int       `json:"n"`
}

// Paging limits.
const (
	DefaultLimit = 100
	MaxLimit     = 1000
)

// Page is one page of a list, newest first. Next is "" on the last page.
type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next,omitempty"`
}

// TransitionQuery picks transitions. Zero fields don't filter.
type TransitionQuery struct {
	Cluster   string
	UID       string
	Namespace string // only objects in this namespace; zero doesn't filter
	Since     time.Time
	Until     time.Time
	Limit     int
}

// OccurrenceQuery picks occurrences. Zero fields don't filter.
type OccurrenceQuery struct {
	Cluster string
	UID     string
	Signal  string
	Open    bool      // only those still open
	Since   time.Time // resolved at or after this, or still open
	// OpenAt picks those open at this moment: opened at or before it, and
	// not resolved by then.
	OpenAt time.Time
	Limit  int
}

// Classes of rows, which retention keeps for different times.
const (
	ClassChanges = "changes" // changes and versions of everything but pods
	ClassPods    = "pods"    // pods' changes, versions and effective records
	ClassHealth  = "health"  // transitions, occurrences and gaps
)

// Policy says how long history is kept.
//
// Retention keeps every moment of its window whole: a version goes only
// once the version that replaced it is older than the window, so it wasn't
// current at any moment the window covers, and the same holds for health
// transitions. The state at any T inside the window can then be rebuilt
// (ObjectsAt). An object's newest version stays while the object exists,
// and its newest transition while history knows the object.
type Policy struct {
	Changes time.Duration // changes and versions
	Pods    time.Duration // pods' records
	Health  time.Duration // transitions, occurrences, gaps
	// MaxBytes caps the database's size; 0 means no absolute cap.
	MaxBytes int64
	// MaxShare caps it at this share of its filesystem (0.8); 0 means no cap.
	MaxShare float64
}

// DefaultPolicy is the retention the design record settled on.
var DefaultPolicy = Policy{
	Changes:  14 * 24 * time.Hour,
	Pods:     3 * 24 * time.Hour,
	Health:   30 * 24 * time.Hour,
	MaxShare: 0.8,
}

// Retained says what one Retain run deleted.
type Retained struct {
	ByAge  int64 `json:"byAge"`  // rows older than the policy
	BySize int64 `json:"bySize"` // the oldest rows, to stay under the cap
}

// Status describes the store for /api/health and the pages.
type Status struct {
	Backend string `json:"backend"` // embedded, off
	State   string `json:"state"`   // ok, off, unavailable
	Reason  string `json:"reason,omitempty"`
	Path    string `json:"path,omitempty"`
	Schema  int    `json:"schema,omitempty"`
	// Size is the database's size in bytes, Filesystem its filesystem's.
	Size       int64     `json:"size,omitempty"`
	Filesystem int64     `json:"filesystem,omitempty"`
	Since      time.Time `json:"since,omitzero"` // when the database was made
	// Persistence says whether /data outlives the pod or container: volume,
	// empty_dir, container, or unknown.
	Persistence string   `json:"persistence,omitempty"`
	Retained    Retained `json:"retained"` // the last retention run's deletions by size
}

// States of a store.
const (
	StateOK          = "ok"
	StateOff         = "off"
	StateUnavailable = "unavailable"
)
