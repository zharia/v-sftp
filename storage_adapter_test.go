package main

import (
	"testing"
)

func TestSQLStorageAdapterReadReturnsMetadataFromOpenedRow(t *testing.T) {
	dbfs, db := testDatabaseFS(t)
	defer db.Close()
	if err := dbfs.mkdir("snapshot", 0755); err != nil { t.Fatal(err) }

	writer, err := dbfs.writeMode("snapshot/file.bin", 0600)
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("original"), 0); err != nil { t.Fatal(err) }
	if err := writer.(*dbWriter).Close(); err != nil { t.Fatal(err) }

	adapter := &sqlFilesystemAdapter{backend:dbfs}
	reader, err := adapter.Read(t.Context(), "snapshot/file.bin")
	if err != nil { t.Fatal(err) }
	meta := reader.Metadata()
	if meta.ID == "" || meta.Size != int64(len("original")) || meta.Mode.Perm() != 0600 || meta.Revision == 0 {
		t.Fatalf("unexpected read metadata: %+v", meta)
	}
	got := make([]byte, meta.Size)
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("read opened file = %d, %v", n, err)
	}
	if string(got) != "original" { t.Fatalf("opened file content = %q", got) }
	if err := reader.Close(); err != nil { t.Fatal(err) }

	// Replacing content in place preserves the SQL node identity and advances
	// its revision. The adapter must report the new revision on a subsequent
	// open; this test does not assert old-reader snapshot isolation, which the
	// current chunk schema does not yet provide.
	replacement, err := dbfs.writeMode("snapshot/file.bin", 0644)
	if err != nil { t.Fatal(err) }
	if _, err := replacement.WriteAt([]byte("replacement payload"), 0); err != nil { t.Fatal(err) }
	if err := replacement.(*dbWriter).Close(); err != nil { t.Fatal(err) }

	next, err := adapter.Read(t.Context(), "snapshot/file.bin")
	if err != nil { t.Fatal(err) }
	nextMeta := next.Metadata()
	if nextMeta.ID != meta.ID { t.Fatalf("stable node ID changed: old=%q new=%q", meta.ID, nextMeta.ID) }
	if nextMeta.Size != int64(len("replacement payload")) || nextMeta.Revision <= meta.Revision {
		t.Fatalf("replacement metadata did not advance: old=%+v new=%+v", meta, nextMeta)
	}
	nextBytes := make([]byte, nextMeta.Size)
	if n, err := next.ReadAt(nextBytes, 0); err != nil || n != len(nextBytes) {
		t.Fatalf("read replacement = %d, %v", n, err)
	}
	if string(nextBytes) != "replacement payload" { t.Fatalf("replacement content = %q", nextBytes) }
	if err := next.Close(); err != nil { t.Fatal(err) }
}
