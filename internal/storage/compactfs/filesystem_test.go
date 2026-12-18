package compactfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"sync"
	"strings"
	"syscall"

	"codelabs.co.zm/v-sftp/internal/storage"
	"github.com/lfhy/compactfs/fs/core"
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

type readCountingDataFile struct {
	core.DataFile
	mu    sync.Mutex
	calls int
	sizes []int
}

func (f *readCountingDataFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	f.mu.Lock()
	f.calls++
	f.sizes = append(f.sizes, len(p))
	f.mu.Unlock()
	return f.DataFile.ReadAt(ctx, p, off)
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
	createdMetadata, err := filesystem.Stat(ctx, "document.txt")
	if err != nil {
		t.Fatal(err)
	}
	if createdMetadata.Mode.Perm() != 0o640 {
		t.Fatalf("new file mode = %04o, want 0640", createdMetadata.Mode.Perm())
	}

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

func TestReaderCoalescesSequentialReadsAndPreservesRandomReadSemantics(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = byte((i*37 + 11) % 251)
	}
	writeCommitted(t, filesystem, "sequential.bin", payload)

	opened, err := filesystem.Read(context.Background(), "sequential.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	cached := opened.(*reader)
	counted := &readCountingDataFile{DataFile: cached.file}
	cached.file = counted

	buffer := make([]byte, 32<<10)
	for offset := 0; offset < len(payload); offset += len(buffer) {
		n, err := opened.ReadAt(buffer, int64(offset))
		want := min(len(buffer), len(payload)-offset)
		if n != want || (err != nil && err != io.EOF) {
			t.Fatalf("sequential read at %d: n=%d err=%v, want n=%d", offset, n, err, want)
		}
		if !bytes.Equal(buffer[:n], payload[offset:offset+n]) {
			t.Fatalf("sequential read at %d returned incorrect bytes", offset)
		}
	}
	counted.mu.Lock()
	calls := counted.calls
	counted.mu.Unlock()
	if calls > 5 {
		t.Fatalf("1 MiB sequential read used %d underlying reads, want at most 5", calls)
	}

	random := make([]byte, 19)
	randomOffset := int64(123456)
	if n, err := opened.ReadAt(random, randomOffset); err != nil || n != len(random) {
		t.Fatalf("random read: n=%d err=%v", n, err)
	}
	if !bytes.Equal(random, payload[randomOffset:randomOffset+int64(len(random))]) {
		t.Fatal("random read returned incorrect bytes")
	}

	tail := make([]byte, 32)
	n, err := opened.ReadAt(tail, int64(len(payload)-10))
	if n != 10 || err != io.EOF || !bytes.Equal(tail[:n], payload[len(payload)-10:]) {
		t.Fatalf("short read at EOF: n=%d err=%v bytes=%v", n, err, tail[:n])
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

func TestOpenWriterFollowsRename(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	if err := filesystem.Mkdir(ctx, "before", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := filesystem.Mkdir(ctx, "after", 0o755); err != nil {
		t.Fatal(err)
	}
	writer, err := filesystem.BeginWrite(ctx, "before/file", storage.WriteOptions{Mode: 0o644})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("survives rename")
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
		_ = writer.Abort()
		t.Fatalf("write open file: n=%d err=%v", n, err)
	}
	if err := filesystem.Rename(ctx, "before/file", "after/moved"); err != nil {
		_ = writer.Abort()
		t.Fatalf("rename active writer: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer after rename: %v", err)
	}
	if _, err := filesystem.Stat(ctx, "before/file"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old path after rename = %v, want not-exist", err)
	}
	got, reader := readAll(t, filesystem, "after/moved")
	_ = reader.Close()
	if !bytes.Equal(got, payload) {
		t.Fatalf("renamed writer content = %q, want %q", got, payload)
	}
}

func TestConcurrentExclusiveAndReplacementWritersHaveSingleWinner(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	const contenders = 24

	start := make(chan struct{})
	writers := make(chan storage.Writer, contenders)
	errs := make(chan error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			writer, err := filesystem.BeginWrite(ctx, "exclusive.bin", storage.WriteOptions{Exclusive: true})
			if err != nil {
				errs <- err
				return
			}
			writers <- writer
		}()
	}
	close(start)
	wg.Wait()
	close(writers)
	close(errs)
	var winners []storage.Writer
	for writer := range writers {
		winners = append(winners, writer)
	}
	if len(winners) != 1 {
		for _, writer := range winners {
			_ = writer.Abort()
		}
		t.Fatalf("exclusive-create winners = %d, want 1", len(winners))
	}
	for err := range errs {
		if !errors.Is(err, os.ErrExist) {
			_ = winners[0].Abort()
			t.Fatalf("exclusive-create conflict = %v, want os.ErrExist", err)
		}
	}
	if err := winners[0].Abort(); err != nil {
		t.Fatal(err)
	}

	writeCommitted(t, filesystem, "replace.bin", []byte("published version"))
	start = make(chan struct{})
	writers = make(chan storage.Writer, 2)
	errs = make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			writer, err := filesystem.BeginWrite(ctx, "replace.bin", storage.WriteOptions{PreserveExisting: true})
			if err != nil {
				errs <- err
				return
			}
			writers <- writer
		}()
	}
	close(start)
	wg.Wait()
	close(writers)
	close(errs)
	winners = winners[:0]
	for writer := range writers {
		winners = append(winners, writer)
	}
	if len(winners) != 1 {
		for _, writer := range winners {
			_ = writer.Abort()
		}
		t.Fatalf("replacement-writer winners = %d, want 1", len(winners))
	}
	for err := range errs {
		if !errors.Is(err, syscall.EBUSY) {
			_ = winners[0].Abort()
			t.Fatalf("replacement-writer conflict = %v, want EBUSY", err)
		}
	}
	if err := winners[0].Abort(); err != nil {
		t.Fatal(err)
	}
	got, reader := readAll(t, filesystem, "replace.bin")
	_ = reader.Close()
	if !bytes.Equal(got, []byte("published version")) {
		t.Fatalf("aborted replacement changed published file: %q", got)
	}
}

