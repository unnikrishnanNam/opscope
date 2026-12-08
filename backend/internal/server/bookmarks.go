package server

// Bookmarks and the post-mortem export (docs/design/time-machine.md, M6).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"opscope/internal/changes"
	"opscope/internal/clusters"
	"opscope/internal/store"
)

// Limits on what anyone who can open Opscope may write: a bookmark is a
// name, and a cluster has a few hundred at most.
const (
	maxBookmarkName  = 100
	maxBookmarks     = 500
	maxBookmarkBytes = 4 << 10
)

// namespaceName is what a namespace's name may be (a DNS label).
var namespaceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// noHistory answers a request that needs a history store when there's none.
func noHistory(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, pastError{Error: "Opscope keeps no history here", Code: "no_history"})
}

// listBookmarks answers GET /bookmarks: the cluster's bookmarks, oldest
// moment first.
func listBookmarks(manager *clusters.Manager, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		if cfg.History == nil {
			noHistory(w)
			return
		}
		list, err := cfg.History.Bookmarks(r.Context(), cluster.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read the bookmarks: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"bookmarks": list})
	}
}

// addBookmark answers POST /bookmarks {name, namespace, at}: a name for a
// moment, kept in the store for everyone who can open Opscope.
func addBookmark(manager *clusters.Manager, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		if cfg.History == nil {
			noHistory(w)
			return
		}
		var in struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
			At        string `json:"at"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBookmarkBytes)
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
		in.Name = strings.TrimSpace(in.Name)
		at, err := time.Parse(time.RFC3339Nano, in.At)
		switch {
		case in.Name == "":
			err = errors.New("a bookmark needs a name")
		case utf8.RuneCountInString(in.Name) > maxBookmarkName:
			err = errors.New("a bookmark's name is at most 100 characters")
		case in.Namespace != "" && !namespaceName.MatchString(in.Namespace):
			err = errors.New("namespace isn't a namespace's name")
		case err != nil:
			err = errors.New("at: a moment in RFC 3339, such as 2026-12-07T14:02:00Z")
		case at.After(time.Now().Add(time.Minute)):
			err = errors.New("that moment hasn't happened yet")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		list, err := cfg.History.Bookmarks(r.Context(), cluster.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read the bookmarks: "+err.Error())
			return
		}
		if len(list) >= maxBookmarks {
			writeError(w, http.StatusConflict, "this cluster has 500 bookmarks, the most it keeps: remove some first")
			return
		}
		id := make([]byte, 8)
		rand.Read(id)
		b := store.Bookmark{Cluster: cluster.ID, ID: hex.EncodeToString(id), Namespace: in.Namespace, Name: in.Name,
			At: at.UTC().Truncate(time.Millisecond), Created: time.Now().UTC().Truncate(time.Millisecond)}
		if err := cfg.History.SetBookmark(r.Context(), b); err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't keep the bookmark: "+err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, b)
	}
}

// deleteBookmark answers DELETE /bookmarks/{bookmark}.
func deleteBookmark(manager *clusters.Manager, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		if cfg.History == nil {
			noHistory(w)
			return
		}
		switch err := cfg.History.DeleteBookmark(r.Context(), cluster.ID, r.PathValue("bookmark")); {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "no such bookmark")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "couldn't remove the bookmark: "+err.Error())
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// PostmortemSchema names the export's shape; a change to it is a new
// version, so whatever reads exports can tell.
const PostmortemSchema = "opscope.postmortem/v1"

// maxExportChanges is the most changes an export holds: the newest.
const maxExportChanges = 5000

// postmortem is the export: a window of a namespace's history in one file.
type postmortem struct {
	Schema       string    `json:"schema"`
	Opscope      string    `json:"opscope"` // the version that wrote it
	Cluster      string    `json:"cluster"`
	ClusterName  string    `json:"clusterName"`
	Namespace    string    `json:"namespace"`
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	Exported     time.Time `json:"exported"`
	HistorySince time.Time `json:"historySince"` // the oldest moment history was whole for
	// Notes say what it leaves out, in words.
	Notes []string `json:"notes"`
	// State is the namespace as history kept it at From.
	State struct {
		At      time.Time      `json:"at"`
		Objects []exportObject `json:"objects"`
	} `json:"state"`
	Changes     []store.Change     `json:"changes"` // oldest first, with their diffs
	ChangesCut  bool               `json:"changesCut,omitempty"`
	Transitions []store.Transition `json:"transitions"`
	Signals     []store.Occurrence `json:"signals"` // open at some moment of the window
	Gaps        []store.Gap        `json:"gaps"`
}

type exportObject struct {
	Resource        store.Ref       `json:"resource"`
	Version         int             `json:"version"`
	ResourceVersion string          `json:"resourceVersion"`
	Seen            time.Time       `json:"seen"`
	Object          json.RawMessage `json:"object"`
}

var exportNotes = []string{
	"Objects are as history keeps them: metadata and spec, without status. A ConfigMap's or Secret's data says only which keys there were: values are never kept.",
	"EndpointSlices and Events aren't kept in history.",
	"Changes made while Opscope wasn't watching are recorded when it noticed them, with the gap they were made in (between).",
}

// exportWindow answers GET /export?namespace=&from=&to=: the post-mortem
// file for a window of a namespace's history, as a download.
func exportWindow(manager *clusters.Manager, cfg Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cluster, ok := findCluster(w, r, manager)
		if !ok {
			return
		}
		if cfg.History == nil {
			noHistory(w)
			return
		}
		namespace := r.URL.Query().Get("namespace")
		from, err := parseAt(r, "from")
		var to time.Time
		if err == nil {
			to, err = parseAt(r, "to")
		}
		now := time.Now()
		if to.IsZero() {
			to = now
		}
		switch {
		case err != nil:
		case namespace == "" || !namespaceName.MatchString(namespace):
			err = errors.New("?namespace= is needed: an export is of one namespace")
		case from.IsZero():
			err = errors.New("?from= is needed: where the window starts")
		case !from.Before(to):
			err = errors.New("from must be before to")
		case to.After(now.Add(time.Minute)):
			err = errors.New("to: that moment hasn't happened yet")
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		ctx := r.Context()
		s := cfg.History
		complete, err := s.CompleteSince(ctx, cluster.ID)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusConflict, pastError{Error: "Opscope has no history of this cluster", Code: "before_history"})
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
			return
		}
		since := complete[store.ClassChanges]
		if from.Before(since) {
			writeJSON(w, http.StatusConflict, pastError{Error: "history of this cluster goes back to " + since.Format(time.RFC3339),
				Code: "before_history", Since: since})
			return
		}

		out := postmortem{Schema: PostmortemSchema, Opscope: cfg.Version, Cluster: cluster.ID, ClusterName: cluster.Name,
			Namespace: namespace, From: from.UTC(), To: to.UTC(), Exported: now.UTC(), HistorySince: since, Notes: exportNotes,
			Changes: []store.Change{}, Transitions: []store.Transition{}, Signals: []store.Occurrence{}, Gaps: []store.Gap{}}
		if from.Before(complete[store.ClassPods]) {
			out.Notes = append(out.Notes, "Pods are kept for less time than other objects: there are none in the state at the window's start.")
		}
		out.State.At = out.From
		out.State.Objects = []exportObject{}
		fail := func(err error) {
			writeError(w, http.StatusInternalServerError, "couldn't read history: "+err.Error())
		}
		err = s.ObjectsAt(ctx, store.ObjectsQuery{Cluster: cluster.ID, Namespaces: []string{namespace}, At: from}, func(v store.Version) error {
			if v.Resource.Resource == "pods" && from.Before(complete[store.ClassPods]) {
				return nil
			}
			obj, err := maskedObject(v)
			if err != nil {
				return err
			}
			out.State.Objects = append(out.State.Objects, exportObject{Resource: v.Resource, Version: v.Version,
				ResourceVersion: v.ResourceVersion, Seen: v.Seen, Object: obj})
			return nil
		})
		if err != nil {
			fail(err)
			return
		}

		// The changes, newest first a page at a time, then each with its
		// diff (lists leave it out); kept oldest first.
		cq := store.ChangeQuery{Cluster: cluster.ID, Namespace: namespace, Since: from, Until: to, Limit: store.MaxLimit}
		var listed []store.Change
		for len(listed) < maxExportChanges {
			page, err := s.Changes(ctx, cq)
			if err != nil {
				fail(err)
				return
			}
			listed = append(listed, page.Items...)
			if page.Next == "" {
				break
			}
			cq.Cursor = page.Next
		}
		if len(listed) > maxExportChanges {
			listed, out.ChangesCut = listed[:maxExportChanges], true
		}
		for i := len(listed) - 1; i >= 0; i-- {
			c, err := s.Change(ctx, cluster.ID, listed[i].ID)
			if err != nil {
				fail(err)
				return
			}
			out.Changes = append(out.Changes, c)
		}

		if out.Transitions, err = s.Transitions(ctx, store.TransitionQuery{Cluster: cluster.ID, Namespace: namespace, Since: from, Until: to}); err != nil {
			fail(err)
			return
		}
		occ, err := s.Occurrences(ctx, store.OccurrenceQuery{Cluster: cluster.ID, Since: from})
		if err != nil {
			fail(err)
			return
		}
		for _, o := range occ { // newest opened first
			if o.Resource.Namespace == namespace && !o.Opened.After(to) {
				out.Signals = append(out.Signals, o)
			}
		}
		if out.Gaps, err = s.Gaps(ctx, cluster.ID, from, to); err != nil {
			fail(err)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="`+exportName(cluster.ID, namespace, from, to)+`"`)
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.Encode(out)
	}
}

// maskedObject is a version's object for the export: a ConfigMap's or
// Secret's data with each value a placeholder, so no hash leaves the store.
func maskedObject(v store.Version) (json.RawMessage, error) {
	if v.Resource.Resource != "configmaps" && v.Resource.Resource != "secrets" {
		return v.Object, nil
	}
	var tree map[string]any
	if err := json.Unmarshal(v.Object, &tree); err != nil {
		return nil, err
	}
	masked, _ := changes.Masked(v.Resource.Resource, tree, tree)
	return json.Marshal(masked)
}

// exportName is the file's name: opscope-<cluster>-<namespace>-<from>-<to>.json,
// with anything a file name shouldn't hold left out.
func exportName(cluster, namespace string, from, to time.Time) string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
				return r
			}
			return -1
		}, s)
	}
	const stamp = "20060102T150405Z"
	return "opscope-" + clean(cluster) + "-" + clean(namespace) + "-" + from.UTC().Format(stamp) + "-" + to.UTC().Format(stamp) + ".json"
}
