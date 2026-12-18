package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"
)

type healthState struct {
	ready atomic.Bool
	check func(context.Context) error
	checksTimeout time.Duration
}

func (s *healthState) setReadinessCheck(check func(context.Context) error) {
	s.check = check
}

func newHealthHandler(check func(context.Context) error, metrics ...*runtimeMetrics) (*healthState, http.Handler) {
	state := &healthState{checksTimeout: 2 * time.Second, check: check}
	mux := http.NewServeMux()
	mux.HandleFunc("/livez", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeHealthResponse(w, http.StatusOK, "live")
	})
	readyHandler := func(w http.ResponseWriter, r *http.Request) {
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
		if state.check == nil || state.check(ctx) != nil {
			writeHealthResponse(w, http.StatusServiceUnavailable, "not_ready")
			return
		}
		writeHealthResponse(w, http.StatusOK, "ready")
	}
	mux.HandleFunc("/readyz", readyHandler)
	mux.HandleFunc("/healthz", readyHandler)
	if len(metrics) > 0 && metrics[0] != nil { mux.Handle("/metrics", metrics[0]) }
	return state, mux
}

func writeHealthResponse(w http.ResponseWriter, status int, state string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct { Status string `json:"status"` }{Status: state})
}