func TestFilesystemCloseAbortsActiveWriters(t *testing.T) {
	engine, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	writer, err := filesystem.BeginWrite(ctx, "unfinished.bin", storage.WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteAt([]byte("must not publish"), 0); err != nil {
		t.Fatal(err)
	}
	if err := filesystem.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("writer close after filesystem shutdown: %v", err)
	}

	reopened, err := Open(Config{BaseDir: filepath.Dir(engine.root), AccountID: "adapter-test", RawCacheBytes: 64 << 20})
	if err != nil {
		t.Fatal(err)
	}
	reopenedFS, err := NewFilesystem(reopened)
	if err != nil {
		_ = reopened.Close()
		t.Fatal(err)
	}
	if _, err := reopenedFS.Stat(ctx, "unfinished.bin"); !errors.Is(err, os.ErrNotExist) {
		_ = reopenedFS.Close()
		t.Fatalf("shutdown published unfinished writer: %v", err)
	}
	if err := reopenedFS.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExistingWriterTracksRenameAndMetadataReplacementPreservesReaders(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	if err := filesystem.Mkdir(ctx, "before", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := filesystem.Mkdir(ctx, "after", 0o755); err != nil {
		t.Fatal(err)
	}
	writeCommitted(t, filesystem, "before/file", []byte("original"))
	oldReader, err := filesystem.Read(ctx, "before/file")
	if err != nil {
		t.Fatal(err)
	}
	defer oldReader.Close()

	writer, err := filesystem.BeginWrite(ctx, "before/file", storage.WriteOptions{PreserveExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteAt([]byte("X"), 0); err != nil {
		_ = writer.Abort()
		t.Fatal(err)
	}
	if err := filesystem.Remove(ctx, "before/file", false); !errors.Is(err, syscall.EBUSY) {
		_ = writer.Abort()
		t.Fatalf("remove with active writer = %v, want EBUSY", err)
	}
	if err := filesystem.Rename(ctx, "before/file", "after/moved"); err != nil {
		_ = writer.Abort()
		t.Fatalf("rename existing open inode: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("publish writer after existing-inode rename: %v", err)
	}
	old := make([]byte, len("original"))
	if n, err := oldReader.ReadAt(old, 0); err != nil && err != io.EOF {
		t.Fatal(err)
	} else if n != len(old) || string(old) != "original" {
		t.Fatalf("original open reader after rename = %q, want original", old[:n])
	}
	got, reader := readAll(t, filesystem, "after/moved")
	_ = reader.Close()
	if string(got) != "Xriginal" {
		t.Fatalf("renamed writer result = %q, want Xriginal", got)
	}

	stableReader, err := filesystem.Read(ctx, "after/moved")
	if err != nil {
		t.Fatal(err)
	}
	defer stableReader.Close()
	size := int64(4)
	mode := os.FileMode(0o600)
	if err := filesystem.SetMetadata(ctx, "after/moved", storage.MetadataUpdate{Size: &size, Mode: &mode}); err != nil {
		t.Fatal(err)
	}
	stable := make([]byte, len("Xriginal"))
	if n, err := stableReader.ReadAt(stable, 0); err != nil && err != io.EOF {
		t.Fatal(err)
	} else if n != len(stable) || string(stable) != "Xriginal" {
		t.Fatalf("reader changed after metadata replacement = %q, want Xriginal", stable[:n])
	}
	got, reader = readAll(t, filesystem, "after/moved")
	_ = reader.Close()
	if string(got) != "Xrig" {
		t.Fatalf("truncated metadata replacement = %q, want Xrig", got)
	}
}

func TestCleanStoragePathRejectsParentComponents(t *testing.T) {
	for _, input := range []string{"../escape", "nested/../escape", "/../../etc", "nested/.."} {
		if _, err := cleanStoragePath(input); !errors.Is(err, syscall.EPERM) {
			t.Errorf("cleanStoragePath(%q) error = %v, want EPERM", input, err)
		}
	}
	for input, want := range map[string]string{"/": "", "/nested/file": "nested/file", "nested//file": "nested/file"} {
		got, err := cleanStoragePath(input)
		if err != nil {
			t.Errorf("cleanStoragePath(%q): %v", input, err)
			continue
		}
		if got != want { t.Errorf("cleanStoragePath(%q) = %q, want %q", input, got, want) }
	}
}

func TestOwnershipMetadataChangesAreRejectedWithoutPublishing(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	writeCommitted(t, filesystem, "owned.bin", []byte("original"))
	uid := uint32(1001)
	if err := filesystem.SetMetadata(ctx, "owned.bin", storage.MetadataUpdate{UID: &uid}); !errors.Is(err, storage.ErrUnsupportedMetadata) {
		t.Fatalf("SetMetadata UID error = %v, want ErrUnsupportedMetadata", err)
	}
	writer, err := filesystem.BeginWrite(ctx, "owned.bin", storage.WriteOptions{PreserveExisting: true, RequireExisting: true})
	if err != nil { t.Fatal(err) }
	gid := uint32(1001)
	if err := writer.SetMetadata(storage.MetadataUpdate{GID: &gid}); !errors.Is(err, storage.ErrUnsupportedMetadata) {
		_ = writer.Abort()
		t.Fatalf("Writer.SetMetadata GID error = %v, want ErrUnsupportedMetadata", err)
	}
	if err := writer.Abort(); err != nil { t.Fatal(err) }
	got, reader := readAll(t, filesystem, "owned.bin")
	_ = reader.Close()
	if string(got) != "original" { t.Fatalf("ownership rejection changed file content to %q", got) }
}

func TestExclusivePublicationConflictLeavesDestinationUntouched(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	writer, err := filesystem.BeginWrite(ctx, "exclusive-race.bin", storage.WriteOptions{Exclusive: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteAt([]byte("private candidate"), 0); err != nil {
		_ = writer.Abort()
		t.Fatal(err)
	}
	tempDir, err := filesystem.lookupTempDirectory(ctx, false)
	if err != nil {
		_ = writer.Abort()
		t.Fatal(err)
	}
	external, err := filesystem.access.CreateData(ctx, RootInode, "exclusive-race.bin", 0)
	if err != nil {
		_ = writer.Abort()
		t.Fatal(err)
	}
	if _, err := external.WriteAt(ctx, []byte("winner"), 0); err != nil {
		_ = external.CloseLocal(ctx)
		_ = writer.Abort()
		t.Fatal(err)
	}
	if err := external.CloseLocal(ctx); err != nil {
		_ = writer.Abort()
		t.Fatal(err)
	}
	if err := writer.Close(); !errors.Is(err, os.ErrExist) {
		_ = writer.Abort()
		t.Fatalf("exclusive publication conflict = %v, want os.ErrExist", err)
	}
	if state := writer.State(); !state.Active {
		_ = writer.Abort()
		t.Fatalf("failed publication lost active writer state: %+v", state)
	}
	got, reader := readAll(t, filesystem, "exclusive-race.bin")
	_ = reader.Close()
	if !bytes.Equal(got, []byte("winner")) {
		_ = writer.Abort()
		t.Fatalf("exclusive conflict changed destination: %q", got)
	}
	if err := writer.Abort(); err != nil {
		t.Fatal(err)
	}
	entries, err := filesystem.access.ReadDirectory(ctx, tempDir.Inode, "", directoryPageSize)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("aborted failed publication left private temporary entries: %+v", entries)
	}
}

func TestRemoveDirectoryRejectsActiveChildWriter(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	if err := filesystem.Mkdir(ctx, "active-parent", 0o700); err != nil {
		t.Fatal(err)
	}
	writer, err := filesystem.BeginWrite(ctx, "active-parent/pending.bin", storage.WriteOptions{Mode: 0o600})
	if err != nil {
		t.Fatal(err)
	}
	if err := filesystem.Remove(ctx, "active-parent", true); !errors.Is(err, syscall.EBUSY) {
		t.Fatalf("remove directory with active child writer = %v, want EBUSY", err)
	}
	if err := writer.Abort(); err != nil {
		t.Fatalf("abort child writer: %v", err)
	}
	if err := filesystem.Remove(ctx, "active-parent", true); err != nil {
		t.Fatalf("remove empty directory after writer abort: %v", err)
	}
}

func TestSetMetadataSupportsDirectoryModeAndTimestamps(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	if err := filesystem.Mkdir(ctx, "metadata-dir", 0o755); err != nil {
		t.Fatal(err)
	}
	mode := os.FileMode(0o700)
	modTime := time.Date(2026, 12, 18, 4, 30, 0, 0, time.UTC)
	accessTime := time.Date(2026, 12, 17, 3, 20, 0, 0, time.UTC)
	if err := filesystem.SetMetadata(ctx, "metadata-dir", storage.MetadataUpdate{
		Mode: &mode, ModTime: &modTime, AccessTime: &accessTime,
	}); err != nil {
		t.Fatalf("set directory metadata: %v", err)
	}
	got, err := filesystem.Stat(ctx, "metadata-dir")
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode.Perm() != mode.Perm() || !got.ModTime.Equal(modTime) || !got.AccessTime.Equal(accessTime) {
		t.Fatalf("directory metadata=%#v, want mode=%04o mtime=%s atime=%s", got, mode.Perm(), modTime, accessTime)
	}
	size := int64(1)
	if err := filesystem.SetMetadata(ctx, "metadata-dir", storage.MetadataUpdate{Size: &size}); !errors.Is(err, syscall.EISDIR) {
		t.Fatalf("directory size update=%v, want EISDIR", err)
	}
	if err := filesystem.Close(); err != nil {
		t.Fatalf("close filesystem: %v", err)
	}
	if err := filesystem.SetMetadata(ctx, "metadata-dir", storage.MetadataUpdate{Mode: &mode}); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("directory metadata update after close=%v, want os.ErrClosed", err)
	}
}

func TestNamespacePreservesUnicodeNormalizationAndCaseDistinctions(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	names := []string{"é", "e\u0301", "Case", "case", "back\\slash"}
	entries := make(map[string]string, len(names))
	for _, name := range names {
		if err := filesystem.Mkdir(ctx, name, 0o755); err != nil {
			t.Fatalf("create %q: %v", name, err)
		}
		entry, err := filesystem.Stat(ctx, name)
		if err != nil {
			t.Fatalf("stat %q: %v", name, err)
		}
		entries[name] = entry.ID
	}
	for i, left := range names {
		for _, right := range names[i+1:] {
			if entries[left] == entries[right] {
				t.Fatalf("distinct names %q and %q collapsed to node ID %q", left, right, entries[left])
			}
		}
	}
}

func TestRenameAcrossDirectoriesAndDirectorySubtrees(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	for _, dir := range []string{"source", "destination", "source/sub"} {
		if err := filesystem.Mkdir(ctx, dir, 0700); err != nil { t.Fatal(err) }
	}
	writeCommitted(t, filesystem, "source/sub/move.bin", []byte("cross-directory rename"))
	if err := filesystem.Rename(ctx, "source/sub/move.bin", "destination/move.bin"); err != nil {
		t.Fatalf("rename across directories: %v", err)
	}
	got, reader := readAll(t, filesystem, "destination/move.bin")
	_ = reader.Close()
	if string(got) != "cross-directory rename" { t.Fatalf("cross-directory rename content=%q", got) }

	writeCommitted(t, filesystem, "source/sub/keep.bin", []byte("directory subtree"))
	if err := filesystem.Rename(ctx, "source", "renamed"); err != nil {
		t.Fatalf("rename non-empty directory: %v", err)
	}
	got, reader = readAll(t, filesystem, "renamed/sub/keep.bin")
	_ = reader.Close()
	if string(got) != "directory subtree" { t.Fatalf("directory rename content=%q", got) }
}

func TestConcurrentWritersToDifferentFilesDoNotInterfere(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	if err := filesystem.Mkdir(ctx, "shared", 0700); err != nil { t.Fatal(err) }
	type writeJob struct { path string; payload []byte }
	jobs := []writeJob{
		{path: "shared/left.bin", payload: bytes.Repeat([]byte("LEFT"), 4096)},
		{path: "shared/right.bin", payload: bytes.Repeat([]byte("RIGHT"), 4096)},
	}
	writers := make([]storage.Writer, len(jobs))
	for i, job := range jobs {
		writer, err := filesystem.BeginWrite(ctx, job.path, storage.WriteOptions{Mode: 0600})
		if err != nil { t.Fatal(err) }
		writers[i] = writer
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(jobs)*2)
	for i, job := range jobs {
		wg.Add(1)
		go func(i int, job writeJob) {
			defer wg.Done()
			if n, err := writers[i].WriteAt(job.payload, 0); err != nil || n != len(job.payload) {
				errs <- fmt.Errorf("write %s: n=%d err=%v", job.path, n, err)
				_ = writers[i].Abort()
				return
			}
			if err := writers[i].Close(); err != nil { errs <- fmt.Errorf("close %s: %w", job.path, err) }
		}(i, job)
	}
	wg.Wait()
	close(errs)
	for err := range errs { t.Error(err) }
	for _, job := range jobs {
		got, reader := readAll(t, filesystem, job.path)
		_ = reader.Close()
		if !bytes.Equal(got, job.payload) { t.Errorf("%s content was cross-contaminated or incomplete", job.path) }
	}
}

func TestDirectoryListingsRemainCoherentDuringConcurrentMutations(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	if err := filesystem.Mkdir(ctx, "listing", 0700); err != nil { t.Fatal(err) }
	var writers sync.WaitGroup
	var readers sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	recordErr := func(err error) {
		if err == nil { return }
		errMu.Lock()
		if firstErr == nil { firstErr = err }
		errMu.Unlock()
	}
	for worker := 0; worker < 3; worker++ {
		writers.Add(1)
		go func(worker int) {
			defer writers.Done()
			for i := 0; i < 40; i++ {
				name := fmt.Sprintf("listing/w%d-%d", worker, i)
				writer, err := filesystem.BeginWrite(ctx, name, storage.WriteOptions{Mode: 0600})
				if err != nil { recordErr(err); return }
				if _, err := writer.WriteAt([]byte("entry"), 0); err != nil { _ = writer.Abort(); recordErr(err); return }
				if err := writer.Close(); err != nil { recordErr(err); return }
				renamed := name + ".renamed"
				if err := filesystem.Rename(ctx, name, renamed); err != nil { recordErr(err); return }
				if err := filesystem.Remove(ctx, renamed, false); err != nil { recordErr(err); return }
			}
		}(worker)
	}
	for reader := 0; reader < 3; reader++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for i := 0; i < 120; i++ {
				entries, err := filesystem.List(ctx, "listing")
				if err != nil { recordErr(err); return }
				seen := make(map[string]struct{}, len(entries))
				for _, entry := range entries {
					if entry.Name == "" || strings.Contains(entry.Name, "/") {
						recordErr(fmt.Errorf("listing returned invalid child name %q", entry.Name))
						return
					}
					if _, exists := seen[entry.Name]; exists {
						recordErr(fmt.Errorf("listing returned duplicate child %q", entry.Name))
						return
					}
					seen[entry.Name] = struct{}{}
				}
			}
		}()
	}
	writers.Wait()
	readers.Wait()
	if firstErr != nil { t.Fatal(firstErr) }
}



// TestCompactFSAdapterCrashHelper is a subprocess fixture. It deliberately
// exits without running cleanup so recovery is tested against process death,
// not a graceful Close path.
func TestCompactFSAdapterCrashHelper(t *testing.T) {
	base := os.Getenv("V_SFTP_ADAPTER_CRASH_ROOT")
	if base == "" { return }
	stage := os.Getenv("V_SFTP_ADAPTER_CRASH_STAGE")
	engine, err := Open(Config{BaseDir: base, AccountID: "adapter-crash", RawCacheBytes: 64 << 20})
	if err != nil { t.Fatal(err) }
	filesystem, err := NewFilesystem(engine)
	if err != nil { t.Fatal(err) }
	ctx := context.Background()
	if err := filesystem.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	if err := filesystem.Recover(ctx); err != nil { t.Fatal(err) }
	writer, err := filesystem.BeginWrite(ctx, "document.bin", storage.WriteOptions{PreserveExisting: true})
	if err != nil { t.Fatal(err) }
	replacement := []byte("replacement survives only after publication")
	if n, err := writer.WriteAt(replacement, 0); err != nil || n != len(replacement) {
		t.Fatalf("write replacement: n=%d err=%v", n, err)
	}
	if err := writer.Sync(); err != nil { t.Fatalf("sync staged replacement: %v", err) }
	if stage == "after-close" {
		if err := writer.Close(); err != nil { t.Fatalf("publish replacement: %v", err) }
	} else if stage != "after-sync" {
		t.Fatalf("unknown crash stage %q", stage)
	}
	// Bypass filesystem/engine close and all deferred cleanup.
	os.Exit(0)
}

func TestCompactFSAdapterProcessCrashPublicationBoundaries(t *testing.T) {
	for _, stage := range []string{"after-sync", "after-close"} {
		t.Run(stage, func(t *testing.T) {
			base := t.TempDir()
			engine, err := Open(Config{BaseDir: base, AccountID: "adapter-crash", RawCacheBytes: 64 << 20})
			if err != nil { t.Fatal(err) }
			filesystem, err := NewFilesystem(engine)
			if err != nil { _ = engine.Close(); t.Fatal(err) }
			ctx := context.Background()
			if err := filesystem.EnsureRoot(ctx); err != nil { _ = filesystem.Close(); t.Fatal(err) }
			if err := filesystem.Recover(ctx); err != nil { _ = filesystem.Close(); t.Fatal(err) }
			original := []byte("previous committed version remains atomic")
			writeCommitted(t, filesystem, "document.bin", original)
			if err := filesystem.Close(); err != nil { t.Fatal(err) }

			command := exec.Command(os.Args[0], "-test.run=^TestCompactFSAdapterCrashHelper$")
			command.Env = append(os.Environ(),
				"V_SFTP_ADAPTER_CRASH_ROOT="+base,
				"V_SFTP_ADAPTER_CRASH_STAGE="+stage,
			)
			output, err := command.CombinedOutput()
			if err != nil { t.Fatalf("crash-writer subprocess failed: %v\\n%s", err, output) }

			reopenedEngine, err := Open(Config{BaseDir: base, AccountID: "adapter-crash", RawCacheBytes: 64 << 20})
			if err != nil { t.Fatalf("reopen after process termination: %v", err) }
			reopenedFS, err := NewFilesystem(reopenedEngine)
			if err != nil { _ = reopenedEngine.Close(); t.Fatal(err) }
			if err := reopenedFS.Recover(ctx); err != nil { _ = reopenedFS.Close(); t.Fatalf("recover abandoned staging: %v", err) }
			got, reader := readAll(t, reopenedFS, "document.bin")
			if err := reader.Close(); err != nil { _ = reopenedFS.Close(); t.Fatal(err) }
			want := original
			if stage == "after-close" { want = []byte("replacement survives only after publication") }
			if !bytes.Equal(got, want) {
				_ = reopenedFS.Close()
				t.Fatalf("recovered namespace after %s = %q, want %q", stage, got, want)
			}
			tempDir, err := reopenedFS.lookupTempDirectory(ctx, false)
			if err != nil { _ = reopenedFS.Close(); t.Fatalf("lookup private staging directory: %v", err) }
			entries, err := reopenedFS.access.ReadDirectory(ctx, tempDir.Inode, "", directoryPageSize)
			if err != nil { _ = reopenedFS.Close(); t.Fatal(err) }
			if len(entries) != 0 {
				_ = reopenedFS.Close()
				t.Fatalf("staging entries remain after %s recovery: %+v", stage, entries)
			}
			if err := reopenedFS.Close(); err != nil { t.Fatal(err) }
		})
	}
}


type injectedDataFileError struct {
	core.DataFile
	writeErr error
	syncErr error
}

func (f *injectedDataFileError) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.writeErr != nil { return 0, f.writeErr }
	return f.DataFile.WriteAt(ctx, p, off)
}

func (f *injectedDataFileError) Sync(ctx context.Context, dataOnly bool) error {
	if f.syncErr != nil { return f.syncErr }
	return f.DataFile.Sync(ctx, dataOnly)
}

func TestDiskCapacityErrorsPropagateAndNeverPublishFailedUpload(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	previous := []byte("last committed version")
	writeCommitted(t, filesystem, "capacity.bin", previous)

	cases := []struct {
		name string
		writeErr error
		syncErr error
	}{
		{name: "filesystem full during write", writeErr: syscall.ENOSPC},
		{name: "filesystem quota exhausted during sync", syncErr: syscall.EDQUOT},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			writerValue, err := filesystem.BeginWrite(ctx, "capacity.bin", storage.WriteOptions{Mode: 0o640})
			if err != nil { t.Fatal(err) }
			writer := writerValue.(*writer)
			writer.file = &injectedDataFileError{DataFile: writer.file, writeErr: testCase.writeErr, syncErr: testCase.syncErr}
			payload := []byte("replacement must not be published")
			if n, err := writer.WriteAt(payload, 0); err != nil {
				if !errors.Is(err, testCase.writeErr) || n != 0 { t.Fatalf("write result n=%d err=%v, want %v", n, err, testCase.writeErr) }
			} else {
				if n != len(payload) { t.Fatalf("short staged write: %d", n) }
				if err := writer.Sync(); !errors.Is(err, testCase.syncErr) { t.Fatalf("sync error = %v, want %v", err, testCase.syncErr) }
			}
			if err := writer.Abort(); err != nil { t.Fatalf("abort failed staged upload: %v", err) }
			got, reader := readAll(t, filesystem, "capacity.bin")
			_ = reader.Close()
			if !bytes.Equal(got, previous) { t.Fatalf("failed capacity operation changed published file: got %q want %q", got, previous) }
		})
	}
}

