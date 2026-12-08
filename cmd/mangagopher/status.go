package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"
)

var version = "dev"
var revision = "unknown"

func withStatus(app http.Handler, db *sql.DB) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var row int
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM shelf LIMIT 1)").Scan(&row); err != nil {
			http.Error(w, "catalog unavailable", http.StatusServiceUnavailable)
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
