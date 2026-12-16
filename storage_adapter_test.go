package main

import (
	"io"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestSQLStorageAdapterReadReturnsStableContentAndMetadataSnapshot(t *testing.T) {
	dbfs, db := testDatabaseFS(t)
	defer db.Close()
	if err := dbfs.mkdir("snapshot", 0755); err != nil { t.Fatal(err) }

	first, err := dbfs.writeMode("snapshot/file.bin", 0600)
	if err != nil { t.Fatal(err) }
	if _, err := first.WriteAt([]byte("original"), 0); err != nil { t.Fatal(err) }
	if err := first.(*dbWriter).Close(); err != nil { t.Fatal(err) }

	adapter := &sqlFilesystemAdapter{backend:dbfs}
	oldReader, err := adapter.Read(t.Context(), "snapshot/file.bin")
	if err != nil { t.Fatal(err) }
	oldMeta := oldReader.Metadata()
	if oldMeta.ID == "" || oldMeta.Size != int64(len("original")) || oldMeta.Mode.Perm() != 0600 || oldMeta.Revision == 0 {
		t.Fatalf("unexpected original snapshot metadata: %+v", oldMeta)
	}

	replacement, err := dbfs.writeMode("snapshot/file.bin", 0644)
	if err != nil { t.Fatal(err) }
	if _, err := replacement.WriteAt([]byte("replacement payload"), 0); err != nil { t.Fatal(err) }
	if err := replacement.(*dbWriter).Close(); err != nil { t.Fatal(err) }

	oldBytes := make([]byte, oldMeta.Size)
	if n, err := oldReader.ReadAt(oldBytes, 0); err != nil || n != len(oldBytes) {
		t.Fatalf("read old snapshot = %d, %v", n, err)
	}
	if string(oldBytes) != "original" { t.Fatalf("old snapshot content = %q", oldBytes) }
	if err := oldReader.Close(); err != nil { t.Fatal(err) }

	newReader, err := adapter.Read(t.Context(), "snapshot/file.bin")
	if err != nil { t.Fatal(err) }
	newMeta := newReader.Metadata()
	if newMeta.ID == oldMeta.ID { t.Fatalf("replacement reused node ID %q; expected a new identity", newMeta.ID) }
	if newMeta.Size != int64(len("replacement payload")) || newMeta.Revision == oldMeta.Revision {
		t.Fatalf("replacement metadata did not advance: old=%+v new=%+v", oldMeta, newMeta)
	}
	newBytes := make([]byte, newMeta.Size)
	if n, err := newReader.ReadAt(newBytes, 0); err != nil || n != len(newBytes) {
		t.Fatalf("read new snapshot = %d, %v", n, err)
	}
	if string(newBytes) != "replacement payload" { t.Fatalf("new snapshot content = %q", newBytes) }
	if err := newReader.Close(); err != nil { t.Fatal(err) }

	// The snapshot reader obeys io.ReaderAt's EOF contract even after close:
	// Close releases no resources because the implementation is lazy.
	buf := make([]byte, 1)
	if n, err := newReader.ReadAt(buf, newMeta.Size); n != 0 || err != io.EOF {
		t.Fatalf("read at snapshot EOF = %d, %v", n, err)
	}

	var _ storage.Reader = oldReader
}
