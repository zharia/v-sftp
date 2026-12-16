package main

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
		"time"

	"github.com/pkg/sftp"
	"codelabs.co.zm/v-sftp/internal/storage"
	"go.uber.org/zap"
)

// Constants for supported SFTP request methods
const (
	SSH_FXP_REMOVE   = "Remove"
	SSH_FXP_RENAME   = "Rename"
	SSH_FXP_MKDIR    = "Mkdir"
	SSH_FXP_RMDIR    = "Rmdir"
	SSH_FXP_SET_STAT = "Setstat"
)

// SftpHandler is used by sftp.NewRequestServer to handle requests.
// It uses the OS filesystem but enforces virtual root + permission checks.
type SftpHandler struct {
	user   *User
	logger *zap.SugaredLogger
	storageBackend string
	dbFS *databaseFileSystem
	fs storage.Filesystem
	root *os.Root
}

// hasPermission checks if the user has the specified permission.
func (h *SftpHandler) hasPermission(perm Permission) bool {
	hasPerm := h.user.Perms&perm != 0
	h.logger.Debugf("Checking permission [%s] for user %s: %v", perm, h.user.Username, hasPerm)
	return hasPerm
}
func (p Permission) String() string {
	switch p {
	case PermRead:
		return "read"
	case PermWrite:
		return "write"
	case PermDelete:
		return "delete"
	case PermList:
		return "list"
	default:
		return "unknown"
	}
}

// Fileread reads a file from the user's root directory.
// Handles download/open-for-read requests
func (h *SftpHandler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	h.logger.Debugf("[FileRead] User: %s, Path: %s", h.user.Username, r.Filepath)
	if !h.hasPermission(PermRead) {
		h.logger.Warnf("Read permission denied for user: %s", h.user.Username)
		return nil, os.ErrPermission
	}

	if h.storageBackend == "couchbase" { if h.fs == nil { return nil, errors.New("Couchbase filesystem is not initialised") }; return h.fs.Read(context.Background(), r.Filepath) }
	if h.storageBackend == "database" { return h.dbFS.read(r.Filepath) }
	path, err := virtualPath(r.Filepath)
	if err != nil { return nil, err }
	if h.root == nil { return nil, errors.New("filesystem root is not initialised") }
	file, err := h.root.Open(path)
	if err != nil {
		h.logger.Errorf("Error opening file: %v", err)
		return nil, err
	}
	return file, nil
}

func (h *SftpHandler) openCouchbaseWriter(r *sftp.Request, flags sftp.FileOpenFlags) (storage.Writer, error) {
	if h.fs == nil { return nil, errors.New("Couchbase filesystem is not initialised") }
	name, err := virtualPath(r.Filepath)
	if err != nil { return nil, err }
	if name == "." { return nil, os.ErrInvalid }
	_, statErr := h.fs.Stat(context.Background(), name)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) { return nil, statErr }
	if flags.Excl && flags.Creat && exists { return nil, os.ErrExist }
	if !exists && !flags.Creat { return nil, os.ErrNotExist }
	return h.fs.BeginWrite(context.Background(), name, storage.WriteOptions{Mode:0666, PreserveExisting:exists && !flags.Trunc, Exclusive:flags.Creat && flags.Excl, Append:flags.Append})
}

func (h *SftpHandler) setCouchbaseMetadata(r *sftp.Request) error {
	attrs, flags := r.Attributes(), r.AttrFlags()
	if attrs == nil { return nil }
	var update storage.MetadataUpdate
	if flags.Permissions { mode := os.FileMode(attrs.Mode); update.Mode = &mode }
	if flags.UidGid { uid, gid := attrs.UID, attrs.GID; update.UID, update.GID = &uid, &gid }
	if flags.Size { if attrs.Size > uint64(1<<63-1) { return os.ErrInvalid }; size := int64(attrs.Size); update.Size = &size }
	if flags.Acmodtime { atime, mtime := time.Unix(int64(attrs.Atime),0), time.Unix(int64(attrs.Mtime),0); update.AccessTime, update.ModTime = &atime, &mtime }
	return h.fs.SetMetadata(context.Background(), r.Filepath, update)
}

// Filewrite writes a file to the user's root directory.
// Handles upload/open-for-write requests
type dbAppendWriterAt struct { *dbWriter }

func (w *dbAppendWriterAt) WriteAt(p []byte, _ int64) (int, error) { return w.Append(p) }

