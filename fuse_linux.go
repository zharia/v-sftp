//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

type databaseFuseNode struct {
	fs.Inode
	store *databaseFileSystem
	name string
	perms Permission
}

type databaseFuseHandle struct { reader io.ReaderAt }

func (n *databaseFuseNode) child(name string) string {
	if n.name == "" { return name }
	return path.Join(n.name, name)
}

func fuseErr(err error) syscall.Errno {
	switch {
	case err == nil: return 0
	case errors.Is(err, os.ErrNotExist): return syscall.ENOENT
	case errors.Is(err, os.ErrPermission): return syscall.EACCES
	case errors.Is(err, os.ErrExist): return syscall.EEXIST
	case errors.Is(err, os.ErrInvalid): return syscall.EINVAL
	default: return syscall.EIO
	}
}

func fuseMode(info os.FileInfo) uint32 {
	mode := uint32(info.Mode().Perm())
	if info.IsDir() { return mode | syscall.S_IFDIR }
	return mode | syscall.S_IFREG
}

func (n *databaseFuseNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.perms&PermList == 0 { return nil, syscall.EACCES }
	childName := n.child(name)
	info, err := n.store.stat(childName)
	if err != nil { return nil, fuseErr(err) }
	child := &databaseFuseNode{store:n.store, name:childName, perms:n.perms}
	return n.NewInode(ctx, child, fs.StableAttr{Mode:fuseMode(info)}), 0
}

func (n *databaseFuseNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if n.perms&PermList == 0 { return nil, syscall.EACCES }
	entries, err := n.store.list(n.name)
	if err != nil { return nil, fuseErr(err) }
	out := make([]fuse.DirEntry, 0, len(entries)+2)
	out = append(out, fuse.DirEntry{Name:".", Mode:syscall.S_IFDIR}, fuse.DirEntry{Name:"..", Mode:syscall.S_IFDIR})
	for _, entry := range entries {
		out = append(out, fuse.DirEntry{Name:entry.Name(), Mode:fuseMode(entry)})
	}
	return fs.NewListDirStream(out), 0
}

func (n *databaseFuseNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	info, err := n.store.stat(n.name)
	if err != nil { return fuseErr(err) }
	out.Mode = fuseMode(info)
	out.Size = uint64(info.Size())
	out.Mtime = uint64(info.ModTime().Unix())
	out.Atime = out.Mtime
	out.Nlink = 1
	if info.IsDir() { out.Nlink = 2 }
	return 0
}

func (n *databaseFuseNode) Open(ctx context.Context, flags uint32, out *fuse.OpenOut) (fs.FileHandle, uint32, syscall.Errno) {
	if n.perms&PermRead == 0 { return nil, 0, syscall.EACCES }
	if flags&(uint32(syscall.O_WRONLY)|uint32(syscall.O_RDWR)|uint32(syscall.O_TRUNC)|uint32(syscall.O_APPEND)) != 0 {
		return nil, 0, syscall.EROFS
	}
	reader, err := n.store.read(n.name)
	if err != nil { return nil, 0, fuseErr(err) }
	return &databaseFuseHandle{reader:reader}, fuse.FOPEN_KEEP_CACHE, 0
}

func (h *databaseFuseHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	n, err := h.reader.ReadAt(dest, off)
	if err != nil && !errors.Is(err, io.EOF) { return nil, fuseErr(err) }
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *databaseFuseHandle) Release(ctx context.Context) syscall.Errno { return 0 }

// The first adapter release is read-only. FUSE write/flush/release semantics
// will be enabled only after their staging lifecycle has dedicated tests.
func runDatabaseFuse(store *UserStore, username, mountpoint string) error {
	if mountpoint == "" || username == "" { return errors.New("usage: v-sftp mount-db-fuse <username> <mountpoint>") }
	user, err := store.FetchUserByUsername(context.Background(), username)
	if err != nil { return err }
	if user.Disabled { return errors.New("user is disabled") }
	if user.Perms&PermRead == 0 || user.Perms&PermList == 0 {
		return errors.New("FUSE browsing requires both read and list permissions")
	}
	if err := os.MkdirAll(mountpoint, 0755); err != nil { return err }
	dbfs := &databaseFileSystem{db:store.db, dbType:store.dbType, userID:user.ID}
	if err := dbfs.ensureRoot(); err != nil { return err }
	root := &databaseFuseNode{store:dbfs, name:"", perms:user.Perms}
	server, err := fs.Mount(mountpoint, root, &fs.Options{
		MountOptions: fuse.MountOptions{
			FsName:"v-sftp",
			Name:"v-sftp database view",
			Options:[]string{"ro", "default_permissions"},
		},
	})
	if err != nil { return err }
	server.Wait()
	dbfs.close()
	return nil
}
