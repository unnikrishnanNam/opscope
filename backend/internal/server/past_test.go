package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"opscope/internal/graph"
	"opscope/internal/resources"
	"opscope/internal/state"
	"opscope/internal/store"
)

func TestGraphAt(t *testing.T) {
	fake := &fakeGraphs{g: shopGraph(true), info: graph.Info{Built: graph.BuiltLive}}
	h := graphServer(t, fake)
	when := "2026-12-07T14:02:00.5Z"

	rec := get(h, "/api/clusters/lab/graph/subgraph?namespace=shop&at="+when)
	var a answer
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &a) != nil || a.Built != graph.BuiltHistory {
		t.Fatalf("at a moment: %d %s", rec.Code, rec.Body.String())
	}
	want, _ := time.Parse(time.RFC3339Nano, when)
	if len(fake.moments) != 1 || !fake.moments[0].Equal(want) || fake.namespaces[0] != "shop" {
		t.Errorf("asked for %v in %v", fake.moments, fake.namespaces)
	}
	// at=now and no at are now: the live graph.
	for _, path := range []string{"/api/clusters/lab/graph/subgraph?namespace=shop&at=now", "/api/clusters/lab/graph/subgraph?namespace=shop"} {
		rec := get(h, path)
		if json.Unmarshal(rec.Body.Bytes(), &a); a.Built != graph.BuiltLive {
			t.Errorf("%s: built %q", path, a.Built)
		}
	}
	if len(fake.moments) != 1 {
		t.Errorf("now was read from history: %v", fake.moments)
	}
	if rec := get(h, "/api/clusters/lab/graph/subgraph?namespace=shop&at=yesterday"); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad moment: %d %s", rec.Code, rec.Body.String())
	}
}

func TestGraphAtErrors(t *testing.T) {
	since := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		err   error
		code  int
		which string
		since bool
	}{
		{&state.BeforeHistoryError{At: since.Add(-time.Hour), Since: since}, http.StatusConflict, "before_history", true},
		{&state.BeforeHistoryError{At: since}, http.StatusConflict, "before_history", false},
		{resources.ErrNoHistory, http.StatusConflict, "no_history", false},
		{state.ErrNotYet, http.StatusBadRequest, "not_yet", false},
		{fmt.Errorf("disk on fire"), http.StatusInternalServerError, "", false},
	} {
		h := graphServer(t, &fakeGraphs{g: shopGraph(true), pastErr: tc.err})
		rec := get(h, "/api/clusters/lab/graph/subgraph?namespace=shop&at=2026-12-07T08:00:00Z")
		var e pastError
		json.Unmarshal(rec.Body.Bytes(), &e)
		if rec.Code != tc.code || e.Code != tc.which || e.Since.IsZero() == tc.since || e.Error == "" {
			t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body.String())
		}
	}
}

func TestGraphCompare(t *testing.T) {
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: "shop", Name: name, UID: types.UID("uid-" + name), ResourceVersion: "1"}
	}
	before := graph.Build(nil, []graph.Object{
		{Resource: "pods", Object: &corev1.Pod{ObjectMeta: meta("web-1")}},
		{Resource: "configmaps", Object: &corev1.ConfigMap{ObjectMeta: meta("flags")}},
	})
	changed := meta("flags")
	changed.ResourceVersion = "2"
	after := graph.Build(nil, []graph.Object{
		{Resource: "pods", Object: &corev1.Pod{ObjectMeta: meta("web-2")}},
		{Resource: "configmaps", Object: &corev1.ConfigMap{ObjectMeta: changed}},
	})
	from := time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	fake := &fakeGraphs{g: after, past: map[int64]*graph.Graph{from.Unix(): before, to.Unix(): after}}
	h := graphServer(t, fake)

	rec := get(h, "/api/clusters/lab/graph/compare?namespace=shop&from="+from.Format(time.RFC3339)+"&to="+to.Format(time.RFC3339))
	var out comparison
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	marks := map[string]string{}
	for _, n := range out.Nodes {
		marks[n.Name] = n.Compare
	}
	if marks["web-1"] != graph.Removed || marks["web-2"] != graph.Added || marks["flags"] != graph.Changed {
		t.Errorf("marks: %v", marks)
	}
	if out.Counts[graph.Added] != 1 || out.Counts[graph.Removed] != 1 || out.Counts[graph.Changed] != 1 {
		t.Errorf("counts: %v", out.Counts)
	}
	if out.From.Built != graph.BuiltHistory || !out.To.At.Equal(to) || out.From.Partial == nil {
		t.Errorf("infos: %+v, %+v", out.From, out.To)
	}

	// "now" is read from history too, a moment back.
	fake.moments = nil
	start := time.Now()
	get(h, "/api/clusters/lab/graph/compare?namespace=shop&from="+from.Format(time.RFC3339))
	if len(fake.moments) != 2 || !fake.moments[1].Before(start) || start.Sub(fake.moments[1]) > 5*time.Second {
		t.Errorf("compare with now read %v", fake.moments)
	}
	for _, q := range []string{"", "from=nope", "from=" + to.Format(time.RFC3339) + "&to=" + from.Format(time.RFC3339)} {
		if rec := get(h, "/api/clusters/lab/graph/compare?namespace=shop&"+q); rec.Code != http.StatusBadRequest {
			t.Errorf("%q: %d %s", q, rec.Code, rec.Body.String())
		}
	}
	fake.pastErr = resources.ErrNoHistory
	if rec := get(h, "/api/clusters/lab/graph/compare?from="+from.Format(time.RFC3339)); rec.Code != http.StatusConflict {
		t.Errorf("without history: %d", rec.Code)
	}
}

