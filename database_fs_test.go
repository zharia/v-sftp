package main

import (
	"bytes"
	"fmt"
	"errors"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	_ "modernc.org/sqlite"
)

func testDatabaseFS(t *testing.T) (*databaseFileSystem, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	// SQLite :memory: databases are connection-local. The FUSE integration
	// test serves requests from multiple goroutines, so pin this fixture to
	// one connection rather than letting database/sql open empty databases.
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE sftp_files (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		path TEXT NOT NULL,
		parent_path TEXT NOT NULL DEFAULT '',
		is_directory BOOLEAN NOT NULL,
		content BLOB,
		mode INTEGER NOT NULL,
		size INTEGER NOT NULL,
		mod_time DATETIME NOT NULL,
		access_time DATETIME NOT NULL,
		revision BIGINT NOT NULL DEFAULT 1,
		UNIQUE(user_id,path)
	)`)
	if err != nil { db.Close(); t.Fatal(err) }
	if err := ensureFileChunkSchema(db, "sqlite"); err != nil { db.Close(); t.Fatal(err) }
	fs := &databaseFileSystem{db:db, dbType:"sqlite", userID:7}
	if err := fs.ensureRoot(); err != nil { db.Close(); t.Fatal(err) }
	return fs, db
}


func TestDatabaseFilesystemWriteStagesChunksBeforeAtomicPublish(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("staged", 0755); err != nil { t.Fatal(err) }

	writer, err := fs.write("staged/large.bin")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)
	payload := make([]byte, databaseFileChunkSize*3+17)
	for i := range payload { payload[i] = byte(i*31 + 7) }

	// Deliberately write out of order and cross chunk boundaries.
	if n, err := writer.WriteAt(payload[databaseFileChunkSize-9:databaseFileChunkSize*2+13], databaseFileChunkSize-9); err != nil || n != len(payload[databaseFileChunkSize-9:databaseFileChunkSize*2+13]) {
		t.Fatalf("middle WriteAt = %d, %v", n, err)
	}
	if n, err := writer.WriteAt(payload[:databaseFileChunkSize-9], 0); err != nil || n != databaseFileChunkSize-9 {
		t.Fatalf("first WriteAt = %d, %v", n, err)
	}
	if n, err := writer.WriteAt(payload[databaseFileChunkSize*2+13:], int64(databaseFileChunkSize*2+13)); err != nil || n != len(payload)-(databaseFileChunkSize*2+13) {
		t.Fatalf("final WriteAt = %d, %v", n, err)
	}

	var stagedChunks int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&stagedChunks); err != nil { t.Fatal(err) }
	if stagedChunks != 0 { t.Fatalf("staged chunks before buffer flush = %d, want 0", stagedChunks) }
	if w.hasStagedChunks { t.Fatal("writer marked chunks staged before a staging flush") }
	if len(w.chunks) != 4 { t.Fatalf("buffered chunks = %d, want 4", len(w.chunks)) }
	if _, err := fs.stat("staged/large.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file became visible before Close: %v", err)
	}

	if err := w.Close(); err != nil { t.Fatal(err) }
	info, err := fs.stat("staged/large.bin")
	if err != nil { t.Fatal(err) }
	if info.Size() != int64(len(payload)) { t.Fatalf("published size = %d, want %d", info.Size(), len(payload)) }
	reader, err := fs.read("staged/large.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(payload))
	if n, err := reader.ReadAt(got, 0); err != nil && err != io.EOF { t.Fatal(err) } else if n != len(payload) { t.Fatalf("ReadAt = %d, want %d", n, len(payload)) }
	if !bytes.Equal(got, payload) { t.Fatal("published payload differs from staged writes") }
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&stagedChunks); err != nil { t.Fatal(err) }
	if stagedChunks != 0 { t.Fatalf("staging rows after publish = %d, want 0", stagedChunks) }
}


func TestDatabaseFilesystemWriterReusesChunkBuffersAfterStagingFlush(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("reuse", 0755); err != nil { t.Fatal(err) }

	writer, err := fs.write("reuse/large.bin")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)

	firstSize := databaseWriteBufferLimit + 2*databaseFileChunkSize
	first := bytes.Repeat([]byte{0x5a}, firstSize)
	if n, err := w.WriteAt(first, 0); err != nil || n != len(first) {
		t.Fatalf("initial WriteAt = %d/%d, %v", n, len(first), err)
	}
	if len(w.spareChunks) != databaseWriteBufferLimit/databaseFileChunkSize+1 {
		t.Fatalf("recycled chunks after flush = %d, want %d", len(w.spareChunks), databaseWriteBufferLimit/databaseFileChunkSize+1)
	}
	if len(w.chunks)+len(w.spareChunks) > databaseWriteBufferLimit/databaseFileChunkSize+1 {
		t.Fatalf("active plus spare chunk buffers = %d, exceeds bounded capacity", len(w.chunks)+len(w.spareChunks))
	}
	recycled := &w.spareChunks[len(w.spareChunks)-1][0]

	// Reuse a buffer at a previously untouched offset. The old contents must
	// be cleared, or this sparse write would publish stale bytes.
	lastOffset := int64(firstSize + databaseFileChunkSize)
	if n, err := w.WriteAt([]byte{0xa5}, lastOffset); err != nil || n != 1 {
		t.Fatalf("sparse WriteAt = %d/1, %v", n, err)
	}
	chunk := w.chunks[lastOffset/int64(databaseFileChunkSize)]
	if &chunk[0] != recycled {
		t.Fatal("writer allocated a new chunk instead of reusing the recycled buffer")
	}
	if chunk[1] != 0 {
		t.Fatalf("recycled chunk retained stale byte 0x%02x after reuse", chunk[1])
	}
	if len(w.chunks)+len(w.spareChunks) > databaseWriteBufferLimit/databaseFileChunkSize+1 {
		t.Fatalf("active plus spare chunk buffers = %d, exceeds bounded capacity", len(w.chunks)+len(w.spareChunks))
	}

	if err := w.Close(); err != nil { t.Fatal(err) }
	reader, err := fs.read("reuse/large.bin")
	if err != nil { t.Fatal(err) }
	want := make([]byte, lastOffset+1)
	copy(want, first)
	want[lastOffset] = 0xa5
	got := make([]byte, len(want))
	if n, err := reader.ReadAt(got, 0); err != nil && err != io.EOF {
		t.Fatal(err)
	} else if n != len(got) {
		t.Fatalf("published read = %d, want %d", n, len(got))
	}
	if !bytes.Equal(got, want) { t.Fatal("published payload contains stale or missing bytes after buffer reuse") }
}

func TestDatabaseFilesystemWriterSyncPersistsWithoutPublishing(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("sync", 0755); err != nil { t.Fatal(err) }

	writer, err := fs.writeMode("sync/file.bin", 0600)
	if err != nil { t.Fatal(err) }
	w := writer
	if _, err := w.WriteAt([]byte("first"), 0); err != nil { t.Fatal(err) }
	if err := w.Sync(); err != nil { t.Fatal(err) }

	var staged int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&staged); err != nil { t.Fatal(err) }
	if staged != 1 { t.Fatalf("staged rows after Sync = %d, want 1", staged) }
	if !w.hasStagedChunks { t.Fatal("writer did not record that chunks were flushed to staging") }
	if _, err := fs.stat("sync/file.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file became visible after Sync but before Close: %v", err)
	}

	if _, err := w.WriteAt([]byte("-second"), 5); err != nil { t.Fatal(err) }
	if err := w.Close(); err != nil { t.Fatal(err) }
	info, err := fs.stat("sync/file.bin")
	if err != nil { t.Fatal(err) }
	if info.Size() != int64(len("first-second")) { t.Fatalf("published size = %d", info.Size()) }
	if info.Mode().Perm() != 0600 { t.Fatalf("published mode = %o, want 600", info.Mode().Perm()) }
	reader, err := fs.read("sync/file.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len("first-second"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("published read = %d, %v", n, err)
	}
	if string(got) != "first-second" { t.Fatalf("published content = %q", got) }
}


func TestDatabaseFilesystemWriteStagingLeaseRefreshAndExpiry(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("leases", 0755); err != nil { t.Fatal(err) }

	writer, err := fs.write("leases/active.bin")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)
	if err := w.renewLease(); err != nil { t.Fatalf("renew active writer lease: %v", err) }
	chunk := make([]byte, databaseFileChunkSize)
	if _, err := writer.WriteAt(chunk, 0); err != nil { t.Fatal(err) }
	if err := w.flushStagedLocked(); err != nil { t.Fatal(err) }

	// Simulate an old lease, then prove a subsequent write and flush renew it.
	if _, err := db.Exec("UPDATE sftp_file_write_staging SET updated_at=datetime('now','-8 days') WHERE stage_id=?", w.stageID); err != nil { t.Fatal(err) }
	chunk[0] = 0x7f
	if _, err := writer.WriteAt(chunk, 0); err != nil { t.Fatal(err) }
	if err := w.flushStagedLocked(); err != nil { t.Fatal(err) }
	var renewed int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE stage_id=? AND updated_at > datetime('now','-1 minute')", w.stageID).Scan(&renewed); err != nil { t.Fatal(err) }
	if renewed != 1 { t.Fatalf("renewed staging rows = %d, want 1", renewed) }

	// An abandoned staging ID older than the seven-day lease is reclaimed
	// during schema initialisation, without affecting the active writer.
	if _, err := db.Exec(`INSERT INTO sftp_file_write_staging(user_id,stage_id,chunk_index,content,updated_at)
		VALUES(?,?,?,?,datetime('now','-8 days'))`, fs.userID, "abandoned-test-stage", 0, chunk); err != nil { t.Fatal(err) }
	if _, err := db.Exec(`INSERT INTO sftp_file_writer_leases(user_id,stage_id,lease_until) VALUES(?,?,datetime('now','-1 day'))`, fs.userID, "abandoned-test-stage"); err != nil { t.Fatal(err) }
	if err := ensureFileChunkSchema(db, "sqlite"); err != nil { t.Fatal(err) }
	var abandoned, active int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE stage_id='abandoned-test-stage'").Scan(&abandoned); err != nil { t.Fatal(err) }
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE stage_id=?", w.stageID).Scan(&active); err != nil { t.Fatal(err) }
	if abandoned != 0 { t.Fatalf("abandoned rows remaining = %d, want 0", abandoned) }
	if active != 1 { t.Fatalf("active rows remaining = %d, want 1", active) }
	if err := w.Close(); err != nil { t.Fatal(err) }
}

func TestDatabaseFilesystemRoundTripAndRename(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	if err := fs.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	rootEntries, err := fs.list("")
	if err != nil {
		t.Fatal(err)
	}
	if len(rootEntries) != 1 || rootEntries[0].Name() != "docs" {
		t.Fatalf("root listing = %#v, want only docs", rootEntries)
	}
	writer, err := fs.write("docs/report.txt")
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("world"), 5); err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("hello"), 0); err != nil { t.Fatal(err) }
	if closer, ok := writer.(io.Closer); ok { if err := closer.Close(); err != nil { t.Fatal(err) } } else { t.Fatal("database writer must be closeable") }

	reader, err := fs.read("docs/report.txt")
	if err != nil { t.Fatal(err) }
	got := make([]byte, 10)
	if n, err := reader.ReadAt(got, 0); err != nil && err != io.EOF { t.Fatal(err) } else if n != 10 { t.Fatalf("read %d bytes, want 10", n) }
	if string(got) != "helloworld" { t.Fatalf("read %q, want %q", got, "helloworld") }

	entries, err := fs.list("docs")
	if err != nil { t.Fatal(err) }
	if len(entries) != 1 || entries[0].Name() != "report.txt" { t.Fatalf("unexpected directory entries: %#v", entries) }

	if err := fs.rename("docs/report.txt", "docs/renamed.txt"); err != nil { t.Fatal(err) }
	if _, err := fs.stat("docs/renamed.txt"); err != nil { t.Fatal(err) }
	if err := fs.remove("docs", true); err == nil {
		t.Fatal("removing a non-empty directory should fail")
	}
	if err := fs.remove("docs", false); err == nil {
		t.Fatal("file removal must reject a directory")
	}
	if err := fs.remove("docs/renamed.txt", false); err != nil { t.Fatal(err) }
	if _, err := fs.stat("docs/renamed.txt"); !os.IsNotExist(err) { t.Fatalf("removed file stat error = %v, want not-exist", err) }
	if err := fs.remove("docs", true); err != nil {
		t.Fatalf("remove now-empty directory: %v", err)
	}
}


func TestDatabaseFilesystemStatUsesStoredMetadata(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	_, err := db.Exec(`INSERT INTO sftp_files
		(user_id, path, is_directory, content, mode, size, mod_time, access_time)
		VALUES(?, ?, FALSE, ?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		fs.userID, "large.bin", []byte("payload"), int64(0644), int64(1024*1024))
	if err != nil {
		t.Fatal(err)
	}

	info, err := fs.stat("large.bin")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 1024*1024 {
		t.Fatalf("stat size = %d, want %d", info.Size(), 1024*1024)
	}
	if info.IsDir() {
		t.Fatal("regular file reported as directory")
	}
}


