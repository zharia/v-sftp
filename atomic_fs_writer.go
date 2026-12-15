package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

const atomicUploadTempPrefix = ".v-sftp-tmp-"

// atomicFSWriter keeps incomplete uploads in a hidden sibling file. A normal
// SFTP CLOSE atomically publishes it; transfer failure or disconnect removes
// the temporary file and leaves the previous target untouched.
type atomicFSWriter struct {
	mu sync.Mutex
	root *os.Root
	file *os.File
	target string
	temp string
	mode os.FileMode
	appendOnly bool
	exclusive bool
	publishEmpty bool
	dirty bool
	failed error
	closed bool
}

func newAtomicFSWriter(root *os.Root, target string, flags sftp.FileOpenFlags) (*atomicFSWriter, error) {
	if root == nil { return nil, errors.New("filesystem root is not initialised") }
	if target == "" || target == "." { return nil, os.ErrInvalid }
	info, statErr := root.Lstat(target)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) { return nil, statErr }
	if exists && info.Mode()&os.ModeSymlink != 0 { return nil, errors.New("writes through symlink paths are not supported") }
	if exists && info.IsDir() { return nil, errors.New("cannot open a directory for writing") }
	if flags.Creat && flags.Excl && exists { return nil, os.ErrExist }
	if !exists && !flags.Creat { return nil, os.ErrNotExist }

	mode := os.FileMode(0644)
	if exists { mode = info.Mode().Perm() }
	parent := filepath.Dir(target)
	for attempt := 0; attempt < 8; attempt++ {
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil { return nil, err }
		temp := filepath.Join(parent, atomicUploadTempPrefix+hex.EncodeToString(random[:]))
		openFlags := os.O_RDWR | os.O_CREATE | os.O_EXCL
		if flags.Append { openFlags |= os.O_APPEND }
		file, err := root.OpenFile(temp, openFlags, 0600)
		if errors.Is(err, os.ErrExist) { continue }
		if err != nil { return nil, err }
		if exists && !flags.Trunc {
			source, openErr := root.Open(target)
			if openErr != nil { _ = file.Close(); _ = root.Remove(temp); return nil, openErr }
			_, copyErr := io.Copy(file, source)
			closeErr := source.Close()
			if copyErr != nil { _ = file.Close(); _ = root.Remove(temp); return nil, copyErr }
			if closeErr != nil { _ = file.Close(); _ = root.Remove(temp); return nil, closeErr }
		}
		return &atomicFSWriter{root: root, file: file, target: target, temp: temp, mode: mode, appendOnly: flags.Append, exclusive: flags.Creat && flags.Excl, publishEmpty: !exists || flags.Trunc}, nil
	}
	return nil, errors.New("could not allocate a unique upload staging file")
}

func (w *atomicFSWriter) ReadAt(p []byte, off int64) (int, error) {
	w.mu.Lock(); defer w.mu.Unlock()
	if w.closed { return 0, os.ErrClosed }
	if w.failed != nil { return 0, w.failed }
	return w.file.ReadAt(p, off)
}

func (w *atomicFSWriter) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock(); defer w.mu.Unlock()
	if w.closed { return 0, os.ErrClosed }
	if w.failed != nil { return 0, w.failed }
	var n int
	var err error
	if w.appendOnly { n, err = w.file.Write(p) } else { n, err = w.file.WriteAt(p, off) }
	if err == nil && n != len(p) { err = io.ErrShortWrite }
	if err != nil { w.failed = fmt.Errorf("filesystem upload write failed: %w", err); return n, w.failed }
	if n > 0 { w.dirty = true }
	return n, nil
}

// applySetstat applies handle-based SFTP attributes to the staged upload. The
// final target is intentionally absent until CLOSE publishes the completed file.
func (w *atomicFSWriter) applySetstat(attrs *sftp.FileStat, flags sftp.FileAttrFlags) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return os.ErrClosed }
	if w.failed != nil { return w.failed }
	if attrs == nil { return nil }
	if flags.Size {
		if attrs.Size > uint64(1<<63-1) { return os.ErrInvalid }
		if err := w.file.Truncate(int64(attrs.Size)); err != nil { return err }
	}
	if flags.Permissions {
		perm := os.FileMode(attrs.Mode & 0o777)
		if err := w.file.Chmod(perm); err != nil { return err }
		w.mode = perm
	}
	if flags.UidGid && (attrs.UID != 0 || attrs.GID != 0) {
		if err := w.file.Chown(int(attrs.UID), int(attrs.GID)); err != nil { return err }
	}
	if flags.Acmodtime {
		if err := w.root.Chtimes(w.temp, time.Unix(int64(attrs.Atime), 0), time.Unix(int64(attrs.Mtime), 0)); err != nil { return err }
	}
	return nil
}

func (w *atomicFSWriter) Sync() error {
	w.mu.Lock(); defer w.mu.Unlock()
	if w.closed { return os.ErrClosed }
	if w.failed != nil { return w.failed }
	return w.file.Sync()
}

func (w *atomicFSWriter) TransferError(err error) {
	if err == nil { return }
	w.mu.Lock(); defer w.mu.Unlock()
	if !w.closed && w.failed == nil { w.failed = fmt.Errorf("SFTP transfer interrupted: %w", err) }
}

func (w *atomicFSWriter) abortLocked() {
	_ = w.file.Close()
	_ = w.root.Remove(w.temp)
}

func (w *atomicFSWriter) Close() error {
	w.mu.Lock(); defer w.mu.Unlock()
	if w.closed { return nil }
	w.closed = true
	if w.failed != nil { w.abortLocked(); return w.failed }
	if !w.dirty && !w.publishEmpty { w.abortLocked(); return nil }
	if err := w.file.Chmod(w.mode); err != nil { w.abortLocked(); return err }
	if err := w.file.Sync(); err != nil { w.abortLocked(); return err }
	if err := w.file.Close(); err != nil { _ = w.root.Remove(w.temp); return err }
	if w.exclusive {
		if err := w.root.Link(w.temp, w.target); err != nil { _ = w.root.Remove(w.temp); return err }
		if err := w.root.Remove(w.temp); err != nil { return err }
		return syncRootDirectory(w.root, filepath.Dir(w.target))
	}
	if err := w.root.Rename(w.temp, w.target); err != nil { _ = w.root.Remove(w.temp); return err }
	return syncRootDirectory(w.root, filepath.Dir(w.target))
}

var _ io.ReaderAt = (*atomicFSWriter)(nil)
var _ io.WriterAt = (*atomicFSWriter)(nil)
var _ io.Closer = (*atomicFSWriter)(nil)
