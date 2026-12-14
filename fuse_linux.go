//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

type databaseFuseNode struct {
	fs.Inode
	store *databaseFileSystem
	name string
	perms Permission
	pendingMu sync.Mutex
	pending *dbWriter
}

type databaseFuseHandle struct {
	reader io.ReaderAt
	writer *dbWriter
	node *databaseFuseNode
	append bool
}

var (
	_ fs.NodeLookuper = (*databaseFuseNode)(nil)
	_ fs.NodeReaddirer = (*databaseFuseNode)(nil)
	_ fs.NodeGetattrer = (*databaseFuseNode)(nil)
	_ fs.NodeOpener = (*databaseFuseNode)(nil)
	_ fs.NodeMkdirer = (*databaseFuseNode)(nil)
	_ fs.NodeUnlinker = (*databaseFuseNode)(nil)
	_ fs.NodeRmdirer = (*databaseFuseNode)(nil)
	_ fs.NodeRenamer = (*databaseFuseNode)(nil)
	_ fs.NodeCreater = (*databaseFuseNode)(nil)
	_ fs.NodeSetattrer = (*databaseFuseNode)(nil)

	_ fs.FileReader = (*databaseFuseHandle)(nil)
	_ fs.FileWriter = (*databaseFuseHandle)(nil)
	_ fs.FileFlusher = (*databaseFuseHandle)(nil)
	_ fs.FileFsyncer = (*databaseFuseHandle)(nil)
	_ fs.FileReleaser = (*databaseFuseHandle)(nil)
)


func validFuseName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		path.Base(name) == name && !strings.ContainsAny(name, `/\\\\`) &&
		!strings.ContainsRune(name, 0)
}

func (n *databaseFuseNode) setPending(writer *dbWriter) {
	n.pendingMu.Lock()
	n.pending = writer
	n.pendingMu.Unlock()
}

func (n *databaseFuseNode) pendingWriter() *dbWriter {
	n.pendingMu.Lock()
	defer n.pendingMu.Unlock()
	return n.pending
}

func (n *databaseFuseNode) writerFor(handle fs.FileHandle) *dbWriter {
	if file, ok := handle.(*databaseFuseHandle); ok && file.writer != nil {
		return file.writer
	}
	return n.pendingWriter()
}

func (n *databaseFuseNode) clearPending(writer *dbWriter) {
	n.pendingMu.Lock()
	if n.pending == writer { n.pending = nil }
	n.pendingMu.Unlock()
}

func (n *databaseFuseNode) currentPath() string {
	if current := n.Inode.Path(nil); current != "" {
		return current
	}
	return n.name
}

func (n *databaseFuseNode) child(name string) string {
	parent := n.currentPath()
	if parent == "" { return name }
	return path.Join(parent, name)
}

func fuseErr(err error) syscall.Errno {
	switch {
	case err == nil: return 0
	case errors.Is(err, os.ErrNotExist): return syscall.ENOENT
	case errors.Is(err, os.ErrPermission): return syscall.EACCES
	case errors.Is(err, os.ErrExist): return syscall.EEXIST
	case errors.Is(err, os.ErrInvalid): return syscall.EINVAL
	case err.Error() == "directory not empty": return syscall.ENOTEMPTY
	case err.Error() == "is a directory": return syscall.EISDIR
	case err.Error() == "not a directory": return syscall.ENOTDIR
	case err.Error() == "append conflict" || strings.Contains(strings.ToLower(err.Error()), "concurrent write conflict"): return syscall.EAGAIN
	case strings.Contains(strings.ToLower(err.Error()), "unique constraint") ||
		strings.Contains(strings.ToLower(err.Error()), "duplicate key"): return syscall.EEXIST
	default: return syscall.EIO
	}
}

func fuseMode(info os.FileInfo) uint32 {
	mode := uint32(info.Mode().Perm())
	if info.IsDir() { return mode | syscall.S_IFDIR }
	return mode | syscall.S_IFREG
}

