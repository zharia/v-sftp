//go:build linux

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	fusefs "github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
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


func TestDatabaseFuseOpenSupportsNonTruncatingWrites(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	if err := store.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	original := []byte("preserve the beginning and end of this existing file")
	initial, err := store.write("docs/existing.txt")
	if err != nil { t.Fatal(err) }
	if n, err := initial.WriteAt(original, 0); err != nil || n != len(original) {
		t.Fatalf("initial write = %d, %v", n, err)
	}
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }

	node := &databaseFuseNode{store: store, name: "docs/existing.txt", perms: PermRead | PermWrite}
	handle, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY), &fuse.OpenOut{})
	if errno != 0 { t.Fatalf("non-truncating open errno = %v", errno) }
	fh := handle.(*databaseFuseHandle)
	replacement := []byte("middle")
	if n, errno := fh.Write(context.Background(), replacement, 17); errno != 0 || int(n) != len(replacement) {
		t.Fatalf("FUSE write = %d, %v", n, errno)
	}
	if errno := fh.Release(context.Background()); errno != 0 {
		t.Fatalf("FUSE release errno = %v", errno)
	}
	reader, err := store.read("docs/existing.txt")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(original))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("read after FUSE update = %d, %v", n, err)
	}
	want := append([]byte(nil), original...)
	copy(want[17:], replacement)
	if string(got) != string(want) { t.Fatalf("updated contents = %q, want %q", got, want) }
}


func TestDatabaseFuseOpenReadWriteSeesStagedChanges(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	if err := store.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	original := []byte("read-write handles must see their own staged updates")
	initial, err := store.write("docs/shared.txt")
	if err != nil { t.Fatal(err) }
	if n, err := initial.WriteAt(original, 0); err != nil || n != len(original) {
		t.Fatalf("initial write = %d, %v", n, err)
	}
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }

	node := &databaseFuseNode{store: store, name: "docs/shared.txt", perms: PermRead | PermWrite}
	handle, _, errno := node.Open(context.Background(), uint32(syscall.O_RDWR), &fuse.OpenOut{})
	if errno != 0 { t.Fatalf("O_RDWR open errno = %v", errno) }
	fh := handle.(*databaseFuseHandle)
	first := make([]byte, len(original))
	result, errno := fh.Read(context.Background(), first, 0)
	if errno != 0 { t.Fatalf("initial handle read errno = %v", errno) }
	read, status := result.Bytes(nil)
	if status != fuse.OK || string(read) != string(original) {
		t.Fatalf("initial handle read = %q, %v", read, status)
	}

	replacement := []byte("staged")
	if n, errno := fh.Write(context.Background(), replacement, 12); errno != 0 || int(n) != len(replacement) {
		t.Fatalf("handle write = %d, %v", n, errno)
	}
	second := make([]byte, len(original))
	result, errno = fh.Read(context.Background(), second, 0)
	if errno != 0 { t.Fatalf("read-your-writes errno = %v", errno) }
	read, status = result.Bytes(nil)
	want := append([]byte(nil), original...)
	copy(want[12:], replacement)
	if status != fuse.OK || string(read) != string(want) {
		t.Fatalf("read-your-writes = %q, %v; want %q", read, status, want)
	}
	if errno := fh.Release(context.Background()); errno != 0 {
		t.Fatalf("O_RDWR release errno = %v", errno)
	}

	published, err := store.read("docs/shared.txt")
	if err != nil { t.Fatal(err) }
	final := make([]byte, len(original))
	if n, err := published.ReadAt(final, 0); err != nil || n != len(final) {
		t.Fatalf("published read = %d, %v", n, err)
	}
	if string(final) != string(want) { t.Fatalf("published contents = %q, want %q", final, want) }
}


func TestDatabaseFuseSetattrSupportsZeroTruncateAndMetadata(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	if err := store.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	payload := []byte("truncate me")
	writer, err := store.write("docs/file.txt")
	if err != nil { t.Fatal(err) }
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
		t.Fatalf("initial write = %d, %v", n, err)
	}
	if err := writer.(io.Closer).Close(); err != nil { t.Fatal(err) }

	node := &databaseFuseNode{store: store, name: "docs/file.txt", perms: PermRead | PermWrite}
	out := &fuse.AttrOut{}
	zero := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_SIZE, Size:0}}
	if errno := node.Setattr(context.Background(), nil, zero, out); errno != 0 {
		t.Fatalf("zero-size setattr errno = %v", errno)
	}
	info, err := store.stat("docs/file.txt")
	if err != nil { t.Fatal(err) }
	if info.Size() != 0 { t.Fatalf("size after zero truncate = %d, want 0", info.Size()) }

	mode := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_MODE, Mode:0600}}
	if errno := node.Setattr(context.Background(), nil, mode, out); errno != 0 {
		t.Fatalf("mode setattr errno = %v", errno)
	}
	if info, err = store.stat("docs/file.txt"); err != nil { t.Fatal(err) }
	if info.Mode().Perm() != 0600 { t.Fatalf("mode = %o, want 600", info.Mode().Perm()) }

	extend := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_SIZE, Size:8}}
	if errno := node.Setattr(context.Background(), nil, extend, out); errno != 0 {
		t.Fatalf("size extension errno = %v", errno)
	}
	reader, err := store.read("docs/file.txt")
	if err != nil { t.Fatal(err) }
	zeros := make([]byte, 8)
	if n, err := reader.ReadAt(zeros, 0); err != nil || n != len(zeros) {
		t.Fatalf("read extended file = %d, %v", n, err)
	}
	for i, value := range zeros { if value != 0 { t.Fatalf("extended byte %d = %d, want zero", i, value) } }

	owner := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_UID, Owner:fuse.Owner{Uid:1234}}}
	if errno := node.Setattr(context.Background(), nil, owner, out); errno != syscall.EPERM {
		t.Fatalf("ownership setattr errno = %v, want EPERM", errno)
	}
}

