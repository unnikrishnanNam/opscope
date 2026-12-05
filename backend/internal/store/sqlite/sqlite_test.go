package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
	if st := db.Status(ctx); !st.Since.Equal(since) || st.Schema != 1 {
		t.Errorf("Status after reopening: %+v, want since %v", st, since)
	}
	if _, err := os.Stat(filepath.Join(dir, File)); err != nil {
		t.Error(err)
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
