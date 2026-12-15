package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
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

func TestPortalServesMetadataJavaScript(t *testing.T) {
	p := &webPortal{}
	rec := httptest.NewRecorder()
	p.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal/metadata.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("metadata script returned %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Fatalf("metadata script content type = %q", got)
	}
	if !strings.Contains(rec.Body.String(), "/portal/api/metadata") {
		t.Fatal("metadata script does not call the metadata API")
	}
}

func TestPortalMetadataFilesystemReadsAuthenticatedFile(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "metadata-user")
	if err := os.MkdirAll(userRoot, 0750); err != nil {
		t.Fatal(err)
	}
	pdf := metadataPDFFixture("/Title (Portal Metadata Report) /Author (Portal Test)")
	if err := os.WriteFile(filepath.Join(userRoot, "report.pdf"), pdf, 0640); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY, display_name TEXT NOT NULL, group_name TEXT NOT NULL,
		username TEXT UNIQUE NOT NULL, password_hash TEXT, public_key TEXT,
		root_path TEXT NOT NULL, perms INTEGER NOT NULL, disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO sftp_users
		(id,display_name,group_name,username,root_path,perms,disabled)
		VALUES(7,'Metadata User','test','metadata-user',?,?,FALSE)`, userRoot, int(PermList))
	if err != nil {
		t.Fatal(err)
	}
	logger := zap.NewNop().Sugar()
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "filesystem", logger: logger}
	p := &webPortal{
		store: store, backend: "filesystem", logger: logger,
		sessions: map[string]portalSession{
			"metadata-session": {
				User: &User{ID: 7, Username: "metadata-user", RootPath: userRoot, Perms: PermList},
				Expires: time.Now().Add(time.Hour),
			},
		},
	}
	req := httptest.NewRequest(http.MethodGet, "/portal/api/metadata?path=report.pdf", nil)
	req.AddCookie(&http.Cookie{Name: portalSessionCookie, Value: "metadata-session"})
	rec := httptest.NewRecorder()
	p.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("metadata endpoint returned %d: %s", rec.Code, rec.Body.String())
	}
	var result portalMetadata
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Name != "report.pdf" || result.MIMEType != "application/pdf" || !result.Extracted {
		t.Fatalf("unexpected portal metadata: %#v", result)
	}
	foundTitle := false
	for _, entry := range result.Entries {
		if entry.Namespace == "dc" && entry.Key == "title" && entry.Value == "Portal Metadata Report" {
			foundTitle = true
		}
	}
	if !foundTitle {
		t.Fatalf("PDF title missing from portal metadata: %#v", result.Entries)
	}
}


func TestPortalMetadataDatabaseReadsStoredFile(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	pdf := metadataPDFFixture("/Title (Database Metadata Report) /Author (Database Test)")
	writer, err := fs.writeMode("report.pdf", 0640)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt(pdf, 0); err != nil || n != len(pdf) {
		t.Fatalf("write PDF = %d, %v", n, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY, display_name TEXT NOT NULL, group_name TEXT NOT NULL,
		username TEXT UNIQUE NOT NULL, password_hash TEXT, public_key TEXT,
		root_path TEXT NOT NULL, perms INTEGER NOT NULL, disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO sftp_users
		(id,display_name,group_name,username,root_path,perms,disabled)
		VALUES(7,'Metadata User','test','metadata-user','',?,FALSE)`, int(PermList))
	if err != nil {
		t.Fatal(err)
	}
	logger := zap.NewNop().Sugar()
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "database", logger: logger}
	p := &webPortal{
		store: store, backend: "database", logger: logger,
		sessions: map[string]portalSession{
			"database-metadata-session": {
				User: &User{ID: fs.userID, Username: "metadata-user", Perms: PermList},
				Expires: time.Now().Add(time.Hour),
			},
		},
	}
	req := httptest.NewRequest(http.MethodGet, "/portal/api/metadata?path=report.pdf", nil)
	req.AddCookie(&http.Cookie{Name: portalSessionCookie, Value: "database-metadata-session"})
	rec := httptest.NewRecorder()
	p.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("database metadata endpoint returned %d: %s", rec.Code, rec.Body.String())
	}
	var result portalMetadata
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Name != "report.pdf" || result.MIMEType != "application/pdf" || !result.Extracted {
		t.Fatalf("unexpected database-backed metadata: %#v", result)
	}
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

