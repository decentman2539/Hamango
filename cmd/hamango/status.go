package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"hamango"
	obs "hamango/internal/observability"
)

var version = hamango.Version()
var revision = "unknown"

func withStatus(app http.Handler, db *sql.DB) http.Handler {
	mux := obs.NewMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var row int
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM shelf LIMIT 1)").Scan(&row); err != nil {
			obs.Fail(w, err, "catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"version": version, "revision": revision})
	})
	mux.Handle("/", app)
	return mux
}
