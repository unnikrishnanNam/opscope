package server

import (
	"context"
	"net/http"

	"opscope/internal/store"
)

// healthResponse is the JSON body returned by GET /api/health.
type healthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	// Store is the history store: whether it's on, why not, and how big it
	// is. A store that's off or unavailable doesn't make Opscope unhealthy.
	Store *store.Status `json:"store,omitempty"`
}

// healthHandler reports that the server is up, for the Kubernetes liveness
// and readiness probes, and how the history store is doing.
func healthHandler(version string, storeStatus func(context.Context) store.Status) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp := healthResponse{Status: "ok", Version: version}
		if storeStatus != nil {
			st := storeStatus(r.Context())
			resp.Store = &st
		}
		writeJSON(w, http.StatusOK, resp)
	}
}
