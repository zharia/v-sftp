package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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


func TestPortalFilesystemOpenDoesNotProvisionMissingUserRoot(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	user := &User{Username: "missing", RootPath: filepath.Join(base, "missing")}
	if root, err := openExistingUserFilesystemRoot(user); err == nil {
		_ = root.Close()
		t.Fatal("opened a user root that does not exist")
	}
	if _, err := os.Stat(filepath.Join(base, "missing")); !os.IsNotExist(err) {
		t.Fatalf("read-only portal created a missing user root: %v", err)
	}
}

func TestPortalPreviewTypesArePassiveAndAllowlisted(t *testing.T) {
 for name,want:=range map[string]string{"photo.jpg":"image/jpeg","photo.PNG":"image/png","animation.gif":"image/gif","modern.avif":"image/avif","manual.pdf":"application/pdf","notes.md":"text/plain; charset=utf-8"}{if got:=portalPreviewType(name);got!=want{t.Errorf("portalPreviewType(%q)=%q, want %q",name,got,want)}}
 for _,name:=range []string{"active.svg","page.html","script.js","archive.zip","unknown.bin"}{if got:=portalPreviewType(name);got!=""{t.Errorf("portalPreviewType(%q)=%q, want unsupported",name,got)}}
}
func TestPortalRegistersPreviewRoute(t *testing.T){p:=&webPortal{};rec:=httptest.NewRecorder();p.handler().ServeHTTP(rec,httptest.NewRequest(http.MethodGet,"/portal/api/preview?path=photo.jpg",nil));if rec.Code!=http.StatusUnauthorized{t.Fatalf("unauthenticated preview returned %d, want 401",rec.Code)}}


func TestPortalServesEmbeddedGalleryJavaScript(t *testing.T) {
	p := &webPortal{}
	rec := httptest.NewRecorder()
	p.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal/gallery.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("gallery script returned %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Fatalf("gallery script content type = %q", got)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("gallery script response was empty")
	}
}

func TestLandingPageIsServedAtRoot(t *testing.T) {
 p := &webPortal{}
 handler := p.handler()
 rec := httptest.NewRecorder()
 handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
 if rec.Code != http.StatusOK { t.Fatalf("landing page returned %d, want 200", rec.Code) }
 body := rec.Body.String()
 for _, want := range []string{"Your files.", "How it works", "href=\"/portal/\"", "read-only"} {
  if !strings.Contains(strings.ToLower(body), strings.ToLower(want)) { t.Errorf("landing page missing %q", want) }
 }
 if rec.Header().Get("Cache-Control") != "no-store" { t.Fatal("landing page must not be cached") }
}
func TestLandingStylesheetIsServed(t *testing.T) {
 p := &webPortal{}
 rec := httptest.NewRecorder()
 p.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal/landing.css", nil))
 if rec.Code != http.StatusOK { t.Fatalf("landing stylesheet returned %d, want 200", rec.Code) }
 if got := rec.Header().Get("Content-Type"); got != "text/css; charset=utf-8" { t.Fatalf("landing stylesheet content type = %q", got) }
 if rec.Body.Len() == 0 { t.Fatal("landing stylesheet response was empty") }
}
