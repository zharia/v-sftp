package compactfs

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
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


type managerResourceSnapshot struct {
	ResidentBytes int64
	OpenFDs int
	MetadataDBHandles int
	RawWritebackHandles int
	Goroutines int
}

func readManagerResourceSnapshot(t *testing.T) managerResourceSnapshot {
	t.Helper()
	snapshot := managerResourceSnapshot{Goroutines: runtime.NumGoroutine()}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil { t.Fatal(err) }
	for _, line := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kib, err := strconv.ParseInt(fields[1], 10, 64)
				if err != nil { t.Fatal(err) }
				snapshot.ResidentBytes = kib * 1024
			}
		}
	}
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil { t.Fatal(err) }
	snapshot.OpenFDs = len(fds)
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if err != nil { continue }
		if strings.HasSuffix(target, "/metadata.db") { snapshot.MetadataDBHandles++ }
		if strings.Contains(target, "/raw-writeback/") { snapshot.RawWritebackHandles++ }
	}
	return snapshot
}

func compactFSDiskFootprint(t *testing.T, root string) map[string]int64 {
	t.Helper()
	footprint := map[string]int64{"metadata": 0, "immutable_objects": 0, "raw_writeback": 0, "other": 0}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil { return err }
		if entry.IsDir() { return nil }
		info, err := entry.Info()
		if err != nil { return err }
		rel, err := filepath.Rel(root, path)
		if err != nil { return err }
		switch {
		case strings.HasSuffix(rel, "metadata.db"):
			footprint["metadata"] += info.Size()
		case strings.Contains(rel, string(os.PathSeparator)+"objects"+string(os.PathSeparator)):
			footprint["immutable_objects"] += info.Size()
		case strings.Contains(rel, string(os.PathSeparator)+"raw-writeback"+string(os.PathSeparator)):
			footprint["raw_writeback"] += info.Size()
		default:
			footprint["other"] += info.Size()
		}
		return nil
	})
	if err != nil { t.Fatal(err) }
	return footprint
}

func TestManagerResourceEnvelopeAtConfiguredVolumeLimit(t *testing.T) {
	if runtime.GOOS != "linux" { t.Skip("resource envelope currently uses Linux /proc") }
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "volumes")
	const volumeCount = 32
	manager, err := NewManager(ManagerConfig{BaseDir: root, RawCacheBytes: 4 << 20, MaxOpenVolumes: volumeCount})
	if err != nil { t.Fatal(err) }
	defer manager.Close()

	before := readManagerResourceSnapshot(t)
	payload := bytes.Repeat([]byte("v-sftp-capacity"), 4096)
	for accountID := 1; accountID <= volumeCount; accountID++ {
		filesystemValue, err := manager.ForUser(ctx, accountID)
		if err != nil { t.Fatalf("open account volume %d: %v", accountID, err) }
		filesystem := filesystemValue.(*Filesystem)
		writer, err := filesystem.BeginWrite(ctx, fmt.Sprintf("capacity-%02d.bin", accountID), storage.WriteOptions{Mode: 0600})
		if err != nil { t.Fatalf("begin account %d write: %v", accountID, err) }
		if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
			t.Fatalf("write account %d payload: n=%d err=%v", accountID, n, err)
		}
		if err := writer.Close(); err != nil { t.Fatalf("publish account %d payload: %v", accountID, err) }
		if err := filesystem.engine.SyncBackend(ctx); err != nil { t.Fatalf("sync account %d immutable objects: %v", accountID, err) }
	}
	after := readManagerResourceSnapshot(t)
	footprint := compactFSDiskFootprint(t, root)
	t.Logf("CompactFS capacity envelope volumes=%d raw_cache_configured_bytes=%d", volumeCount, volumeCount*(4<<20))
	t.Logf("process resources before=%+v after=%+v delta_rss_bytes=%d delta_fds=%d delta_goroutines=%d", before, after, after.ResidentBytes-before.ResidentBytes, after.OpenFDs-before.OpenFDs, after.Goroutines-before.Goroutines)
	t.Logf("open_handles metadata_db=%d raw_writeback=%d", after.MetadataDBHandles, after.RawWritebackHandles)
	t.Logf("disk_footprint_bytes metadata=%d immutable_objects=%d raw_writeback=%d other=%d", footprint["metadata"], footprint["immutable_objects"], footprint["raw_writeback"], footprint["other"])
	if after.MetadataDBHandles < volumeCount {
		t.Fatalf("expected at least one open metadata DB handle per volume: got %d want >=%d", after.MetadataDBHandles, volumeCount)
	}
	if after.OpenFDs <= before.OpenFDs || after.ResidentBytes <= 0 {
		t.Fatalf("resource snapshot did not capture opened volumes: before=%+v after=%+v", before, after)
	}
}
