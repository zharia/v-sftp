//go:build linux && integration

package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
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
	if got := root.Rename(context.Background(), "source", root, "renamed", 2); got != syscall.EOPNOTSUPP {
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



func TestDatabaseFuseLookupPopulatesKernelOwnerAttributes(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	writer, err := store.writeMode("entry.txt", 0640)
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("entry"), 0); err != nil { t.Fatal(err) }
	if err := writer.(io.Closer).Close(); err != nil { t.Fatal(err) }

	root := &databaseFuseNode{store:store, perms:PermRead | PermList | PermWrite}
	out := &fuse.EntryOut{}
	if _, errno := root.Lookup(context.Background(), "entry.txt", out); errno != 0 {
		t.Fatalf("lookup errno = %v", errno)
	}
	if out.Uid != uint32(os.Getuid()) || out.Gid != uint32(os.Getgid()) {
		t.Fatalf("kernel-visible owner = %d:%d, want %d:%d", out.Uid, out.Gid, os.Getuid(), os.Getgid())
	}
	if out.Mode&syscall.S_IFMT != syscall.S_IFREG || out.Mode&0777 != 0640 {
		t.Fatalf("kernel-visible mode = %#o, want regular file 0640", out.Mode)
	}
	if out.Size != uint64(len("entry")) {
		t.Fatalf("kernel-visible size = %d, want %d", out.Size, len("entry"))
	}
}

