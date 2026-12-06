package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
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

// A Job's "deletion started" and "deleted" come milliseconds apart: its
// pods' changes are under one of them, never both.
func TestChangesPutEachChildUnderOneRow(t *testing.T) {
	db, err := sqlite.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	job := ref("j1", "jobs", "certgen")
	ms := func(n int) time.Time { return at(0).Add(time.Duration(n) * time.Millisecond) }
	change := func(id string, r store.Ref, owner *store.Ref, op string, seen time.Time) store.Change {
		return store.Change{ID: id, Cluster: "lab", Resource: r, Owner: owner, Op: op, Version: 1, Seen: seen, Summary: op}
	}
	err = db.Write(context.Background(), store.Batch{Changes: []store.Change{
		change("started", job, nil, store.OpUpdated, ms(0)),
		change("pod-changed", ref("p1", "pods", "certgen-a"), &job, store.OpUpdated, ms(5)),
		change("deleted", job, nil, store.OpDeleted, ms(15)),
		change("pod-deleted", ref("p1", "pods", "certgen-a"), &job, store.OpDeleted, ms(15)),
		change("pod-gone", ref("p1", "pods", "certgen-a"), &job, store.OpUpdated, ms(40)),
	}})
	if err != nil {
		t.Fatal(err)
	}
	db.SetCluster(context.Background(), store.Cluster{ID: "lab", Since: at(-60)})
	ids, children := rowIDs(changesOf(t, changesServer(t, db), "/api/clusters/lab/changes").Rows)
	if !slices.Equal(ids, []string{"deleted", "started"}) {
		t.Errorf("rows %v", ids)
	}
	if !slices.Equal(children["started"], []string{"pod-changed"}) || !slices.Equal(children["deleted"], []string{"pod-deleted", "pod-gone"}) {
		t.Errorf("each pod change under one row: %v", children)
	}

	// The same a row a page, and with the other row filtered out: the
	// neighbours come from the store, not the page.
	h := changesServer(t, db)
	paged := map[string][]string{}
	for path := "/api/clusters/lab/changes?limit=1"; ; {
		out := changesOf(t, h, path)
		_, c := rowIDs(out.Rows)
		maps.Copy(paged, c)
		if out.Next == "" {
			break
		}
		path = "/api/clusters/lab/changes?limit=1&cursor=" + url.QueryEscape(out.Next)
	}
	if !maps.EqualFunc(paged, children, slices.Equal) {
		t.Errorf("a row a page: %v", paged)
	}
	_, deleted := rowIDs(changesOf(t, h, "/api/clusters/lab/changes?op=deleted").Rows)
	if !slices.Equal(deleted["deleted"], []string{"pod-deleted", "pod-gone"}) {
		t.Errorf("filtered: %v", deleted)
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

func TestChangesSearch(t *testing.T) {
	h := changesServer(t, changesHistory(t))
	ids, _ := rowIDs(changesOf(t, h, "/api/clusters/lab/changes?q=WEB-CONFIG").Rows)
	if !slices.Equal(ids, []string{"config"}) {
		t.Errorf("by name: %v", ids)
	}
	ids, _ = rowIDs(changesOf(t, h, "/api/clusters/lab/changes?q=replicas+2").Rows)
	if !slices.Equal(ids, []string{"scale"}) {
		t.Errorf("by summary: %v", ids)
	}
}

// The image change at 10:00 made the Deployment fail at 10:01, for a
// signal; the scale at 10:30 was followed by it getting better.
func TestChangesSayWhenHealthGotWorseAfter(t *testing.T) {
	history := changesHistory(t)
	err := history.Write(context.Background(), store.Batch{
		Transitions: []store.Transition{
			{Cluster: "lab", UID: "d1", From: "healthy", To: "failing", At: at(1), Signals: []string{"sig-1"}},
			{Cluster: "lab", UID: "d1", From: "failing", To: "healthy", At: at(31)},
		},
		Occurrences: []store.Occurrence{{Cluster: "lab", Signal: "sig-1", Resource: ref("d1", "deployments", "web"),
			Type: "replicas_unavailable", Severity: "critical", Opened: at(1), Count: 1, Message: "0 of 2 ready"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := changesServer(t, history)
	for _, row := range changesOf(t, h, "/api/clusters/lab/changes").Rows {
		switch row.ID {
		case "image":
			if row.After == nil || row.After.To != "failing" || !row.After.At.Equal(at(1)) ||
				row.After.Signal == nil || row.After.Signal.ID != "sig-1" || row.After.Signal.Message != "0 of 2 ready" {
				t.Errorf("image: %+v", row.After)
			}
		default:
			if row.After != nil {
				t.Errorf("%s: nothing got worse after it: %+v", row.ID, row.After)
			}
		}
	}
}

func TestChangesTimeline(t *testing.T) {
	history := changesHistory(t)
	err := history.Write(context.Background(), store.Batch{Occurrences: []store.Occurrence{
		{Cluster: "lab", Signal: "sig-1", Resource: ref("d1", "deployments", "web"), Type: "replicas_unavailable",
			Severity: "critical", Opened: at(1), Count: 1},
		{Cluster: "lab", Signal: "sig-2", Resource: ref("p1", "pods", "web-2-a"), Type: "info_only",
			Severity: "info", Opened: at(2), Count: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h := changesServer(t, history)
	from := at(0).UTC().Format(time.RFC3339)
	until := at(48).UTC().Format(time.RFC3339)
	rec := get(h, "/api/clusters/lab/changes/timeline?since="+from+"&until="+until)
	var out timelineAnswer
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	// 48 minutes in one-minute buckets; the rows /changes lists (not the
	// pods and ReplicaSet under them) at 10:00, 10:20 and 10:30.
	if out.Step != 60 || len(out.Buckets) != 48 || out.Total != 3 || !out.HistorySince.Equal(at(-60)) {
		t.Fatalf("step %d, %d buckets, total %d", out.Step, len(out.Buckets), out.Total)
	}
	for _, m := range []int{0, 20, 30} {
		if b := out.Buckets[m]; b.Person != 1 || !b.From.Equal(at(m)) {
			t.Errorf("bucket %d: %+v", m, b)
		}
	}
	if len(out.Issues) != 1 || out.Issues[0].Signal != "sig-1" {
		t.Errorf("issues, without info ones: %+v", out.Issues)
	}
	if len(out.Gaps) != 1 {
		t.Errorf("gaps %+v", out.Gaps)
	}
	// Each bucket names its changes for the hover card, without diffs.
	if top := out.Buckets[0].Top; len(top) != 1 || top[0].ID != "image" || top[0].Diff != nil {
		t.Errorf("bucket 0 top: %+v", top)
	}
	if len(out.Buckets[1].Top) != 0 {
		t.Errorf("a bucket without changes names none: %+v", out.Buckets[1].Top)
	}

	// A person's change comes before a controller's newer one in its card.
	err = history.Write(context.Background(), store.Batch{Changes: []store.Change{{ID: "hpa", Cluster: "lab",
		Resource: ref("h1", "horizontalpodautoscalers", "web"), Op: store.OpUpdated, Version: 1, Seen: at(30).Add(30 * time.Second),
		Actor: store.Actor{Class: "controller", Managers: []string{"kube-controller-manager"}}, Summary: "status"}}})
	if err != nil {
		t.Fatal(err)
	}
	rec = get(h, "/api/clusters/lab/changes/timeline?since="+from+"&until="+until)
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Buckets[30].Top) != 2 ||
		out.Buckets[30].Top[0].ID != "scale" || out.Buckets[30].Top[1].ID != "hpa" {
		t.Errorf("bucket 30 top: %+v", out.Buckets[30].Top)
	}

	// A range that starts mid-minute still has buckets on the minute; the
	// first reaches back to its start and keeps that minute's change.
	mid := at(0).Add(30 * time.Second).UTC().Format(time.RFC3339)
	rec = get(h, "/api/clusters/lab/changes/timeline?since="+mid+"&until="+until)
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.From.Equal(at(0).Add(30*time.Second)) ||
		!out.Buckets[0].From.Equal(at(0)) || out.Buckets[0].Person != 1 || !out.Buckets[1].From.Equal(at(1)) {
		t.Errorf("round buckets: from %v, first %+v", out.From, out.Buckets[0])
	}

	// The same filters as the list.
	rec = get(h, "/api/clusters/lab/changes/timeline?since="+from+"&until="+until+"&kind=configmaps")
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Total != 1 || out.Buckets[20].Person != 1 {
		t.Errorf("configmaps only: total %d", out.Total)
	}
	// With no since, from when history began, an hour before the changes.
	rec = get(h, "/api/clusters/lab/changes/timeline")
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.From.Equal(at(-60)) || out.Total != 4 || len(out.Buckets) > timelineBuckets+1 {
		t.Errorf("all of history: from %v, total %d, %d buckets", out.From, out.Total, len(out.Buckets))
	}
	// A week back starts when history began, an hour before the changes.
	rec = get(h, "/api/clusters/lab/changes/timeline?since=7d")
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.From.Equal(at(-60)) {
		t.Errorf("a week: from %v", out.From)
	}
	if rec := get(h, "/api/clusters/lab/changes/timeline?since="+until+"&until="+from); rec.Code != http.StatusBadRequest {
		t.Errorf("since after until: %d", rec.Code)
	}
}

func TestTimelineSteps(t *testing.T) {
	for _, tc := range []struct{ span, want time.Duration }{
		{time.Hour, 2 * time.Minute},
		{24 * time.Hour, 30 * time.Minute},
		{7 * 24 * time.Hour, 4 * time.Hour},
		{30 * 24 * time.Hour, 24 * time.Hour},
	} {
		if got := timelineStep(tc.span); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.span, got, tc.want)
		}
	}
}
