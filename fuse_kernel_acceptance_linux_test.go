//go:build linux && fuseacceptance

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

func waitForCommittedContent(t *testing.T, store storage.Filesystem, name string, expected []byte) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		reader, err := store.Read(context.Background(), name)
		if err == nil {
			got := make([]byte, len(expected))
			n, readErr := reader.ReadAt(got, 0)
			closeErr := reader.Close()
			if readErr == nil && closeErr == nil && n == len(expected) && bytes.Equal(got, expected) {
				return
			}
			if readErr != nil { lastErr = readErr } else if closeErr != nil { lastErr = closeErr }
		} else {
			lastErr = err
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("file %q did not publish expected content %q (last error: %v)", name, expected, lastErr)
}

func waitForKernelContent(t *testing.T, filename string, expected []byte) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last []byte
	var lastErr error
	for time.Now().Before(deadline) {
		got, err := os.ReadFile(filename)
		if err == nil {
			last = got
			if bytes.Equal(got, expected) {
				return
			}
		} else {
			lastErr = err
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("kernel path %q did not resolve committed content %q (last content=%q, last error=%v)", filename, expected, last, lastErr)
}

func waitForCommittedFile(t *testing.T, store storage.Filesystem, name string, expectedSize int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		meta, err := store.Stat(context.Background(), name)
		if err == nil && meta.Size == expectedSize {
			return
		}
		lastErr = err
		time.Sleep(10 * time.Millisecond)
	}
	if lastErr != nil {
		t.Fatalf("file %q was not published by FUSE release: %v", name, lastErr)
	}
	meta, err := store.Stat(context.Background(), name)
	t.Fatalf("file %q did not reach expected size %d (metadata=%+v, err=%v)", name, expectedSize, meta, err)
}