func TestDatabaseFilesystemSetstatPreservesPayloadWhenOnlyMetadataChanges(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	if err := fs.mkdir("docs", 0755); err != nil {
		t.Fatal(err)
	}
	writer, err := fs.write("docs/file.bin")
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("payload remains unchanged")
	if _, err := writer.WriteAt(payload, 0); err != nil {
		t.Fatal(err)
	}
	if err := writer.(*dbWriter).Close(); err != nil {
		t.Fatal(err)
	}

	if err := fs.setstat("docs/file.bin", &sftp.FileStat{Mode: 0600}, sftp.FileAttrFlags{Permissions: true}); err != nil {
		t.Fatal(err)
	}
	info, err := fs.stat("docs/file.bin")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(payload)) {
		t.Fatalf("size after metadata update = %d, want %d", info.Size(), len(payload))
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode after metadata update = %o, want 600", info.Mode().Perm())
	}
	reader, err := fs.read("docs/file.bin")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := reader.ReadAt(got, 0); err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("payload after metadata update = %q, want %q", got, payload)
	}
}

func TestDatabaseFilesystemUserIsolationAndTraversal(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	other := &databaseFileSystem{db:db, dbType:"sqlite", userID:8}
	if err := other.ensureRoot(); err != nil { t.Fatal(err) }
	if err := fs.mkdir("private", 0755); err != nil { t.Fatal(err) }
	writer, err := fs.write("private/secret")
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("secret"), 0); err != nil { t.Fatal(err) }
	if err := writer.(io.Closer).Close(); err != nil { t.Fatal(err) }
	if _, err := other.stat("private"); !os.IsNotExist(err) { t.Fatalf("other user can see private directory (stat error: %v)", err) }
	if _, err := fs.stat("../outside"); !os.IsPermission(err) { t.Fatalf("traversal error = %v, want permission denied", err) }
}


