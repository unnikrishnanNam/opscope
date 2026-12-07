package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"opscope/internal/changes"
	"opscope/internal/clusters"
	"opscope/internal/collector"
	"opscope/internal/graph"
	"opscope/internal/resources"
	"opscope/internal/store"
)

// historyAnswer is what GET /history returns: one object's versions, its
// health alongside, the gaps, its last known good, and the objects that had
// its name before.
type historyAnswer struct {
	Stored       bool      `json:"stored"`
	Recording    bool      `json:"recording"`
	Reason       string    `json:"reason,omitempty"`
	HistorySince time.Time `json:"historySince,omitzero"`
	// Object is the object these versions are of: the one that has the
	// name now, or the last one that had it. Null when history has none.
	Object       *store.Ref           `json:"object"`
	Deleted      bool                 `json:"deleted"`
	Versions     []historyVersion     `json:"versions"` // newest first
	Changes      []store.Change       `json:"changes"`  // what containers started with, digests: changes without a version of their own
	Transitions  []store.Transition   `json:"transitions"`
	Gaps         []store.Gap          `json:"gaps"`
	LastChange   *store.Change        `json:"lastChange,omitempty"`
	LKG          *lkgAnswer           `json:"lkg,omitempty"`
	Workload     *store.Ref           `json:"workload,omitempty"`     // a pod's: whose last known good stands for it
	UsedBy       []usedBy             `json:"usedBy,omitempty"`       // a ConfigMap's or Secret's workloads
	Predecessors []historyPredecessor `json:"predecessors,omitempty"` // earlier objects with this name
}

// historyVersion is one version, with the change that made it.
type historyVersion struct {
	Version int           `json:"version"`
	Seen    time.Time     `json:"seen"`
	Deleted bool          `json:"deleted,omitempty"`
	LKG     bool          `json:"lkg,omitempty"`
	Change  *store.Change `json:"change,omitempty"` // none for the first one Opscope saw
}

// lkgAnswer is a workload's last known good, or why it has none.
type lkgAnswer struct {
	Version int       `json:"version,omitempty"`
	Seen    time.Time `json:"seen,omitzero"`
	Reason  string    `json:"reason,omitempty"`
}

// usedBy is a workload that uses a ConfigMap or Secret, with the keys that
// changed since its last known good.
type usedBy struct {
	Workload store.Ref     `json:"workload"`
	LKG      *lkgAnswer    `json:"lkg"`
	Keys     []store.Field `json:"keys,omitempty"` // paths and ops only
}

type historyPredecessor struct {
	UID     string    `json:"uid"`
	Seen    time.Time `json:"seen"` // when it was last seen: its deletion
	Deleted bool      `json:"deleted"`
}

