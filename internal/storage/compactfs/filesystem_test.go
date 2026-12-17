package compactfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func newTestFilesystem(t *testing.T) (*Engine, *Filesystem) {
	t.Helper()
	engine, err := Open(Config{BaseDir: t.TempDir(), AccountID: "adapter-test", RawCacheBytes: 64 << 20})
	if err != nil {
		t.Fatal(err)
	}
	filesystem, err := NewFilesystem(engine)
	if err != nil {
		_ = engine.Close()
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := filesystem.EnsureRoot(ctx); err != nil {
		_ = engine.Close()
		t.Fatal(err)
	}
	if err := filesystem.Recover(ctx); err != nil {
		_ = engine.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := filesystem.Close(); err != nil {
			t.Errorf("close CompactFS adapter: %v", err)
		}
	})
	return engine, filesystem
}

func writeCommitted(t *testing.T, filesystem *Filesystem, name string, data []byte) {
	t.Helper()
	writer, err := filesystem.BeginWrite(context.Background(), name, storage.WriteOptions{Mode: 0o640})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt(data, 0); err != nil || n != len(data) {
		_ = writer.Abort()
		t.Fatalf("write %s: n=%d err=%v", name, n, err)
	}
	if err := writer.Close(); err != nil {
		_ = writer.Abort()
		t.Fatalf("publish %s: %v", name, err)
	}
}

