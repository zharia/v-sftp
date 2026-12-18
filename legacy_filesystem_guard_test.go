package main

import (
	"context"
	"strings"
	"testing"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestLegacyFilesystemGuardAllowsEmptyAccounts(t *testing.T) {
	engine, err := couchbasestorage.Open(t.TempDir(), "legacy-guard-empty")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	if _, err := engine.Accounts().CreatePassword(ctx, "empty-user", "Empty User", "ops", "correct horse battery staple", 3); err != nil {
		t.Fatal(err)
	}
	if err := rejectUnmigratedLegacyFilesystem(ctx, engine); err != nil {
		t.Fatalf("empty legacy filesystem was rejected: %v", err)
	}
}

func TestLegacyFilesystemGuardRejectsDirectoryOnlyHome(t *testing.T) {
	engine, err := couchbasestorage.Open(t.TempDir(), "legacy-guard-directory")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	accountID, err := engine.Accounts().CreatePassword(ctx, "legacy-directory-user", "Legacy Directory User", "ops", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	legacyFS := engine.ForUser(accountID)
	if err := legacyFS.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	if err := legacyFS.Mkdir(ctx, "empty-directory", 0o750); err != nil { t.Fatal(err) }
	if err := rejectUnmigratedLegacyFilesystem(ctx, engine); err == nil {
		t.Fatal("legacy directory-only home was not detected")
	}
}

func TestLegacyFilesystemGuardRejectsExistingFiles(t *testing.T) {
	engine, err := couchbasestorage.Open(t.TempDir(), "legacy-guard-populated")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	accountID, err := engine.Accounts().CreatePassword(ctx, "legacy-user", "Legacy User", "ops", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	legacyFS := engine.ForUser(accountID)
	if err := legacyFS.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	writer, err := legacyFS.BeginWrite(ctx, "important.bin", storage.WriteOptions{Mode: 0600})
	if err != nil { t.Fatal(err) }
	if n, err := writer.WriteAt([]byte("legacy user data"), 0); err != nil || n != len("legacy user data") {
		t.Fatalf("write legacy fixture: n=%d err=%v", n, err)
	}
	if err := writer.Close(); err != nil { t.Fatal(err) }
	err = rejectUnmigratedLegacyFilesystem(ctx, engine)
	if err == nil || !strings.Contains(err.Error(), "legacy Couchbase filesystem data detected") {
		t.Fatalf("expected actionable migration guard, got %v", err)
	}
}