func (h *SftpHandler) openDatabaseWriter(r *sftp.Request, flags sftp.FileOpenFlags) (*dbWriter, error) {
	name, err := h.dbFS.clean(r.Filepath)
	if err != nil { return nil, err }
	if name == "" { return nil, os.ErrInvalid }
	_, statErr := h.dbFS.stat(name)
	exists := statErr == nil
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) { return nil, statErr }
	if flags.Creat && flags.Excl && exists { return nil, os.ErrExist }
	if flags.Trunc {
		if !exists && !flags.Creat { return nil, os.ErrNotExist }
		created, err := h.dbFS.write(name)
		if err != nil { return nil, err }
		writer, ok := created.(*dbWriter)
		if !ok { return nil, errors.New("database backend returned an unsupported writer") }
		if flags.Excl {
			if err := writer.reserveExclusive(); err != nil { _ = writer.abort(); return nil, err }
		}
		return writer, nil
	}
	if exists {
		return h.dbFS.writeExistingMode(name)
	}
	if !flags.Creat { return nil, os.ErrNotExist }
	created, err := h.dbFS.write(name)
	if err != nil { return nil, err }
	writer, ok := created.(*dbWriter)
	if !ok { return nil, errors.New("database backend returned an unsupported writer") }
	if flags.Excl {
		if err := writer.reserveExclusive(); err != nil { _ = writer.abort(); return nil, err }
	}
	return writer, nil
}

func (h *SftpHandler) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	h.logger.Debugf("[Filewrite] User: %s, Path: %s", h.user.Username, r.Filepath)
	if !h.hasPermission(PermWrite) { return nil, os.ErrPermission }
	flags := r.Pflags()
	if !flags.Write && !flags.Append { return nil, os.ErrPermission }
	if h.storageBackend == "couchbase" { return h.openCouchbaseWriter(r, flags) }
	if h.storageBackend == "database" {
		writer, err := h.openDatabaseWriter(r, flags)
		if err != nil { return nil, err }
		if flags.Append { return &dbAppendWriterAt{dbWriter: writer}, nil }
		return writer, nil
	}
	path, err := virtualPath(r.Filepath)
	if err != nil { return nil, err }
	if h.root == nil { return nil, errors.New("filesystem root is not initialised") }
	if path == "." { return nil, os.ErrInvalid }
	return newAtomicFSWriter(h.root, path, flags)
}

// OpenFile provides read/write handles for SFTP clients that open a file with
// both read and write permissions. The pkg/sftp server otherwise exposes only
// one direction per handle.
func (h *SftpHandler) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) {
	if !h.hasPermission(PermWrite) || !h.hasPermission(PermRead) { return nil, os.ErrPermission }
	flags := r.Pflags()
	if !flags.Read || (!flags.Write && !flags.Append) { return nil, os.ErrInvalid }
	if h.storageBackend == "couchbase" { return h.openCouchbaseWriter(r, flags) }
	if h.storageBackend == "database" {
		writer, err := h.openDatabaseWriter(r, flags)
		if err != nil { return nil, err }
		if flags.Append { return &dbAppendWriterAt{dbWriter: writer}, nil }
		return writer, nil
	}
	path, err := virtualPath(r.Filepath)
	if err != nil { return nil, err }
	if h.root == nil { return nil, errors.New("filesystem root is not initialised") }
	if path == "." { return nil, os.ErrInvalid }
	return newAtomicFSWriter(h.root, path, flags)
}

