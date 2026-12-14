package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"
)

type healthState struct {
	ready atomic.Bool
	db *sql.DB
	checksTimeout time.Duration
}

func newHealthHandler(db *sql.DB) (*healthState, http.Handler) {
	state := &healthState{db: db, checksTimeout: 2 * time.Second}
	mux := http.NewServeMux()
	mux.HandleFunc("/livez", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeHealthResponse(w, http.StatusOK, "live")
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !state.ready.Load() {
			writeHealthResponse(w, http.StatusServiceUnavailable, "not_ready")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), state.checksTimeout)
		defer cancel()
		if state.db == nil || state.db.PingContext(ctx) != nil {
			writeHealthResponse(w, http.StatusServiceUnavailable, "not_ready")
			return
		}
		writeHealthResponse(w, http.StatusOK, "ready")
	})
	return state, mux
}

func writeHealthResponse(w http.ResponseWriter, status int, state string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct { Status string `json:"status"` }{Status: state})
}
