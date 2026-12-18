package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
)

const defaultSFTPUmask os.FileMode = 0o022

const (
	SSH_FXP_REMOVE = "Remove"
	SSH_FXP_RENAME = "Rename"
	SSH_FXP_MKDIR = "Mkdir"
	SSH_FXP_RMDIR = "Rmdir"
	SSH_FXP_SET_STAT = "Setstat"
)

type SftpHandler struct {
	user *User
	logger *zap.SugaredLogger
	fs storage.Filesystem
	umask os.FileMode
	umaskSet bool
	writerMu sync.Mutex
	writers map[*sessionWriter]struct{}
	metrics *runtimeMetrics
}

type sessionWriter struct {
	storage.Writer
	path string
	handler *SftpHandler
	metrics *runtimeMetrics
	tracked bool
	closed bool
	aborted bool
	mu sync.Mutex
}

type sessionReader struct {
	storage.Reader
	metrics *runtimeMetrics
}

func (r *sessionReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.Reader.ReadAt(p, off)
	if r.metrics != nil { if n > 0 { r.metrics.sftpReadBytes.Add(uint64(n)) }; if err != nil && err != io.EOF { r.metrics.storageErrors.Add(1) } }
	return n, err
}

func (r *sessionReader) Close() error {
	err := r.Reader.Close()
	if err != nil && r.metrics != nil { r.metrics.storageErrors.Add(1) }
	return err
}

func (h *SftpHandler) trackWriter(writer storage.Writer, path string) *sessionWriter {
	tracked := &sessionWriter{Writer: writer, path: path, handler: h, metrics: h.metrics, tracked: true}
	if h.metrics != nil { h.metrics.activeWriters.Add(1) }
	h.writerMu.Lock()
	if h.writers == nil { h.writers = make(map[*sessionWriter]struct{}) }
	h.writers[tracked] = struct{}{}
	h.writerMu.Unlock()
	return tracked
}

func (w *sessionWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.aborted { return nil }
	started := time.Now()
	err := w.Writer.Close()
	if err == nil { w.closed = true }
	if w.metrics != nil {
		w.metrics.writerPublishCount.Add(1)
		w.metrics.writerPublishDurationNS.Add(uint64(time.Since(started).Nanoseconds()))
		if err != nil { w.metrics.writerPublishFailures.Add(1); w.metrics.storageErrors.Add(1) }
	}
	if err != nil {
		// A failed publication must not leave a staged inode and name
		// reservation alive after the SFTP handle has been closed.
		if abortErr := w.Writer.Abort(); abortErr != nil {
			if w.metrics != nil { w.metrics.storageErrors.Add(1) }
			return errors.Join(err, fmt.Errorf("abort failed SFTP publication: %w", abortErr))
		}
		w.aborted = true
	}
	w.handler.untrackWriter(w)
	return err
}

func (w *sessionWriter) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.Writer.WriteAt(p, off)
	if w.metrics != nil { if n > 0 { w.metrics.sftpWriteBytes.Add(uint64(n)) }; if err != nil { w.metrics.storageErrors.Add(1) } }
	return n, err
}

func (w *sessionWriter) ReadAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.Writer.ReadAt(p, off)
	if w.metrics != nil { if n > 0 { w.metrics.sftpReadBytes.Add(uint64(n)) }; if err != nil && err != io.EOF { w.metrics.storageErrors.Add(1) } }
	return n, err
}

func (w *sessionWriter) Append(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.Writer.Append(p)
	if w.metrics != nil { if n > 0 { w.metrics.sftpWriteBytes.Add(uint64(n)) }; if err != nil { w.metrics.storageErrors.Add(1) } }
	return n, err
}

func (w *sessionWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	err := w.Writer.Sync()
	if err != nil && w.metrics != nil { w.metrics.storageErrors.Add(1) }
	return err
}

var errSessionWriterClosed = errors.New("SFTP staged writer is already closed")