// Filecmd handles other file commands like Delete, Rename, Mkdir, Rmdir
func (h *SftpHandler) Filecmd(r *sftp.Request) error {
	h.logger.Debugf("[Filecmd] User: %s, Method: %s, Path: %s", h.user.Username, r.Method, r.Filepath)
	if h.storageBackend == "couchbase" {
		if h.fs == nil { return errors.New("Couchbase filesystem is not initialised") }
		name, err := virtualPath(r.Filepath); if err != nil { return err }; if name == "." { return os.ErrPermission }
		switch r.Method {
		case SSH_FXP_REMOVE: if !h.hasPermission(PermDelete) { return os.ErrPermission }; return h.fs.Remove(context.Background(), name, false)
		case SSH_FXP_RENAME:
			if !h.hasPermission(PermWrite) { return os.ErrPermission }
			target, err := virtualPath(r.Target); if err != nil { return err }; if target == "." { return os.ErrPermission }
			return h.fs.Rename(context.Background(), name, target)
		case SSH_FXP_MKDIR: if !h.hasPermission(PermWrite) { return os.ErrPermission }; return h.fs.Mkdir(context.Background(), name, 0755)
		case SSH_FXP_RMDIR: if !h.hasPermission(PermDelete) { return os.ErrPermission }; return h.fs.Remove(context.Background(), name, true)
		case SSH_FXP_SET_STAT: if !h.hasPermission(PermWrite) { return os.ErrPermission }; return h.setCouchbaseMetadata(r)
		default: return os.ErrInvalid
		}
	}
	if h.storageBackend == "database" {		if _, err := h.dbFS.clean(r.Filepath); err != nil { return err }
		switch r.Method {
		case SSH_FXP_REMOVE:
			if !h.hasPermission(PermDelete) { return os.ErrPermission }
			return h.dbFS.remove(r.Filepath, false)
		case SSH_FXP_RENAME:
			if !h.hasPermission(PermWrite) { return os.ErrPermission }
			return h.dbFS.rename(r.Filepath, r.Target)
		case SSH_FXP_MKDIR:
			if !h.hasPermission(PermWrite) { return os.ErrPermission }
			return h.dbFS.mkdir(r.Filepath, 0755)
		case SSH_FXP_RMDIR:
			if !h.hasPermission(PermDelete) { return os.ErrPermission }
			return h.dbFS.remove(r.Filepath, true)
		case SSH_FXP_SET_STAT:
			if !h.hasPermission(PermWrite) { return os.ErrPermission }
			return h.dbFS.setstat(r.Filepath, r.Attributes(), r.AttrFlags())
		default:
			return os.ErrInvalid
		}
	}
	if h.root == nil { return errors.New("filesystem root is not initialised") }
	path, err := virtualPath(r.Filepath)
	if err != nil { return err }
	switch r.Method {
	case SSH_FXP_REMOVE:
		if !h.hasPermission(PermDelete) {
			h.logger.Warnf("Delete permission denied for user: %s", h.user.Username)
			return os.ErrPermission
		}
		// Handle file deletion
		if path == "." { return os.ErrPermission }
		if err := h.root.Remove(path); err != nil {
			h.logger.Errorf("Error deleting file: %v", err)
			return err
		}
	case SSH_FXP_RENAME:
		if !h.hasPermission(PermWrite) {
			h.logger.Warnf("Write permission denied for user: %s", h.user.Username)
			return os.ErrPermission
		}
		newPath, err := virtualPath(r.Target)
		if err != nil { return err }
		if path == "." || newPath == "." { return os.ErrPermission }
		if err := h.root.Rename(path, newPath); err != nil {
			h.logger.Errorf("Error renaming file: %v", err)
			return err
		}
	case SSH_FXP_MKDIR:
		if !h.hasPermission(PermWrite) {
			h.logger.Warnf("Write permission denied for user: %s", h.user.Username)
			return os.ErrPermission
		}
		// Handle directory creation
		if err := h.root.MkdirAll(path, 0755); err != nil {
			h.logger.Errorf("Error creating directory: %v", err)
			return err
		}
	case SSH_FXP_RMDIR:
		if !h.hasPermission(PermDelete) {
			h.logger.Warnf("Delete permission denied for user: %s", h.user.Username)
			return os.ErrPermission
		}
		// Handle directory removal
		if path == "." { return os.ErrPermission }
		// SFTP RMDIR removes an empty directory only. Recursive deletion is
		// never implied by this protocol operation.
		if err := h.root.Remove(path); err != nil {
			h.logger.Errorf("Error removing directory: %v", err)
			return err
		}
	case SSH_FXP_SET_STAT:
		// Apply Setstat attributes best-effort with virtual-root safety and permission checks.
		if !h.hasPermission(PermWrite) {
			h.logger.Warnf("Setstat denied (write permission required) for user: %s", h.user.Username)
			return os.ErrPermission
		}
		attrs := r.Attributes()
		attrFlags := r.AttrFlags()
		if attrs == nil {
			h.logger.Debugf("[Setstat] No attributes provided for %s", r.Filepath)
			return nil
		}
		// 1) Permissions (Mode)
		if attrFlags.Permissions {
			perm := os.FileMode(attrs.Mode & 0o777)
			if err := h.root.Chmod(path, perm); err != nil {
				h.logger.Errorf("[Setstat] Chmod failed on %s: %v", r.Filepath, err)
				return err
			}
			h.logger.Debugf("[Setstat] Applied chmod %04o to %s", uint32(perm), r.Filepath)
		}
		// 2) Times (Atime/Mtime)
		if attrFlags.Acmodtime {
			atime := time.Unix(int64(attrs.Atime), 0)
			mtime := time.Unix(int64(attrs.Mtime), 0)
			if err := h.root.Chtimes(path, atime, mtime); err != nil {
				h.logger.Errorf("[Setstat] Chtimes failed on %s: %v", r.Filepath, err)
				return err
			}
			h.logger.Debugf("[Setstat] Applied chtimes atime=%v mtime=%v to %s", atime, mtime, r.Filepath)
		}
		// 3) Ownership (UID/GID) — unsupported on Windows.
		if runtime.GOOS != "windows" && (attrs.UID != 0 || attrs.GID != 0) {
			if err := h.root.Chown(path, int(attrs.UID), int(attrs.GID)); err != nil {
				h.logger.Errorf("[Setstat] Chown failed on %s: %v", r.Filepath, err)
				return err
			}
			h.logger.Debugf("[Setstat] Applied chown uid=%d gid=%d to %s", attrs.UID, attrs.GID, r.Filepath)
		} else if runtime.GOOS == "windows" && (attrs.UID != 0 || attrs.GID != 0) {
			h.logger.Debugf("[Setstat] Skipping chown on Windows for %s (uid=%d gid=%d)", r.Filepath, attrs.UID, attrs.GID)
		}
		// 4) Size (truncate). Ambiguity: FileStat lacks flags; to avoid destructive truncation to 0
		// when size is not explicitly set, we only act when Size > 0.
		if attrFlags.Size {
			if attrs.Size > uint64(1<<63-1) { return os.ErrInvalid }
			// Ensure it is a regular file before truncating
			fi, statErr := h.root.Stat(path)
			if statErr != nil {
				h.logger.Errorf("[Setstat] Stat before truncate failed on %s: %v", r.Filepath, statErr)
				return statErr
			}
			if fi.Mode().IsRegular() {
				file, openErr := h.root.OpenFile(path, os.O_WRONLY, 0)
				if openErr != nil { return openErr }
				defer file.Close()
				if err := file.Truncate(int64(attrs.Size)); err != nil {
					h.logger.Errorf("[Setstat] Truncate failed on %s: %v", r.Filepath, err)
					return err
				}
				h.logger.Debugf("[Setstat] Applied truncate size=%d to %s", attrs.Size, r.Filepath)
			} else {
				h.logger.Warnf("[Setstat] Skip truncate: %s is not a regular file", r.Filepath)
			}
}
		return nil
	default:
		h.logger.Warnf("Unsupported file command: %s", r.Method)
		return os.ErrInvalid
	}
	return nil
}

