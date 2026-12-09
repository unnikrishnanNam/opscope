// Opscope is a lightweight, read-only Kubernetes dashboard for day-to-day
// operations.
//
// This file is the entry point: it reads configuration from environment
// variables, loads the known clusters, starts the HTTP server, and shuts it
// down cleanly when asked to stop.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/klog/v2"

	"opscope/internal/bus"
	"opscope/internal/changes"
	"opscope/internal/clusters"
	"opscope/internal/collector"
	"opscope/internal/graph"
	"opscope/internal/metrics"
	"opscope/internal/resources"
	"opscope/internal/server"
	"opscope/internal/signals"
	"opscope/internal/signals/logs"
	"opscope/internal/state"
	"opscope/internal/store"
)

// version is overwritten at build time with:
//
//	go build -ldflags "-X main.version=1.2.3"
var version = "dev"

// shutdownTimeout is how long running requests get to finish when Opscope
// is asked to stop. Kubernetes waits 30 seconds by default before killing a
// pod, so this fits well inside that.
const shutdownTimeout = 10 * time.Second

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	// client-go logs through klog, in its own format. Its lines go to
	// Opscope's log at debug level instead: the collectors already say what
	// matters (a cluster lost and back, a kind that can't be watched), and a
	// lost connection would otherwise print a line for every kind.
	klog.SetSlogLogger(slog.New(debugOnly{logger.Handler()}))

	cfg := server.Config{
		Version:     version,
		StaticDir:   getEnv("STATIC_DIR", "../frontend/dist"),
		VolumeUsage: os.Getenv("OPSCOPE_VOLUME_USAGE") == "true",
	}
	addr := ":" + getEnv("PORT", "8080")
	dataDir := getEnv("DATA_DIR", "../data")
	// Collectors keep a watch cache per cluster; OPSCOPE_LIVE=false turns
	// them off, and every page then calls the cluster as in v1.3.
	live := os.Getenv("OPSCOPE_LIVE") != "false"
	// The Signal engine reads a few lines of failing containers' logs;
	// OPSCOPE_LOG_SIGNALS=false turns that off.
	logSignals := os.Getenv("OPSCOPE_LOG_SIGNALS") != "false"
	// History (the Change log) is kept in DATA_DIR; OPSCOPE_STORE=off keeps
	// none, as before v1.7.
	storeMode := getEnv("OPSCOPE_STORE", "embedded")
	if storeMode != "embedded" && storeMode != "off" {
		logger.Error("bad history setting", "error", fmt.Sprintf("OPSCOPE_STORE=%q: want embedded or off", storeMode))
		os.Exit(1)
	}
	retention, err := retentionPolicy(os.Getenv("OPSCOPE_HISTORY_DAYS"), os.Getenv("OPSCOPE_HISTORY_MAX_BYTES"))
	if err != nil {
		logger.Error("bad history setting", "error", err)
		os.Exit(1)
	}

	logger.Info("starting opscope", "addr", addr, "version", version, "static_dir", cfg.StaticDir, "data_dir", dataDir,
		"volume_usage", cfg.VolumeUsage, "live", live, "log_signals", logSignals, "store", storeMode)

	// ctx is cancelled when the process gets SIGTERM (what Kubernetes and
	// `docker stop` send) or SIGINT (Ctrl+C in a terminal).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	manager := clusters.NewManager(dataDir)

	// The history store. Opscope starts without one if it can't be opened,
	// and /api/health and the pages that need it say why.
	history, storeStatus := openStore(ctx, storeMode, dataDir)
	if history != nil {
		defer history.Close()
		go keepStore(ctx, history, retention, logger)
		logger.Info("history store ready", "path", storeStatus.Path, "persistence", storeStatus.Persistence,
			"keep_days", int(retention.Changes/(24*time.Hour)))
		if storeStatus.Persistence == "empty_dir" || storeStatus.Persistence == "container" {
			logger.Warn("history is lost when the pod or container is replaced; mount a volume at the data folder to keep it",
				"data_dir", dataDir, "persistence", storeStatus.Persistence)
		}
		// ConfigMap and Secret values are hashed with a key kept next to
		// the history, so hashes from before a restart compare with new
		// ones. Without it, the key is new each run.
		if key, err := store.HashKey(dataDir); err != nil {
			logger.Warn("couldn't read or make the hash key; ConfigMap and Secret keys will all look changed after a restart",
				"error", err)
		} else {
			collector.SetHashKey(key)
		}
	} else if storeStatus.State == store.StateUnavailable {
		logger.Warn("starting without history", "reason", storeStatus.Reason)
	} else {
		logger.Info("history is off", "reason", storeStatus.Reason)
	}
	if history != nil {
		cfg.History = history
	}
	cfg.Store = func(ctx context.Context) store.Status {
		if history == nil {
			return storeStatus
		}
		return history.Status(ctx)
	}

	// One collector per cluster, started as each cluster is loaded below or
	// added in the UI, and stopped when it's removed or ctx is cancelled.
	collectors := collector.NewSet(ctx, live, bus.New(), logger)
	// The Graph engine follows the collectors' events, so it subscribes
	// before the first collector starts.
	graphs := graph.NewEngine(collectors, logger)
	go graphs.Run(ctx)
	// The Change log: every change the collectors see, kept in the history
	// store. It subscribes before the first collector starts, and finishes
	// writing before the store is closed. The Signal engine reads its
	// history back from it.
	var ledger *changes.Ledger
	ledgerDone := make(chan struct{})
	switch {
	case history != nil && live:
		ledger = changes.NewLedger(history, collectors, logger)
		ledger.Follow(manager)
		go func() {
			ledger.Run(ctx)
			close(ledgerDone)
		}()
	case history != nil:
		// Nothing is recorded with live data off, but a cluster removed in
		// the UI still takes its earlier history with it.
		manager.Watch(func(*clusters.Cluster) {}, func(id string) {
			go func() {
				if err := history.DeleteCluster(context.WithoutCancel(ctx), id); err != nil {
					logger.Warn("couldn't delete a removed cluster's history", "cluster", id, "error", err)
				}
			}()
		})
		close(ledgerDone)
	default:
		close(ledgerDone)
	}
	// The Signal engine follows them too, and the graph reads each node's
	// health from it.
	issues := signals.NewEngine(collectors, signals.Default, logger)
	if ledger != nil {
		issues.SetHistory(ledger.History())
	}
	if cfg.VolumeUsage {
		// volume_nearly_full, from the same kubelet numbers the pages show.
		volumes := metrics.NewVolumes()
		issues.SetVolumeUsage(func(ctx context.Context, id string) (map[string]signals.Fill, error) {
			cluster, ok := manager.Get(id)
			if !ok {
				return nil, nil
			}
			report, err := volumes.Read(ctx, id, cluster.Client, collectors.Source(cluster), "")
			if err != nil {
				return nil, err
			}
			fills := map[string]signals.Fill{}
			for _, v := range report.Volumes {
				fills[v.Namespace+"/"+v.Name] = signals.Fill{Used: v.Used, Capacity: v.Capacity,
					InodesUsed: v.InodesUsed, Inodes: v.Inodes, Seen: time.Now()}
			}
			return fills, nil
		})
	}
	if logSignals {
		// A few lines of failing containers' logs, matched and dropped:
		// docs/deployment.md, "Log signals".
		issues.SetLogReader(func(ctx context.Context, id, namespace, pod, container string, previous bool) (io.ReadCloser, error) {
			cluster, ok := manager.Get(id)
			if !ok {
				return nil, fmt.Errorf("no cluster %q", id)
			}
			return resources.PodLogs(ctx, cluster.Stream, namespace, pod, resources.LogOptions{
				Container: container, Tail: logs.MaxLines, Previous: previous, LimitBytes: logs.MaxBytes,
			})
		})
	}
	go issues.Run(ctx)
	graphs.SetHealth(func(cluster, resource, uid string) *graph.Health {
		h := issues.HealthOf(cluster, resource, uid)
		if h == nil {
			return nil
		}
		return &graph.Health{State: h.State, Since: h.Since, Signals: h.Signals}
	})
	// The time machine: graphs of the past, rebuilt from the history store,
	// with health from the Signal engine's history.
	if history != nil {
		past := state.New(history)
		past.SetHealth(func(ctx context.Context, cluster string, at time.Time) (func(resource, uid string) *graph.Health, error) {
			fn, err := issues.HealthAt(ctx, cluster, at)
			if fn == nil || err != nil {
				return nil, err
			}
			return func(resource, uid string) *graph.Health {
				h := fn(resource, uid)
				if h == nil {
					return nil
				}
				return &graph.Health{State: h.State, Since: h.Since, Signals: h.Signals}
			}, nil
		})
		graphs.SetPast(past)
	}
	collectors.Follow(manager)

	// 1. Clusters from the environment. A broken setting here is a mistake
	//    by whoever started Opscope, so we stop with a clear message instead
	//    of starting half-configured.
	if os.Getenv("OPSCOPE_IN_CLUSTER") == "true" {
		// Running as a pod: read the cluster we're in, with the pod's service account.
		cluster, err := manager.LoadInCluster(os.Getenv("OPSCOPE_CLUSTER_NAME"))
		if err != nil {
			logger.Error("can't use the in-cluster service account", "error", err)
			os.Exit(1)
		}
		logger.Info("loaded cluster from service account", "id", cluster.ID, "server", cluster.Server)
	}
	if path := os.Getenv("OPSCOPE_KUBECONFIG"); path != "" {
		cluster, err := manager.LoadFromFile(path, os.Getenv("OPSCOPE_CONTEXT"), os.Getenv("OPSCOPE_CLUSTER_NAME"))
		if err != nil {
			logger.Error("can't load OPSCOPE_KUBECONFIG", "path", path, "error", err)
			os.Exit(1)
		}
		logger.Info("loaded cluster from environment", "id", cluster.ID, "server", cluster.Server)
	}

	// 2. Clusters that were added in the UI earlier.
	for _, err := range manager.LoadSaved() {
		logger.Warn("skipping saved cluster", "error", err)
	}

	logger.Info("clusters ready", "count", len(manager.List()))

	// Sample CPU and memory usage in the background, for the sparklines.
	// It stops when ctx is cancelled.
	usage := metrics.NewHistory()
	go usage.Collect(ctx, manager, collectors.Source, logger)

	srv := &http.Server{
		Addr:              addr,
		Handler:           server.New(cfg, manager, collectors, graphs, issues, usage, logger),
		ReadHeaderTimeout: 10 * time.Second, // don't let a slow client hold a connection open forever
	}

	// ListenAndServe blocks, so it runs in its own goroutine; the main
	// goroutine waits for a stop signal (or for the server to fail).
	serverErr := make(chan error, 1)
	go func() { serverErr <- srv.ListenAndServe() }()

	select {
	case err := <-serverErr:
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	case <-ctx.Done():
	}

	// Graceful shutdown: stop accepting new connections and let running
	// requests finish. Followed log streams never finish on their own, so
	// whatever is still open after the timeout is closed.
	logger.Info("shutting down", "timeout", shutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("closing connections that didn't finish in time", "error", err)
		srv.Close()
	}
	if err := <-serverErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server error during shutdown", "error", err)
	}
	<-ledgerDone
	if history != nil {
		// The last heartbeat is when Opscope stopped: a clean stop says so
		// now, not up to a minute before, so history's gap is what it was.
		beatCtx, cancelBeat := context.WithTimeout(context.Background(), 5*time.Second)
		if _, err := history.Heartbeat(beatCtx, time.Now()); err != nil {
			logger.Warn("couldn't record when Opscope stopped", "error", err)
		}
		cancelBeat()
	}
	logger.Info("stopped")
}

// debugOnly passes every record on at debug level.
type debugOnly struct{ slog.Handler }

func (h debugOnly) Enabled(ctx context.Context, _ slog.Level) bool {
	return h.Handler.Enabled(ctx, slog.LevelDebug)
}

func (h debugOnly) Handle(ctx context.Context, r slog.Record) error {
	r.Level = slog.LevelDebug
	return h.Handler.Handle(ctx, r)
}

func (h debugOnly) WithAttrs(attrs []slog.Attr) slog.Handler {
	return debugOnly{h.Handler.WithAttrs(attrs)}
}

func (h debugOnly) WithGroup(name string) slog.Handler {
	return debugOnly{h.Handler.WithGroup(name)}
}

// getEnv returns the value of an environment variable, or a fallback if it is empty.
func getEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