func TestDatabaseFuseAppendModeAppendsAndRejectsStaleConcurrentHandle(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	seed, err := store.write("append.txt")
	if err != nil { t.Fatal(err) }
	if _, err := seed.WriteAt([]byte("base"), 0); err != nil { t.Fatal(err) }
	if err := seed.(io.Closer).Close(); err != nil { t.Fatal(err) }
	node := &databaseFuseNode{store:store, name:"append.txt", perms:PermRead | PermWrite}
	firstHandle, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY|syscall.O_APPEND))
	if errno != 0 { t.Fatalf("append open = %v", errno) }
	secondHandle, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY|syscall.O_APPEND))
	if errno != 0 { t.Fatalf("second append open = %v", errno) }
	first, second := firstHandle.(*databaseFuseHandle), secondHandle.(*databaseFuseHandle)
	if n, errno := first.Write(context.Background(), []byte("-one"), 0); errno != 0 || n != 4 { t.Fatalf("first append = %d, %v", n, errno) }
	if n, errno := second.Write(context.Background(), []byte("-two"), 0); errno != 0 || n != 4 { t.Fatalf("second staged append = %d, %v", n, errno) }
	if errno := first.Release(context.Background()); errno != 0 { t.Fatalf("first release = %v", errno) }
	if errno := second.Release(context.Background()); errno != syscall.EAGAIN { t.Fatalf("stale concurrent append release = %v, want EAGAIN", errno) }
	reader, err := store.read("append.txt")
	if err != nil { t.Fatal(err) }
	got := make([]byte, 8)
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read = %d, %v", n, err) }
	if string(got) != "base-one" { t.Fatalf("contents = %q, want base-one", got) }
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
	handle, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY))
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
	handle, _, errno := node.Open(context.Background(), uint32(syscall.O_RDWR))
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

	// Some Linux FUSE setattr requests carry the caller's unchanged owner
	// alongside chmod. Such fields are harmless no-ops because this VFS
	// exposes the mounting process identity rather than persistent ownership.
	unchangedOwner := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{
		Valid:fuse.FATTR_UID | fuse.FATTR_GID,
		Owner:fuse.Owner{Uid:uint32(os.Getuid()), Gid:uint32(os.Getgid())},
	}}
	if errno := node.Setattr(context.Background(), nil, unchangedOwner, out); errno != 0 {
		t.Fatalf("identity-preserving ownership setattr errno = %v, want success", errno)
	}
	changedOwner := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{
		Valid:fuse.FATTR_UID,
		Owner:fuse.Owner{Uid:uint32(os.Getuid()) + 1},
	}}
	if errno := node.Setattr(context.Background(), nil, changedOwner, out); errno != syscall.EPERM {
		t.Fatalf("ownership-changing setattr errno = %v, want EPERM", errno)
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
		if os.Getenv("REQUIRE_FUSE_MOUNT") == "1" {
			t.Fatalf("kernel FUSE device is required for this acceptance run: %v", err)
		}
		t.Skipf("kernel FUSE device unavailable: %v", err)
	}
	store, db := testDatabaseFS(t)
	db.SetMaxOpenConns(1) // SQLite :memory: databases are connection-local.
	defer db.Close()
	payload := []byte("database-backed FUSE integration")
	initial, err := store.write("mounted.txt")
	if err != nil { t.Fatal(err) }
	if n, err := initial.WriteAt(payload, 0); err != nil || n != len(payload) { t.Fatalf("seed write = %d, %v", n, err) }
	if err := initial.(io.Closer).Close(); err != nil { t.Fatal(err) }
	mountpoint := t.TempDir()
	root := &databaseFuseNode{store:store, perms:PermRead | PermList | PermWrite | PermDelete}
	noCache := time.Duration(0)
	server, err := fusefs.Mount(mountpoint, root, &fusefs.Options{
		EntryTimeout: &noCache,
		AttrTimeout: &noCache,
		MountOptions:fuse.MountOptions{FsName:"v-sftp-test", Name:"v-sftp integration test", Options:[]string{"default_permissions"}},
	})
	if err != nil {
		if os.Getenv("REQUIRE_FUSE_MOUNT") == "1" {
			t.Fatalf("FUSE mount is required for this acceptance run: %v", err)
		}
		t.Skipf("FUSE mount unavailable in this environment: %v", err)
	}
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
	created := filepath.Join(mountpoint, "created.txt")
	if err := os.WriteFile(created, payload, 0640); err != nil {
		t.Fatalf("create through FUSE: %v", err)
	}
	createdData, err := os.ReadFile(created)
	if err != nil || string(createdData) != string(payload) {
		t.Fatalf("read created FUSE file = %q, %v", createdData, err)
	}
	if err := os.Remove(created); err != nil { t.Fatalf("remove created FUSE file: %v", err) }

	openWriter, err := os.OpenFile(file, os.O_WRONLY, 0)
	if err != nil { t.Fatalf("open before rename: %v", err) }
	renamed := filepath.Join(mountpoint, "renamed.txt")
	if err := os.Rename(file, renamed); err != nil {
		_, oldErr := store.stat("mounted.txt")
		_, newErr := store.stat("renamed.txt")
		t.Fatalf("mounted rename: %v (old path stat: %v; new path stat: %v)", err, oldErr, newErr)
	}
	if n, err := openWriter.WriteAt([]byte("post-rename"), 0); err != nil || n != len("post-rename") {
		t.Fatalf("write through open handle after rename = %d, %v", n, err)
	}
	if err := openWriter.Close(); err != nil { t.Fatalf("release writer after rename: %v", err) }
	renamedData, err := os.ReadFile(renamed)
	if err != nil { t.Fatalf("read renamed file: %v", err) }
	if len(renamedData) < len("post-rename") || string(renamedData[:len("post-rename")]) != "post-rename" {
		t.Fatalf("renamed file did not receive open-handle write: %q", renamedData)
	}
	if err := os.Chmod(renamed, 0600); err != nil { t.Fatal(err) }
	if err := os.Truncate(renamed, 0); err != nil { t.Fatal(err) }
	info, err := os.Stat(renamed)
	if err != nil { t.Fatal(err) }
	if info.Size() != 0 { t.Fatalf("mounted file size after truncate = %d, want 0", info.Size()) }
	if info.Mode().Perm() != 0600 { t.Fatalf("mounted file mode = %o, want 600", info.Mode().Perm()) }
	if err := os.Remove(renamed); err != nil { t.Fatal(err) }

	// A directory move must also rebind writers opened below that directory.
	if err := os.Mkdir(filepath.Join(mountpoint, "before"), 0755); err != nil { t.Fatal(err) }
	nested := filepath.Join(mountpoint, "before", "nested.txt")
	if err := os.WriteFile(nested, []byte("initial"), 0640); err != nil { t.Fatal(err) }
	nestedWriter, err := os.OpenFile(nested, os.O_WRONLY, 0)
	if err != nil { t.Fatalf("open nested file before directory rename: %v", err) }
	if err := os.Rename(filepath.Join(mountpoint, "before"), filepath.Join(mountpoint, "after")); err != nil {
		nestedWriter.Close()
		t.Fatalf("rename directory with open descendant: %v", err)
	}
	if n, err := nestedWriter.WriteAt([]byte("updated"), 0); err != nil || n != len("updated") {
		nestedWriter.Close()
		t.Fatalf("write through descendant handle after directory rename = %d, %v", n, err)
	}
	if err := nestedWriter.Close(); err != nil { t.Fatalf("release descendant writer after directory rename: %v", err) }
	nestedData, err := os.ReadFile(filepath.Join(mountpoint, "after", "nested.txt"))
	if err != nil { t.Fatalf("read descendant after directory rename: %v", err) }
	if string(nestedData) != "updated" { t.Fatalf("renamed directory descendant content = %q, want updated", nestedData) }
}




