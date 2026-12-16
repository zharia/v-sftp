package main

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInspectStorageReportsCouchbaseAndAccountDatabaseStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DB_TYPE", "sqlite")
	t.Setenv("DB_DSN", filepath.Join(dir, "storage.db"))
	t.Setenv("LOG_PATH", filepath.Join(dir, "service.log"))

	store := NewUserStore(getEnvOrDefault("DB_DSN", ""))
	if store == nil {
		t.Fatal("NewUserStore returned nil")
	}
	defer store.db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5e9)
	defer cancel()
	report, err := store.InspectStorage(ctx)
	if err != nil {
		t.Fatalf("InspectStorage: %v", err)
	}
	if report.Backend != "couchbase" || report.DatabaseStatus != "connected" {
		t.Fatalf("unexpected account database status: %#v", report)
	}
	if report.DatabasePayloadMetricsAvailable || report.FilesystemRootStatus != "not_applicable" || report.IntegrityStatus != "not_applicable" {
		t.Fatalf("account database diagnostics incorrectly claim filesystem metrics: %#v", report)
	}
	if report.UserCount != 0 || report.VirtualFileCount != 0 || report.PayloadBytes != 0 {
		t.Fatalf("unexpected non-empty fresh account database: %#v", report)
	}
}