// populateFuseAttr fills the kernel-visible attributes returned with LOOKUP.
// default_permissions evaluates ownership and mode from this entry response;
// Getattr alone is insufficient because the kernel may enforce permissions
// before issuing a later setattr request.
func populateFuseAttr(out *fuse.Attr, info os.FileInfo) {
	modTime := info.ModTime()
	out.Mode = fuseMode(info)
	out.Size = uint64(info.Size())
	out.Mtime = uint64(modTime.Unix())
	out.Atime = out.Mtime
	out.Ctime = out.Mtime
	out.Uid = uint32(os.Getuid())
	out.Gid = uint32(os.Getgid())
	out.Nlink = 1
	if info.IsDir() { out.Nlink = 2 }
}

func (n *databaseFuseNode) checkMode(required os.FileMode) syscall.Errno {
	info, err := n.store.stat(n.currentPath())
	if err != nil { return fuseErr(err) }
	if info.Mode().Perm()&required != required { return syscall.EACCES }
	return 0
}

func (n *databaseFuseNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.perms&PermList == 0 { return nil, syscall.EACCES }
	if !validFuseName(name) { return nil, syscall.EINVAL }
	if errno := n.checkMode(0100); errno != 0 { return nil, errno }
	childName := n.child(name)
	info, err := n.store.stat(childName)
	if err != nil { return nil, fuseErr(err) }
	child := &databaseFuseNode{store:n.store, name:childName, perms:n.perms}
	inode := n.NewInode(ctx, child, fs.StableAttr{Mode:fuseMode(info)})
	populateFuseAttr(&out.Attr, info)
	return inode, 0
}

func (n *databaseFuseNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if n.perms&PermList == 0 { return nil, syscall.EACCES }
	if errno := n.checkMode(0500); errno != 0 { return nil, errno }
	entries, err := n.store.list(n.currentPath())
	if err != nil { return nil, fuseErr(err) }
	out := make([]fuse.DirEntry, 0, len(entries)+2)
	out = append(out, fuse.DirEntry{Name:".", Mode:syscall.S_IFDIR}, fuse.DirEntry{Name:"..", Mode:syscall.S_IFDIR})
	for _, entry := range entries {
		out = append(out, fuse.DirEntry{Name:entry.Name(), Mode:fuseMode(entry)})
	}
	return fs.NewListDirStream(out), 0
}

func (n *databaseFuseNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	pending := false
	if writer := n.writerFor(f); writer != nil {
		size, mode, active := writer.Snapshot()
		if active {
			out.Mode = uint32(mode.Perm()) | syscall.S_IFREG
			out.Size = uint64(size)
			pending = true
		}
	}
	if !pending {
		info, err := n.store.stat(n.currentPath())
		if err != nil { return fuseErr(err) }
		out.Mode = fuseMode(info)
		out.Size = uint64(info.Size())
		out.Mtime = uint64(info.ModTime().Unix())
		out.Atime = out.Mtime
	}
	out.Uid = uint32(os.Getuid())
	out.Gid = uint32(os.Getgid())
	out.Nlink = 1
	if out.Mode&syscall.S_IFMT == syscall.S_IFDIR { out.Nlink = 2 }
	return 0
}

