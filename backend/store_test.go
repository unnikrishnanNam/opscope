package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

func TestOpenStore(t *testing.T) {
	ctx := context.Background()

	s, st := openStore(ctx, "off", t.TempDir())
	if s != nil || st.State != store.StateOff {
		t.Errorf("off: %v, %+v", s, st)
	}
	s, st = openStore(ctx, "postgres", t.TempDir())
	if s != nil || st.State != store.StateUnavailable || st.Reason == "" {
		t.Errorf("unknown store: %+v", st)
	}

	// The data folder is made if it isn't there.
	dir := filepath.Join(t.TempDir(), "data")
	s, st = openStore(ctx, "", dir)
	if s == nil || st.State != store.StateOK || st.Path != filepath.Join(dir, sqlite.File) {
		t.Fatalf("embedded: %+v", st)
	}
	s.Close()
}

func TestOpenStoreWithoutWriteAccess(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	s, st := openStore(context.Background(), "embedded", dir)
	if s != nil || st.State != store.StateUnavailable || !strings.Contains(st.Reason, "can't write to") {
		t.Errorf("read-only folder: %+v", st)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left %d files behind", len(entries))
	}
}

func TestOpenStoreLeavesANewerDatabaseAlone(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := sqlite.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	// Pretend a newer Opscope wrote it.
	if err := setSchema(dir, 99); err != nil {
		t.Fatal(err)
	}
	s, st := openStore(ctx, "embedded", dir)
	if s != nil || st.State != store.StateUnavailable {
		t.Errorf("newer database: %+v", st)
	}
}

func TestRetentionPolicy(t *testing.T) {
	p, err := retentionPolicy("", "")
	if err != nil || p != store.DefaultPolicy {
		t.Errorf("defaults: %+v, %v", p, err)
	}
	p, err = retentionPolicy("30", "2Gi")
	if err != nil || p.Changes != 30*24*time.Hour || p.MaxBytes != 2<<30 || p.Pods != store.DefaultPolicy.Pods {
		t.Errorf("30 days, 2Gi: %+v, %v", p, err)
	}
	for _, bad := range [][2]string{{"0", ""}, {"two", ""}, {"", "lots"}, {"", "-1Gi"}} {
		if _, err := retentionPolicy(bad[0], bad[1]); err == nil {
			t.Errorf("%q, %q: no error", bad[0], bad[1])
		}
	}
}

// setSchema writes a schema version into the database in dir.
func setSchema(dir string, n int) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, sqlite.File))
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(`UPDATE meta SET value = ? WHERE key = 'schema'`, n)
	return err
}
