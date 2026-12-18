package compactfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestManagerSharesAndRecoversAccountVolumes(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "volumes")
	manager, err := NewManager(ManagerConfig{BaseDir: root, RawCacheBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}

	first, err := manager.ForUser(ctx, 41)
	if err != nil {
		t.Fatal(err)
	}
	again, err := manager.ForUser(ctx, 41)
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Fatal("same account must reuse its process-owned CompactFS volume")
	}
	if err := first.Mkdir(ctx, "persisted", 0o750); err != nil {
		t.Fatal(err)
	}
	if err := manager.Check(ctx); err != nil {
		t.Fatalf("healthy manager readiness check: %v", err)
	}

	other, err := manager.ForUser(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Stat(ctx, "persisted"); !os.IsNotExist(err) {
		t.Fatalf("account volumes are not isolated: Stat error = %v", err)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ForUser(ctx, 41); err == nil {
		t.Fatal("closed manager accepted a new volume request")
	}
	if err := manager.Check(ctx); err == nil {
		t.Fatal("closed manager reported ready")
	}

	reopened, err := NewManager(ManagerConfig{BaseDir: root, RawCacheBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	recovered, err := reopened.ForUser(ctx, 41)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := recovered.Stat(ctx, "persisted")
	if err != nil {
		t.Fatal(err)
	}
	if !metadata.Directory || metadata.Mode.Perm() != 0o750 {
		t.Fatalf("recovered directory metadata = %#v", metadata)
	}
}

func TestManagerRejectsInvalidAccountAndCancelledContext(t *testing.T) {
	manager, err := NewManager(ManagerConfig{BaseDir: filepath.Join(t.TempDir(), "volumes")})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if _, err := manager.ForUser(context.Background(), 0); err == nil {
		t.Fatal("expected invalid account ID to be rejected")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := manager.ForUser(ctx, 1); err == nil {
		t.Fatal("expected cancelled context to be rejected")
	}
}

var _ storage.Filesystem = (*Filesystem)(nil)

func TestManagerEnforcesOpenVolumeLimit(t *testing.T) {
	manager, err := NewManager(ManagerConfig{BaseDir: filepath.Join(t.TempDir(), "volumes"), MaxOpenVolumes: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if _, err := manager.ForUser(context.Background(), 101); err != nil {
		t.Fatalf("open first account volume: %v", err)
	}
	if _, err := manager.ForUser(context.Background(), 101); err != nil {
		t.Fatalf("reusing an open account volume must not consume another slot: %v", err)
	}
	if _, err := manager.ForUser(context.Background(), 102); err == nil {
		t.Fatal("manager exceeded its configured open-volume limit")
	}
}

func TestManagerReadinessDetectsMissingStorageRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "volumes")
	manager, err := NewManager(ManagerConfig{BaseDir: root})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := manager.Check(context.Background()); err == nil {
		t.Fatal("manager reported ready after its storage root disappeared")
	}
}

func TestManagerRejectsNegativeCapacityConfiguration(t *testing.T) {
	if _, err := NewManager(ManagerConfig{BaseDir: filepath.Join(t.TempDir(), "volumes"), RawCacheBytes: -1}); err == nil {
		t.Fatal("negative raw cache capacity was accepted")
	}
	if _, err := NewManager(ManagerConfig{BaseDir: filepath.Join(t.TempDir(), "volumes"), MaxOpenVolumes: -1}); err == nil {
		t.Fatal("negative open-volume limit was accepted")
	}
}

func TestManagerRejectsBroadlyAccessibleStorageRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManager(ManagerConfig{BaseDir: root}); err == nil {
		t.Fatal("broadly accessible CompactFS root was accepted")
	}
}