func (n *databaseFuseNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if n.perms&PermWrite == 0 { return syscall.EACCES }
	if f == nil && n.pendingWriter() != nil {
		if _, sizeRequested := in.GetSize(); sizeRequested { return syscall.EBUSY }
	}
	requestedUID, uidRequested := in.GetUID()
	requestedGID, gidRequested := in.GetGID()
	// Ownership is not represented by this filesystem. Linux may nevertheless
	// include the caller's unchanged UID/GID in a chmod setattr request. Accept
	// those identity-preserving fields as no-ops, but never permit ownership
	// changes that the database cannot persist.
	if uidRequested && requestedUID != uint32(os.Getuid()) { return syscall.EPERM }
	if gidRequested && requestedGID != uint32(os.Getgid()) { return syscall.EPERM }
	_, modeRequested := in.GetMode()
	_, sizeRequested := in.GetSize()
	_, mtimeRequested := in.GetMTime()
	_, atimeRequested := in.GetATime()
	if !modeRequested && !sizeRequested && !mtimeRequested && !atimeRequested {
		return n.Getattr(ctx, f, out)
	}
	if writer := n.writerFor(f); writer != nil {
		currentSize, _, active := writer.Snapshot()
		if active {
			if value, ok := in.GetSize(); ok && value != uint64(currentSize) {
				if value > uint64(^uint64(0)>>1) { return syscall.EFBIG }
				if err := writer.Truncate(int64(value)); err != nil { return fuseErr(err) }
			}
			var mode *os.FileMode
			if value, ok := in.GetMode(); ok { v := os.FileMode(value); mode = &v }
			var modTime, accessTime *time.Time
			if value, ok := in.GetMTime(); ok { modTime = &value }
			if value, ok := in.GetATime(); ok { accessTime = &value }
			if err := writer.SetMetadata(mode, modTime, accessTime); err != nil { return fuseErr(err) }
			return n.Getattr(ctx, f, out)
		}
	}

	var mode *os.FileMode
	if value, ok := in.GetMode(); ok {
		v := os.FileMode(value)
		mode = &v
	}
	var size *int64
	if value, ok := in.GetSize(); ok {
		if value > uint64(^uint64(0)>>1) { return syscall.EFBIG }
		v := int64(value)
		size = &v
	}
	var modTime, accessTime *time.Time
	if value, ok := in.GetMTime(); ok { modTime = &value }
	if value, ok := in.GetATime(); ok { accessTime = &value }

	if err := n.store.setattr(n.currentPath(), mode, size, modTime, accessTime); err != nil {
		return fuseErr(err)
	}
	return n.Getattr(ctx, f, out)
}

func (n *databaseFuseNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	writable := flags&(uint32(syscall.O_WRONLY)|uint32(syscall.O_RDWR)) != 0
	if flags&uint32(syscall.O_TRUNC) != 0 && !writable { return nil, 0, syscall.EACCES }
	requiredMode := os.FileMode(0400)
	if writable { requiredMode = 0200 }
	if flags&uint32(syscall.O_RDWR) != 0 { requiredMode = 0600 }
	if errno := n.checkMode(requiredMode); errno != 0 { return nil, 0, errno }
	if writable {
		if n.perms&PermWrite == 0 { return nil, 0, syscall.EACCES }
		if flags&uint32(syscall.O_RDWR) != 0 && n.perms&PermRead == 0 { return nil, 0, syscall.EACCES }
		var writer *dbWriter
		var err error
		writer, err = n.store.writeExistingMode(n.currentPath())
		if err == nil && flags&uint32(syscall.O_TRUNC) != 0 {
			err = writer.Truncate(0)
			if err != nil { _ = writer.abort(); writer = nil }
		}
		if err != nil { return nil, 0, fuseErr(err) }
		return &databaseFuseHandle{writer:writer, node:n, append:flags&uint32(syscall.O_APPEND) != 0}, fuse.FOPEN_DIRECT_IO, 0
	}
	if n.perms&PermRead == 0 { return nil, 0, syscall.EACCES }
	reader, err := n.store.read(n.currentPath())
	if err != nil { return nil, 0, fuseErr(err) }
	return &databaseFuseHandle{reader:reader}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *databaseFuseNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.perms&PermWrite == 0 { return nil, syscall.EACCES }
	if errno := n.checkMode(0300); errno != 0 { return nil, errno }
	if !validFuseName(name) { return nil, syscall.EINVAL }
	childName := n.child(name)
	if err := n.store.mkdir(childName, os.FileMode(mode)); err != nil { return nil, fuseErr(err) }
	info, err := n.store.stat(childName)
	if err != nil { return nil, fuseErr(err) }
	child := &databaseFuseNode{store:n.store, name:childName, perms:n.perms}
	inode := n.NewInode(ctx, child, fs.StableAttr{Mode:fuseMode(info)})
	populateFuseAttr(&out.Attr, info)
	return inode, 0
}

