package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	"opscope/internal/store"
	"opscope/internal/store/sqlite"
)

// openStore opens the history store OPSCOPE_STORE asks for. Opscope always
// starts: a store that's off or can't be opened gives a nil Store and a
// status that says why, and the pages that need history say so.
func openStore(ctx context.Context, mode, dataDir string) (store.Store, store.Status) {
	switch mode {
	case "off":
		return nil, store.Status{Backend: "off", State: store.StateOff, Reason: "OPSCOPE_STORE is off"}
	case "", "embedded":
	default:
		return nil, store.Status{Backend: mode, State: store.StateUnavailable,
			Reason: fmt.Sprintf("OPSCOPE_STORE=%q isn't a store Opscope knows; use embedded or off", mode)}
	}
	unavailable := func(reason string) (store.Store, store.Status) {
		return nil, store.Status{Backend: "embedded", State: store.StateUnavailable, Reason: reason,
			Persistence: store.Persistence(dataDir)}
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return unavailable(fmt.Sprintf("can't create %s: %v", dataDir, err))
	}
	// Say plainly when the folder is read-only, rather than SQLite's
	// "unable to open database file".
	probe, err := os.CreateTemp(dataDir, ".write-check-*")
	if err != nil {
		return unavailable(fmt.Sprintf("can't write to %s, so no history is kept", dataDir))
	}
	probe.Close()
	os.Remove(probe.Name())
	db, err := sqlite.Open(ctx, dataDir)
	if errors.Is(err, store.ErrSchemaNewer) {
		return unavailable(fmt.Sprintf("the history in %s was written by a newer version of Opscope, so it's left as it is", dataDir))
	}
	if err != nil {
		return unavailable(fmt.Sprintf("can't open the history in %s: %v", dataDir, err))
	}
	return db, db.Status(ctx)
}

// retentionPolicy is store.DefaultPolicy with OPSCOPE_HISTORY_DAYS and
// OPSCOPE_HISTORY_MAX_BYTES applied.
func retentionPolicy(days, maxBytes string) (store.Policy, error) {
	p := store.DefaultPolicy
	if days != "" {
		n, err := strconv.Atoi(days)
		if err != nil || n < 1 {
			return p, fmt.Errorf("OPSCOPE_HISTORY_DAYS=%q: want a whole number of days, 1 or more", days)
		}
		p.Changes = time.Duration(n) * 24 * time.Hour
	}
	if maxBytes != "" {
		q, err := resource.ParseQuantity(maxBytes)
		if err != nil || q.Sign() <= 0 {
			return p, fmt.Errorf("OPSCOPE_HISTORY_MAX_BYTES=%q: want a size such as 500Mi or 2Gi", maxBytes)
		}
		p.MaxBytes = q.Value()
	}
	return p, nil
}

// How often the store's upkeep runs.
const (
	heartbeatEvery = time.Minute
	retainEvery    = time.Hour
)

// keepStore records a heartbeat every minute, so a restart knows how long
// Opscope was stopped, and applies retention every hour, the first time a
// minute after startup. It returns when ctx is cancelled.
func keepStore(ctx context.Context, s store.Store, p store.Policy, logger *slog.Logger) {
	beat := time.NewTicker(heartbeatEvery)
	defer beat.Stop()
	retain := time.NewTimer(time.Minute)
	defer retain.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-beat.C:
			if _, err := s.Heartbeat(ctx, now); err != nil && ctx.Err() == nil {
				logger.Warn("couldn't record the store's heartbeat", "error", err)
			}
		case now := <-retain.C:
			r, err := s.Retain(ctx, p, now)
			switch {
			case err != nil && ctx.Err() == nil:
				logger.Warn("couldn't apply history retention", "error", err)
			case r.BySize > 0:
				logger.Warn("deleted the oldest history to stay under the size cap", "rows", r.BySize)
			case r.ByAge > 0:
				logger.Info("deleted history past its retention", "rows", r.ByAge)
			}
			retain.Reset(retainEvery)
		}
	}
}