// GET /api/clusters/{id}/history?resource=&namespace=&name=
//
// One object's history: its versions with the changes that made them, its
// health transitions and the gaps alongside, its last known good (a
// workload's; a pod's workload; for a ConfigMap or Secret, each workload
// that uses it, with the keys changed since), and earlier objects that had
// the same name.
func getHistory(manager *clusters.Manager, live *collector.Set, graphs graphReader, cfg Config) http.HandlerFunc {
	sources := live.Source
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		resource, namespace, name, ok := objectParams(w, r)
		if !ok {
			return
		}
		out := historyAnswer{Versions: []historyVersion{}, Changes: []store.Change{}, Transitions: []store.Transition{}, Gaps: []store.Gap{}}
		out.Stored, out.Recording, out.Reason = historyState(r, cfg, live, cluster.ID)
		if !out.Stored {
			writeJSON(w, http.StatusOK, out)
			return
		}
		ctx := r.Context()
		s := cfg.History
		if rec, err := s.Cluster(ctx, cluster.ID); err == nil {
			out.HistorySince = rec.Since
		}
		named, err := s.Named(ctx, cluster.ID, resource, namespace, name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		if len(named) == 0 {
			writeJSON(w, http.StatusOK, out)
			return
		}
		subject := named[0]
		if uid := r.URL.Query().Get("uid"); uid != "" {
			if i := slices.IndexFunc(named, func(v store.Version) bool { return v.Resource.UID == uid }); i >= 0 {
				subject = named[i]
			}
		}
		for _, p := range named {
			if p.Resource.UID != subject.Resource.UID {
				out.Predecessors = append(out.Predecessors, historyPredecessor{UID: p.Resource.UID, Seen: p.Seen, Deleted: p.Deleted})
			}
		}
		ref := subject.Resource
		out.Object, out.Deleted = &ref, subject.Deleted
		if err := fillHistory(ctx, s, cluster.ID, &out); err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		if err := fillLKG(r, s, graphs, sources(cluster), cluster, &out); err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't work out the last known good: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// fillHistory reads an object's versions, the changes that made them, its
// transitions and the gaps since it was first seen.
func fillHistory(ctx context.Context, s store.Store, cluster string, out *historyAnswer) error {
	uid := out.Object.UID
	versions, err := s.Versions(ctx, cluster, uid)
	if err != nil {
		return err
	}
	page, err := s.Changes(ctx, store.ChangeQuery{Cluster: cluster, UID: uid, Limit: store.MaxLimit})
	if err != nil {
		return err
	}
	// A version's change was seen with it; the others (what containers
	// started with, a tag's new digest) have no version of their own.
	byVersion := map[int]*store.Change{}
	for i := range page.Items {
		c := &page.Items[i]
		if v := slices.IndexFunc(versions, func(v store.Version) bool { return v.Version == c.Version && v.Seen.Equal(c.Seen) }); v >= 0 && c.Op != store.OpEffective {
			if _, taken := byVersion[c.Version]; !taken {
				byVersion[c.Version] = c
				continue
			}
		}
		out.Changes = append(out.Changes, *c)
	}
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		out.Versions = append(out.Versions, historyVersion{Version: v.Version, Seen: v.Seen, Deleted: v.Deleted, Change: byVersion[v.Version]})
	}
	for _, c := range page.Items {
		if c.Op != store.OpEffective {
			c := c
			out.LastChange = &c
			break
		}
	}
	if out.Transitions, err = s.Transitions(ctx, store.TransitionQuery{Cluster: cluster, UID: uid}); err != nil {
		return err
	}
	if len(versions) > 0 {
		if out.Gaps, err = s.Gaps(ctx, cluster, versions[0].Seen, time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// fillLKG works out the last known good that stands for the object.
func fillLKG(r *http.Request, s store.Store, graphs graphReader, src resources.Source, cluster *clusters.Cluster, out *historyAnswer) error {
	ctx := r.Context()
	ref := *out.Object
	switch {
	case slices.Contains(changes.Workloads, ref.Resource):
		out.LKG = lkgOf(ctx, s, cluster.ID, ref.UID)
		for i := range out.Versions {
			out.Versions[i].LKG = out.LKG.Version == out.Versions[i].Version
		}
	case ref.Resource == "pods":
		workload, ok, err := changes.WorkloadOf(ctx, s, cluster.ID, ref.UID)
		if err != nil {
			return err
		}
		if ok {
			out.Workload = &workload
			out.LKG = lkgOf(ctx, s, cluster.ID, workload.UID)
		}
	case ref.Resource == "configmaps" || ref.Resource == "secrets":
		users, err := workloadsUsing(r, s, graphs, src, cluster, ref)
		if err != nil {
			return err
		}
		for _, wl := range users {
			u := usedBy{Workload: wl, LKG: lkgOf(ctx, s, cluster.ID, wl.UID)}
			if u.LKG.Version != 0 {
				if u.Keys, err = changes.KeysChangedSince(ctx, s, cluster.ID, ref.UID, u.LKG.Seen); err != nil {
					return err
				}
			}
			out.UsedBy = append(out.UsedBy, u)
		}
	}
	return nil
}

func lkgOf(ctx context.Context, s store.Store, cluster, uid string) *lkgAnswer {
	v, err := changes.LastKnownGood(ctx, s, cluster, uid, time.Time{})
	switch {
	case err == nil:
		return &lkgAnswer{Version: v.Version, Seen: v.Seen}
	case errors.Is(err, changes.ErrNoLastKnownGood), errors.Is(err, store.ErrNotFound):
		// The page says since when, in the reader's time (historySince).
		return &lkgAnswer{Reason: "no version has been healthy for five minutes in a row since history began"}
	default:
		return &lkgAnswer{Reason: "couldn't be worked out: " + err.Error()}
	}
}

// workloadsUsing finds the workloads that use a ConfigMap or Secret: what
// references it in the graph, pods followed to their workloads.
func workloadsUsing(r *http.Request, s store.Store, graphs graphReader, src resources.Source, cluster *clusters.Cluster, ref store.Ref) ([]store.Ref, error) {
	var refs []graph.Node
	err := graphs.Read(r.Context(), cluster.ID, src, ref.Namespace, func(g *graph.Graph, _ graph.Info) error {
		n, err := g.Find(ref.Resource, ref.Namespace, ref.Name, graph.Query{})
		if err != nil {
			return nil // the graph doesn't hold it (deleted, or not read): no users to show
		}
		sub, err := g.Downstream(n.ID, graph.Query{Depth: 1, Kinds: []string{graph.References}})
		if err != nil {
			return nil
		}
		refs = sub.Nodes
		return nil
	})
	if err != nil {
		return nil, nil // no graph for this cluster now: say nothing about users
	}
	seen := map[string]bool{}
	var out []store.Ref
	for _, n := range refs {
		if n.ID == "" || n.Name == ref.Name && n.Resource == ref.Resource {
			continue
		}
		var wl store.Ref
		switch {
		case slices.Contains(changes.Workloads, n.Resource):
			wl = store.Ref{UID: n.ID, Resource: n.Resource, Kind: n.Kind, Namespace: n.Namespace, Name: n.Name}
		case n.Resource == "pods":
			found, ok, err := changes.WorkloadOf(r.Context(), s, cluster.ID, n.ID)
			if err != nil || !ok {
				continue
			}
			wl = found
		default:
			continue
		}
		if !seen[wl.UID] {
			seen[wl.UID] = true
			out = append(out, wl)
		}
	}
	return out, nil
}

// diffAnswer is two versions of one object, side by side.
type diffAnswer struct {
	Object store.Ref     `json:"object"`
	From   diffEnd       `json:"from"`
	To     diffEnd       `json:"to"`
	Fields []store.Field `json:"fields"`
	Rows   []changes.Row `json:"rows"`
}

type diffEnd struct {
	Version int       `json:"version"`
	Seen    time.Time `json:"seen"`
	LKG     bool      `json:"lkg,omitempty"`
}

// GET /api/clusters/{id}/history/diff?resource=&namespace=&name=&from=&to=&uid=
//
// Two versions of one object side by side, as YAML with only the changed
// parts and a few lines around them, and the fields that changed. from and
// to are version numbers; to=current (the default) is the newest, and
// from=lkg a workload's last known good. Without from, the version before
// to. A ConfigMap's or Secret's values are never shown: only whether each
// changed.
func getHistoryDiff(manager *clusters.Manager, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		resource, namespace, name, ok := objectParams(w, r)
		if !ok {
			return
		}
		if cfg.History == nil {
			writeError(w, http.StatusNotFound, "there's no history store")
			return
		}
		ctx := r.Context()
		s := cfg.History
		named, err := s.Named(ctx, cluster.ID, resource, namespace, name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		if len(named) == 0 {
			writeError(w, http.StatusNotFound, "history has nothing of that object")
			return
		}
		subject := named[0]
		if uid := r.URL.Query().Get("uid"); uid != "" {
			i := slices.IndexFunc(named, func(v store.Version) bool { return v.Resource.UID == uid })
			if i < 0 {
				writeError(w, http.StatusNotFound, "no object with that UID had this name")
				return
			}
			subject = named[i]
		}
		uid := subject.Resource.UID
		q := r.URL.Query()
		to := subject.Version
		if v := q.Get("to"); v != "" && v != "current" {
			if to, err = strconv.Atoi(v); err != nil {
				writeError(w, http.StatusBadRequest, "to must be a version number or current")
				return
			}
		}
		var from int
		lkg := false
		switch v := q.Get("from"); v {
		case "":
			from = to - 1
		case "lkg":
			if !slices.Contains(changes.Workloads, resource) {
				writeError(w, http.StatusBadRequest, "only Deployments, StatefulSets and DaemonSets have a last known good")
				return
			}
			good, err := changes.LastKnownGood(ctx, s, cluster.ID, uid, time.Time{})
			if err != nil {
				writeError(w, http.StatusNotFound, "no last known good: "+err.Error())
				return
			}
			from, lkg = good.Version, true
		default:
			if from, err = strconv.Atoi(v); err != nil {
				writeError(w, http.StatusBadRequest, "from must be a version number or lkg")
				return
			}
		}
		a, errA := versionTree(ctx, s, cluster.ID, uid, from)
		b, errB := versionTree(ctx, s, cluster.ID, uid, to)
		if errors.Is(errA, store.ErrNotFound) || errors.Is(errB, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "history doesn't keep that version (retention may have removed it)")
			return
		}
		if errA != nil || errB != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+errors.Join(errA, errB).Error())
			return
		}
		out := diffAnswer{Object: subject.Resource, From: diffEnd{Version: from, Seen: a.seen, LKG: lkg},
			To: diffEnd{Version: to, Seen: b.seen}}
		out.Fields = changes.Diff(resource, a.tree, b.tree)
		ma, mb := changes.Masked(resource, a.tree, b.tree)
		out.Rows = changes.SideBySide(changes.YAML(ma), changes.YAML(mb))
		if out.Rows == nil {
			out.Rows = []changes.Row{}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

type treeAt struct {
	tree map[string]any
	seen time.Time
}

func versionTree(ctx context.Context, s store.Store, cluster, uid string, n int) (treeAt, error) {
	v, err := s.Version(ctx, cluster, uid, n)
	if err != nil {
		return treeAt{}, err
	}
	tree, err := changes.NormalizeJSON("", v.Object)
	if err != nil {
		return treeAt{}, err
	}
	return treeAt{tree: tree, seen: v.Seen}, nil
}

// objectParams reads resource, namespace and name, and checks them.
func objectParams(w http.ResponseWriter, r *http.Request) (resource, namespace, name string, ok bool) {
	q := r.URL.Query()
	resource, namespace, name = q.Get("resource"), q.Get("namespace"), q.Get("name")
	k, known := resources.Lookup(resource)
	if !known || name == "" {
		writeError(w, http.StatusBadRequest, "resource and name are needed, and resource must be a kind Opscope knows")
		return "", "", "", false
	}
	if !k.Namespaced {
		namespace = ""
	}
	return resource, namespace, name, true
}