func TestDatabaseFuseEnforcesOwnerModeBits(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()

	writeOnly, err := store.writeMode("write-only.txt", 0200)
	if err != nil { t.Fatal(err) }
	if _, err := writeOnly.WriteAt([]byte("w"), 0); err != nil { t.Fatal(err) }
	if err := writeOnly.Close(); err != nil { t.Fatal(err) }
	readNode := &databaseFuseNode{store:store, name:"write-only.txt", perms:PermRead | PermWrite}
	if _, _, errno := readNode.Open(context.Background(), 0); errno != syscall.EACCES {
		t.Fatalf("read-only open of owner-write-only file = %v, want EACCES", errno)
	}
	handle, _, errno := readNode.Open(context.Background(), uint32(syscall.O_WRONLY))
	if errno != 0 { t.Fatalf("write-only open = %v", errno) }
	if errno := handle.(*databaseFuseHandle).Release(context.Background()); errno != 0 {
		t.Fatalf("release write-only handle = %v", errno)
	}

	readOnly, err := store.writeMode("read-only.txt", 0400)
	if err != nil { t.Fatal(err) }
	if _, err := readOnly.WriteAt([]byte("r"), 0); err != nil { t.Fatal(err) }
	if err := readOnly.Close(); err != nil { t.Fatal(err) }
	writeNode := &databaseFuseNode{store:store, name:"read-only.txt", perms:PermRead | PermWrite}
	if _, _, errno := writeNode.Open(context.Background(), uint32(syscall.O_WRONLY)); errno != syscall.EACCES {
		t.Fatalf("write-only open of owner-read-only file = %v, want EACCES", errno)
	}

	root := &databaseFuseNode{store:store, perms:PermRead | PermList | PermWrite | PermDelete}
	mode := os.FileMode(0500)
	if err := store.setattr("", &mode, nil, nil, nil); err != nil { t.Fatal(err) }
	if _, errno := root.Mkdir(context.Background(), "blocked", 0755, &fuse.EntryOut{}); errno != syscall.EACCES {
		t.Fatalf("mkdir in non-writable directory = %v, want EACCES", errno)
	}
	mode = 0400
	if err := store.setattr("", &mode, nil, nil, nil); err != nil { t.Fatal(err) }
	if _, errno := root.Lookup(context.Background(), "read-only.txt", &fuse.EntryOut{}); errno != syscall.EACCES {
		t.Fatalf("lookup in non-searchable directory = %v, want EACCES", errno)
	}
	if _, errno := root.Readdir(context.Background()); errno != syscall.EACCES {
		t.Fatalf("readdir in non-readable directory = %v, want EACCES", errno)
	}
}


