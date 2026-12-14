package main

import (
	"database/sql"
	"io"
	"os"
	"testing"

	"github.com/pkg/sftp"
	_ "modernc.org/sqlite"
)

func testDatabaseFS(t *testing.T) (*databaseFileSystem, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	_, err = db.Exec(`CREATE TABLE sftp_files (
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
	)`)
	if err != nil { db.Close(); t.Fatal(err) }
	fs := &databaseFileSystem{db:db, dbType:"sqlite", userID:7}
	if err := fs.ensureRoot(); err != nil { db.Close(); t.Fatal(err) }
	return fs, db
}

func TestDatabaseFilesystemRoundTripAndRename(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()

	if err := fs.mkdir("docs", 0755); err != nil { t.Fatal(err) }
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
	if err := fs.remove("docs/renamed.txt", false); err != nil { t.Fatal(err) }
	if _, err := fs.stat("docs/renamed.txt"); !os.IsNotExist(err) { t.Fatalf("removed file stat error = %v, want not-exist", err) }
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

	if err := fs.setstat("docs/file.bin", &sftp.FileStat{Mode: 0600}); err != nil {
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