// Rename implements the database-backed namespace move. The database layer
// updates an entire directory subtree in one transaction without copying file
// payload chunks. go-fuse updates its inode namespace after this returns success.
func (n *databaseFuseNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if flags &^ uint32(1) != 0 {
		return syscall.EOPNOTSUPP
	}
	if n.perms&PermDelete == 0 {
		return syscall.EACCES
	}
	if errno := n.checkMode(0300); errno != 0 { return errno }
	if !validFuseName(name) {
		return syscall.EINVAL
	}
	destination, ok := newParent.(*databaseFuseNode)
	if !ok || destination.store != n.store {
		return syscall.EXDEV
	}
	if destination.perms&PermWrite == 0 {
		return syscall.EACCES
	}
	if errno := destination.checkMode(0300); errno != 0 { return errno }
	if !validFuseName(newName) {
		return syscall.EINVAL
	}
	oldPath := n.child(name)
	newPath := destination.child(newName)
	if oldPath == newPath {
		if _, err := n.store.stat(oldPath); err != nil {
			return fuseErr(err)
		}
		return 0
	}
	renameErr := error(nil)
	if flags == 1 { renameErr = n.store.rename(oldPath, newPath) } else { renameErr = n.store.renameReplace(oldPath, newPath) }
	if errno := fuseErr(renameErr); errno != 0 { return errno }
	oldClean, oldCleanErr := n.store.clean(oldPath)
	newClean, newCleanErr := n.store.clean(newPath)
	if oldCleanErr != nil { return fuseErr(oldCleanErr) }
	if newCleanErr != nil { return fuseErr(newCleanErr) }
	n.store.rebindWriters(oldClean, newClean)
	return 0
}

func (n *databaseFuseNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if n.perms&PermDelete == 0 { return syscall.EACCES }
	if errno := n.checkMode(0300); errno != 0 { return errno }
	if !validFuseName(name) { return syscall.EINVAL }
	return fuseErr(n.store.remove(n.child(name), false))
}

func (n *databaseFuseNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if n.perms&PermDelete == 0 { return syscall.EACCES }
	if errno := n.checkMode(0300); errno != 0 { return errno }
	if !validFuseName(name) { return syscall.EINVAL }
	return fuseErr(n.store.remove(n.child(name), true))
}

func (n *databaseFuseNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if n.perms&PermWrite == 0 { return nil, nil, 0, syscall.EACCES }
	if errno := n.checkMode(0300); errno != 0 { return nil, nil, 0, errno }
	if !validFuseName(name) {
		return nil, nil, 0, syscall.EINVAL
	}
	childName := n.child(name)
	if flags&uint32(syscall.O_EXCL) != 0 {
		if _, err := n.store.stat(childName); err == nil { return nil, nil, 0, syscall.EEXIST } else if !errors.Is(err, os.ErrNotExist) { return nil, nil, 0, fuseErr(err) }
	}
	writer, err := n.store.writeMode(childName, os.FileMode(mode))
	if err != nil { return nil, nil, 0, fuseErr(err) }
	if flags&uint32(syscall.O_EXCL) != 0 {
		if err := writer.reserveExclusive(); err != nil {
			_ = writer.abort()
			return nil, nil, 0, fuseErr(err)
		}
	}
	child := &databaseFuseNode{store:n.store, name:childName, perms:n.perms, pending:writer}
	inode := n.NewInode(ctx, child, fs.StableAttr{Mode:syscall.S_IFREG | (mode & 0777)})
	out.Mode = syscall.S_IFREG | (mode & 0777)
	out.Size = 0
	out.Uid = uint32(os.Getuid())
	out.Gid = uint32(os.Getgid())
	out.Nlink = 1
	now := uint64(time.Now().Unix())
	out.Mtime, out.Atime, out.Ctime = now, now, now
	return inode, &databaseFuseHandle{writer:writer, node:child, append:flags&uint32(syscall.O_APPEND) != 0}, fuse.FOPEN_DIRECT_IO, 0
}