func TestDatabaseFuseSetattrRejectsActiveWriter(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	if err := store.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	writer, err := store.write("docs/file.txt")
	if err != nil { t.Fatal(err) }
	node := &databaseFuseNode{store: store, name: "docs/file.txt", perms: PermWrite, pending: writer.(*dbWriter)}
	in := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_SIZE, Size:1}}
	if errno := node.Setattr(context.Background(), nil, in, &fuse.AttrOut{}); errno != syscall.EBUSY {
		t.Fatalf("setattr with active writer errno = %v, want EBUSY", errno)
	}
	_ = writer.(io.Closer).Close()
}


func TestDatabaseFuseMountEndToEnd(t *testing.T) {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skipf("kernel FUSE device unavailable: %v", err)
	}
	store, db := testDatabaseFS(t)
	defer db.Close()
	payload := []byte("database-backed FUSE integration")
	initial, err := store.write("mounted.txt")
	if err != nil { t.Fatal(err) }
	if n, err := initial.WriteAt(payload, 0); err != nil || n != len(payload) { t.Fatalf("seed write = %d, %v", n, err) }
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }
	mountpoint := t.TempDir()
	root := &databaseFuseNode{store:store, perms:PermRead | PermList | PermWrite | PermDelete}
	server, err := fusefs.Mount(mountpoint, root, &fusefs.Options{
		MountOptions:fuse.MountOptions{FsName:"v-sftp-test", Name:"v-sftp integration test", Options:[]string{"default_permissions"}},
	})
	if err != nil { t.Skipf("FUSE mount unavailable in this environment: %v", err) }
	defer func() {
		if err := server.Unmount(); err != nil { t.Errorf("unmount FUSE test mount: %v", err) }
	}()

	file := filepath.Join(mountpoint, "mounted.txt")
	got, err := os.ReadFile(file)
	if err != nil { t.Fatalf("mounted read: %v", err) }
	if string(got) != string(payload) { t.Fatalf("mounted read = %q, want %q", got, payload) }
	if err := os.WriteFile(file, []byte("replacement through FUSE"), 0640); err != nil {
		t.Fatalf("truncate-on-open write through FUSE: %v", err)
	}

	renamed := filepath.Join(mountpoint, "renamed.txt")
	if err := os.Rename(file, renamed); err != nil { t.Fatal(err) }
	if err := os.Chmod(renamed, 0600); err != nil { t.Fatal(err) }
	if err := os.Truncate(renamed, 0); err != nil { t.Fatal(err) }
	info, err := os.Stat(renamed)
	if err != nil { t.Fatal(err) }
	if info.Size() != 0 { t.Fatalf("mounted file size after truncate = %d, want 0", info.Size()) }
	if info.Mode().Perm() != 0600 { t.Fatalf("mounted file mode = %o, want 600", info.Mode().Perm()) }
	if err := os.Remove(renamed); err != nil { t.Fatal(err) }
}


func TestDatabaseFuseCreatePublishesNewFile(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	node := &databaseFuseNode{store:store, perms:PermWrite | PermRead | PermList}
	_, rawHandle, _, errno := node.Create(context.Background(), "created.txt", uint32(syscall.O_WRONLY|syscall.O_EXCL), 0640, &fuse.EntryOut{})
	if errno != 0 { t.Fatalf("FUSE create errno = %v", errno) }
	handle := rawHandle.(*databaseFuseHandle)
	payload := []byte("created through the FUSE node contract")
	if n, errno := handle.Write(context.Background(), payload, 0); errno != 0 || int(n) != len(payload) {
		t.Fatalf("created handle write = %d, %v", n, errno)
	}
	if errno := handle.Release(context.Background()); errno != 0 { t.Fatalf("created handle release = %v", errno) }
	reader, err := store.read("created.txt")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(payload))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("created file read = %d, %v", n, err) }
	if string(got) != string(payload) { t.Fatalf("created contents = %q, want %q", got, payload) }
	if _, _, _, errno := node.Create(context.Background(), "created.txt", uint32(syscall.O_WRONLY|syscall.O_EXCL), 0640, &fuse.EntryOut{}); errno != syscall.EEXIST {
		t.Fatalf("exclusive create errno = %v, want EEXIST", errno)
	}
}
