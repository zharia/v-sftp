package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

func TestParseLegacyTimestamp(t *testing.T) {
	tests := []struct {
		value string
		want time.Time
	}{
		{"2025-01-02 03:04:05", time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)},
		{"2025-01-02 03:04:05.123456+02:00", time.Date(2025, 1, 2, 1, 4, 5, 123456000, time.UTC)},
		{"2025-01-02T03:04:05Z", time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)},
	}
	for _, test := range tests {
		got, err := parseLegacyTimestamp(test.value)
		if err != nil { t.Errorf("parse %q: %v", test.value, err); continue }
		if !got.Equal(test.want) { t.Errorf("parse %q = %s, want %s", test.value, got, test.want) }
	}
	if _, err := parseLegacyTimestamp("not-a-timestamp"); err == nil {
		t.Fatal("invalid legacy timestamp was accepted")
	}
}

func TestImportLegacyAccountsPreservesCredentialsAndIdentity(t *testing.T) {
	source, err := sql.Open("sqlite", t.TempDir()+"/legacy.db")
	if err != nil { t.Fatal(err) }
	defer source.Close()
	_, err = source.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY,
		display_name TEXT NOT NULL,
		group_name TEXT NOT NULL,
		username TEXT UNIQUE NOT NULL,
		password_hash TEXT,
		public_key TEXT,
		perms INTEGER NOT NULL,
		disabled BOOLEAN NOT NULL,
		created_at DATETIME NOT NULL
	)`)
	if err != nil { t.Fatal(err) }
	const hash = "$2a$10$012345678901234567890u12345678901234567890123456789012"
	const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFakeButPreservedKey legacy@example"
	_, err = source.Exec(`INSERT INTO sftp_users
		(id, display_name, group_name, username, password_hash, public_key, perms, disabled, created_at)
		VALUES
		(7, 'Legacy Ada', 'finance', 'ada', ?, NULL, 3, 1, '2025-01-02 03:04:05'),
		(19, 'Legacy Zed', 'ops', 'zed', NULL, ?, 15, 0, '2024-06-07 08:09:10')`, hash, publicKey)
	if err != nil { t.Fatal(err) }

	storageDir := filepath.Join(t.TempDir(), "storage")
	if err := os.Mkdir(storageDir, 0700); err != nil {
		t.Fatal(err)
	}
	engine, err := couchbasestorage.Open(storageDir, "legacy-import-target")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	store := engine.Accounts()
	ctx := context.Background()
	imported, err := importLegacyAccounts(ctx, source, store)
	if err != nil { t.Fatal(err) }
	if imported != 2 { t.Fatalf("imported %d records, want 2", imported) }

	ada, err := store.GetByUsername(ctx, "ada")
	if err != nil { t.Fatal(err) }
	zed, err := store.GetByUsername(ctx, "zed")
	if err != nil { t.Fatal(err) }
	if ada.ID != 7 || ada.DisplayName != "Legacy Ada" || ada.GroupName != "finance" ||
		ada.PasswordHash != hash || ada.PublicKey != "" || ada.Perms != 3 || !ada.Disabled {
		t.Fatalf("legacy password account was not preserved: %#v", ada)
	}
	if zed.ID != 19 || zed.DisplayName != "Legacy Zed" || zed.GroupName != "ops" ||
		zed.PasswordHash != "" || zed.PublicKey != publicKey || zed.Perms != 15 || zed.Disabled {
		t.Fatalf("legacy public-key account was not preserved: %#v", zed)
	}
	if !ada.CreatedAt.Equal(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Fatalf("legacy password account timestamp changed: %s", ada.CreatedAt)
	}

	// Re-running after an interrupted deployment is safe: existing identical
	// records are accepted without changing their stable IDs or credentials.
	imported, err = importLegacyAccounts(ctx, source, store)
	if err != nil { t.Fatalf("idempotent re-import: %v", err) }
	if imported != 2 { t.Fatalf("re-imported %d records, want 2", imported) }
	count, err := store.Count(ctx)
	if err != nil || count != 2 { t.Fatalf("target account count=%d err=%v, want 2", count, err) }
}
