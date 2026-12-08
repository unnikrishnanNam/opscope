package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"opscope/internal/store"
	"opscope/internal/store/storetest"
)

func open(t *testing.T) store.Store {
	t.Helper()
	db, err := Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestConformance(t *testing.T) { storetest.Run(t, open) }

func TestReopenKeepsHistory(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	since := db.Status(ctx).Since
	when := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if err := db.Write(ctx, store.Batch{Gaps: []store.Gap{{Cluster: "c1", From: when, To: when, Reason: "relist"}}}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db, err = Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if gs, _ := db.Gaps(ctx, "c1", time.Time{}, time.Time{}); len(gs) != 1 {
		t.Errorf("after reopening: %+v", gs)
	}
	if st := db.Status(ctx); !st.Since.Equal(since) || st.Schema != len(migrationNames()) {
		t.Errorf("Status after reopening: %+v, want since %v", st, since)
	}
	if _, err := os.Stat(filepath.Join(dir, File)); err != nil {
		t.Error(err)
	}
}

// A database from v1.7 (schema 2), whose old retention rule left an object
// without its first versions, is whole from that object's oldest version on.
func TestUpgradeRecordsWhatOldRetentionRemoved(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	v := func(uid, resource string, n int, seen time.Time) store.Version {
		return store.Version{Cluster: "c1", Resource: store.Ref{UID: uid, Resource: resource, Namespace: "shop", Name: uid},
			Version: n, Seen: seen, Object: []byte(`{}`)}
	}
	if err := db.Write(ctx, store.Batch{Versions: []store.Version{
		v("whole", "deployments", 1, t0), v("whole", "deployments", 2, t0.Add(time.Hour)),
		v("cut", "deployments", 3, t0.Add(2*time.Hour)), v("cut", "deployments", 4, t0.Add(5*time.Hour)), // 1 and 2 removed
		v("pod", "pods", 2, t0.Add(3*time.Hour)), // 1 removed
	}, Transitions: []store.Transition{
		{Cluster: "c1", UID: "cut", From: "healthy", To: "failing", At: t0.Add(4 * time.Hour)},
		{Cluster: "c1", UID: "gone", From: "healthy", To: "failing", At: t0.Add(4 * time.Hour)},
	}}); err != nil {
		t.Fatal(err)
	}
	db.SetCluster(ctx, store.Cluster{ID: "c1", Since: t0})
	// Back to schema 2, as v1.7 left it.
	for _, q := range []string{`DROP TABLE bookmarks`, `DROP INDEX transitions_ns`, `ALTER TABLE transitions DROP COLUMN namespace`,
		`DROP TABLE complete`, `DROP INDEX versions_at`, `UPDATE meta SET value = '2' WHERE key = 'schema'`} {
		if _, err := db.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	db, err = Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := db.CompleteSince(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Time{store.ClassChanges: t0.Add(2 * time.Hour), store.ClassPods: t0.Add(3 * time.Hour), store.ClassHealth: t0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CompleteSince after upgrading:\n got %v\nwant %v", got, want)
	}
	// Migration 004 gives transitions their object's namespace, from its
	// versions; one history has no version of keeps none.
	ts, _ := db.Transitions(ctx, store.TransitionQuery{Cluster: "c1"})
	ns := map[string]string{}
	for _, tr := range ts {
		ns[tr.UID] = tr.Namespace
	}
	if want := map[string]string{"cut": "shop", "gone": ""}; !reflect.DeepEqual(ns, want) {
		t.Errorf("transitions' namespaces after upgrading: %v, want %v", ns, want)
	}
}

// A database from a newer Opscope is refused and left as it was.
func TestNewerSchemaIsRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE meta SET value = '99' WHERE key = 'schema'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before, _ := os.ReadFile(filepath.Join(dir, File))

	if _, err := Open(ctx, dir); !errors.Is(err, store.ErrSchemaNewer) {
		t.Fatalf("Open: %v, want ErrSchemaNewer", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, File))
	if string(before) != string(after) {
		t.Error("the newer database was changed")
	}
}

func TestOpenFailsInAFolderThatIsntThere(t *testing.T) {
	if _, err := Open(context.Background(), filepath.Join(t.TempDir(), "missing", "deeper")); err == nil {
		t.Error("Open succeeded in a folder that doesn't exist")
	}
}

// A database the C1 to C3 builds made (schema 1) is brought up to date,
// and keeps what it had.
func TestAnOlderSchemaIsMigrated(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, File))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := migrations.ReadFile(migrationNames()[0])
	for _, stmt := range []string{string(first),
		`INSERT INTO meta (key, value) VALUES ('schema', '1'), ('created', '1764900000000')`,
		`INSERT INTO occurrences (cluster, signal, opened, uid, resource, kind, namespace, name, type, severity, resolved, count)
		 VALUES ('c1', 's1', 1764900000000, 'p1', 'pods', 'Pod', 'shop', 'web', 'crash_loop', 'critical', 0, 3)`} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if st := db.Status(ctx); st.Schema != len(migrationNames()) {
		t.Errorf("schema %d", st.Schema)
	}
	occ, err := db.Occurrences(ctx, store.OccurrenceQuery{Cluster: "c1"})
	if err != nil || len(occ) != 1 || occ[0].Count != 3 || occ[0].Message != "" || occ[0].Owner != nil {
		t.Errorf("the old row should read back with the new fields empty: %+v %v", occ, err)
	}
}
