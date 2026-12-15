package admincontrol

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListenFetchAndSocketPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admin.sock")
	server, err := Listen(path, func() Snapshot {
		return Snapshot{ActiveConnections: 3, Connections: []ConnectionSummary{{Username: "later", RemoteAddr: "192.0.2.2", ConnectedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)}, {Username: "earlier", RemoteAddr: "192.0.2.1", ConnectedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}}
	})
	if err != nil { t.Fatal(err) }
	defer server.Close()

	info, err := os.Stat(path)
	if err != nil { t.Fatal(err) }
	if info.Mode().Perm() != 0600 { t.Fatalf("socket permissions = %o, want 600", info.Mode().Perm()) }

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := Fetch(ctx, path)
	if err != nil { t.Fatal(err) }
	if got.ActiveConnections != 3 { t.Fatalf("active connections = %d, want 3", got.ActiveConnections) }
	if got.ObservedAt.IsZero() { t.Fatal("expected server observation timestamp") }
	if len(got.Connections) != 2 || got.Connections[0].Username != "earlier" { t.Fatalf("connections were not ordered deterministically: %#v", got.Connections) }
}

func TestListenRefusesExistingPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.sock")
	if err := os.WriteFile(path, []byte("not a socket"), 0600); err != nil { t.Fatal(err) }
	if _, err := Listen(path, func() Snapshot { return Snapshot{} }, filepath.Join(t.TempDir(), "missing.log")); err == nil {
		t.Fatal("expected existing path to be refused")
	}
}