func readAll(t *testing.T, filesystem *Filesystem, name string) ([]byte, storage.Reader) {
	t.Helper()
	reader, err := filesystem.Read(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	metadata := reader.Metadata()
	buffer := make([]byte, metadata.Size)
	n, err := reader.ReadAt(buffer, 0)
	if err != nil && err != io.EOF {
		_ = reader.Close()
		t.Fatal(err)
	}
	return buffer[:n], reader
}

func TestFilesystemStagedPublicationAndStableReader(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	oldBytes := []byte("published version one")
	newBytes := []byte("published version two")
	writeCommitted(t, filesystem, "document.txt", oldBytes)

	oldReader, err := filesystem.Read(ctx, "document.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer oldReader.Close()

	writer, err := filesystem.BeginWrite(ctx, "document.txt", storage.WriteOptions{Mode: 0o600})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt(newBytes, 0); err != nil || n != len(newBytes) {
		_ = writer.Abort()
		t.Fatalf("write replacement: n=%d err=%v", n, err)
	}
	if err := writer.Sync(); err != nil {
		_ = writer.Abort()
		t.Fatalf("sync private writer: %v", err)
	}
	if state := writer.State(); !state.Active || state.Metadata.Name != "document.txt" {
		_ = writer.Abort()
		t.Fatalf("writer state before commit = %+v", state)
	}
	if _, err := filesystem.Stat(ctx, "document.txt"); err != nil {
		_ = writer.Abort()
		t.Fatalf("old destination disappeared before close: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("publish replacement: %v", err)
	}
	if state := writer.State(); state.Active {
		t.Fatalf("writer remains active after successful close: %+v", state)
	}

	oldView := make([]byte, len(oldBytes))
	if n, err := oldReader.ReadAt(oldView, 0); err != nil && err != io.EOF {
		t.Fatalf("read old snapshot: %v", err)
	} else if n != len(oldBytes) || !bytes.Equal(oldView, oldBytes) {
		t.Fatalf("open reader changed after replacement: got %q, want %q", oldView[:n], oldBytes)
	}
	got, newReader := readAll(t, filesystem, "document.txt")
	defer newReader.Close()
	if !bytes.Equal(got, newBytes) {
		t.Fatalf("published bytes = %q, want %q", got, newBytes)
	}
}

func TestFilesystemAbortPreserveAppendAndSparseTruncate(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()

	aborted, err := filesystem.BeginWrite(ctx, "aborted.txt", storage.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = aborted.WriteAt([]byte("must never publish"), 0)
	if err := aborted.Abort(); err != nil {
		t.Fatal(err)
	}
	if _, err := filesystem.Stat(ctx, "aborted.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("aborted file Stat error = %v, want not-exist", err)
	}

	writeCommitted(t, filesystem, "data.bin", []byte("abcdef"))
	preserve, err := filesystem.BeginWrite(ctx, "data.bin", storage.WriteOptions{PreserveExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := preserve.WriteAt([]byte("XY"), 2); err != nil || n != 2 {
		_ = preserve.Abort()
		t.Fatalf("random overwrite: n=%d err=%v", n, err)
	}
	if err := preserve.Close(); err != nil {
		t.Fatal(err)
	}
	got, reader := readAll(t, filesystem, "data.bin")
	_ = reader.Close()
	if !bytes.Equal(got, []byte("abXYef")) {
		t.Fatalf("preserved random write = %q, want abXYef", got)
	}

	appendWriter, err := filesystem.BeginWrite(ctx, "data.bin", storage.WriteOptions{Append: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := appendWriter.Append([]byte("++")); err != nil || n != 2 {
		_ = appendWriter.Abort()
		t.Fatalf("append: n=%d err=%v", n, err)
	}
	if err := appendWriter.Close(); err != nil {
		t.Fatal(err)
	}
	got, reader = readAll(t, filesystem, "data.bin")
	_ = reader.Close()
	if !bytes.Equal(got, []byte("abXYef++")) {
		t.Fatalf("append result = %q, want abXYef++", got)
	}

	sparse, err := filesystem.BeginWrite(ctx, "sparse.bin", storage.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := sparse.Truncate(12); err != nil {
		_ = sparse.Abort()
		t.Fatal(err)
	}
	if n, err := sparse.WriteAt([]byte("tail"), 8); err != nil || n != 4 {
		_ = sparse.Abort()
		t.Fatalf("sparse tail write: n=%d err=%v", n, err)
	}
	if err := sparse.Close(); err != nil {
		t.Fatal(err)
	}
	got, reader = readAll(t, filesystem, "sparse.bin")
	_ = reader.Close()
	want := []byte{0, 0, 0, 0, 0, 0, 0, 0, 't', 'a', 'i', 'l'}
	if !bytes.Equal(got, want) {
		t.Fatalf("sparse file = %v, want %v", got, want)
	}
}

func TestFilesystemExclusiveCreateAndOpenReaderAfterUnlink(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	writeCommitted(t, filesystem, "occupied.txt", []byte("keep me"))

	if _, err := filesystem.BeginWrite(ctx, "occupied.txt", storage.WriteOptions{Exclusive: true}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create on existing path = %v, want exist", err)
	}
	reader, err := filesystem.Read(ctx, "occupied.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := filesystem.Remove(ctx, "occupied.txt", false); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, len("keep me"))
	if n, err := reader.ReadAt(buffer, 0); err != nil && err != io.EOF {
		t.Fatalf("read after unlink: %v", err)
	} else if n != len(buffer) || string(buffer) != "keep me" {
		t.Fatalf("open reader after unlink = %q, want keep me", buffer[:n])
	}
}

func TestFilesystemHidesPrivateUploadsAndReapsAbandonedInodes(t *testing.T) {
	engine, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	tempDir, err := filesystem.lookupTempDirectory(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	orphan, err := filesystem.access.CreateData(ctx, tempDir.Inode, "upload-abandoned", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := orphan.CloseLocal(ctx); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	base := filepath.Dir(engine.root)
	reopenedEngine, err := Open(Config{BaseDir: base, AccountID: "adapter-test", RawCacheBytes: 64 << 20})
	if err != nil {
		t.Fatalf("reopen account engine: %v", err)
	}
	reopenedFS, err := NewFilesystem(reopenedEngine)
	if err != nil {
		_ = reopenedEngine.Close()
		t.Fatal(err)
	}
	if err := reopenedFS.Recover(ctx); err != nil {
		_ = reopenedFS.Close()
		t.Fatalf("recover abandoned upload: %v", err)
	}
	recoveredDir, err := reopenedFS.lookupTempDirectory(ctx, false)
	if err != nil {
		_ = reopenedFS.Close()
		t.Fatal(err)
	}
	entries, err := reopenedFS.access.ReadDirectory(ctx, recoveredDir.Inode, "", directoryPageSize)
	if err != nil {
		_ = reopenedFS.Close()
		t.Fatal(err)
	}
	if len(entries) != 0 {
		_ = reopenedFS.Close()
		t.Fatalf("abandoned upload entries remain after recovery: %+v", entries)
	}
	rootEntries, err := reopenedFS.List(ctx, "/")
	if err != nil {
		_ = reopenedFS.Close()
		t.Fatal(err)
	}
	for _, entry := range rootEntries {
		if entry.Name == privateTempDirectory {
			_ = reopenedFS.Close()
			t.Fatal("private upload directory leaked into SFTP listing")
		}
	}
	if _, err := reopenedFS.Stat(ctx, privateTempDirectory+"/upload-abandoned"); !errors.Is(err, os.ErrNotExist) {
		_ = reopenedFS.Close()
		t.Fatalf("private upload path Stat error = %v, want not-exist", err)
	}
	if err := reopenedFS.Close(); err != nil {
		t.Fatal(err)
	}
}