func TestDatabaseFilesystemReadAtFetchesRequestedRanges(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	if err := fs.mkdir("docs", 0755); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 1024*1024)
	for i := range payload {
		payload[i] = byte(i * 31)
	}
	writer, err := fs.write("docs/large.bin")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
		t.Fatalf("write = %d, %v; want %d, nil", n, err, len(payload))
	}
	if err := writer.(io.Closer).Close(); err != nil {
		t.Fatal(err)
	}

	reader, err := fs.read("docs/large.bin")
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 32*1024)
	offset := int64(databaseFileChunkSize - 123) // deliberately cross a chunk boundary
	n, err := reader.ReadAt(chunk, offset)
	if err != nil {
		t.Fatalf("range read: %v", err)
	}
	if n != len(chunk) {
		t.Fatalf("range read = %d bytes, want %d", n, len(chunk))
	}
	for i, got := range chunk {
		if want := payload[int(offset)+i]; got != want {
			t.Fatalf("byte %d = %d, want %d", i, got, want)
		}
	}

	// An unaligned request straddling two independently stored chunks must
	// return a contiguous byte range without exposing chunk boundaries.
	boundaryOffset := int64(databaseFileChunkSize - 17)
	boundary := make([]byte, 97)
	if n, err := reader.ReadAt(boundary, boundaryOffset); err != nil || n != len(boundary) {
		t.Fatalf("cross-chunk read = %d, %v; want %d, nil", n, err, len(boundary))
	}
	for i, got := range boundary {
		if want := payload[int(boundaryOffset)+i]; got != want {
			t.Fatalf("cross-chunk byte %d = %d, want %d", i, got, want)
		}
	}

	// A read crossing EOF returns the available bytes and io.EOF, as required
	// by io.ReaderAt.
	tail := make([]byte, 32)
	n, err = reader.ReadAt(tail, int64(len(payload)-7))
	if n != 7 || err != io.EOF {
		t.Fatalf("tail read = %d, %v; want 7, io.EOF", n, err)
	}
	if string(tail[:n]) != string(payload[len(payload)-7:]) {
		t.Fatal("tail read returned incorrect bytes")
	}
	if n, err = reader.ReadAt(tail, int64(len(payload))); n != 0 || err != io.EOF {
		t.Fatalf("read at EOF = %d, %v; want 0, io.EOF", n, err)
	}
	if n, err = reader.ReadAt(nil, 0); n != 0 || err != nil {
		t.Fatalf("zero-length read = %d, %v; want 0, nil", n, err)
	}
	if n, err = reader.ReadAt(tail, -1); n != 0 || err != os.ErrInvalid {
		t.Fatalf("negative-offset read = %d, %v; want invalid argument", n, err)
	}
}


func TestDatabaseFilesystemRenameMovesPathsWithoutInvalidatingOpenReader(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	if err := fs.mkdir("before-東京", 0755); err != nil {
		t.Fatal(err)
	}
	if err := fs.mkdir("before-東京/nested", 0755); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, 1024*1024)
	for i := range payload {
		payload[i] = byte(i * 17)
	}
	writer, err := fs.write("before-東京/nested/large.bin")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
		t.Fatalf("write = %d, %v; want %d, nil", n, err, len(payload))
	}
	if err := writer.(io.Closer).Close(); err != nil {
		t.Fatal(err)
	}

	reader, err := fs.read("before-東京/nested/large.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.rename("before-東京", "after-東京"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.stat("after-東京/nested/large.bin"); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	if _, err := fs.stat("before-東京/nested/large.bin"); !os.IsNotExist(err) {
		t.Fatalf("old path still exists: %v", err)
	}

	got := make([]byte, 32*1024)
	const offset = 512 * 1024
	if n, err := reader.ReadAt(got, offset); err != nil || n != len(got) {
		t.Fatalf("open reader after rename = %d, %v; want %d, nil", n, err, len(got))
	}
	for i, value := range got {
		if want := payload[offset+i]; value != want {
			t.Fatalf("renamed reader byte %d = %d, want %d", i, value, want)
		}
	}
}


func TestEnsureFilesystemSchemaMigratesParentPaths(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE sftp_users (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO sftp_users(id) VALUES(7)"); err != nil {
		t.Fatal(err)
	}
	// Simulate the pre-parent_path schema used by existing installations.
	if _, err := db.Exec(`CREATE TABLE sftp_files (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		path TEXT NOT NULL,
		is_directory BOOLEAN NOT NULL,
		content BLOB,
		mode INTEGER NOT NULL,
		size INTEGER NOT NULL,
		mod_time DATETIME NOT NULL,
		access_time DATETIME NOT NULL,
		UNIQUE(user_id,path)
	)`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "docs", "docs/sub", "docs/file", "docs/sub/nested"} {
		_, err := db.Exec(`INSERT INTO sftp_files
			(user_id,path,is_directory,content,mode,size,mod_time,access_time)
			VALUES(?,?,?,NULL,493,0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`,
			7, name, name == "" || name == "docs" || name == "docs/sub")
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := ensureFilesystemSchema(db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	// The migration must be safe to run again and must install its lookup index.
	if err := ensureFilesystemSchema(db, "sqlite"); err != nil {
		t.Fatalf("repeat schema migration: %v", err)
	}
	var migratedRevision int64
	if err := db.QueryRow("SELECT revision FROM sftp_files WHERE user_id=? AND path=?", 7, "docs/file").Scan(&migratedRevision); err != nil {
		t.Fatalf("read migrated file revision: %v", err)
	}
	if migratedRevision != 1 { t.Fatalf("migrated file revision = %d, want 1", migratedRevision) }
	var schemaVersion int
	if err := db.QueryRow("SELECT version FROM sftp_schema_versions WHERE component='filesystem'").Scan(&schemaVersion); err != nil {
		t.Fatalf("read filesystem schema version: %v", err)
	}
	if schemaVersion != filesystemSchemaVersion { t.Fatalf("filesystem schema version = %d, want %d", schemaVersion, filesystemSchemaVersion) }
	indexes, err := db.Query("PRAGMA index_list('sftp_files')")
	if err != nil {
		t.Fatal(err)
	}
	foundParentIndex := false
	for indexes.Next() {
		var seq, unique, partial int
		var name, origin string
		if err := indexes.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			indexes.Close()
			t.Fatal(err)
		}
		if name == "idx_sftp_files_user_parent" {
			foundParentIndex = true
		}
	}
	if err := indexes.Err(); err != nil {
		indexes.Close()
		t.Fatal(err)
	}
	indexes.Close()
	if !foundParentIndex {
		t.Fatal("parent-path lookup index was not created")
	}
	wantParents := map[string]string{
		"": "",
		"docs": "",
		"docs/sub": "docs",
		"docs/file": "docs",
		"docs/sub/nested": "docs/sub",
	}
	for name, want := range wantParents {
		var got string
		if err := db.QueryRow("SELECT parent_path FROM sftp_files WHERE user_id=? AND path=?", 7, name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("parent_path(%q) = %q, want %q", name, got, want)
		}
	}
	fs := &databaseFileSystem{db: db, dbType: "sqlite", userID: 7}
	entries, err := fs.list("docs")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("docs listing returned %d entries, want 2", len(entries))
	}
}