func TestPortalSignupDisabledByDefault(t *testing.T) {
 p:=&webPortal{}
 rec:=httptest.NewRecorder()
 p.handler().ServeHTTP(rec,httptest.NewRequest(http.MethodPost,"/portal/api/signup",strings.NewReader(`{"username":"newuser","display_name":"New User","password":"long-enough-password"}`)))
 if rec.Code!=http.StatusNotFound { t.Fatalf("disabled signup returned %d, want 404",rec.Code) }
 cfg:=httptest.NewRecorder()
 p.handler().ServeHTTP(cfg,httptest.NewRequest(http.MethodGet,"/portal/api/config",nil))
 if !strings.Contains(cfg.Body.String(),`"signup_enabled":false`) { t.Fatalf("unexpected portal config: %s",cfg.Body.String()) }
 landing:=httptest.NewRecorder()
 p.handler().ServeHTTP(landing,httptest.NewRequest(http.MethodGet,"/",nil))
 if strings.Contains(landing.Body.String(),`id="landing-signup-link" href`) || strings.Contains(landing.Body.String(),`id="landing-signup-cta" href`) { t.Fatal("landing page exposed signup links while signup is disabled") }
}
func TestPortalSignupCreatesLeastPrivilegeAccountAndSession(t *testing.T) {
 db,err:=sql.Open("sqlite",":memory:");if err!=nil{t.Fatal(err)};db.SetMaxOpenConns(1);defer db.Close()
 _,err=db.Exec(`CREATE TABLE sftp_users (
 id INTEGER PRIMARY KEY AUTOINCREMENT,display_name TEXT NOT NULL,group_name TEXT NOT NULL,
 username TEXT UNIQUE NOT NULL,password_hash TEXT,public_key TEXT,root_path TEXT NOT NULL,
 perms INTEGER NOT NULL,disabled BOOLEAN NOT NULL DEFAULT FALSE
 )`);if err!=nil{t.Fatal(err)}
 logger:=zap.NewNop().Sugar()
 store:=&UserStore{db:db,dbType:"sqlite",storageBackend:"database",logger:logger}
 p:=&webPortal{store:store,backend:"database",logger:logger,signupEnabled:true,signupLimiter:newAuthAttemptLimiter(3,time.Minute,32),sessions:make(map[string]portalSession)}
 req:=httptest.NewRequest(http.MethodPost,"/portal/api/signup",strings.NewReader(`{"username":"newuser","display_name":"New User","password":"long-enough-password"}`));req.RemoteAddr="192.0.2.10:12345"
 rec:=httptest.NewRecorder();p.handler().ServeHTTP(rec,req)
 if rec.Code!=http.StatusOK{t.Fatalf("signup returned %d: %s",rec.Code,rec.Body.String())}
 if rec.Header().Get("Set-Cookie")==""{t.Fatal("signup did not establish a session cookie")}
 var group,username,hash string;var perms int;var disabled bool
 if err:=db.QueryRow("SELECT username,group_name,password_hash,perms,disabled FROM sftp_users").Scan(&username,&group,&hash,&perms,&disabled);err!=nil{t.Fatal(err)}
 if username!="newuser"||group!="self-service"||hash==""||perms!=int(PermRead|PermList|PermWrite)||disabled{t.Fatalf("unexpected self-service account: username=%q group=%q hash=%t perms=%d disabled=%v",username,group,hash!="",perms,disabled)}
 var response struct{CSRF string `json:"csrf"`;User struct{Username string `json:"username"`} `json:"user"`}
 if err:=json.Unmarshal(rec.Body.Bytes(),&response);err!=nil{t.Fatal(err)}
 if response.CSRF==""||response.User.Username!="newuser"{t.Fatalf("signup did not return signed-in identity: %#v",response)}
}


// TestPortalFilesystemListingReturnsUploadedFiles exercises the complete
// authenticated portal path against the same filesystem root used by SFTP.
func TestPortalFilesystemListingReturnsUploadedFiles(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "zharia")
	if err := os.MkdirAll(userRoot, 0750); err != nil { t.Fatal(err) }
	payload := []byte("uploaded through SFTP")
	if err := os.WriteFile(filepath.Join(userRoot, "atmospheric-stratus-42819.png"), payload, 0640); err != nil { t.Fatal(err) }

	// Verify the confined root itself sees the file before exercising HTTP.
	root, err := openExistingUserFilesystemRoot(&User{Username: "zharia", RootPath: userRoot})
	if err != nil { t.Fatal(err) }
	dir, err := root.Open(".")
	if err != nil { root.Close(); t.Fatal(err) }
	rootEntries, readErr := dir.ReadDir(-1)
	_ = dir.Close()
	_ = root.Close()
	if readErr != nil { t.Fatal(readErr) }
	if len(rootEntries) != 1 || rootEntries[0].Name() != "atmospheric-stratus-42819.png" {
		t.Fatalf("confined filesystem root sees %d entries (%v); root=%q", len(rootEntries), rootEntries, userRoot)
	}

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY, display_name TEXT NOT NULL, group_name TEXT NOT NULL,
		username TEXT UNIQUE NOT NULL, password_hash TEXT, public_key TEXT,
		root_path TEXT NOT NULL, perms INTEGER NOT NULL, disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil { t.Fatal(err) }
	_, err = db.Exec(`INSERT INTO sftp_users
		(id,display_name,group_name,username,root_path,perms,disabled)
		VALUES(1,'Test User','test','zharia',?, ?, FALSE)`,
		userRoot, int(PermRead|PermList))
	if err != nil { t.Fatal(err) }

	logger := zap.NewNop().Sugar()
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "filesystem", logger: logger}
	p := &webPortal{
		store: store, backend: "filesystem", logger: logger,
		sessions: map[string]portalSession{
			"test-session": {User: &User{ID: 1, Username: "zharia", RootPath: userRoot, Perms: PermRead|PermList}, Expires: time.Now().Add(time.Hour)},
		},
		secureCookie: false,
	}
	req := httptest.NewRequest(http.MethodGet, "/portal/api/files", nil)
	req.AddCookie(&http.Cookie{Name: portalSessionCookie, Value: "test-session"})
	rec := httptest.NewRecorder()
	p.handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("listing returned %d: %s", rec.Code, rec.Body.String()) }

	var listing portalListing
	if err := json.Unmarshal(rec.Body.Bytes(), &listing); err != nil { t.Fatal(err) }
	if listing.Count != 1 || len(listing.Items) != 1 {
		t.Fatalf("listing returned count=%d items=%#v; expected uploaded file", listing.Count, listing.Items)
	}
	item := listing.Items[0]
	if item.Name != "atmospheric-stratus-42819.png" || item.Size != int64(len(payload)) || item.Directory {
		t.Fatalf("unexpected listed file: %#v", item)
	}
}