func TestDatabaseFuseActiveHandleTruncateAndExtend(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	payload := make([]byte, databaseFileChunkSize+100)
	for i := range payload { payload[i] = byte('a' + (i % 26)) }
	seed, err := store.write("truncate.txt")
	if err != nil { t.Fatal(err) }
	if _, err := seed.WriteAt(payload, 0); err != nil { t.Fatal(err) }
	if err := seed.(io.Closer).Close(); err != nil { t.Fatal(err) }

	node := &databaseFuseNode{store:store, name:"truncate.txt", perms:PermRead | PermWrite}
	handle, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY))
	if errno != 0 { t.Fatalf("open writer: %v", errno) }
	fh := handle.(*databaseFuseHandle)
	shrink := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_SIZE, Size:uint64(databaseFileChunkSize+5)}}
	if errno := node.Setattr(context.Background(), fh, shrink, &fuse.AttrOut{}); errno != 0 { t.Fatalf("shrink active writer: %v", errno) }
	extend := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_SIZE, Size:uint64(databaseFileChunkSize+9)}}
	if errno := node.Setattr(context.Background(), fh, extend, &fuse.AttrOut{}); errno != 0 { t.Fatalf("extend active writer: %v", errno) }
	if errno := fh.Release(context.Background()); errno != 0 { t.Fatalf("release after truncate: %v", errno) }

	reader, err := store.read("truncate.txt")
	if err != nil { t.Fatal(err) }
	got := make([]byte, databaseFileChunkSize+9)
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read truncated file = %d, %v", n, err) }
	want := append([]byte(nil), payload[:databaseFileChunkSize+5]...)
	want = append(want, 0, 0, 0, 0)
	if string(got) != string(want) { t.Fatalf("truncate then extend tail = %v, want %v", got[len(got)-9:], want[len(want)-9:]) }
}

func TestDatabaseFuseOpenHandlesKeepTheirOwnWriterForSetattr(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	seed, err := store.write("multi-handle.txt")
	if err != nil { t.Fatal(err) }
	if _, err := seed.WriteAt([]byte("abcdefghij"), 0); err != nil { t.Fatal(err) }
	if err := seed.(io.Closer).Close(); err != nil { t.Fatal(err) }

	node := &databaseFuseNode{store:store, name:"multi-handle.txt", perms:PermRead | PermWrite}
	firstRaw, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY))
	if errno != 0 { t.Fatal(errno) }
	secondRaw, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY))
	if errno != 0 { t.Fatal(errno) }
	first, second := firstRaw.(*databaseFuseHandle), secondRaw.(*databaseFuseHandle)
	truncate := &fuse.SetAttrIn{SetAttrInCommon:fuse.SetAttrInCommon{Valid:fuse.FATTR_SIZE, Size:3}}
	if errno := node.Setattr(context.Background(), first, truncate, &fuse.AttrOut{}); errno != 0 { t.Fatalf("setattr first handle: %v", errno) }
	if errno := first.Release(context.Background()); errno != 0 { t.Fatalf("release first handle: %v", errno) }
	if errno := second.Release(context.Background()); errno != syscall.EAGAIN { t.Fatalf("stale second handle release = %v, want EAGAIN", errno) }
}

func TestDatabaseFuseRejectsInvalidPathComponents(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	root := &databaseFuseNode{store:store, perms:PermRead | PermList | PermWrite | PermDelete}
	for _, name := range []string{"", ".", "..", "../escape", "nested/name", `nested\\escape`} {
		if _, errno := root.Lookup(context.Background(), name, &fuse.EntryOut{}); errno != syscall.EINVAL { t.Errorf("Lookup(%q) = %v, want EINVAL", name, errno) }
		if _, errno := root.Mkdir(context.Background(), name, 0755, &fuse.EntryOut{}); errno != syscall.EINVAL { t.Errorf("Mkdir(%q) = %v, want EINVAL", name, errno) }
		if errno := root.Unlink(context.Background(), name); errno != syscall.EINVAL { t.Errorf("Unlink(%q) = %v, want EINVAL", name, errno) }
		if errno := root.Rmdir(context.Background(), name); errno != syscall.EINVAL { t.Errorf("Rmdir(%q) = %v, want EINVAL", name, errno) }
	}
}

