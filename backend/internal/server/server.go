// Package server wires up all HTTP routes for Opscope.
//
// Routes starting with /api/ return JSON. Everything else is the React app.
package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"opscope/internal/clusters"
	"opscope/internal/collector"
	"opscope/internal/metrics"
	"opscope/internal/store"
)

// Config holds the settings the server needs.
type Config struct {
	Version   string // shown by /api/health
	StaticDir string // folder with the built React app (index.html, assets/)
	// VolumeUsage turns on reading volume usage from the nodes' kubelets
	// (OPSCOPE_VOLUME_USAGE). Off, Opscope never calls the node proxy.
	VolumeUsage bool
	// Store reports the history store's status for /api/health; nil reports
	// none.
	Store func(context.Context) store.Status
	// History is the history store the Changes page reads; nil without one.
	History store.Store
}

// New returns an http.Handler with every route registered.
func New(cfg Config, manager *clusters.Manager, live *collector.Set, graphs graphReader, issues signalReader, history *metrics.History, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()

	// API routes. Go 1.22+ lets us put the HTTP method and {placeholders}
	// in the pattern; handlers read placeholders with r.PathValue("id").
	mux.HandleFunc("GET /api/health", healthHandler(cfg.Version, cfg.Store))

	mux.HandleFunc("GET /api/clusters", listClusters(manager))
	mux.HandleFunc("POST /api/clusters", addCluster(manager))
	mux.HandleFunc("POST /api/clusters/inspect", inspectKubeconfig())
	mux.HandleFunc("GET /api/clusters/{id}", getCluster(manager))
	mux.HandleFunc("DELETE /api/clusters/{id}", removeCluster(manager))

	// One route for every list: namespaces, pods, deployments, ...
	// The {resource} part picks the lister (see internal/resources).
	mux.HandleFunc("GET /api/clusters/{id}/{resource}", listResource(manager, live))

	// A fixed path segment beats a {placeholder}, so this route wins over
	// the one above for /api/clusters/{id}/overview.
	mux.HandleFunc("GET /api/clusters/{id}/overview", getOverview(manager, live, issues))
	// How many objects need a look, by kind and signal type (beats {resource}/{name}).
	mux.HandleFunc("GET /api/clusters/{id}/health/counts", getHealthCounts(manager, issues, live.Source))
	// The Issues feed, one signal, and one object's health (fixed segments
	// beat {resource}, {resource}/{name}).
	mux.HandleFunc("GET /api/clusters/{id}/issues", getIssues(manager, issues, live.Source))
	mux.HandleFunc("GET /api/clusters/{id}/issues/{signal}", getIssue(manager, issues, live.Source))
	mux.HandleFunc("GET /api/clusters/{id}/health", getHealth(manager, issues, live.Source))
	// The Change log, and one change with its diff.
	mux.HandleFunc("GET /api/clusters/{id}/changes", listChanges(manager, live, cfg))
	mux.HandleFunc("GET /api/clusters/{id}/changes/timeline", changesTimeline(manager, live, cfg))
	mux.HandleFunc("GET /api/clusters/{id}/changes/{change}", getChange(manager, cfg))
	// One object's history, and two of its versions side by side.
	mux.HandleFunc("GET /api/clusters/{id}/history", getHistory(manager, live, graphs, cfg))
	mux.HandleFunc("GET /api/clusters/{id}/history/diff", getHistoryDiff(manager, cfg))
	// The time machine's bookmarks, and a window of history as one file.
	mux.HandleFunc("GET /api/clusters/{id}/bookmarks", listBookmarks(manager, cfg))
	mux.HandleFunc("POST /api/clusters/{id}/bookmarks", addBookmark(manager, cfg))
	mux.HandleFunc("DELETE /api/clusters/{id}/bookmarks/{bookmark}", deleteBookmark(manager, cfg))
	mux.HandleFunc("GET /api/clusters/{id}/export", exportWindow(manager, cfg))

	// Every object's name, for the command palette (also beats {resource}).
	mux.HandleFunc("GET /api/clusters/{id}/names", listNames(manager, live))

	// The cluster's collector: what its watch cache holds (also beats {resource}).
	mux.HandleFunc("GET /api/clusters/{id}/live", getLiveStatus(manager, live))
	// What changed in it, as server-sent events (beats {resource}/{name}).
	mux.HandleFunc("GET /api/clusters/{id}/live/stream", streamLive(manager, live))

	// The graph of how objects connect (beats {resource}/{name} and
	// {resource}/{namespace}/{name}).
	registerGraph(mux, manager, graphs, live.Source)

	// Live CPU and memory usage from metrics-server.
	mux.HandleFunc("GET /api/clusters/{id}/metrics/nodes", getNodeMetrics(manager, live, history))
	mux.HandleFunc("GET /api/clusters/{id}/metrics/pods", getPodMetrics(manager))

	// How full each claim's volume is, from the kubelets; only when turned on.
	mux.HandleFunc("GET /api/clusters/{id}/metrics/volumes", getVolumeUsage(cfg.VolumeUsage, metrics.NewVolumes(), manager, live))

	// One value of one secret, fetched only when the user clicks "Reveal".
	mux.HandleFunc("GET /api/clusters/{id}/secrets/{namespace}/{name}/{key}", getSecretValue(manager))

	// One object's details: with a namespace, or without for cluster-wide kinds.
	mux.HandleFunc("GET /api/clusters/{id}/{resource}/{namespace}/{name}", getDetail(manager, live, graphs))
	mux.HandleFunc("GET /api/clusters/{id}/{resource}/{name}", getDetail(manager, live, graphs))

	// A pod's logs, streamed as plain text.
	mux.HandleFunc("GET /api/clusters/{id}/pods/{namespace}/{name}/logs", streamLogs(manager))

	// Any other /api/ path is a 404 in JSON, so the frontend never gets
	// index.html back when it asked for data.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint: "+r.URL.Path)
	})

	// Everything else is the frontend.
	mux.Handle("/", staticHandler(cfg.StaticDir))

	return logRequests(logger, mux)
}

// writeJSON sends any value as a JSON response.
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// writeError sends an error in the shape {"error": "..."}.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// writeErrorDetail is like writeError but adds the raw error as "detail",
// for errors where the friendly message hides useful specifics.
func writeErrorDetail(w http.ResponseWriter, status int, message, detail string) {
	writeJSON(w, status, map[string]string{"error": message, "detail": detail})
}

// logRequests is a middleware: it wraps another handler and logs one line
// per request after it finishes.
func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(recorder, r)

		logger.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", recorder.status,
			"duration", time.Since(start).Round(time.Microsecond),
		)
	})
}

// statusRecorder remembers the status code a handler wrote, so the
// logging middleware can print it.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap gives access to the original ResponseWriter. http.ResponseController
// uses it to reach the real writer's Flush, which streaming logs need.
func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}
