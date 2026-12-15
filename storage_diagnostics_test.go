package main

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInspectStorageDatabaseReportsIntegrityAndMetrics(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DB_TYPE", "sqlite")
	t.Setenv("DB_DSN", filepath.Join(dir, "storage.db"))
	t.Setenv("STORAGE_BACKEND", "database")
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
	if report.Backend != "database" || report.DatabaseStatus != "connected" {
		t.Fatalf("unexpected backend/database status: %#v", report)
	}
	if !report.DatabasePayloadMetricsAvailable || report.FilesystemSchemaVersion < 1 {
		t.Fatalf("database storage metrics/schema unavailable: %#v", report)
	}
	if report.IntegrityStatus != "ok" {
		t.Fatalf("SQLite integrity check = %q, want ok", report.IntegrityStatus)
	}
	if report.UserCount != 0 || report.VirtualFileCount != 0 || report.PayloadBytes != 0 {
		t.Fatalf("unexpected non-empty fresh database: %#v", report)
	}
}
