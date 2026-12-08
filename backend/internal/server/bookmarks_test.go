package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/changes"
	"opscope/internal/collector"
	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

func send(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func TestBookmarks(t *testing.T) {
	h := changesServer(t, changesHistory(t))
	at := time.Date(2026, 12, 7, 14, 2, 0, 0, time.UTC)

	rec := send(h, http.MethodPost, "/api/clusters/lab/bookmarks", `{"name": "  before the deploy  ", "namespace": "shop", "at": "2026-12-07T14:02:00Z"}`)
	var b store.Bookmark
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &b) != nil {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	if b.ID == "" || b.Name != "before the deploy" || b.Namespace != "shop" || !b.At.Equal(at) || b.Created.IsZero() {
		t.Errorf("added %+v", b)
	}
	send(h, http.MethodPost, "/api/clusters/lab/bookmarks", `{"name": "the whole cluster, earlier", "at": "2026-12-07T13:00:00Z"}`)

	var list struct{ Bookmarks []store.Bookmark }
	json.Unmarshal(get(h, "/api/clusters/lab/bookmarks").Body.Bytes(), &list)
	if len(list.Bookmarks) != 2 || list.Bookmarks[0].Name != "the whole cluster, earlier" || list.Bookmarks[1].ID != b.ID {
		t.Errorf("list, oldest moment first: %+v", list.Bookmarks)
	}

	for _, body := range []string{
		`{"name": "", "at": "2026-12-07T14:02:00Z"}`,
		`{"name": "` + strings.Repeat("x", 101) + `", "at": "2026-12-07T14:02:00Z"}`,
		`{"name": "x", "namespace": "Not A Namespace", "at": "2026-12-07T14:02:00Z"}`,
		`{"name": "x", "at": "yesterday"}`,
		`{"name": "x", "at": "2099-01-01T00:00:00Z"}`,
		`not json`,
	} {
		if rec := send(h, http.MethodPost, "/api/clusters/lab/bookmarks", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body.String())
		}
	}

	if rec := send(h, http.MethodDelete, "/api/clusters/lab/bookmarks/"+b.ID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(h, http.MethodDelete, "/api/clusters/lab/bookmarks/"+b.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete again: %d", rec.Code)
	}

	// Without a history store there's nothing to keep them in.
	off := changesServer(t, nil)
	if rec := get(off, "/api/clusters/lab/bookmarks"); rec.Code != http.StatusConflict {
		t.Errorf("without a store: %d", rec.Code)
	}
}

// The export holds a window of a namespace's history, and no value of a
// Secret or ConfigMap, nor the hashes history keeps of them.
func TestExportHoldsNoValues(t *testing.T) {
	collector.SetHashKey([]byte("a test key, not a real one, long enough"))
	ctx := context.Background()
	db, err := sqlite.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	t0 := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	db.SetCluster(ctx, store.Cluster{ID: "lab", Since: t0})

	values := []string{"hunter2-not-real", "db.internal.example", "s3cr3t-token-not-real"}
	secret := func(rv, token string) *corev1.Secret {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "shop", UID: "s1", ResourceVersion: rv},
			Data: map[string][]byte{"password": []byte(values[0]), "token": []byte(token)}}
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "shop", UID: "c1", ResourceVersion: "1"},
		Data: map[string]string{"DB_HOST": values[1]}}
	// As the ledger records them: trimmed by the collector, described,
	// versioned.
	var b store.Batch
	var hashes []string
	add := func(resource string, n int, seen time.Time, old, obj runtime.Object) {
		trimmed, _ := collector.Trim(obj)
		if old != nil {
			o, _ := collector.Trim(old)
			old = o.(runtime.Object)
		}
		d, _, err := changes.Describe(resource, old, trimmed.(runtime.Object))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(d.Object)
		if data, ok := d.Object["data"].(map[string]any); ok {
			for _, v := range data {
				hashes = append(hashes, v.(string))
			}
		}
		m := trimmed.(metav1.Object)
		ref := store.Ref{UID: string(m.GetUID()), Resource: resource, Namespace: "shop", Name: m.GetName()}
		b.Versions = append(b.Versions, store.Version{Cluster: "lab", Resource: ref, Version: n, ResourceVersion: m.GetResourceVersion(), Seen: seen, Object: raw})
		b.Changes = append(b.Changes, store.Change{ID: ref.UID + m.GetResourceVersion(), Cluster: "lab", Resource: ref, Op: d.Op,
			Version: n, Seen: seen, Actor: store.Actor{Class: "person"}, Summary: d.Summary, Diff: d.Diff, Risk: d.Risk})
	}
	add("secrets", 1, t0.Add(time.Minute), nil, secret("1", "old"))
	add("configmaps", 1, t0.Add(time.Minute), nil, cm)
	add("secrets", 2, t0.Add(time.Hour), secret("1", "old"), secret("2", values[2]))
	if err := db.Write(ctx, b); err != nil {
		t.Fatal(err)
	}
	if len(hashes) < 4 {
		t.Fatalf("only %d hashes in the store's objects: the test isn't testing", len(hashes))
	}

	h := changesServer(t, db)
	from := t0.Add(30 * time.Minute).Format(time.RFC3339)
	rec := get(h, "/api/clusters/lab/export?namespace=shop&from="+from)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment; filename="opscope-lab-shop-`) {
		t.Errorf("Content-Disposition %q", cd)
	}
	var out postmortem
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Schema != PostmortemSchema || out.Namespace != "shop" || len(out.State.Objects) != 2 || len(out.Changes) != 1 ||
		out.Changes[0].Resource.UID != "s1" || len(out.Changes[0].Diff) == 0 {
		t.Errorf("export: schema %q, %d objects, changes %+v", out.Schema, len(out.State.Objects), out.Changes)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(changes.ValueNotKept)) {
		t.Error("the data's keys aren't there with a placeholder")
	}
	for _, v := range values {
		for _, form := range []string{v, base64.StdEncoding.EncodeToString([]byte(v))} {
			if bytes.Contains(rec.Body.Bytes(), []byte(form)) {
				t.Errorf("%q is in the export", form)
			}
		}
	}
	for _, hash := range hashes {
		if bytes.Contains(rec.Body.Bytes(), []byte(hash)) {
			t.Errorf("a hash the store keeps, %q, is in the export", hash)
		}
	}

	for _, tc := range []struct {
		query string
		code  int
	}{
		{"from=" + from, http.StatusBadRequest},                                                 // no namespace
		{"namespace=shop", http.StatusBadRequest},                                               // no from
		{"namespace=shop&from=" + t0.Add(-time.Hour).Format(time.RFC3339), http.StatusConflict}, // before history
	} {
		if rec := get(h, "/api/clusters/lab/export?"+tc.query); rec.Code != tc.code {
			t.Errorf("%s: %d, want %d: %s", tc.query, rec.Code, tc.code, rec.Body.String())
		}
	}
}
