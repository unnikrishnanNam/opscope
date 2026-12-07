package store_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

func gap(i int) store.Batch {
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Second)
	return store.Batch{Gaps: []store.Gap{{Cluster: "c1", From: at, To: at, Reason: "relist"}}}
}

func TestWriterWritesEverythingQueuedBeforeStopping(t *testing.T) {
	db, err := sqlite.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := store.NewWriter(db, 2000, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	go w.Run(ctx)
	for i := range 1200 { // more than one flush's worth
		if !w.Add(gap(i)) {
			t.Fatalf("queue full at %d", i)
		}
	}
	cancel()
	select {
	case <-w.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("Run didn't return")
	}
	gs, err := db.Gaps(context.Background(), "c1", time.Time{}, time.Time{})
	if err != nil || len(gs) != 1200 {
		t.Errorf("%d gaps written, %v; want 1200", len(gs), err)
	}
	if w.Failed() != 0 {
		t.Errorf("%d failed batches", w.Failed())
	}
}

func TestWriterSaysWhenItsQueueIsFull(t *testing.T) {
	w := store.NewWriter(nil, 1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if !w.Add(store.Batch{}) {
		t.Error("an empty batch needs no room")
	}
	if !w.Add(gap(1)) {
		t.Fatal("the first batch didn't fit")
	}
	if w.Add(gap(2)) {
		t.Error("a full queue took another batch")
	}
}

func TestWriterCountsFailedWrites(t *testing.T) {
	db, err := sqlite.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db.Close() // every write now fails
	w := store.NewWriter(db, 10, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	go w.Run(ctx)
	w.Add(gap(1))
	cancel()
	<-w.Done()
	if w.Failed() != 1 {
		t.Errorf("Failed: %d, want 1", w.Failed())
	}
}