// Legacy inline BLOBs are migrated exactly once into independently addressable
// chunks, and the old payload column is cleared after the transaction commits.
func TestEnsureFileChunkSchemaMigratesLegacyPayload(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	payload := make([]byte, databaseFileChunkSize+19)
	for i := range payload { payload[i] = byte(i*13) }
	_, err := db.Exec(`INSERT INTO sftp_files(user_id,path,parent_path,is_directory,content,mode,size,mod_time,access_time)
		VALUES(?,?,?,?,?,?,?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, fs.userID,"legacy.bin","",false,payload,0644,len(payload))
	if err != nil { t.Fatal(err) }
	if err := ensureFileChunkSchema(db,"sqlite"); err != nil { t.Fatal(err) }
	var legacy any
	if err := db.QueryRow("SELECT content FROM sftp_files WHERE user_id=? AND path=?",fs.userID,"legacy.bin").Scan(&legacy); err != nil { t.Fatal(err) }
	if legacy != nil { t.Fatal("legacy inline payload was not cleared") }
	var chunks int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_chunks WHERE user_id=? AND file_id=(SELECT id FROM sftp_files WHERE user_id=? AND path=?)",fs.userID,fs.userID,"legacy.bin").Scan(&chunks); err != nil { t.Fatal(err) }
	if chunks != 2 { t.Fatalf("chunk count = %d, want 2",chunks) }
	reader, err := fs.read("legacy.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte,len(payload))
	if n,err:=reader.ReadAt(got,0); err!=nil || n!=len(payload) { t.Fatalf("read migrated payload = %d, %v",n,err) }
	for i:=range payload { if got[i]!=payload[i] { t.Fatalf("migrated byte %d = %d, want %d",i,got[i],payload[i]) } }
}

// Resizing truncates discarded chunks and zero-fills any extended sparse range.
func TestDatabaseFilesystemSetstatResizesChunkedPayload(t *testing.T) {
	fs,db:=testDatabaseFS(t)
	defer db.Close()
	if err:=fs.mkdir("docs",0755); err!=nil { t.Fatal(err) }
	payload:=make([]byte,databaseFileChunkSize+100)
	for i:=range payload { payload[i]=byte(i*7) }
	writer,err:=fs.write("docs/resize.bin")
	if err!=nil { t.Fatal(err) }
	if _,err=writer.WriteAt(payload,0); err!=nil { t.Fatal(err) }
	if err=writer.(io.Closer).Close(); err!=nil { t.Fatal(err) }
	if err=fs.setstat("docs/resize.bin",&sftp.FileStat{Size:uint64(databaseFileChunkSize+10)}, sftp.FileAttrFlags{Size: true}); err!=nil { t.Fatal(err) }
	if err=fs.setstat("docs/resize.bin",&sftp.FileStat{Size:uint64(databaseFileChunkSize+40)}, sftp.FileAttrFlags{Size: true}); err!=nil { t.Fatal(err) }
	reader,err:=fs.read("docs/resize.bin")
	if err!=nil { t.Fatal(err) }
	got:=make([]byte,databaseFileChunkSize+40)
	if n,err:=reader.ReadAt(got,0); err!=nil || n!=len(got) { t.Fatalf("resized read = %d, %v",n,err) }
	for i:=0;i<databaseFileChunkSize+10;i++ { if got[i]!=payload[i] { t.Fatalf("retained byte %d = %d, want %d",i,got[i],payload[i]) } }
	for i:=databaseFileChunkSize+10;i<len(got);i++ { if got[i]!=0 { t.Fatalf("extended byte %d = %d, want zero",i,got[i]) } }
}


// The CI PostgreSQL service exercises the same chunked payload contract against
// the network database driver, including migration of a legacy inline bytea.
func TestPostgresDatabaseFilesystemChunkedPayload(t *testing.T) {
	dsn := os.Getenv("POSTGRES_TEST_DSN")
	if dsn == "" { t.Skip("POSTGRES_TEST_DSN is not configured") }
	db, err := sql.Open("postgres", dsn)
	if err != nil { t.Fatal(err) }
	t.Cleanup(func(){ _ = db.Close() })
	if err := db.Ping(); err != nil { t.Fatalf("connect PostgreSQL test database: %v",err) }
	for _, table := range []string{"sftp_file_write_staging","sftp_file_chunks","sftp_files","sftp_users"} {
		if _,err:=db.Exec("DROP TABLE IF EXISTS "+table); err!=nil { t.Fatal(err) }
	}
	t.Cleanup(func(){
		for _,table:=range []string{"sftp_file_write_staging","sftp_file_chunks","sftp_file_writer_leases","sftp_files","sftp_users"} { _,_ = db.Exec("DROP TABLE IF EXISTS "+table) }
	})
	if _,err:=db.Exec("CREATE TABLE sftp_users (id SERIAL PRIMARY KEY)"); err!=nil { t.Fatal(err) }
	var userID int
	if err:=db.QueryRow("INSERT INTO sftp_users DEFAULT VALUES RETURNING id").Scan(&userID); err!=nil { t.Fatal(err) }
	if err:=ensureFilesystemSchema(db,"postgres"); err!=nil { t.Fatal(err) }
	dbB, err := sql.Open("postgres", dsn)
	if err != nil { t.Fatal(err) }
	dbB.SetMaxOpenConns(4)
	t.Cleanup(func(){ _ = dbB.Close() })
	if err := dbB.Ping(); err != nil { t.Fatal(err) }
	fs:=&databaseFileSystem{db:db,dbType:"postgres",userID:userID}
	fsB:=&databaseFileSystem{db:dbB,dbType:"postgres",userID:userID}
	defer fs.close()
	if err:=fs.ensureRoot(); err!=nil { t.Fatal(err) }

	legacyPayload:=make([]byte,databaseFileChunkSize+23)
	for i:=range legacyPayload { legacyPayload[i]=byte(i*19) }
	if _,err:=db.Exec(`INSERT INTO sftp_files(user_id,path,parent_path,is_directory,content,mode,size,mod_time,access_time)
		VALUES($1,$2,'',FALSE,$3,420,$4,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`,userID,"legacy.bin",legacyPayload,len(legacyPayload)); err!=nil { t.Fatal(err) }
	if err:=ensureFileChunkSchema(db,"postgres"); err!=nil { t.Fatal(err) }
	legacyReader,err:=fs.read("legacy.bin")
	if err!=nil { t.Fatal(err) }
	legacyGot:=make([]byte,len(legacyPayload))
	if n,err:=legacyReader.ReadAt(legacyGot,0); err!=nil || n!=len(legacyGot) { t.Fatalf("legacy PostgreSQL read = %d, %v",n,err) }
	for i:=range legacyPayload { if legacyGot[i]!=legacyPayload[i] { t.Fatalf("legacy PostgreSQL byte %d differs",i) } }

	if err:=fs.mkdir("docs",0755); err!=nil { t.Fatal(err) }
	payload:=make([]byte,3*databaseFileChunkSize+101)
	for i:=range payload { payload[i]=byte(i*23) }
	writer,err:=fs.write("docs/large.bin")
	if err!=nil { t.Fatal(err) }
	if n,err:=writer.WriteAt(payload,0); err!=nil || n!=len(payload) { t.Fatalf("PostgreSQL write = %d, %v",n,err) }
	if err:=writer.(io.Closer).Close(); err!=nil { t.Fatal(err) }
	reader,err:=fs.read("docs/large.bin")
	if err!=nil { t.Fatal(err) }
	if err:=fs.rename("docs","renamed"); err!=nil { t.Fatal(err) }
	rangeOffset:=int64(databaseFileChunkSize-11)
	rangeData:=make([]byte,databaseFileChunkSize+29)
	if n,err:=reader.ReadAt(rangeData,rangeOffset); err!=nil || n!=len(rangeData) { t.Fatalf("cross-chunk PostgreSQL read = %d, %v",n,err) }
	for i:=range rangeData { if rangeData[i]!=payload[int(rangeOffset)+i] { t.Fatalf("PostgreSQL range byte %d differs",i) } }

	update,err:=fs.writeExistingMode("renamed/large.bin")
	if err!=nil { t.Fatal(err) }
	patch:=[]byte("postgres-update")
	if n,err:=update.WriteAt(patch,77); err!=nil || n!=len(patch) { t.Fatalf("PostgreSQL non-truncating write = %d, %v",n,err) }
	if err:=update.Sync(); err!=nil { t.Fatal(err) }
	if err:=update.Close(); err!=nil { t.Fatal(err) }
	updatedReader,err:=fs.read("renamed/large.bin")
	if err!=nil { t.Fatal(err) }
	updated:=make([]byte,len(payload))
	if n,err:=updatedReader.ReadAt(updated,0); err!=nil || n!=len(updated) { t.Fatalf("PostgreSQL updated read = %d, %v",n,err) }
	want:=append([]byte(nil),payload...)
	copy(want[77:],patch)
	if !bytes.Equal(updated,want) { t.Fatal("PostgreSQL non-truncating update changed bytes outside its write range") }

	// Two independent database pools must not merge stale non-truncating
	// writers into a hybrid payload.
	first, err := fs.writeExistingMode("renamed/large.bin")
	if err != nil { t.Fatal(err) }
	second, err := fsB.writeExistingMode("renamed/large.bin")
	if err != nil { t.Fatal(err) }
	if _, err := first.WriteAt([]byte("FIRST"), 11); err != nil { t.Fatal(err) }
	if _, err := second.WriteAt([]byte("SECOND"), 31); err != nil { t.Fatal(err) }
	if err := first.Close(); err != nil { t.Fatalf("first PostgreSQL writer close: %v", err) }
	if err := second.Close(); err == nil { t.Fatal("second PostgreSQL writer published from a stale revision") }
	visibleReader, err := fs.read("renamed/large.bin")
	if err != nil { t.Fatal(err) }
	visible := make([]byte, len(updated))
	if n, err := visibleReader.ReadAt(visible, 0); err != nil || n != len(visible) { t.Fatalf("read PostgreSQL conflict result = %d, %v", n, err) }
	visibleWant := append([]byte(nil), updated...)
	copy(visibleWant[11:], []byte("FIRST"))
	if !bytes.Equal(visible, visibleWant) { t.Fatal("PostgreSQL concurrent writers produced mixed content") }

	// Race a lease renewal against reclamation through a second pool. Exactly
	// one outcome is valid: renewal preserves both rows, or reaping deletes both.
	raceWriter, err := fs.write("renamed/lease-race.bin")
	if err != nil { t.Fatal(err) }
	race := raceWriter.(*dbWriter)
	race.stopLeaseHeartbeat()
	if _, err := race.WriteAt([]byte("lease-race"), 0); err != nil { t.Fatal(err) }
	if err := race.Sync(); err != nil { t.Fatal(err) }
	if _, err := db.Exec("UPDATE sftp_file_writer_leases SET lease_until=CURRENT_TIMESTAMP + INTERVAL '50 milliseconds' WHERE user_id=$1 AND stage_id=$2", userID, race.stageID); err != nil { t.Fatal(err) }
	startRace := make(chan struct{})
	renewDone := make(chan error, 1)
	reapDone := make(chan error, 1)
	go func(){ <-startRace; renewDone <- race.renewLease() }()
	go func(){ <-startRace; reapDone <- reapExpiredFileWriteLeases(dbB, "postgres", time.Now().UTC().Add(100*time.Millisecond)) }()
	close(startRace)
	renewErr := <-renewDone
	if err := <-reapDone; err != nil { t.Fatal(err) }
	var leaseRows, stageRows int
	if err := dbB.QueryRow("SELECT COUNT(*) FROM sftp_file_writer_leases WHERE user_id=$1 AND stage_id=$2", userID, race.stageID).Scan(&leaseRows); err != nil { t.Fatal(err) }
	if err := dbB.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=$1 AND stage_id=$2", userID, race.stageID).Scan(&stageRows); err != nil { t.Fatal(err) }
	if renewErr == nil {
		if leaseRows != 1 || stageRows == 0 { t.Fatalf("PostgreSQL renewal won but rows diverged: leases=%d staging=%d", leaseRows, stageRows) }
	} else if leaseRows != 0 || stageRows != 0 {
		t.Fatalf("PostgreSQL reaper won but left partial state: renewErr=%v leases=%d staging=%d", renewErr, leaseRows, stageRows)
	}
	_, _ = db.Exec("DELETE FROM sftp_file_write_staging WHERE user_id=$1 AND stage_id=$2", userID, race.stageID)
	_, _ = db.Exec("DELETE FROM sftp_file_writer_leases WHERE user_id=$1 AND stage_id=$2", userID, race.stageID)

	// Exclusive-create reservations and FUSE rename replacement use the same
	// portable schema and must behave identically on PostgreSQL.
	exclusiveA, err := fs.write("renamed/exclusive.bin")
	if err != nil { t.Fatal(err) }
	exclusiveB, err := fsB.write("renamed/exclusive.bin")
	if err != nil { t.Fatal(err) }
	writerA, writerB := exclusiveA.(*dbWriter), exclusiveB.(*dbWriter)
	if err := writerA.reserveExclusive(); err != nil { t.Fatalf("first PostgreSQL exclusive reservation: %v", err) }
	if err := writerB.reserveExclusive(); !errors.Is(err, os.ErrExist) { t.Fatalf("second PostgreSQL exclusive reservation = %v, want os.ErrExist", err) }
	if err := writerB.abort(); err != nil { t.Fatal(err) }
	if err := writerA.Close(); err != nil { t.Fatalf("publish PostgreSQL exclusive create: %v", err) }

	for name, value := range map[string]string{"renamed/replace-source.txt":"source","renamed/replace-destination.txt":"destination"} {
		w, err := fs.write(name)
		if err != nil { t.Fatal(err) }
		if _, err := w.WriteAt([]byte(value), 0); err != nil { t.Fatal(err) }
		if err := w.(io.Closer).Close(); err != nil { t.Fatal(err) }
	}
	if err := fs.renameReplace("renamed/replace-source.txt", "renamed/replace-destination.txt"); err != nil { t.Fatalf("PostgreSQL atomic rename replacement: %v", err) }
	replacedReader, err := fs.read("renamed/replace-destination.txt")
	if err != nil { t.Fatal(err) }
	replaced := make([]byte, len("source"))
	if n, err := replacedReader.ReadAt(replaced, 0); err != nil || n != len(replaced) { t.Fatalf("PostgreSQL replacement read = %d, %v", n, err) }
	if string(replaced) != "source" { t.Fatalf("PostgreSQL replacement content = %q", replaced) }

	if err:=fs.remove("renamed/large.bin",false); err!=nil { t.Fatal(err) }
}


func TestDatabaseFilesystemNonTruncatingWritePreservesUntouchedChunks(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	if err := fs.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	original := make([]byte, databaseFileChunkSize*3+19)
	for i := range original { original[i] = byte((i*31 + 7) % 251) }
	initial, err := fs.write("docs/existing.bin")
	if err != nil { t.Fatal(err) }
	if n, err := initial.WriteAt(original, 0); err != nil || n != len(original) {
		t.Fatalf("initial write = %d, %v", n, err)
	}
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }

	writer, err := fs.writeExistingMode("docs/existing.bin")
	if err != nil { t.Fatal(err) }
	replacement := []byte("updated-middle-of-existing-file")
	offset := int64(databaseFileChunkSize + 113)
	if n, err := writer.WriteAt(replacement, offset); err != nil || n != len(replacement) {
		t.Fatalf("non-truncating write = %d, %v", n, err)
	}
	if err := writer.Sync(); err != nil { t.Fatal(err) }
	staged := make([]byte, len(replacement))
	if n, err := writer.ReadAt(staged, offset); err != nil || n != len(staged) {
		t.Fatalf("read staged update = %d, %v", n, err)
	}
	if !bytes.Equal(staged, replacement) { t.Fatalf("staged read = %q, want %q", staged, replacement) }
	if err := writer.Close(); err != nil { t.Fatal(err) }

	reader, err := fs.read("docs/existing.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(original))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("read updated file = %d, %v", n, err)
	}
	want := append([]byte(nil), original...)
	copy(want[int(offset):], replacement)
	if !bytes.Equal(got, want) {
		t.Fatal("non-truncating update changed bytes outside the requested range")
	}
}

func TestDatabaseFilesystemLiveLeaseProtectsIdleStaging(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("idle", 0755); err != nil { t.Fatal(err) }
	writer, err := fs.write("idle/open.bin")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)
	defer w.stopLeaseHeartbeat()
	if _, err := w.WriteAt([]byte("durable staged bytes"), 0); err != nil { t.Fatal(err) }
	if err := w.Sync(); err != nil { t.Fatal(err) }
	// Staging data can be old while the writer lease remains live.
	if _, err := db.Exec("UPDATE sftp_file_write_staging SET updated_at=datetime('now','-8 days') WHERE user_id=? AND stage_id=?", fs.userID, w.stageID); err != nil { t.Fatal(err) }
	if err := reapExpiredFileWriteLeases(db, "sqlite", time.Now().UTC()); err != nil { t.Fatal(err) }
	var staged int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&staged); err != nil { t.Fatal(err) }
	if staged != 1 { t.Fatalf("live idle writer staging rows = %d, want 1", staged) }
	// Once the database lease expires, both its chunks and lease are reclaimed.
	if _, err := db.Exec("UPDATE sftp_file_writer_leases SET lease_until=datetime('now','-1 minute') WHERE user_id=? AND stage_id=?", fs.userID, w.stageID); err != nil { t.Fatal(err) }
	if err := reapExpiredFileWriteLeases(db, "sqlite", time.Now().UTC()); err != nil { t.Fatal(err) }
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&staged); err != nil { t.Fatal(err) }
	if staged != 0 { t.Fatalf("expired writer staging rows = %d, want 0", staged) }
}


func TestDatabaseWriterRenewLeaseDetectsMissingLease(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("lease-loss", 0755); err != nil { t.Fatal(err) }
	writer, err := fs.write("lease-loss/file")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)
	if _, err := db.Exec("DELETE FROM sftp_file_writer_leases WHERE user_id=? AND stage_id=?", fs.userID, w.stageID); err != nil { t.Fatal(err) }
	if err := w.renewLease(); err == nil {
		t.Fatal("renewLease succeeded after the lease row was deleted")
	}
	w.recordLeaseFailure(errors.New("simulated lease renewal failure"))
	if _, err := w.WriteAt([]byte("must not stage"), 0); err == nil {
		t.Fatal("write succeeded after lease loss was recorded")
	}
	if err := w.Close(); err == nil {
		t.Fatal("Close published a file after lease loss")
	}
	if _, err := fs.stat("lease-loss/file"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file became visible after lease loss: %v", err)
	}
}

func TestDatabaseWriterCloseRefusesExpiredLease(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("lease-expiry", 0755); err != nil { t.Fatal(err) }
	writer, err := fs.write("lease-expiry/file")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)
	if _, err := w.WriteAt([]byte("staged"), 0); err != nil { t.Fatal(err) }
	if _, err := db.Exec("UPDATE sftp_file_writer_leases SET lease_until=datetime('now','-1 minute') WHERE user_id=? AND stage_id=?", fs.userID, w.stageID); err != nil { t.Fatal(err) }
	if err := w.Close(); err == nil {
		t.Fatal("Close published with an expired lease")
	}
	if _, err := fs.stat("lease-expiry/file"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file became visible with expired lease: %v", err)
	}
}

func TestDatabaseWriterCannotFlushOrPublishAfterReclamation(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("reclaimed", 0755); err != nil { t.Fatal(err) }
	writer, err := fs.write("reclaimed/file")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)
	defer w.stopLeaseHeartbeat()
	if _, err := w.WriteAt([]byte("staged bytes"), 0); err != nil { t.Fatal(err) }
	if _, err := db.Exec("UPDATE sftp_file_writer_leases SET lease_until=datetime('now','-1 minute') WHERE user_id=? AND stage_id=?", fs.userID, w.stageID); err != nil { t.Fatal(err) }
	if err := reapExpiredFileWriteLeases(db, "sqlite", time.Now().UTC()); err != nil { t.Fatal(err) }
	if err := w.Sync(); err == nil { t.Fatal("Sync recreated or used a reclaimed writer lease") }
	if err := w.Close(); err == nil { t.Fatal("Close published after lease reclamation") }
	if _, err := fs.stat("reclaimed/file"); !errors.Is(err, os.ErrNotExist) { t.Fatalf("reclaimed file became visible: %v", err) }
	var stagingRows, leaseRows int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&stagingRows); err != nil { t.Fatal(err) }
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_writer_leases WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&leaseRows); err != nil { t.Fatal(err) }
	if stagingRows != 0 || leaseRows != 0 { t.Fatalf("reclaimed writer rows remain: staging=%d leases=%d", stagingRows, leaseRows) }
}

func TestDatabaseWriterPublicationFailurePreservesPreviousCompleteFile(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("atomic", 0755); err != nil { t.Fatal(err) }
	original := []byte("previous-complete-version")
	initial, err := fs.write("atomic/file.bin")
	if err != nil { t.Fatal(err) }
	if _, err := initial.WriteAt(original, 0); err != nil { t.Fatal(err) }
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }
	var fileID int64
	if err := db.QueryRow("SELECT id FROM sftp_files WHERE user_id=? AND path=?", fs.userID, "atomic/file.bin").Scan(&fileID); err != nil { t.Fatal(err) }
	update, err := fs.writeExistingMode("atomic/file.bin")
	if err != nil { t.Fatal(err) }
	replacement := []byte("new-version-must-not-partially-publish")
	if _, err := update.WriteAt(replacement, 0); err != nil { t.Fatal(err) }
	if err := update.Sync(); err != nil { t.Fatal(err) }
	trigger := fmt.Sprintf(`CREATE TRIGGER fail_publication BEFORE INSERT ON sftp_file_chunks WHEN NEW.file_id=%d BEGIN SELECT RAISE(ABORT,'injected publication failure'); END`, fileID)
	if _, err := db.Exec(trigger); err != nil { t.Fatal(err) }
	if err := update.Close(); err == nil { t.Fatal("publication unexpectedly succeeded despite injected chunk failure") }
	reader, err := fs.read("atomic/file.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(original))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read previous version = %d, %v", n, err) }
	if !bytes.Equal(got, original) { t.Fatalf("failed publication changed visible file: %q", got) }
	if _, err := db.Exec("DROP TRIGGER fail_publication"); err != nil { t.Fatal(err) }
	if err := update.Close(); err != nil { t.Fatalf("retry publication after removing injected failure: %v", err) }
	reader, err = fs.read("atomic/file.bin")
	if err != nil { t.Fatal(err) }
	got = make([]byte, len(replacement))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read replacement = %d, %v", n, err) }
	if !bytes.Equal(got, replacement) { t.Fatal("successful retry did not publish complete replacement") }
}

func TestDatabaseFilesystemRejectsStaleConcurrentUpdateWriter(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("conflicts", 0755); err != nil { t.Fatal(err) }
	initial, err := fs.write("conflicts/file")
	if err != nil { t.Fatal(err) }
	if _, err := initial.WriteAt([]byte("original-content"), 0); err != nil { t.Fatal(err) }
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }
	first, err := fs.writeExistingMode("conflicts/file")
	if err != nil { t.Fatal(err) }
	second, err := fs.writeExistingMode("conflicts/file")
	if err != nil { t.Fatal(err) }
	if _, err := first.WriteAt([]byte("FIRST"), 0); err != nil { t.Fatal(err) }
	if _, err := second.WriteAt([]byte("SECOND"), 0); err != nil { t.Fatal(err) }
	if err := first.Close(); err != nil { t.Fatalf("first writer publication: %v", err) }
	if err := second.Close(); err == nil { t.Fatal("stale second writer published a mixed-version file") }
	reader, err := fs.read("conflicts/file")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len("original-content"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read committed version = %d, %v", n, err) }
	if string(got) != "FIRSTnal-content" { t.Fatalf("visible content = %q, want first writer's complete patch", got) }
}

func TestSQLiteLeaseRenewalRacesReaperAcrossIndependentPools(t *testing.T) {
	dbPath := t.TempDir() + string(os.PathSeparator) + "lease-race.db"
	dbA, err := sql.Open("sqlite", dbPath)
	if err != nil { t.Fatal(err) }
	dbB, err := sql.Open("sqlite", dbPath)
	if err != nil { dbA.Close(); t.Fatal(err) }
	defer dbA.Close()
	defer dbB.Close()
	dbA.SetMaxOpenConns(4)
	dbB.SetMaxOpenConns(4)
	if _, err := dbA.Exec(`CREATE TABLE sftp_files (id INTEGER PRIMARY KEY AUTOINCREMENT,user_id INTEGER NOT NULL,path TEXT NOT NULL,parent_path TEXT NOT NULL DEFAULT '',is_directory BOOLEAN NOT NULL,content BLOB,mode INTEGER NOT NULL,size INTEGER NOT NULL,mod_time DATETIME NOT NULL,access_time DATETIME NOT NULL,revision BIGINT NOT NULL DEFAULT 1,UNIQUE(user_id,path))`); err != nil { t.Fatal(err) }
	if err := ensureFileChunkSchema(dbA, "sqlite"); err != nil { t.Fatal(err) }
	fs := &databaseFileSystem{db: dbA, dbType: "sqlite", userID: 91}
	if err := fs.ensureRoot(); err != nil { t.Fatal(err) }
	if err := fs.mkdir("race", 0755); err != nil { t.Fatal(err) }
	writer, err := fs.write("race/file")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)
	w.stopLeaseHeartbeat()
	if _, err := w.WriteAt([]byte("durable"), 0); err != nil { t.Fatal(err) }
	if err := w.Sync(); err != nil { t.Fatal(err) }
	if _, err := dbA.Exec("UPDATE sftp_file_writer_leases SET lease_until=strftime('%Y-%m-%d %H:%M:%f','now','+0.05 seconds') WHERE user_id=? AND stage_id=?", fs.userID, w.stageID); err != nil { t.Fatal(err) }
	start := make(chan struct{})
	renewDone := make(chan error, 1)
	reapDone := make(chan error, 1)
	go func() { <-start; renewDone <- w.renewLease() }()
	go func() { <-start; reapDone <- reapExpiredFileWriteLeases(dbB, "sqlite", time.Now().UTC().Add(100*time.Millisecond)) }()
	close(start)
	renewErr := <-renewDone
	if err := <-reapDone; err != nil { t.Fatal(err) }
	var leases, chunks int
	if err := dbB.QueryRow("SELECT COUNT(*) FROM sftp_file_writer_leases WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&leases); err != nil { t.Fatal(err) }
	if err := dbB.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&chunks); err != nil { t.Fatal(err) }
	if renewErr == nil {
		if leases != 1 || chunks != 1 { t.Fatalf("renewal won but lease/staging diverged: leases=%d chunks=%d", leases, chunks) }
	} else if leases != 0 || chunks != 0 {
		t.Fatalf("reaper won but left orphaned state: renewErr=%v leases=%d chunks=%d", renewErr, leases, chunks)
	}
}

func TestSQLiteCrashAfterStageSyncPreservesPreviousPublishedFile(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "crash-recovery.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE sftp_files (id INTEGER PRIMARY KEY AUTOINCREMENT,user_id INTEGER NOT NULL,path TEXT NOT NULL,parent_path TEXT NOT NULL DEFAULT '',is_directory BOOLEAN NOT NULL,content BLOB,mode INTEGER NOT NULL,size INTEGER NOT NULL,mod_time DATETIME NOT NULL,access_time DATETIME NOT NULL,revision BIGINT NOT NULL DEFAULT 1,UNIQUE(user_id,path))`)
	if err != nil { t.Fatal(err) }
	if err := ensureFileChunkSchema(db, "sqlite"); err != nil { t.Fatal(err) }
	fs := &databaseFileSystem{db: db, dbType: "sqlite", userID: 404}
	if err := fs.ensureRoot(); err != nil { t.Fatal(err) }
	if err := fs.mkdir("crash", 0755); err != nil { t.Fatal(err) }
	original := []byte("last-known-good-version")
	initial, err := fs.write("crash/file.bin")
	if err != nil { t.Fatal(err) }
	if _, err := initial.WriteAt(original, 0); err != nil { t.Fatal(err) }
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }
	update, err := fs.writeExistingMode("crash/file.bin")
	if err != nil { t.Fatal(err) }
	w := update
	if _, err := w.WriteAt([]byte("unpublished replacement"), 0); err != nil { t.Fatal(err) }
	if err := w.Sync(); err != nil { t.Fatal(err) }
	var staged int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&staged); err != nil { t.Fatal(err) }
	if staged == 0 { t.Fatal("Sync did not persist staged replacement data") }
	w.stopLeaseHeartbeat()
	if err := db.Close(); err != nil { t.Fatal(err) }

	// Reopen through a distinct database handle, as a restarted process would.
	recoveredDB, err := sql.Open("sqlite", dbPath)
	if err != nil { t.Fatal(err) }
	recoveredDB.SetMaxOpenConns(1)
	defer recoveredDB.Close()
	recoveredFS := &databaseFileSystem{db: recoveredDB, dbType: "sqlite", userID: fs.userID}
	reader, err := recoveredFS.read("crash/file.bin")
	if err != nil { t.Fatalf("previous published file missing after restart: %v", err) }
	got := make([]byte, len(original))
	if n, err := reader.ReadAt(got, 0); err != nil && err != io.EOF { t.Fatal(err) } else if n != len(got) { t.Fatalf("recovered read = %d, want %d", n, len(got)) }
	if !bytes.Equal(got, original) { t.Fatalf("crash exposed incomplete replacement: %q", got) }
	if _, err := recoveredDB.Exec("UPDATE sftp_file_writer_leases SET lease_until=datetime('now','-1 minute') WHERE user_id=? AND stage_id=?", fs.userID, w.stageID); err != nil { t.Fatal(err) }
	if err := reapExpiredFileWriteLeases(recoveredDB, "sqlite", time.Now().UTC()); err != nil { t.Fatal(err) }
	if err := recoveredDB.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&staged); err != nil { t.Fatal(err) }
	if staged != 0 { t.Fatalf("abandoned staging survived reclamation: %d rows", staged) }
	reader, err = recoveredFS.read("crash/file.bin")
	if err != nil { t.Fatal(err) }
	got = make([]byte, len(original))
	if n, err := reader.ReadAt(got, 0); err != nil && err != io.EOF { t.Fatal(err) } else if n != len(got) { t.Fatalf("post-recovery read = %d, want %d", n, len(got)) }
	if !bytes.Equal(got, original) { t.Fatal("reclaiming abandoned staging altered the previous published file") }
}

