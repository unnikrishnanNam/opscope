package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"opscope/internal/changes"
	"opscope/internal/signals"
	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

// A Deployment "web" made at 0, its image changed at 30, failing at 33; an
// earlier "web" deleted before it; a ConfigMap whose key changed.
func historyStore(t *testing.T) store.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	web := ref("d2", "deployments", "web")
	old := ref("d1", "deployments", "web")
	cm := ref("cm1", "configmaps", "web-config")
	dep := func(image string) json.RawMessage {
		return json.RawMessage(`{"metadata":{"name":"web","namespace":"shop"},"spec":{"replicas":2,"template":{"spec":{"containers":[{"name":"web","image":"` + image + `"}]}}}}`)
	}
	v := func(r store.Ref, n, m int, obj json.RawMessage, deleted bool) store.Version {
		return store.Version{Cluster: "lab", Resource: r, Version: n, ResourceVersion: "1", Seen: at(m), Object: obj, Deleted: deleted}
	}
	ch := func(id string, r store.Ref, op string, n, m int, summary string) store.Change {
		return store.Change{ID: id, Cluster: "lab", Resource: r, Op: op, Version: n, Seen: at(m), Summary: summary,
			Actor: store.Actor{Class: "automation", Managers: []string{"helm"}, Source: &store.Source{Tool: "helm", Name: "shop"}}}
	}
	err = db.Write(context.Background(), store.Batch{
		Versions: []store.Version{
			v(old, 1, -60, dep("web:0"), false), v(old, 2, -30, dep("web:0"), true),
			v(web, 1, 0, dep("web:1"), false), v(web, 2, 30, dep("web:2"), false),
			v(cm, 1, 0, json.RawMessage(`{"metadata":{"name":"web-config"},"data":{"A":"hash-a1","B":"hash-b1"}}`), false),
			v(cm, 2, 20, json.RawMessage(`{"metadata":{"name":"web-config"},"data":{"A":"hash-a2","B":"hash-b1"}}`), false),
		},
		Changes: []store.Change{
			ch("old-deleted", old, store.OpDeleted, 2, -30, "deleted"),
			ch("created", web, store.OpCreated, 1, 0, "created"),
			ch("image", web, store.OpUpdated, 2, 30, "image web:1 → web:2"),
			ch("cm-key", cm, store.OpUpdated, 2, 20, "key A changed"),
		},
		Transitions: []store.Transition{{Cluster: "lab", UID: "d2", From: signals.Healthy, To: signals.Failing, At: at(33)}},
		Gaps:        []store.Gap{{Cluster: "lab", From: at(10), To: at(12), Reason: store.GapOpscopeStopped}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db.SetCluster(context.Background(), store.Cluster{ID: "lab", Since: at(-120)})
	return db
}

func historyOf(t *testing.T, h http.Handler, query string) historyAnswer {
	t.Helper()
	rec := get(h, "/api/clusters/lab/history?"+query)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out historyAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHistoryOfAWorkload(t *testing.T) {
	h := changesServer(t, historyStore(t))
	out := historyOf(t, h, "resource=deployments&namespace=shop&name=web")
	if out.Object == nil || out.Object.UID != "d2" || out.Deleted {
		t.Fatalf("the object that has the name now: %+v", out.Object)
	}
	if len(out.Versions) != 2 || out.Versions[0].Version != 2 || out.Versions[0].Change == nil || out.Versions[0].Change.ID != "image" ||
		out.Versions[1].Change == nil || out.Versions[1].Change.ID != "created" {
		t.Errorf("versions, newest first, with their changes: %+v", out.Versions)
	}
	if out.LastChange == nil || out.LastChange.ID != "image" {
		t.Errorf("last change %+v", out.LastChange)
	}
	if len(out.Transitions) != 1 || len(out.Gaps) != 1 {
		t.Errorf("health and gaps alongside: %+v %+v", out.Transitions, out.Gaps)
	}
	// v2 broke three minutes in; v1 was healthy for half an hour.
	if out.LKG == nil || out.LKG.Version != 1 || !out.Versions[1].LKG || out.Versions[0].LKG {
		t.Errorf("last known good %+v", out.LKG)
	}
	if len(out.Predecessors) != 1 || out.Predecessors[0].UID != "d1" || !out.Predecessors[0].Deleted {
		t.Errorf("the earlier web, deleted: %+v", out.Predecessors)
	}
	// The earlier one's own history.
	earlier := historyOf(t, h, "resource=deployments&namespace=shop&name=web&uid=d1")
	if earlier.Object.UID != "d1" || !earlier.Deleted || len(earlier.Versions) != 2 {
		t.Errorf("earlier: %+v", earlier)
	}
	if none := historyOf(t, h, "resource=deployments&namespace=shop&name=nope"); none.Object != nil || none.Versions == nil {
		t.Errorf("nothing in history: %+v", none)
	}
	if rec := get(h, "/api/clusters/lab/history?resource=widgets&name=x"); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown kind: %d", rec.Code)
	}
}

func TestHistoryDiff(t *testing.T) {
	h := changesServer(t, historyStore(t))
	rec := get(h, "/api/clusters/lab/history/diff?resource=deployments&namespace=shop&name=web&from=lkg")
	var out diffAnswer
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if out.From.Version != 1 || !out.From.LKG || out.To.Version != 2 || len(out.Fields) != 1 ||
		out.Fields[0].Path != "spec.template.spec.containers[web].image" {
		t.Errorf("%+v", out)
	}
	var changed []string
	for _, r := range out.Rows {
		if r.Op == changes.RowChanged {
			changed = append(changed, r.Left+" | "+r.Right)
		}
	}
	if len(changed) != 1 || !strings.Contains(changed[0], "web:1") || !strings.Contains(changed[0], "web:2") {
		t.Errorf("one YAML line changed: %v", changed)
	}
	// The version before, by default.
	if rec := get(h, "/api/clusters/lab/history/diff?resource=deployments&namespace=shop&name=web"); rec.Code != http.StatusOK {
		t.Errorf("default: %d", rec.Code)
	}
	for path, want := range map[string]int{
		"resource=configmaps&namespace=shop&name=web-config&from=lkg": http.StatusBadRequest,
		"resource=deployments&namespace=shop&name=web&from=9":         http.StatusNotFound,
		"resource=deployments&namespace=shop&name=nope":               http.StatusNotFound,
		"resource=deployments&namespace=shop&name=web&from=x":         http.StatusBadRequest,
	} {
		if rec := get(h, "/api/clusters/lab/history/diff?"+path); rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
}

// A ConfigMap's versions hold keyed hashes of its values: the diff says
// which keys changed, and no hash leaves the store.
func TestHistoryNeverShowsHashes(t *testing.T) {
	h := changesServer(t, historyStore(t))
	rec := get(h, "/api/clusters/lab/history/diff?resource=configmaps&namespace=shop&name=web-config&from=1&to=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "hash-") {
		t.Errorf("a hash is in the answer: %s", rec.Body.String())
	}
	var out diffAnswer
	json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Fields) != 1 || out.Fields[0].Path != "data.A" || out.Fields[0].Old != nil {
		t.Errorf("fields %+v", out.Fields)
	}
	if !strings.Contains(rec.Body.String(), changes.ValueChanged) {
		t.Error("the changed key says so")
	}
	for _, path := range []string{"/api/clusters/lab/history?resource=configmaps&namespace=shop&name=web-config", "/api/clusters/lab/changes/cm-key"} {
		if rec := get(h, path); strings.Contains(rec.Body.String(), "hash-") {
			t.Errorf("%s: a hash is in the answer", path)
		}
	}
}

func TestHistoryWithoutAStore(t *testing.T) {
	h := changesServer(t, nil)
	out := historyOf(t, h, "resource=deployments&namespace=shop&name=web")
	if out.Stored || out.Reason == "" || out.Object != nil {
		t.Errorf("%+v", out)
	}
	if rec := get(h, "/api/clusters/lab/history/diff?resource=deployments&namespace=shop&name=web"); rec.Code != http.StatusNotFound {
		t.Errorf("diff without a store: %d", rec.Code)
	}
}
