package main

import (
	"context"
	"testing"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

func TestInspectStorageReportsUnifiedCouchbaseDatabase(t *testing.T) {
	engine, err := couchbasestorage.Open(t.TempDir(), "storage-diagnostics")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	store := NewUserStore(engine, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5e9)
	defer cancel()
	report, err := store.InspectStorage(ctx)
	if err != nil { t.Fatalf("InspectStorage: %v", err) }
	if report.Backend != "couchbase" || report.DatabaseDriver != "couchbase-lite" || report.DatabaseStatus != "connected" {
		t.Fatalf("unexpected unified database status: %#v", report)
	}
	if report.DatabasePayloadMetricsAvailable || report.FilesystemRootStatus != "not_applicable" || report.IntegrityStatus != "not_applicable" {
		t.Fatalf("account database diagnostics incorrectly claim filesystem metrics: %#v", report)
	}
	if report.UserCount != 0 || report.VirtualFileCount != 0 || report.PayloadBytes != 0 {
		t.Fatalf("unexpected non-empty fresh account database: %#v", report)
	}
}