// Filelist lists files in a directory within the user's root directory.
// Handles directory listing requests
func (h *SftpHandler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	h.logger.Debugf("[Filelist] User: %s, Method: %s, Path: %s", h.user.Username, r.Method, r.Filepath)
	if r.Method == "Stat" {
		if !h.hasPermission(PermList) && !h.hasPermission(PermRead) { return nil, os.ErrPermission }
		if h.storageBackend == "couchbase" { meta,err:=h.fs.Stat(context.Background(),r.Filepath);if err!=nil{return nil,err};return listerFromFileInfo([]os.FileInfo{storageInfo{meta}}),nil }
		if h.storageBackend == "database" {
			info, err := h.dbFS.stat(r.Filepath)
			if err != nil { return nil, err }
			return listerFromFileInfo([]os.FileInfo{info}), nil
		}
		path, err := virtualPath(r.Filepath)
		if err != nil { return nil, err }
		if h.root == nil { return nil, errors.New("filesystem root is not initialised") }
		info, err := h.root.Stat(path)
		if err != nil { return nil, err }
		return listerFromFileInfo([]os.FileInfo{info}), nil
	}
	if !h.hasPermission(PermList) {
		h.logger.Warnf("List permission denied for user: %s", h.user.Username)
		return nil, os.ErrPermission
	}
	if h.storageBackend == "couchbase" {
		entries,err:=h.fs.List(context.Background(),r.Filepath);if err!=nil{return nil,err}
		infos:=make([]os.FileInfo,0,len(entries));for _,entry:=range entries{infos=append(infos,storageInfo{entry.Metadata})}
		return listerFromFileInfo(infos),nil
	}
	if h.storageBackend == "database" {
		fis, err := h.dbFS.list(r.Filepath)
		if err != nil { return nil, err }
		return listerFromFileInfo(fis), nil
	}
	path, err := virtualPath(r.Filepath)
	if err != nil { return nil, err }
	if h.root == nil { return nil, errors.New("filesystem root is not initialised") }
	fis, err := h.root.Open(path)
	if err != nil {
		h.logger.Errorf("Error reading directory: %v", err)
		return nil, err
	}
	defer fis.Close()
	fisList, err := fis.Readdir(-1)
	if err != nil {
		h.logger.Errorf("Error listing directory contents: %v", err)
		return nil, err
	}
	visible := fisList[:0]
	for _, info := range fisList { if !strings.HasPrefix(info.Name(), atomicUploadTempPrefix) { visible = append(visible, info) } }
	return listerFromFileInfo(visible), nil
}