func TestTimelineHealth(t *testing.T) {
	history := changesHistory(t)
	pod := ref("p9", "pods", "web-9")
	history.Write(context.Background(), store.Batch{
		Versions: []store.Version{{Cluster: "lab", Resource: pod, Version: 1, Seen: at(-30), Object: json.RawMessage(`{}`)}},
		Transitions: []store.Transition{
			{Cluster: "lab", UID: "p9", Namespace: "shop", From: "healthy", To: "failing", At: at(5)},
			{Cluster: "lab", UID: "p9", Namespace: "shop", From: "failing", To: "degraded", At: at(7)},
			{Cluster: "lab", UID: "p9", Namespace: "shop", From: "degraded", To: "healthy", At: at(30)},
		},
	})
	h := changesServer(t, history)
	path := "/api/clusters/lab/changes/timeline?namespace=shop&since=" + at(0).UTC().Format(time.RFC3339) + "&until=" + at(48).UTC().Format(time.RFC3339)
	var out timelineAnswer
	json.Unmarshal(get(h, path).Body.Bytes(), &out)
	if out.Health != nil {
		t.Errorf("health without asking: %+v", out.Health)
	}
	rec := get(h, path+"&health=1")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	// The moments: shop's changes in the range (10:00, 10:20, 10:30, and
	// the rollout's pods) and p9's transitions.
	for _, m := range []int{5, 7, 30} {
		if !slices.ContainsFunc(out.Moments, func(t time.Time) bool { return t.Equal(at(m)) }) {
			t.Errorf("moment %d missing from %v", m, out.Moments)
		}
	}
	if !slices.IsSortedFunc(out.Moments, func(a, b time.Time) int { return a.Compare(b) }) {
		t.Errorf("moments out of order: %v", out.Moments)
	}
	if !out.CompleteSince.Equal(out.HistorySince) {
		t.Errorf("completeSince %v, want when history began, %v", out.CompleteSince, out.HistorySince)
	}
	if len(out.Health) != len(out.Buckets) {
		t.Fatalf("%d health buckets for %d buckets", len(out.Health), len(out.Buckets))
	}
	for i, hc := range out.Health {
		wantFailing := 0
		if i >= 5 && i <= 6 {
			wantFailing = 1
		}
		wantDegraded := 0
		if i >= 7 && i <= 29 {
			wantDegraded = 1
		}
		if !hc.From.Equal(out.Buckets[i].From) || hc.Failing != wantFailing || hc.Degraded != wantDegraded {
			t.Errorf("minute %d: %+v", i, hc)
		}
	}
	// Moment by moment: healthy from the start, failing at 5, degraded at
	// 7, healthy again at 30.
	var steps []string
	for _, st := range out.HealthSteps {
		steps = append(steps, fmt.Sprintf("%s %d/%d", st.At.Sub(at(0)), st.Failing, st.Degraded))
	}
	if got, want := strings.Join(steps, ", "), "0s 0/0, 5m0s 1/0, 7m0s 0/1, 30m0s 0/0"; got != want {
		t.Errorf("health steps: %s, want %s", got, want)
	}
}