// TestKernelMountedCompactFSFuse validates the actual Linux VFS path against the production CompactFS adapter.
func TestKernelMountedCompactFSFuse(t *testing.T) {
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Fatalf("kernel FUSE device is required for this acceptance test: %v", err)
	}

	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{BaseDir:privateTestStorageDir(t)})
	if err != nil { t.Fatal(err) }
	defer manager.Close()
	store, err := manager.ForUser(context.Background(), 909)
	if err != nil { t.Fatal(err) }
	ctx := context.Background()

	mountpoint := t.TempDir()
	root := &couchbaseFuseNode{store:store, name:"", perms:PermRead|PermList|PermWrite|PermDelete}
	zeroTimeout := time.Duration(0)
	server, err := fs.Mount(mountpoint, root, &fs.Options{
		EntryTimeout: &zeroTimeout,
		AttrTimeout: &zeroTimeout,
		MountOptions: fuse.MountOptions{FsName:"v-sftp-acceptance", Name:"v-sftp CompactFS acceptance"},
	})
	if err != nil { t.Fatalf("mount CompactFS FUSE filesystem: %v", err) }
	wait := make(chan struct{})
	go func(){ server.Wait(); close(wait) }()
	firstServer := server
	firstMounted := true
	defer func(){
		if firstMounted {
			if err := firstServer.Unmount(); err != nil { t.Errorf("unmount FUSE filesystem: %v", err) }
			select { case <-wait: case <-time.After(5*time.Second): t.Error("FUSE server did not stop after unmount") }
		}
	}()

	dir := filepath.Join(mountpoint, "資料")
	if err := os.Mkdir(dir, 0700); err != nil { t.Fatalf("kernel mkdir: %v", err) }
	name := filepath.Join(dir, "payload.bin")
	payload := []byte("kernel-mounted FUSE write")
	if err := os.WriteFile(name, payload, 0600); err != nil { t.Fatalf("kernel create/write: %v", err) }
	// Verify the committed database namespace independently of the kernel lookup.
	// FUSE RELEASE has no protocol reply; the kernel may return from close(2)
	// before the userspace release callback has committed the staged writer.
	waitForCommittedFile(t, store, "資料/payload.bin", int64(len(payload)))
	info, err := os.Stat(name)
	if err != nil { t.Fatalf("stat kernel-created file after release: %v", err) }
	if info.Mode().Perm() != 0600 { t.Fatalf("FUSE mode=%04o, want 0600", info.Mode().Perm()) }
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok { t.Fatalf("kernel stat returned %T, want *syscall.Stat_t", info.Sys()) }
	if stat.Uid != uint32(os.Getuid()) || stat.Gid != uint32(os.Getgid()) {
		t.Fatalf("FUSE ownership uid=%d gid=%d, want mounting identity uid=%d gid=%d", stat.Uid, stat.Gid, os.Getuid(), os.Getgid())
	}
	if err := os.Chown(name, int(stat.Uid)+1, int(stat.Gid)+1); err == nil {
		t.Fatal("FUSE unexpectedly accepted chown; ownership changes must be unsupported")
	}
	for _, link := range []struct{name string; create func(string) error}{
		{name:"symbolic-link", create:func(path string) error { return os.Symlink(name, path) }},
		{name:"hard-link", create:func(path string) error { return os.Link(name, path) }},
	} {
		linkPath := filepath.Join(dir, link.name)
		if err := link.create(linkPath); err == nil {
			_ = os.Remove(linkPath)
			t.Fatalf("FUSE unexpectedly created unsupported %s", link.name)
		}
		if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
			t.Fatalf("unsupported %s unexpectedly exists after failed create: %v", link.name, err)
		}
	}
	entries, err := store.List(ctx, "資料")
	if err != nil { t.Fatalf("database list after kernel create/write: %v", err) }
	if len(entries) != 1 || entries[0].Name != "payload.bin" { t.Fatalf("database directory entries after kernel create/write: %+v", entries) }

	// Keep an old descriptor open across atomic replacement. POSIX requires
	// it to retain the old inode while a fresh path lookup sees the new inode.
	oldSnapshot, err := os.Open(name)
	if err != nil { t.Fatalf("open old inode snapshot: %v", err) }
	file, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil { _ = oldSnapshot.Close(); t.Fatalf("kernel open: %v", err) }
	if _, err := file.WriteAt([]byte("updated"), 7); err != nil { t.Fatalf("kernel random-offset write: %v", err) }
	if err := file.Sync(); err != nil { t.Fatalf("kernel fsync: %v", err) }
	// fsync persists the private staged inode, not the namespace publication.
	// A fresh storage-level lookup must continue to observe the old committed
	// version until RELEASE successfully commits the replacement.
	beforeRelease, err := store.Read(ctx, "資料/payload.bin")
	if err != nil { t.Fatalf("read committed version before FUSE release: %v", err) }
	beforeReleaseBytes := make([]byte, len(payload))
	beforeReleaseN, beforeReleaseErr := beforeRelease.ReadAt(beforeReleaseBytes, 0)
	beforeReleaseCloseErr := beforeRelease.Close()
	if beforeReleaseErr != nil || beforeReleaseCloseErr != nil || beforeReleaseN != len(payload) || !bytes.Equal(beforeReleaseBytes, payload) {
		t.Fatalf("FUSE fsync published staged replacement before release: bytes=%q n=%d readErr=%v closeErr=%v want prior committed bytes=%q", beforeReleaseBytes, beforeReleaseN, beforeReleaseErr, beforeReleaseCloseErr, payload)
	}
	if err := file.Close(); err != nil { t.Fatalf("kernel close/release: %v", err) }
	want := append([]byte(nil), payload...)
	copy(want[7:], []byte("updated"))
	waitForCommittedContent(t, store, "資料/payload.bin", want)
	waitForKernelContent(t, name, want)
	oldGot := make([]byte, len(payload))
	if n, err := oldSnapshot.ReadAt(oldGot, 0); err != nil || n != len(oldGot) {
		t.Fatalf("read existing open inode after replacement: n=%d err=%v", n, err)
	}
	if !bytes.Equal(oldGot, payload) {
		t.Fatalf("existing open inode changed after replacement: got=%q want=%q", oldGot, payload)
	}
	if err := oldSnapshot.Close(); err != nil { t.Fatalf("close old inode snapshot: %v", err) }

	// Sparse extension and truncate must retain zero-fill semantics through
	// the actual kernel mount, not merely through adapter handles.
	sparse, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil { t.Fatal(err) }
	if _, err := sparse.WriteAt([]byte("tail"), 1<<20); err != nil { t.Fatalf("sparse write: %v", err) }
	if err := sparse.Sync(); err != nil { t.Fatalf("sparse fsync: %v", err) }
	if err := sparse.Truncate((1<<20)+4); err != nil { t.Fatalf("truncate: %v", err) }
	if err := sparse.Close(); err != nil { t.Fatal(err) }
	waitForCommittedFile(t, store, "資料/payload.bin", (1<<20)+4)

	renamed := filepath.Join(dir, "renamed.bin")
	if err := os.Rename(name, renamed); err != nil { t.Fatalf("kernel rename: %v", err) }
	open, err := os.Open(renamed)
	if err != nil { t.Fatal(err) }
	defer open.Close()
	if err := os.Remove(renamed); err != nil { t.Fatalf("kernel unlink: %v", err) }
	if _, err := open.Read(make([]byte, 8)); err != nil { t.Fatalf("open handle after unlink: %v", err) }
	if err := open.Close(); err != nil { t.Fatal(err) }
	if err := os.Remove(dir); err != nil { t.Fatalf("kernel rmdir: %v", err) }
	persistedPath := filepath.Join(mountpoint, "survives-remount.bin")
	persistedPayload := []byte("database survives FUSE remount")
	if err := os.WriteFile(persistedPath, persistedPayload, 0600); err != nil { t.Fatalf("write remount fixture: %v", err) }
	waitForCommittedFile(t, store, "survives-remount.bin", int64(len(persistedPayload)))

	// The same database must contain the node mutations performed by the
	// mounted filesystem and remain readable after recovery and remount.
	if err := server.Unmount(); err != nil { t.Fatalf("unmount before restart: %v", err) }
	firstMounted = false
	select { case <-wait: case <-time.After(5*time.Second): t.Fatal("FUSE server did not stop before restart") }
	root = &couchbaseFuseNode{store:store, name:"", perms:PermRead|PermList|PermWrite|PermDelete}
	server, err = fs.Mount(mountpoint, root, &fs.Options{MountOptions:fuse.MountOptions{FsName:"v-sftp-acceptance-restart"}})
	if err != nil { t.Fatalf("remount CompactFS FUSE filesystem: %v", err) }
	restarted := make(chan struct{})
	go func(){ server.Wait(); close(restarted) }()
	secondServer := server
	secondMounted := true
	defer func(){
		if secondMounted {
			_ = secondServer.Unmount()
			select { case <-restarted: case <-time.After(5*time.Second): t.Error("remounted FUSE server did not stop after cleanup") }
		}
	}()
	gotAfterRemount, err := os.ReadFile(persistedPath)
	if err != nil { t.Fatalf("read file after recovery/remount: %v", err) }
	if !bytes.Equal(gotAfterRemount, persistedPayload) { t.Fatalf("remounted content=%q want=%q", gotAfterRemount, persistedPayload) }
	if err := os.Remove(persistedPath); err != nil { t.Fatalf("unlink after remount: %v", err) }
	if err := server.Unmount(); err != nil { t.Fatalf("unmount restarted filesystem: %v", err) }
	secondMounted = false
	select { case <-restarted: case <-time.After(5*time.Second): t.Fatal("restarted FUSE server did not stop") }
}