type storageInfo struct { meta storage.Metadata }
func (i storageInfo) Name() string { return i.meta.Name }
func (i storageInfo) Size() int64 { return i.meta.Size }
func (i storageInfo) Mode() os.FileMode { mode:=i.meta.Mode; if i.meta.Directory { mode|=os.ModeDir }; return mode }
func (i storageInfo) ModTime() time.Time { return i.meta.ModTime }
func (i storageInfo) IsDir() bool { return i.meta.Directory }
func (i storageInfo) Sys() any { return i.meta }

// helper: convert []os.FileInfo to sftp.ListerAt
type fileInfoLister struct{ fis []os.FileInfo }

func (l *fileInfoLister) ListAt(ls []os.FileInfo, offset int64) (int, error) {
	// For empty directories, return (0, nil) on the first call so some clients
	// (e.g., WinSCP) don't interpret immediate EOF as an error.
	if len(l.fis) == 0 && offset == 0 {
		return 0, nil
	}
	if offset >= int64(len(l.fis)) {
		return 0, io.EOF
	}
	n := copy(ls, l.fis[offset:])
	if n < len(ls) {
		return n, io.EOF
	}
	return n, nil
}
func listerFromFileInfo(fis []os.FileInfo) sftp.ListerAt { return &fileInfoLister{fis: fis} }

// Lstat implements sftp.LstatFileLister to handle SSH_FXP_LSTAT using our
// virtual root resolution. It returns a ListerAt that yields exactly one
// os.FileInfo corresponding to the requested path.
func (h *SftpHandler) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	// WinSCP issues LSTAT when entering directories; ensure we resolve the
	// virtual path and do not leak the raw request path.
	h.logger.Debugf("[Lstat] User: %s, Path: %s", h.user.Username, r.Filepath)
	if !h.hasPermission(PermList) && !h.hasPermission(PermRead) {
		h.logger.Warnf("Lstat permission denied for user: %s", h.user.Username)
		return nil, os.ErrPermission
	}
	if h.storageBackend == "couchbase" { meta,err:=h.fs.Stat(context.Background(),r.Filepath);if err!=nil{return nil,err};return listerFromFileInfo([]os.FileInfo{storageInfo{meta}}),nil }
	if h.storageBackend == "database" { fi, err := h.dbFS.stat(r.Filepath); if err != nil { return nil, err }; return listerFromFileInfo([]os.FileInfo{fi}), nil }
	path, err := virtualPath(r.Filepath)
	if err != nil { return nil, err }
	if h.root == nil { return nil, errors.New("filesystem root is not initialised") }
	fi, err := h.root.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			h.logger.Warnf("Path does not exist for lstat: %s", r.Filepath)
			return nil, os.ErrNotExist
		}
		h.logger.Errorf("Error lstat path: %v", err)
		return nil, err
	}
	return listerFromFileInfo([]os.FileInfo{fi}), nil
}

// Stat implements sftp.StatFileLister to handle SSH_FXP_STAT using our
// virtual root resolution. It returns a ListerAt that yields exactly one
// os.FileInfo corresponding to the requested path.
func (h *SftpHandler) Stat(r *sftp.Request) (sftp.ListerAt, error) {
	// Ensure we resolve the virtual path and do not leak the raw request path.
	h.logger.Debugf("[Stat] User: %s, Path: %s", h.user.Username, r.Filepath)
	if !h.hasPermission(PermList) && !h.hasPermission(PermRead) {
		h.logger.Warnf("Stat permission denied for user: %s", h.user.Username)
		return nil, os.ErrPermission
	}
	if h.storageBackend == "database" { fi, err := h.dbFS.stat(r.Filepath); if err != nil { return nil, err }; return listerFromFileInfo([]os.FileInfo{fi}), nil }
	path, err := virtualPath(r.Filepath)
	if err != nil { return nil, err }
	if h.root == nil { return nil, errors.New("filesystem root is not initialised") }
	fi, err := h.root.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			h.logger.Warnf("Path does not exist for stat: %s", r.Filepath)
			return nil, os.ErrNotExist
		}
		h.logger.Errorf("Error stat path: %v", err)
		return nil, err
	}
	return listerFromFileInfo([]os.FileInfo{fi}), nil
}
