package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHealthEndpointsSeparateLivenessFromReadiness(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	defer db.Close()
	state, handler := newHealthHandler(db)
	request := func(path string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if got := request("/livez"); got != http.StatusOK { t.Fatalf("initial liveness = %d", got) }
	if got := request("/readyz"); got != http.StatusServiceUnavailable { t.Fatalf("initial readiness = %d", got) }
	state.ready.Store(true)
	if got := request("/readyz"); got != http.StatusOK { t.Fatalf("healthy readiness = %d", got) }
	if err := db.Close(); err != nil { t.Fatal(err) }
	if got := request("/livez"); got != http.StatusOK { t.Fatalf("database outage changed liveness = %d", got) }
	if got := request("/readyz"); got != http.StatusServiceUnavailable { t.Fatalf("database outage readiness = %d", got) }
}

func TestHealthReadinessHonoursRequestDeadline(t *testing.T) {
	state, handler := newHealthHandler(nil)
	state.ready.Store(true)
	state.checksTimeout = time.Millisecond
	state.setReadinessCheck(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	r := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable { t.Fatalf("readiness with timed-out dependency = %d", w.Code) }
}

func TestHealthEndpointsRejectOtherMethods(t *testing.T) {
	_, handler := newHealthHandler(nil)
	for _, path := range []string{"/livez", "/readyz", "/healthz"} {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed { t.Fatalf("%s POST = %d", path, w.Code) }
	}
}


func TestHealthzAliasesReadiness(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	defer db.Close()
	state, handler := newHealthHandler(db)
	state.ready.Store(true)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusOK { t.Fatalf("healthz = %d, want 200", w.Code) }
}