// SetMetadata serializes FSETSTAT with writes, close and abort. OpenSSH sends
// FSETSTAT against the file handle before CLOSE when using "put -p"; applying
// metadata to the published namespace at that point would target a file that
// is intentionally still hidden in the private staging area.
func (w *sessionWriter) SetMetadata(update storage.MetadataUpdate) error {
	w.mu.Lock()
	if w.closed {
		handler, path, metrics := w.handler, w.path, w.metrics
		w.mu.Unlock()
		if handler == nil { return errSessionWriterClosed }
		fs, err := handler.filesystem()
		if err == nil { err = fs.SetMetadata(context.Background(), path, update) }
		if err != nil && metrics != nil { metrics.storageErrors.Add(1) }
		return err
	}
	if w.aborted {
		w.mu.Unlock()
		return os.ErrClosed
	}
	if !w.Writer.State().Active {
		w.mu.Unlock()
		return errSessionWriterClosed
	}
	err := w.Writer.SetMetadata(update)
	if err != nil && w.metrics != nil { w.metrics.storageErrors.Add(1) }
	w.mu.Unlock()
	return err
}

func (w *sessionWriter) Abort() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.aborted { return nil }
	err := w.Writer.Abort()
	if err == nil {
		w.aborted = true
		w.handler.untrackWriter(w)
	} else if w.metrics != nil {
		w.metrics.storageErrors.Add(1)
	}
	return err
}

func (h *SftpHandler) untrackWriter(writer *sessionWriter) {
	h.writerMu.Lock()
	if writer.tracked {
		delete(h.writers, writer)
		writer.tracked = false
		if writer.metrics != nil { writer.metrics.activeWriters.Add(-1) }
	}
	h.writerMu.Unlock()
}

func (h *SftpHandler) abortOpenWriters() {
	h.writerMu.Lock()
	writers := make([]*sessionWriter, 0, len(h.writers))
	for writer := range h.writers { writers = append(writers, writer) }
	h.writerMu.Unlock()
	for _, writer := range writers {
		if err := writer.Abort(); err != nil && h.logger != nil {
			h.logger.Errorf("Failed to abort disconnected SFTP writer: %v", err)
		}
	}
}

// abortOnDisconnectConn aborts staged writes before RequestServer's cleanup
// closes its handles. A protocol CLOSE still commits through sessionWriter.Close.
type abortOnDisconnectConn struct {
	io.ReadWriteCloser
	handler *SftpHandler
	once sync.Once
}

func (c *abortOnDisconnectConn) Read(p []byte) (int, error) {
	n, err := c.ReadWriteCloser.Read(p)
	if err != nil && n == 0 { c.once.Do(c.handler.abortOpenWriters) }
	return n, err
}

func (h *SftpHandler) hasPermission(perm Permission) bool {
	has := h.user.Perms&perm != 0
	h.logger.Debugf("Checking permission [%s] for user %s: %v", perm, h.user.Username, has)
	return has
}

func (p Permission) String() string {
	switch p {
	case PermRead: return "read"
	case PermWrite: return "write"
	case PermDelete: return "delete"
	case PermList: return "list"
	default: return "unknown"
	}
}

func (h *SftpHandler) permissionMask() os.FileMode {
	if h.umaskSet {
		return h.umask.Perm()
	}
	return defaultSFTPUmask
}

func (h *SftpHandler) filesystem() (storage.Filesystem, error) {
	if h.fs == nil { return nil, errors.New("storage filesystem is not initialised") }
	return h.fs, nil
}

func (h *SftpHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	if !h.hasPermission(PermRead) { return nil, os.ErrPermission }
	fs, err := h.filesystem(); if err != nil { return nil, err }
	reader, err := fs.Read(context.Background(), r.Filepath)
	if err != nil { if h.metrics != nil { h.metrics.storageErrors.Add(1) }; return nil, err }
	return &sessionReader{Reader: reader, metrics: h.metrics}, nil
}

