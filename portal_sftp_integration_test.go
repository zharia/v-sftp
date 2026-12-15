//go:build integration

package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/zap"
)

// TestSFTPUploadIsVisibleInPortalListing verifies the cross-component
// contract: a completed SFTP upload must be visible through the authenticated
// portal listing for both supported storage backends.
func TestSFTPUploadIsVisibleInPortalListing(t *testing.T) {
	for _, backend := range []string{"filesystem", "database"} {
		t.Run(backend, func(t *testing.T) {
			fs, db := testDatabaseFS(t)
			t.Cleanup(func() { _ = db.Close() })

			userRoot := ""
			if backend == "filesystem" {
				base := t.TempDir()
				t.Setenv("BASE_FS_ROOT", base)
				userRoot = filepath.Join(base, "upload-user")
				if err := os.MkdirAll(userRoot, 0750); err != nil {
					t.Fatal(err)
				}
			}

			_, err := db.Exec(`CREATE TABLE sftp_users (
				id INTEGER PRIMARY KEY,
				display_name TEXT NOT NULL,
				group_name TEXT NOT NULL,
				username TEXT UNIQUE NOT NULL,
				password_hash TEXT,
				public_key TEXT,
				root_path TEXT NOT NULL,
				perms INTEGER NOT NULL,
				disabled BOOLEAN NOT NULL DEFAULT FALSE
			)`)
			if err != nil {
				t.Fatal(err)
			}
			perms := int(PermRead | PermList | PermWrite)
			_, err = db.Exec(`INSERT INTO sftp_users
				(id, display_name, group_name, username, root_path, perms, disabled)
				VALUES(7, 'Upload User', 'integration', 'upload-user', ?, ?, FALSE)`,
				userRoot, perms)
			if err != nil {
				t.Fatal(err)
			}

			user := &User{
				ID: 7, DisplayName: "Upload User", GroupName: "integration",
				Username: "upload-user", RootPath: userRoot,
				Perms: Permission(perms),
			}
			logger := zap.NewNop().Sugar()
			handler := &SftpHandler{
				user: user, logger: logger, storageBackend: backend,
			}
			if backend == "filesystem" {
				root, err := openUserFilesystemRoot(user)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = root.Close() })
				handler.root = root
			} else {
				handler.dbFS = fs
			}

			client := startSFTPProtocolPair(t, handler)
			const filename = "atmospheric-stratus-42819.png"
			payload := []byte("completed SFTP upload must appear in the portal")
			remote, err := client.Create(filename)
			if err != nil {
				t.Fatalf("create SFTP upload: %v", err)
			}
			if n, err := remote.Write(payload); err != nil || n != len(payload) {
				t.Fatalf("write SFTP upload = %d, %v; want %d bytes", n, err, len(payload))
			}
			if err := remote.Close(); err != nil {
				t.Fatalf("publish SFTP upload on close: %v", err)
			}
			if err := client.Close(); err != nil {
				t.Fatalf("close SFTP client: %v", err)
			}

			store := &UserStore{
				db: db, dbType: "sqlite", storageBackend: backend, logger: logger,
			}
			portal := &webPortal{
				store: store, backend: backend, logger: logger,
				sessions: map[string]portalSession{
					"portal-test-session": {
						User: user, Expires: time.Now().Add(time.Hour),
					},
				},
				secureCookie: false,
			}
			req := httptest.NewRequest(http.MethodGet, "/portal/api/files", nil)
			req.AddCookie(&http.Cookie{Name: portalSessionCookie, Value: "portal-test-session"})
			rec := httptest.NewRecorder()
			portal.handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("portal listing returned %d: %s", rec.Code, rec.Body.String())
			}

			var listing portalListing
			if err := json.Unmarshal(rec.Body.Bytes(), &listing); err != nil {
				t.Fatalf("decode portal listing: %v", err)
			}
			if listing.Count != 1 || len(listing.Items) != 1 {
				t.Fatalf("portal listing count=%d items=%#v; expected uploaded file", listing.Count, listing.Items)
			}
			item := listing.Items[0]
			if item.Name != filename || item.Path != filename || item.Size != int64(len(payload)) || item.Directory {
				t.Fatalf("portal returned incorrect SFTP upload metadata: %#v", item)
			}
		})
	}
}