func TestDatabaseWriterTransferErrorAbortsPublication(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("disconnect", 0755); err != nil { t.Fatal(err) }
	original := []byte("published-before-disconnect")
	initial, err := fs.write("disconnect/file.bin")
	if err != nil { t.Fatal(err) }
	if _, err := initial.WriteAt(original, 0); err != nil { t.Fatal(err) }
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }
	writer, err := fs.writeExistingMode("disconnect/file.bin")
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("partial replacement"), 0); err != nil { t.Fatal(err) }
	writer.TransferError(io.ErrUnexpectedEOF)
	if err := writer.Close(); err == nil { t.Fatal("interrupted database transfer was published") }
	var remainingLeases, remainingStages int
	w := writer
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_writer_leases WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&remainingLeases); err != nil { t.Fatal(err) }
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&remainingStages); err != nil { t.Fatal(err) }
	if remainingLeases != 0 || remainingStages != 0 { t.Fatalf("interrupted transfer left lease/staging rows: %d/%d", remainingLeases, remainingStages) }
	reader, err := fs.read("disconnect/file.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(original))
	if n, err := reader.ReadAt(got, 0); err != nil && err != io.EOF { t.Fatal(err) } else if n != len(got) { t.Fatalf("read previous file = %d, want %d", n, len(got)) }
	if !bytes.Equal(got, original) { t.Fatalf("interrupted transfer changed previous file: %q", got) }
}

