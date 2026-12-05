package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"time"

	"opscope/internal/bus"
	"opscope/internal/collector"
	"opscope/internal/graph"
	"opscope/internal/metrics"
	"opscope/internal/signals"
	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

// Two days ago, on the minute: relative ranges ("1h") are read from now.
var c0 = time.Now().Add(-48 * time.Hour).Truncate(time.Minute)

func at(m int) time.Time { return c0.Add(time.Duration(m) * time.Minute) }

func changesServer(t *testing.T, history store.Store) http.Handler {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	live := collector.NewSet(t.Context(), false, bus.New(), logger)
	cfg := Config{Version: "test", StaticDir: t.TempDir(), History: history, Store: func(context.Context) store.Status {
		return store.Status{Backend: "off", State: store.StateOff, Reason: "OPSCOPE_STORE is off"}
	}}
	return New(cfg, managerWithCluster(t), live, graph.NewEngine(live, logger), signals.NewEngine(live, signals.Default, logger), metrics.NewHistory(), logger)
}

func ref(uid, resource, name string) store.Ref {
	return store.Ref{UID: uid, Resource: resource, Kind: resource, Namespace: "shop", Name: name}
}

// A Deployment's image changed at 10:00 and its rollout made a ReplicaSet
// and pods; a ConfigMap changed at 10:20; the Deployment scaled at 10:30.
func changesHistory(t *testing.T) store.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	web := ref("d1", "deployments", "web")
	owner := &web
	change := func(id string, r store.Ref, owner *store.Ref, op string, m int, summary string, risk ...string) store.Change {
		return store.Change{ID: id, Cluster: "lab", Resource: r, Owner: owner, Op: op, Version: 1, Seen: at(m),
			Actor: store.Actor{Class: "person", Managers: []string{"kubectl-set"}}, Risk: risk, Summary: summary,
			Diff: []store.Field{{Path: "spec.template.spec.containers[web].image", Op: "change", Old: json.RawMessage(`"web:1"`), New: json.RawMessage(`"web:2"`)}}}
	}
	err = db.Write(context.Background(), store.Batch{
		Changes: []store.Change{
			change("image", web, nil, store.OpUpdated, 0, "image web:1 → web:2", "image"),
			change("rs", ref("rs2", "replicasets", "web-2"), owner, store.OpCreated, 0, "created", "lifecycle"),
			change("pod-a", ref("p1", "pods", "web-2-a"), owner, store.OpCreated, 1, "created", "lifecycle"),
			change("pod-b", ref("p2", "pods", "web-2-b"), owner, store.OpCreated, 2, "created", "lifecycle"),
			change("config", ref("cm1", "configmaps", "web-config"), nil, store.OpUpdated, 20, "key LOG_LEVEL changed", "config"),
			change("scale", web, nil, store.OpUpdated, 30, "replicas 2 → 3", "replicas"),
			change("pod-c", ref("p3", "pods", "web-2-c"), owner, store.OpCreated, 31, "created", "lifecycle"),
		},
		Gaps: []store.Gap{{Cluster: "lab", From: at(10), To: at(15), Reason: store.GapOpscopeStopped}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db.SetCluster(context.Background(), store.Cluster{ID: "lab", Since: at(-60)})
	return db
}

func changesOf(t *testing.T, h http.Handler, path string) changesAnswer {
	t.Helper()
	rec := get(h, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: status %d: %s", path, rec.Code, rec.Body.String())
	}
	var out changesAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func rowIDs(rows []changeRow) (ids []string, children map[string][]string) {
	children = map[string][]string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
		for _, c := range r.Children {
			children[r.ID] = append(children[r.ID], c.ID)
		}
	}
	return ids, children
}

func TestChangesGroupARolloutUnderItsChange(t *testing.T) {
	h := changesServer(t, changesHistory(t))
	out := changesOf(t, h, "/api/clusters/lab/changes")
	ids, children := rowIDs(out.Rows)
	// Pods aren't rows of their own; the ReplicaSet and pods the image
	// change made are under it, oldest first; the scale's pod under the scale.
	if !slices.Equal(ids, []string{"scale", "config", "image"}) {
		t.Errorf("rows %v", ids)
	}
	if !slices.Equal(children["image"], []string{"rs", "pod-a", "pod-b"}) || !slices.Equal(children["scale"], []string{"pod-c"}) {
		t.Errorf("children %v", children)
	}
	if !out.Stored || out.Recording || out.Reason == "" || !out.HistorySince.Equal(at(-60)) {
		t.Errorf("live data is off in this test, so nothing is recorded now: %+v", out)
	}
	if len(out.Gaps) != 1 || out.Gaps[0].Reason != store.GapOpscopeStopped {
		t.Errorf("gaps %+v", out.Gaps)
	}
	if out.Rows[0].Diff != nil {
		t.Error("lists leave diffs out")
	}
}

func TestChangesWithPodsAndFilters(t *testing.T) {
	h := changesServer(t, changesHistory(t))
	// With pods, a pod change the window doesn't cover is a row: none here,
	// since every pod is under a change.
	ids, _ := rowIDs(changesOf(t, h, "/api/clusters/lab/changes?pods=true").Rows)
	if !slices.Equal(ids, []string{"scale", "config", "image"}) {
		t.Errorf("rows %v", ids)
	}
	ids, _ = rowIDs(changesOf(t, h, "/api/clusters/lab/changes?risk=config,replicas").Rows)
	if !slices.Equal(ids, []string{"scale", "config"}) {
		t.Errorf("by tag: %v", ids)
	}
	ids, _ = rowIDs(changesOf(t, h, "/api/clusters/lab/changes?kind=configmaps").Rows)
	if !slices.Equal(ids, []string{"config"}) {
		t.Errorf("by kind: %v", ids)
	}
	since := at(15).UTC().Format(time.RFC3339)
	out := changesOf(t, h, "/api/clusters/lab/changes?since="+since)
	if ids, _ := rowIDs(out.Rows); !slices.Equal(ids, []string{"scale", "config"}) || len(out.Gaps) != 1 {
		t.Errorf("since 10:15: %v, gaps %+v", ids, out.Gaps)
	}
	// Paging: two rows a page.
	first := changesOf(t, h, "/api/clusters/lab/changes?limit=2")
	if first.Next == "" {
		t.Fatal("a next page")
	}
	second := changesOf(t, h, "/api/clusters/lab/changes?limit=2&cursor="+first.Next)
	if ids, _ := rowIDs(second.Rows); len(ids) == 0 || slices.Contains(ids, "scale") {
		t.Errorf("second page %v", ids)
	}
	if rows := changesOf(t, h, "/api/clusters/lab/changes?since=1h").Rows; len(rows) != 0 {
		t.Errorf("nothing in the last hour (it's two days old): %d rows", len(rows))
	}
	if rows := changesOf(t, h, "/api/clusters/lab/changes?since=7d").Rows; len(rows) != 3 {
		t.Errorf("all of it in the last week: %d rows", len(rows))
	}
	if rec := get(h, "/api/clusters/lab/changes?since=3650d"); rec.Code != http.StatusBadRequest {
		t.Errorf("more than a year back isn't a span: %d", rec.Code)
	}
	if rec := get(h, "/api/clusters/lab/changes?since=yesterday"); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad time: %d", rec.Code)
	}
}

func TestOneChangeHasItsDiff(t *testing.T) {
	h := changesServer(t, changesHistory(t))
	rec := get(h, "/api/clusters/lab/changes/image")
	var c store.Change
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &c) != nil || len(c.Diff) != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if rec := get(h, "/api/clusters/lab/changes/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown change: %d", rec.Code)
	}
}

func TestChangesWithoutAStoreSayWhy(t *testing.T) {
	h := changesServer(t, nil)
	out := changesOf(t, h, "/api/clusters/lab/changes")
	if out.Stored || out.Reason != "OPSCOPE_STORE is off" || out.Rows == nil || len(out.Rows) != 0 {
		t.Errorf("%+v", out)
	}
}

func TestTheStreamSaysWhenChangesAreWritten(t *testing.T) {
	g := newChangeGatherer("lab", time.Second)
	g.add(bus.HistoryWritten{Cluster: "other", Namespaces: []string{"x"}})
	g.add(bus.HistoryWritten{Cluster: "lab", Namespaces: []string{"", "shop"}})
	due := g.due(time.Now())
	// Cluster-wide kinds ("") aren't listed, as for any kind.
	if len(due) != 1 || due[0].Resource != "changes" || !slices.Equal(due[0].Namespaces, []string{"shop"}) {
		t.Errorf("%+v", due)
	}
}
