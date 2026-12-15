package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPortalPathRejectsTraversalAndPrivateTemporaryPaths(t *testing.T) {
	for _, input := range []string{"../outside", "folder/../../outside", `folder\outside`, atomicUploadTempPrefix + "partial"} {
		if _, err := portalPath(input); err == nil { t.Errorf("portalPath(%q) unexpectedly succeeded", input) }
	}
	for input, want := range map[string]string{"": "", "/": "", "/reports/2026": "reports/2026", "reports/annual report.pdf": "reports/annual report.pdf"} {
		got, err := portalPath(input)
		if err != nil || got != want { t.Errorf("portalPath(%q) = %q, %v; want %q", input, got, err, want) }
	}
}

func TestPortalOnlyExposesReadOnlyRoutes(t *testing.T) {
	p := &webPortal{}
	handler := p.handler()
	for _, route := range []string{"/portal/api/upload", "/portal/api/mkdir", "/portal/api/delete", "/portal/api/rename"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, route, strings.NewReader("{}")))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("mutation route %s returned %d", route, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal/api/files", nil))
	if rec.Code != http.StatusUnauthorized { t.Fatalf("unauthenticated listing returned %d, want 401", rec.Code) }
	if rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("portal security headers were not applied")
	}
}

func TestPortalServesEmbeddedApplication(t *testing.T) {
	p := &webPortal{}
	rec := httptest.NewRecorder()
	p.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal/", nil))
	if rec.Code != http.StatusOK { t.Fatalf("portal returned %d", rec.Code) }
	if !strings.Contains(rec.Body.String(), "Sign in to your files") { t.Fatal("portal login UI missing") }
	if rec.Header().Get("Cache-Control") != "no-store" { t.Fatal("portal document must not be cached") }
}