func TestDatabaseFuseCreateHonoursExclusiveOpen(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	root := &databaseFuseNode{store:store, perms:PermRead | PermList | PermWrite | PermDelete}
	_ = fusefs.NewNodeFS(root, &fusefs.Options{}) // Initialise the go-fuse inode bridge for direct node-operation tests.
	_, handle, _, errno := root.Create(context.Background(), "exclusive.txt", uint32(syscall.O_WRONLY|syscall.O_EXCL), 0640, &fuse.EntryOut{})
	if errno != 0 { t.Fatalf("first exclusive create = %v", errno) }
	if _, _, _, errno := root.Create(context.Background(), "exclusive.txt", uint32(syscall.O_WRONLY|syscall.O_EXCL), 0640, &fuse.EntryOut{}); errno != syscall.EEXIST {
		t.Fatalf("concurrent exclusive create = %v, want EEXIST", errno)
	}
	if errno := handle.(*databaseFuseHandle).Release(context.Background()); errno != 0 { t.Fatalf("release exclusive create: %v", errno) }
	if _, _, _, errno := root.Create(context.Background(), "exclusive.txt", uint32(syscall.O_WRONLY|syscall.O_EXCL), 0640, &fuse.EntryOut{}); errno != syscall.EEXIST {
		t.Fatalf("exclusive create over published file = %v, want EEXIST", errno)
	}
}


func TestDatabaseFuseRenameReplacesFilesAndEmptyDirectories(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	if err := store.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	for name, payload := range map[string]string{"docs/source.txt":"source payload", "docs/destination.txt":"old destination"} {
		w, err := store.write(name)
		if err != nil { t.Fatal(err) }
		if _, err := w.WriteAt([]byte(payload), 0); err != nil { t.Fatal(err) }
		if err := w.(io.Closer).Close(); err != nil { t.Fatal(err) }
	}
	docs := &databaseFuseNode{store:store, name:"docs", perms:PermRead | PermList | PermWrite | PermDelete}
	if errno := docs.Rename(context.Background(), "source.txt", docs, "destination.txt", 0); errno != 0 { t.Fatalf("replace file rename = %v", errno) }
	reader, err := store.read("docs/destination.txt")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len("source payload"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read replacement = %d, %v", n, err) }
	if string(got) != "source payload" { t.Fatalf("replacement content = %q", got) }

	if err := store.mkdir("docs/source-dir", 0755); err != nil { t.Fatal(err) }
	if err := store.mkdir("docs/empty-dest", 0755); err != nil { t.Fatal(err) }
	if errno := docs.Rename(context.Background(), "source-dir", docs, "empty-dest", 0); errno != 0 { t.Fatalf("replace empty directory = %v", errno) }
	if info, err := store.stat("docs/empty-dest"); err != nil || !info.IsDir() { t.Fatalf("replaced directory stat = %v, %v", info, err) }
}

func TestDatabaseFuseRenameNoReplaceAndNonEmptyDestination(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	if err := store.mkdir("docs", 0755); err != nil { t.Fatal(err) }
	for _, name := range []string{"source", "destination"} {
		w, err := store.write("docs/"+name)
		if err != nil { t.Fatal(err) }
		if err := w.(io.Closer).Close(); err != nil { t.Fatal(err) }
	}
	docs := &databaseFuseNode{store:store, name:"docs", perms:PermRead | PermList | PermWrite | PermDelete}
	if errno := docs.Rename(context.Background(), "source", docs, "destination", 1); errno != syscall.EEXIST { t.Fatalf("RENAME_NOREPLACE errno = %v, want EEXIST", errno) }
	if err := store.mkdir("docs/source-dir", 0755); err != nil { t.Fatal(err) }
	if err := store.mkdir("docs/dest-dir", 0755); err != nil { t.Fatal(err) }
	if err := store.mkdir("docs/dest-dir/child", 0755); err != nil { t.Fatal(err) }
	if errno := docs.Rename(context.Background(), "source-dir", docs, "dest-dir", 0); errno != syscall.ENOTEMPTY { t.Fatalf("replace non-empty directory errno = %v, want ENOTEMPTY", errno) }
}


func TestPrepareDatabaseFuseMountpointRequiresEmptyDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mount")
	resolved, err := prepareDatabaseFuseMountpoint(root)
	if err != nil { t.Fatal(err) }
	if !filepath.IsAbs(resolved) { t.Fatalf("mountpoint is not absolute: %q", resolved) }
	if _, err := os.Stat(resolved); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("do not hide"), 0600); err != nil { t.Fatal(err) }
	if _, err := prepareDatabaseFuseMountpoint(root); err == nil { t.Fatal("non-empty mountpoint accepted") }
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, nil, 0600); err != nil { t.Fatal(err) }
	if _, err := prepareDatabaseFuseMountpoint(file); err == nil { t.Fatal("regular file accepted as mountpoint") }
}


