//go:build linux

package main

import (
	"context"
	"io"
	"os"
	"syscall"
	"testing"
)

func TestDatabaseFuseRenameMovesFilesAndDirectories(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()

	if err := store.mkdir("before", 0755); err != nil { t.Fatal(err) }
	if err := store.mkdir("before/nested", 0755); err != nil { t.Fatal(err) }
	if err := store.mkdir("destination", 0755); err != nil { t.Fatal(err) }
	writer, err := store.write("before/nested/data.bin")
	if err != nil { t.Fatal(err) }
	payload := []byte("payload survives namespace movement")
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
		t.Fatalf("write = %d, %v", n, err)
	}
	if err := writer.(io.Closer).Close(); err != nil { t.Fatal(err) }

	root := &databaseFuseNode{store: store, perms: PermDelete | PermWrite}
	if got := root.Rename(context.Background(), "before", root, "after", 0); got != 0 {
		t.Fatalf("directory rename errno = %v", got)
	}
	if _, err := store.stat("after/nested/data.bin"); err != nil {
		t.Fatalf("subtree file missing after directory rename: %v", err)
	}
	if _, err := store.stat("before/nested/data.bin"); !os.IsNotExist(err) {
		t.Fatalf("old subtree path still exists: %v", err)
	}

	source := &databaseFuseNode{store: store, name: "after/nested", perms: PermDelete | PermWrite}
	target := &databaseFuseNode{store: store, name: "destination", perms: PermDelete | PermWrite}
	if got := source.Rename(context.Background(), "data.bin", target, "moved.bin", 0); got != 0 {
		t.Fatalf("file rename errno = %v", got)
	}
	reader, err := store.read("destination/moved.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(payload))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(payload) {
		t.Fatalf("read after file rename = %d, %v", n, err)
	}
	if string(got) != string(payload) { t.Fatalf("payload after rename = %q", got) }
}

func TestDatabaseFuseRenameRejectsUnsupportedAndUnsafeRequests(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	if err := store.mkdir("source", 0755); err != nil { t.Fatal(err) }
	if err := store.mkdir("target", 0755); err != nil { t.Fatal(err) }

	root := &databaseFuseNode{store: store, perms: PermDelete | PermWrite}
	target := &databaseFuseNode{store: store, name: "target", perms: PermDelete | PermWrite}
	if got := root.Rename(context.Background(), "source", root, "renamed", 1); got != syscall.EOPNOTSUPP {
		t.Fatalf("rename flags errno = %v, want EOPNOTSUPP", got)
	}
	if got := root.Rename(context.Background(), "source", root, "bad/name", 0); got != syscall.EINVAL {
		t.Fatalf("separator errno = %v, want EINVAL", got)
	}
	if got := root.Rename(context.Background(), "source", target, "moved", 0); got != 0 {
		t.Fatalf("valid move errno = %v", got)
	}
	if got := root.Rename(context.Background(), "missing", root, "other", 0); got != syscall.ENOENT {
		t.Fatalf("missing source errno = %v, want ENOENT", got)
	}
	if got := target.Rename(context.Background(), "moved", target, "moved", 0); got != 0 {
		t.Fatalf("same-path rename errno = %v, want success", got)
	}
	if got := root.Rename(context.Background(), "missing", root, "missing", 0); got != syscall.ENOENT {
		t.Fatalf("missing same-path rename errno = %v, want ENOENT", got)
	}
}