func (h *SftpHandler) openWriter(r *sftp.Request, flags sftp.FileOpenFlags) (storage.Writer, error) {
	fs, err := h.filesystem(); if err != nil { return nil, err }
	name, err := virtualPath(r.Filepath); if err != nil { return nil, err }
	if name == "." { return nil, os.ErrInvalid }
	requestedMode := os.FileMode(0666)
	if attrs := r.Attributes(); attrs != nil && r.AttrFlags().Permissions {
		requestedMode = os.FileMode(attrs.Mode)
	}
	mode := requestedMode.Perm() &^ h.permissionMask()
	writer, err := fs.BeginWrite(context.Background(), name, storage.WriteOptions{
		Mode: mode,
		PreserveExisting: !flags.Trunc,
		Exclusive: flags.Creat && flags.Excl,
		RequireExisting: !flags.Creat,
		Append: flags.Append,
	})
	if err != nil { if h.metrics != nil { h.metrics.storageErrors.Add(1) }; return nil, err }
	return h.trackWriter(writer, name), nil
}

func (h *SftpHandler) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if !h.hasPermission(PermWrite) { return nil, os.ErrPermission }
	flags := r.Pflags()
	if !flags.Write && !flags.Append { return nil, os.ErrPermission }
	return h.openWriter(r, flags)
}

func (h *SftpHandler) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) {
	if !h.hasPermission(PermWrite) || !h.hasPermission(PermRead) { return nil, os.ErrPermission }
	flags := r.Pflags()
	if !flags.Read || (!flags.Write && !flags.Append) { return nil, os.ErrInvalid }
	return h.openWriter(r, flags)
}

func (h *SftpHandler) setMetadata(r *sftp.Request) error {
	fs, err := h.filesystem(); if err != nil { return err }
	attrs, flags := r.Attributes(), r.AttrFlags()
	if attrs == nil { return nil }
	var update storage.MetadataUpdate
	if flags.Permissions { mode := os.FileMode(attrs.Mode); update.Mode = &mode }
	if flags.UidGid { uid, gid := attrs.UID, attrs.GID; update.UID, update.GID = &uid, &gid }
	if flags.Size {
		if attrs.Size > uint64(1<<63-1) { return os.ErrInvalid }
		size := int64(attrs.Size); update.Size = &size
	}
	if flags.Acmodtime {
		atime, mtime := time.Unix(int64(attrs.Atime), 0), time.Unix(int64(attrs.Mtime), 0)
		update.AccessTime, update.ModTime = &atime, &mtime
	}
	name, err := virtualPath(r.Filepath)
	if err != nil { return err }
	if name == "." { return os.ErrInvalid }

	// FSETSTAT addresses an open handle. During an upload the new file is
	// deliberately absent from the public namespace until CLOSE publishes it.
	// Apply attributes to the matching staged writer first; ordinary SETSTAT
	// and metadata changes after publication fall through to the filesystem.
	h.writerMu.Lock()
	var pending *sessionWriter
	for writer := range h.writers {
		if writer.path == name {
			pending = writer
			break
		}
	}
	h.writerMu.Unlock()
	if pending != nil {
		err = pending.SetMetadata(update)
		if err == nil { return nil }
		if !errors.Is(err, errSessionWriterClosed) { return err }
	}

	err = fs.SetMetadata(context.Background(), name, update)
	if err != nil && h.metrics != nil { h.metrics.storageErrors.Add(1) }
	return err
}