func TestDatabaseFuseOpenTruncatePreservesFileIdentityAndPublishesEmptyFile(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	seed, err := store.write("truncate-open.txt")
	if err != nil { t.Fatal(err) }
	if _, err := seed.WriteAt([]byte("old contents must disappear"), 0); err != nil { t.Fatal(err) }
	if err := seed.(io.Closer).Close(); err != nil { t.Fatal(err) }
	before, err := store.stat("truncate-open.txt")
	if err != nil { t.Fatal(err) }

	node := &databaseFuseNode{store:store, name:"truncate-open.txt", perms:PermRead | PermWrite}
	handle, _, errno := node.Open(context.Background(), uint32(syscall.O_WRONLY|syscall.O_TRUNC))
	if errno != 0 { t.Fatalf("open O_TRUNC: %v", errno) }
	if errno := handle.(*databaseFuseHandle).Release(context.Background()); errno != 0 { t.Fatalf("release O_TRUNC: %v", errno) }
	after, err := store.stat("truncate-open.txt")
	if err != nil { t.Fatal(err) }
	if after.Size() != 0 { t.Fatalf("truncated size = %d, want 0", after.Size()) }
	if before.Name() != after.Name() { t.Fatalf("file name changed: %q -> %q", before.Name(), after.Name()) }
}

func TestDatabaseFuseCreateRejectsPathSeparators(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	root := &databaseFuseNode{store:store, perms:PermRead | PermList | PermWrite | PermDelete}
	for _, name := range []string{"a/b", `a\\b`, ".", "..", ""} {
		if _, _, _, errno := root.Create(context.Background(), name, uint32(syscall.O_WRONLY), 0644, &fuse.EntryOut{}); errno != syscall.EINVAL {
			t.Errorf("Create(%q) = %v, want EINVAL", name, errno)
		}
	}
}

func TestDatabaseFuseReadHandlesBypassKernelDataCache(t *testing.T) {
	store, db := testDatabaseFS(t)
	defer db.Close()
	writer, err := store.write("cache-coherence.txt")
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("data"), 0); err != nil { t.Fatal(err) }
	if err := writer.(io.Closer).Close(); err != nil { t.Fatal(err) }
	node := &databaseFuseNode{store:store, name:"cache-coherence.txt", perms:PermRead | PermWrite}
	handle, openFlags, errno := node.Open(context.Background(), 0)
	if errno != 0 { t.Fatalf("read open: %v", errno) }
	if openFlags&fuse.FOPEN_DIRECT_IO == 0 { t.Fatalf("read open flags = %#x, want FOPEN_DIRECT_IO", openFlags) }
	_ = handle.(*databaseFuseHandle)
}