func TestCompactErrorMappingPreservesCapacityFailures(t *testing.T) {
	for _, capacityErr := range []error{syscall.ENOSPC, syscall.EDQUOT} {
		if got := mapCompactError(capacityErr); !errors.Is(got, capacityErr) {
			t.Errorf("mapCompactError(%v) = %v; capacity failure must remain observable", capacityErr, got)
		}
	}
}


type failingMetadataSyncAccess struct {
	core.Access
	syncErr error
}

func (a *failingMetadataSyncAccess) SyncMetadata(context.Context) error { return a.syncErr }

func TestMetadataCommitCapacityFailureReturnsAmbiguousCommitError(t *testing.T) {
	_, filesystem := newTestFilesystem(t)
	ctx := context.Background()
	previous := []byte("previous committed value")
	replacement := []byte("replacement visible before failed metadata barrier")
	writeCommitted(t, filesystem, "metadata-capacity.bin", previous)

	filesystem.access = &failingMetadataSyncAccess{Access: filesystem.access, syncErr: syscall.ENOSPC}
	writerValue, err := filesystem.BeginWrite(ctx, "metadata-capacity.bin", storage.WriteOptions{Mode: 0o640})
	if err != nil { t.Fatal(err) }
	writer := writerValue.(*writer)
	if n, err := writer.WriteAt(replacement, 0); err != nil || n != len(replacement) {
		t.Fatalf("write replacement: n=%d err=%v", n, err)
	}
	if err := writer.Close(); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Close error = %v, want ENOSPC from namespace durability barrier", err)
	}
	if err := writer.Close(); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("repeated Close error = %v, want retained ENOSPC result", err)
	}
	got, reader := readAll(t, filesystem, "metadata-capacity.bin")
	_ = reader.Close()
	if !bytes.Equal(got, replacement) {
		t.Fatalf("expected rename to be visible in the live namespace despite failed durability barrier: got %q", got)
	}
}
