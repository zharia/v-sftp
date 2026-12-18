//go:build linux

package main

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fuse"
	"codelabs.co.zm/v-sftp/internal/storage"
)

func validFuseName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		path.Base(name) == name && !strings.Contains(name, "/") &&
		!strings.ContainsRune(name, 0)
}

func fuseErr(err error) syscall.Errno {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOENT):
		return syscall.ENOENT
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES):
		return syscall.EACCES
	// Specific POSIX namespace errors must precede os.ErrExist: on Unix,
	// ENOTEMPTY may also satisfy errors.Is(err, os.ErrExist).
	case errors.Is(err, syscall.ENOTEMPTY), err.Error() == "directory not empty":
		return syscall.ENOTEMPTY
	case errors.Is(err, syscall.EISDIR), err.Error() == "is a directory":
		return syscall.EISDIR
	case errors.Is(err, syscall.ENOTDIR), err.Error() == "not a directory":
		return syscall.ENOTDIR
	case errors.Is(err, os.ErrExist), errors.Is(err, syscall.EEXIST):
		return syscall.EEXIST
	case errors.Is(err, os.ErrInvalid), errors.Is(err, syscall.EINVAL):
		return syscall.EINVAL
	case errors.Is(err, syscall.EBUSY):
		return syscall.EBUSY
	case errors.Is(err, syscall.EAGAIN):
		return syscall.EAGAIN
	case errors.Is(err, storage.ErrUnsupportedMetadata):
		return syscall.EOPNOTSUPP
	case err.Error() == "append conflict" || strings.Contains(strings.ToLower(err.Error()), "concurrent write conflict"):
		return syscall.EAGAIN
	default:
		return syscall.EIO
	}
}

func fuseMode(info os.FileInfo) uint32 {
	mode := uint32(info.Mode().Perm())
	if info.IsDir() { return mode | syscall.S_IFDIR }
	return mode | syscall.S_IFREG
}

func populateFuseAttr(out *fuse.Attr, info os.FileInfo) {
	modTime := info.ModTime()
	out.Mode = fuseMode(info)
	out.Size = uint64(info.Size())
	out.Mtime = uint64(modTime.Unix())
	out.Atime, out.Ctime = out.Mtime, out.Mtime
	out.Uid, out.Gid = uint32(os.Getuid()), uint32(os.Getgid())
	out.Nlink = 1
	if info.IsDir() { out.Nlink = 2 }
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
