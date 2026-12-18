package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
	"codelabs.co.zm/v-sftp/internal/storage"
	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

func openTestFilesystem(t *testing.T, root, account string) *compactstorage.Filesystem {
	t.Helper()
	engine, err := compactstorage.Open(compactstorage.Config{BaseDir: root, AccountID: account, RawCacheBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	filesystem, err := compactstorage.NewFilesystem(engine)
	if err != nil {
		_ = engine.Close()
		t.Fatal(err)
	}
	if err := filesystem.EnsureRoot(context.Background()); err != nil {
		_ = filesystem.Close()
		t.Fatal(err)
	}
	if err := filesystem.Recover(context.Background()); err != nil {
		_ = filesystem.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := filesystem.Close(); err != nil {
			t.Errorf("close test filesystem: %v", err)
		}
	})
	return filesystem
}

func TestMigrationCopiesVerifiesAndSkipsIdenticalFiles(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	sourceEngine, err := couchbasestorage.Open(filepath.Join(root, "source"), "legacy-source")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sourceEngine.Close(); err != nil { t.Errorf("close legacy source: %v", err) }
	})
	accountID, err := sourceEngine.Accounts().CreatePassword(ctx, "legacy-user", "Legacy User", "ops", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	source := sourceEngine.ForUser(accountID)
	if err := source.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	destination := openTestFilesystem(t, filepath.Join(root, "destination"), "destination")

	if err := source.Mkdir(ctx, "nested", 0o750); err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("compactfs-migration-"), 90000)
	writer, err := source.BeginWrite(ctx, "nested/payload.bin", storage.WriteOptions{Mode: 0o640, Exclusive: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt(content, 0); err != nil || n != len(content) {
		t.Fatalf("write source: n=%d err=%v", n, err)
	}
	modTime := time.Unix(1_700_000_000, 0).UTC()
	accessTime := time.Unix(1_700_000_100, 0).UTC()
	mode := os.FileMode(0o640)
	if err := writer.SetMetadata(storage.MetadataUpdate{Mode: &mode, ModTime: &modTime, AccessTime: &accessTime}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	var stats migrationStats
	if err := migrateDirectory(ctx, source, destination, ".", &stats); err != nil {
		t.Fatal(err)
	}
	if stats.Directories != 1 || stats.Files != 1 || stats.Bytes != int64(len(content)) {
		t.Fatalf("migration stats = %#v", stats)
	}
	migratedDirectory, err := destination.Stat(ctx, "nested")
	if err != nil {
		t.Fatal(err)
	}
	if !migratedDirectory.Directory || migratedDirectory.Mode.Perm() != 0o750 {
		t.Fatalf("migrated directory metadata = directory:%v mode:%04o; want directory:true mode:0750", migratedDirectory.Directory, migratedDirectory.Mode.Perm())
	}
	reader, err := destination.Read(ctx, "nested/payload.bin")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(content))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("read migrated file: n=%d err=%v", n, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatal("migrated file content differs from source")
	}

	var second migrationStats
	if err := migrateDirectory(ctx, source, destination, ".", &second); err != nil {
		t.Fatal(err)
	}
	if second.Skipped != 1 || second.Files != 0 {
		t.Fatalf("identical destination was not skipped: %#v", second)
	}

	migrated, err := destination.Stat(ctx, "nested/payload.bin")
	if err != nil {
		t.Fatal(err)
	}
	if migrated.Mode.Perm() != mode.Perm() || !migrated.ModTime.Equal(modTime) || !migrated.AccessTime.Equal(accessTime) {
		t.Fatalf("migrated metadata = mode %04o modtime %v atime %v; want mode %04o modtime %v atime %v",
			migrated.Mode.Perm(), migrated.ModTime, migrated.AccessTime, mode.Perm(), modTime, accessTime)
	}

	// Matching bytes alone are insufficient to call a partial migration complete.
	wrongMode := os.FileMode(0o600)
	if err := destination.SetMetadata(ctx, "nested/payload.bin", storage.MetadataUpdate{Mode: &wrongMode}); err != nil {
		t.Fatal(err)
	}
	_, skipped, _, err := migrateFile(ctx, source, destination, "nested/payload.bin", storage.Metadata{})
	if err == nil || skipped {
		t.Fatalf("migration accepted matching bytes with mismatched metadata: skipped=%v err=%v", skipped, err)
	}
}

func TestMigrationRefusesDirectoryModeConflict(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := openTestFilesystem(t, filepath.Join(root, "source"), "source")
	destination := openTestFilesystem(t, filepath.Join(root, "destination"), "destination")
	if err := source.Mkdir(ctx, "restricted", 0o750); err != nil {
		t.Fatal(err)
	}
	if err := destination.Mkdir(ctx, "restricted", 0o700); err != nil {
		t.Fatal(err)
	}
	var stats migrationStats
	if err := migrateDirectory(ctx, source, destination, ".", &stats); err == nil {
		t.Fatal("migration accepted a destination directory with mismatched permissions")
	}
}

func TestMigrationRefusesDifferentExistingDestination(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	source := openTestFilesystem(t, filepath.Join(root, "source"), "source")
	destination := openTestFilesystem(t, filepath.Join(root, "destination"), "destination")

	for fs, data := range map[*compactstorage.Filesystem]string{
		source: "source-content",
		destination: "different-content",
	} {
		writer, err := fs.BeginWrite(ctx, "file.bin", storage.WriteOptions{Mode: 0o600, Exclusive: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.WriteAt([]byte(data), 0); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	_, _, _, err := migrateFile(ctx, source, destination, "file.bin", storage.Metadata{})
	if err == nil {
		t.Fatal("migration overwrote a destination with different content")
	}
	reader, err := destination.Read(ctx, "file.bin")
	if err != nil {
		t.Fatalf("destination disappeared after rejected overwrite: %v", err)
	}
	got := make([]byte, len("different-content"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("read preserved destination: n=%d err=%v", n, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if string(got) != "different-content" {
		t.Fatalf("destination was changed: %q", got)
	}
}

func TestMigrationAcceptsAccountWithoutLegacyRoot(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	sourceEngine, err := couchbasestorage.Open(filepath.Join(root, "source"), "empty-account")
	if err != nil { t.Fatal(err) }
	defer sourceEngine.Close()
	accountID, err := sourceEngine.Accounts().CreatePassword(ctx, "empty-user", "Empty User", "ops", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	destination := openTestFilesystem(t, filepath.Join(root, "destination"), "destination")
	var stats migrationStats
	if err := migrateDirectory(ctx, sourceEngine.ForUser(accountID), destination, ".", &stats); err != nil {
		t.Fatalf("empty legacy home should migrate as empty: %v", err)
	}
	if stats.Files != 0 || stats.Directories != 0 || stats.Bytes != 0 {
		t.Fatalf("unexpected migration stats for empty home: %#v", stats)
	}
}