func (h *SftpHandler) Filecmd(r *sftp.Request) error {
	fs, err := h.filesystem(); if err != nil { return err }
	switch r.Method {
	case SSH_FXP_REMOVE:
		if !h.hasPermission(PermDelete) { return os.ErrPermission }
		name, err := virtualPath(r.Filepath); if err != nil { return err }; if name == "." { return os.ErrPermission }
		return fs.Remove(context.Background(), name, false)
	case SSH_FXP_RENAME:
		// Rename removes the source name and creates/replaces the destination;
		// require both capabilities, matching the FUSE adapter's policy.
		if !h.hasPermission(PermDelete) || !h.hasPermission(PermWrite) { return os.ErrPermission }
		oldName, err := virtualPath(r.Filepath); if err != nil { return err }
		newName, err := virtualPath(r.Target); if err != nil { return err }
		if oldName == "." || newName == "." { return os.ErrPermission }
		return fs.Rename(context.Background(), oldName, newName)
	case SSH_FXP_MKDIR:
		if !h.hasPermission(PermWrite) { return os.ErrPermission }
		name, err := virtualPath(r.Filepath); if err != nil { return err }; if name == "." { return os.ErrExist }
		mode := os.FileMode(0777)
		if attrs := r.Attributes(); attrs != nil && r.AttrFlags().Permissions {
			mode = os.FileMode(attrs.Mode)
		}
		mode = mode.Perm() &^ h.permissionMask()
		return fs.Mkdir(context.Background(), name, mode)
	case SSH_FXP_RMDIR:
		if !h.hasPermission(PermDelete) { return os.ErrPermission }
		name, err := virtualPath(r.Filepath); if err != nil { return err }; if name == "." { return os.ErrPermission }
		return fs.Remove(context.Background(), name, true)
	case SSH_FXP_SET_STAT:
		if !h.hasPermission(PermWrite) { return os.ErrPermission }
		return h.setMetadata(r)
	case "Symlink", "Readlink", "Link", "Hardlink@openssh.com":
		return syscall.EOPNOTSUPP
	default:
		return os.ErrInvalid
	}
}

func (h *SftpHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	fs, err := h.filesystem(); if err != nil { return nil, err }
	if r.Method == "Stat" {
		if !h.hasPermission(PermList) && !h.hasPermission(PermRead) { return nil, os.ErrPermission }
		meta, err := fs.Stat(context.Background(), r.Filepath); if err != nil { return nil, err }
		return listerFromFileInfo([]os.FileInfo{storageInfo{meta}}), nil
	}
	if !h.hasPermission(PermList) { return nil, os.ErrPermission }
	entries, err := fs.List(context.Background(), r.Filepath); if err != nil { return nil, err }
	infos := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries { infos = append(infos, storageInfo{entry.Metadata}) }
	return listerFromFileInfo(infos), nil
}

type storageInfo struct { meta storage.Metadata }
func (i storageInfo) Name() string { return i.meta.Name }
func (i storageInfo) Size() int64 { return i.meta.Size }
func (i storageInfo) Mode() os.FileMode { mode := i.meta.Mode; if i.meta.Directory { mode |= os.ModeDir }; return mode }
func (i storageInfo) ModTime() time.Time { return i.meta.ModTime }
func (i storageInfo) IsDir() bool { return i.meta.Directory }
func (i storageInfo) Sys() any { return i.meta }

type fileInfoLister struct { fis []os.FileInfo }
func (l *fileInfoLister) ListAt(dst []os.FileInfo, offset int64) (int, error) {
	if len(l.fis) == 0 && offset == 0 { return 0, nil }
	if offset >= int64(len(l.fis)) { return 0, io.EOF }
	n := copy(dst, l.fis[offset:])
	if n < len(dst) { return n, io.EOF }
	return n, nil
}
func listerFromFileInfo(fis []os.FileInfo) sftp.ListerAt { return &fileInfoLister{fis: fis} }

func (h *SftpHandler) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	if !h.hasPermission(PermList) && !h.hasPermission(PermRead) { return nil, os.ErrPermission }
	fs, err := h.filesystem(); if err != nil { return nil, err }
	meta, err := fs.Stat(context.Background(), r.Filepath); if err != nil { return nil, err }
	return listerFromFileInfo([]os.FileInfo{storageInfo{meta}}), nil
}

func (h *SftpHandler) Stat(r *sftp.Request) (sftp.ListerAt, error) {
	if !h.hasPermission(PermList) && !h.hasPermission(PermRead) { return nil, os.ErrPermission }
	fs, err := h.filesystem(); if err != nil { return nil, err }
	meta, err := fs.Stat(context.Background(), r.Filepath); if err != nil { return nil, err }
	return listerFromFileInfo([]os.FileInfo{storageInfo{meta}}), nil
}
