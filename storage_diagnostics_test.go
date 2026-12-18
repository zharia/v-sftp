package main

import (
	"context"
	"strings"
	"testing"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

func TestInspectStorageReportsCompactFSAndAccountStoreSeparately(t *testing.T) {
	engine, err := couchbasestorage.Open(privateTestStorageDir(t), "storage-diagnostics")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	store := NewUserStore(engine, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5e9)
	defer cancel()
	report, err := store.InspectStorage(ctx)
	if err != nil { t.Fatalf("InspectStorage: %v", err) }
	if report.Backend != "compactfs" || report.DatabaseStatus != "connected" {
		t.Fatalf("unexpected storage backend/account database status: %#v", report)
	}
	if !strings.Contains(report.DatabaseDriver, "bbolt (CompactFS filesystem)") || !strings.Contains(report.DatabaseDriver, "couchbase-lite") {
		t.Fatalf("diagnostics do not distinguish CompactFS and Couchbase account storage: %#v", report)
	}
	if report.FilesystemRootStatus != "account-volumes-opened-on-demand" || report.IntegrityStatus != "account-store-connected" {
		t.Fatalf("unexpected split storage status: %#v", report)
	}
	if report.DatabasePayloadMetricsAvailable || report.VirtualFileCount != 0 || report.PayloadBytes != 0 {
		t.Fatalf("account-store diagnostics claim CompactFS payload metrics: %#v", report)
	}
	if report.UserCount != 0 {
		t.Fatalf("unexpected non-empty fresh account database: %#v", report)
	}
}