func (h *databaseFuseHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	var n int
	var err error
	if h.writer != nil {
		n, err = h.writer.ReadAt(dest, off)
	} else if h.reader != nil {
		n, err = h.reader.ReadAt(dest, off)
	} else {
		return nil, syscall.EBADF
	}
	if err != nil && !errors.Is(err, io.EOF) { return nil, fuseErr(err) }
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *databaseFuseHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	if h.writer == nil { return 0, syscall.EBADF }
	var n int
	var err error
	if h.append { n, err = h.writer.Append(data) } else { n, err = h.writer.WriteAt(data, off) }
	if err != nil { return uint32(n), fuseErr(err) }
	return uint32(n), 0
}

func (h *databaseFuseHandle) Flush(ctx context.Context) syscall.Errno {
	if h.writer == nil { return 0 }
	return fuseErr(h.writer.Sync())
}

func (h *databaseFuseHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	if h.writer == nil { return 0 }
	return fuseErr(h.writer.Sync())
}


func (h *databaseFuseHandle) Release(ctx context.Context) syscall.Errno {
	if h.writer == nil { return 0 }
	err := h.writer.Close()
	if h.node != nil { h.node.clearPending(h.writer) }
	return fuseErr(err)
}

func prepareDatabaseFuseMountpoint(mountpoint string) (string, error) {
	if mountpoint == "" { return "", errors.New("FUSE mountpoint is required") }
	absolute, err := filepath.Abs(mountpoint)
	if err != nil { return "", err }
	if err := os.MkdirAll(absolute, 0755); err != nil { return "", err }
	info, err := os.Stat(absolute)
	if err != nil { return "", err }
	if !info.IsDir() { return "", errors.New("FUSE mountpoint is not a directory") }
	entries, err := os.ReadDir(absolute)
	if err != nil { return "", err }
	if len(entries) != 0 { return "", errors.New("FUSE mountpoint must be empty") }
	return absolute, nil
}

func runDatabaseFuse(store *UserStore, username, mountpoint string) error {
	if mountpoint == "" || username == "" { return errors.New("usage: v-sftp mount-db-fuse <username> <mountpoint>") }
	absoluteMountpoint, err := prepareDatabaseFuseMountpoint(mountpoint)
	if err != nil { return err }

	user, err := store.FetchUserByUsername(context.Background(), username)
	if err != nil { return err }
	if user.Disabled { return errors.New("user is disabled") }
	if user.Perms&PermRead == 0 || user.Perms&PermList == 0 {
		return errors.New("FUSE browsing requires both read and list permissions")
	}
	dbfs := &databaseFileSystem{db:store.db, dbType:store.dbType, userID:user.ID}
	if err := dbfs.ensureRoot(); err != nil { return err }
	root := &databaseFuseNode{store:dbfs, name:"", perms:user.Perms}
	noCache := time.Duration(0)
	server, err := fs.Mount(absoluteMountpoint, root, &fs.Options{
		EntryTimeout: &noCache,
		AttrTimeout: &noCache,
		MountOptions: fuse.MountOptions{
			FsName:"v-sftp",
			Name:"v-sftp database view",
			Options:[]string{"default_permissions"},
		},
	})
	if err != nil { return err }
	stopSignals := make(chan os.Signal, 1)
	signal.Notify(stopSignals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(stopSignals)
	waitDone := make(chan struct{})
	go func() {
		server.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case sig := <-stopSignals:
		if err := server.Unmount(); err != nil {
			return fmt.Errorf("unmount FUSE filesystem after %s: %w", sig, err)
		}
		<-waitDone
	}
	dbfs.close()
	return nil
}