func TestDatabaseSFTPExclusiveCreateReservesPathAtOpen(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	if err := fs.mkdir("exclusive", 0755); err != nil { t.Fatal(err) }
	handler := &SftpHandler{user: &User{Username: "exclusive", Perms: PermWrite}, storageBackend: "database", dbFS: fs}
	flags := sftp.Request{Filepath: "exclusive/new.bin", Flags: 2 | 8 | 32}
	first, err := handler.openDatabaseWriter(&flags, flags.Pflags())
	if err != nil { t.Fatalf("first exclusive open: %v", err) }
	if _, err := handler.openDatabaseWriter(&flags, flags.Pflags()); !errors.Is(err, os.ErrExist) { t.Fatalf("second exclusive open = %v, want os.ErrExist", err) }
	if err := first.Close(); err != nil { t.Fatalf("close reserved empty file: %v", err) }
	info, err := fs.stat("exclusive/new.bin")
	if err != nil { t.Fatalf("exclusive file was not published: %v", err) }
	if info.Size() != 0 { t.Fatalf("new exclusive file size = %d, want 0", info.Size()) }
}

func TestDatabaseWriterDefersExactBufferBoundaryFlush(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	writer, err := fs.write("buffer-boundary.bin")
	if err != nil { t.Fatal(err) }
	w := writer.(*dbWriter)

	payload := bytes.Repeat([]byte{0xa5}, databaseWriteBufferLimit)
	if n, err := w.WriteAt(payload, 0); err != nil || n != len(payload) {
		t.Fatalf("buffer-boundary WriteAt = %d/%d, %v", n, len(payload), err)
	}
	if w.hasStagedChunks {
		t.Fatal("exactly-full final buffer was flushed before another write arrived")
	}
	if len(w.chunks) != databaseWriteBufferLimit/databaseFileChunkSize {
		t.Fatalf("buffered chunks = %d, want %d", len(w.chunks), databaseWriteBufferLimit/databaseFileChunkSize)
	}
	var staged int
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&staged); err != nil { t.Fatal(err) }
	if staged != 0 { t.Fatalf("staging rows at exact buffer boundary = %d, want 0", staged) }

	secondChunk := bytes.Repeat([]byte{0x3c}, databaseFileChunkSize)
	if n, err := w.WriteAt(secondChunk, databaseWriteBufferLimit); err != nil || n != len(secondChunk) {
		t.Fatalf("buffer-overflow WriteAt = %d/%d, %v", n, len(secondChunk), err)
	}
	if w.hasStagedChunks {
		t.Fatal("writer flushed before the bounded one-chunk headroom was consumed")
	}
	if n, err := w.WriteAt([]byte{0x5a}, databaseWriteBufferLimit+databaseFileChunkSize); err != nil || n != 1 {
		t.Fatalf("post-overflow WriteAt = %d/1, %v", n, err)
	}
	if !w.hasStagedChunks {
		t.Fatal("writer did not flush once the bounded buffer was exceeded")
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", fs.userID, w.stageID).Scan(&staged); err != nil { t.Fatal(err) }
	if staged != databaseWriteBufferLimit/databaseFileChunkSize+1 {
		t.Fatalf("staged chunks after overflow = %d, want %d", staged, databaseWriteBufferLimit/databaseFileChunkSize+1)
	}

	if err := w.Close(); err != nil { t.Fatal(err) }
	info, err := fs.stat("buffer-boundary.bin")
	if err != nil { t.Fatal(err) }
	if info.Size() != int64(databaseWriteBufferLimit+databaseFileChunkSize+1) {
		t.Fatalf("published size = %d, want %d", info.Size(), databaseWriteBufferLimit+databaseFileChunkSize+1)
	}
	reader, err := fs.read("buffer-boundary.bin")
	if err != nil { t.Fatal(err) }
	first := make([]byte, 1)
	last := make([]byte, 1)
	if _, err := reader.ReadAt(first, 0); err != nil { t.Fatal(err) }
	if _, err := reader.ReadAt(last, databaseWriteBufferLimit+databaseFileChunkSize); err != nil { t.Fatal(err) }
	if first[0] != 0xa5 || last[0] != 0x5a {
		t.Fatalf("published boundary bytes = %#x/%#x, want %#x/%#x", first[0], last[0], 0xa5, 0x5a)
	}
}
