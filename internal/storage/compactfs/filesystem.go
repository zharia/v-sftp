package compactfs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/lfhy/compactfs/fs/core"
	"github.com/lfhy/compactfs/fs/meta"

	"codelabs.co.zm/v-sftp/internal/storage"
)

const (
	privateTempDirectory = ".v-sftp-tmp"
	directoryPageSize    = 256
	copyBufferSize       = 256 << 10
	readerReadAheadSize  = 256 << 10
)

// Filesystem adapts CompactFS to V-SFTP's storage contract. Every writer
// targets a private temporary inode; only successful Close publishes it by
// atomic namespace rename. Existing readers therefore retain the old inode.
type Filesystem struct {
	engine *Engine
	access core.Access

	recoveryMu sync.Mutex
	recovered  bool

	writerMu sync.Mutex
	writers  map[string]*writer
	directoryCache *directoryListingCache

	// The private staging directory is immutable after creation. Cache its
	// inode so each SFTP open does not repeat a namespace lookup.
	tempDirMu    sync.Mutex
	tempDirInode uint64
	tempDirReady bool

	closed   bool
	closeErr error
	closeDone chan struct{}
}

// NewFilesystem creates the protocol-neutral V-SFTP adapter over an already
// opened account-scoped CompactFS engine.
func NewFilesystem(engine *Engine) (*Filesystem, error) {
	if engine == nil {
		return nil, errors.New("CompactFS engine is required")
	}
	access := engine.Access()
	if access == nil {
		return nil, os.ErrClosed
	}
	return &Filesystem{engine: engine, access: access, writers: make(map[string]*writer), directoryCache: newDirectoryListingCache(), closeDone: make(chan struct{})}, nil
}

func (f *Filesystem) DurabilityPolicy() string {
	return "SFTP WRITE acknowledgement is not a durability promise; Writer.Sync and successful Writer.Close persist dirty chunks to fsynced local raw writeback; Close also syncs the bbolt namespace commit; Engine.SyncBackend additionally drains immutable objects; host power-loss survival depends on the underlying filesystem and device honoring fsync"
}

func (f *Filesystem) Close() error {
	f.writerMu.Lock()
	if f.closed {
		done := f.closeDone
		f.writerMu.Unlock()
		if done != nil {
			<-done
		}
		f.writerMu.Lock()
		closeErr := f.closeErr
		f.writerMu.Unlock()
		return closeErr
	}
	f.closed = true
	active := make([]*writer, 0, len(f.writers))
	for _, writer := range f.writers {
		active = append(active, writer)
	}
	f.writerMu.Unlock()

	var abortErrors []error
	for _, writer := range active {
		if err := writer.Abort(); err != nil {
			abortErrors = append(abortErrors, err)
		}
	}
	closeErr := errors.Join(errors.Join(abortErrors...), f.engine.Close())

	f.writerMu.Lock()
	f.closeErr = closeErr
	if f.closeDone != nil {
		close(f.closeDone)
	}
	f.writerMu.Unlock()
	return closeErr
}

func (f *Filesystem) EnsureRoot(ctx context.Context) error {
	entry, err := f.access.GetAttr(ctx, RootInode)
	if err != nil {
		return mapCompactError(err)
	}
	if entry.Kind != meta.KindDirectory {
		return syscall.ENOTDIR
	}
	return nil
}

// Recover removes abandoned private upload inodes. CompactFS itself performs
// raw-cache reference recovery inside core.New before Engine.Open returns.
func (f *Filesystem) Recover(ctx context.Context) error {
	f.recoveryMu.Lock()
	defer f.recoveryMu.Unlock()
	if f.recovered {
		return nil
	}
	if err := f.EnsureRoot(ctx); err != nil {
		return err
	}
	dir, err := f.lookupTempDirectory(ctx, false)
	if errors.Is(err, meta.ErrNotFound) {
		f.recovered = true
		return nil
	}
	if err != nil {
		return err
	}
	cursor := ""
	for {
		page, err := f.access.ReadDirectory(ctx, dir.Inode, cursor, directoryPageSize)
		if err != nil {
			return mapCompactError(err)
		}
		if len(page) == 0 {
			break
		}
		for _, entry := range page {
			if entry.Kind != meta.KindFile {
				return fmt.Errorf("unexpected non-file in private upload directory: inode=%d kind=%d", entry.Inode, entry.Kind)
			}
			if err := f.access.Unlink(ctx, dir.Inode, entry.Name, meta.UnlinkNonDirectory); err != nil {
				return mapCompactError(err)
			}
		}
		cursor = page[len(page)-1].Name
	}
	// Always establish the metadata barrier. A previous recovery attempt may
	// have removed entries in memory but failed before confirming the bbolt
	// fsync; retrying must not mistake an empty in-memory directory for proof
	// that the cleanup reached stable storage.
	if err := f.access.SyncMetadata(ctx); err != nil {
		return fmt.Errorf("persist CompactFS recovery cleanup: %w", mapCompactError(err))
	}
	f.recovered = true
	return nil
}

func (f *Filesystem) ensureRecovered(ctx context.Context) error {
	return f.Recover(ctx)
}

func (f *Filesystem) Stat(ctx context.Context, name string) (storage.Metadata, error) {
	result, err := f.resolve(ctx, name, true, false)
	if err != nil {
		return storage.Metadata{}, mapCompactError(err)
	}
	return toStorageMetadata(result.Entry), nil
}

func (f *Filesystem) Read(ctx context.Context, name string) (storage.Reader, error) {
	result, err := f.resolve(ctx, name, true, false)
	if err != nil {
		return nil, mapCompactError(err)
	}
	if result.Entry.Kind == meta.KindDirectory {
		return nil, syscall.EISDIR
	}
	if result.Entry.Kind != meta.KindFile {
		return nil, syscall.EINVAL
	}
	file, err := f.access.OpenData(ctx, result.Entry.Inode)
	if err != nil {
		return nil, mapCompactError(err)
	}
	return &reader{file: file, metadata: toStorageMetadata(result.Entry)}, nil
}

func (f *Filesystem) List(ctx context.Context, name string) ([]storage.Entry, error) {
	result, err := f.resolve(ctx, name, true, false)
	if err != nil {
		return nil, mapCompactError(err)
	}
	if result.Entry.Kind != meta.KindDirectory {
		return nil, syscall.ENOTDIR
	}
	cached, epoch, ok := f.directoryCache.Get(strconv.FormatUint(result.Entry.Inode, 10))
	if ok { return cached, nil }
	var entries []storage.Entry
	parentID := strconv.FormatUint(result.Entry.Inode, 10)
	cursor := ""
	for {
		page, err := f.access.ReadDirectory(ctx, result.Entry.Inode, cursor, directoryPageSize)
		if err != nil {
			return nil, mapCompactError(err)
		}
		if len(page) == 0 {
			break
		}
		if entries == nil {
			// Reserve the first page up front; later pages grow this slice only
			// when the directory exceeds the initial page size.
			entries = make([]storage.Entry, 0, len(page))
		}
		for _, entry := range page {
			if result.Entry.Inode == RootInode && entry.Name == privateTempDirectory {
				continue
			}
			entries = append(entries, storage.Entry{Name: entry.Name, Metadata: toStorageMetadataWithParent(entry, parentID)})
		}
		cursor = page[len(page)-1].Name
	}
	f.directoryCache.SetIfUnchanged(parentID, epoch, entries)
	return entries, nil
}

// Mkdir confirms the namespace transaction is durable before acknowledging success.
func (f *Filesystem) Mkdir(ctx context.Context, name string, mode os.FileMode) error {
	f.writerMu.Lock()
	defer f.writerMu.Unlock()
	if f.closed {
		return os.ErrClosed
	}
	result, err := f.resolve(ctx, name, false, true)
	if err != nil {
		return mapCompactError(err)
	}
	if !result.Missing {
		return os.ErrExist
	}
	if _, exists := f.writers[writerKey(result)]; exists {
		return syscall.EBUSY
	}
	f.directoryCache.InvalidateAll()
	_, err = f.access.Create(ctx, result.Parent, result.Name, meta.KindDirectory, uint32(mode.Perm()), 0, 0)
	if err == nil {
		f.directoryCache.InvalidateAll()
		err = f.access.SyncMetadata(ctx)
	}
	return mapCompactError(err)
}

// Remove confirms the namespace transaction is durable before acknowledging success.
func (f *Filesystem) Remove(ctx context.Context, name string, directory bool) error {
	f.writerMu.Lock()
	defer f.writerMu.Unlock()
	if f.closed {
		return os.ErrClosed
	}
	result, err := f.resolve(ctx, name, false, true)
	if err != nil {
		return mapCompactError(err)
	}
	if _, exists := f.writers[writerKey(result)]; exists {
		return syscall.EBUSY
	}
	if result.Missing {
		return os.ErrNotExist
	}
	if result.Entry.Inode == RootInode {
		return syscall.EBUSY
	}
	if directory {
		for _, active := range f.writers {
			if active.targetParent == result.Entry.Inode {
				return syscall.EBUSY
			}
		}
	}
	kind := meta.UnlinkNonDirectory
	if directory {
		kind = meta.UnlinkDirectory
	}
	f.directoryCache.InvalidateAll()
	err = f.access.Unlink(ctx, result.Parent, result.Name, kind)
	if err == nil {
		f.directoryCache.InvalidateAll()
		err = f.access.SyncMetadata(ctx)
	}
	return mapCompactError(err)
}

// Rename confirms the namespace transaction is durable before acknowledging success.
func (f *Filesystem) Rename(ctx context.Context, oldName, newName string) error {
	f.writerMu.Lock()
	defer f.writerMu.Unlock()
	if f.closed {
		return os.ErrClosed
	}
	source, err := f.resolve(ctx, oldName, false, true)
	if err != nil {
		return mapCompactError(err)
	}
	if !source.Missing && source.Entry.Inode == RootInode {
		return syscall.EBUSY
	}
	destination, err := f.resolve(ctx, newName, false, true)
	if err != nil {
		return mapCompactError(err)
	}
	sourceKey := writerKey(source)
	destinationKey := writerKey(destination)
	active := f.writers[sourceKey]
	if other := f.writers[destinationKey]; other != nil && other != active {
		return syscall.EBUSY
	}
	if active != nil {
		active.mu.Lock()
		defer active.mu.Unlock()
		if active.aborted || active.committed {
			return syscall.EBUSY
		}
		if !source.Missing {
			f.directoryCache.InvalidateAll()
			if err := f.access.RenameEntryFlags(ctx, source.Parent, source.Name, destination.Parent, destination.Name, 0); err != nil {
				return mapCompactError(err)
			}
			if err := f.access.SyncMetadata(ctx); err != nil {
				return mapCompactError(err)
			}
			f.directoryCache.InvalidateAll()
		}
		if source.Missing && sourceKey != destinationKey {
			delete(f.writers, sourceKey)
			f.writers[destinationKey] = active
			active.reservationKey = destinationKey
		}
		active.targetParent = destination.Parent
		active.targetName = destination.Name
		return nil
	}
	if source.Missing {
		return os.ErrNotExist
	}
	f.directoryCache.InvalidateAll()
	err = f.access.RenameEntryFlags(ctx, source.Parent, source.Name, destination.Parent, destination.Name, 0)
	if err == nil {
		f.directoryCache.InvalidateAll()
		err = f.access.SyncMetadata(ctx)
	}
	return mapCompactError(err)
}

// SetMetadata uses the same private-inode publication path as ordinary
// writes. This preserves existing open readers when size or timestamps change.
func (f *Filesystem) SetMetadata(ctx context.Context, name string, update storage.MetadataUpdate) error {
	if update.UID != nil || update.GID != nil {
		return storage.ErrUnsupportedMetadata
	}
	f.writerMu.Lock()
	closed := f.closed
	f.writerMu.Unlock()
	if closed {
		return os.ErrClosed
	}
	target, err := f.resolve(ctx, name, true, false)
	if err != nil {
		return mapCompactError(err)
	}
	if target.Entry.Kind == meta.KindDirectory {
		if update.Size != nil {
			return syscall.EISDIR
		}
		// Serialize directory attribute changes with namespace mutations and
		// shutdown. Directory entries cache child metadata, so invalidate
		// snapshots around the durable attribute update.
		f.writerMu.Lock()
		defer f.writerMu.Unlock()
		if f.closed {
			return os.ErrClosed
		}
		attributes := core.AttrUpdate{
			ModTime: update.ModTime,
			AccessTime: update.AccessTime,
		}
		if update.Mode != nil {
			mode := uint32(update.Mode.Perm())
			attributes.Mode = &mode
		}
		f.directoryCache.InvalidateAll()
		_, err := f.access.SetAttr(ctx, target.Entry.Inode, attributes)
		if err == nil {
			err = f.access.SyncMetadata(ctx)
		}
		if err == nil {
			f.directoryCache.InvalidateAll()
		}
		return mapCompactError(err)
	}
	if target.Entry.Kind != meta.KindFile {
		return syscall.EINVAL
	}
	writer, err := f.BeginWrite(ctx, name, storage.WriteOptions{PreserveExisting: true, RequireExisting: true})
	if err != nil {
		return err
	}
	if err := writer.SetMetadata(update); err != nil {
		_ = writer.Abort()
		return err
	}
	return writer.Close()
}

func (f *Filesystem) BeginWrite(ctx context.Context, name string, options storage.WriteOptions) (storage.Writer, error) {
	if err := f.ensureRecovered(ctx); err != nil {
		return nil, err
	}

	f.writerMu.Lock()
	if f.closed {
		f.writerMu.Unlock()
		return nil, os.ErrClosed
	}
	target, err := f.resolve(ctx, name, true, true)
	if err != nil {
		f.writerMu.Unlock()
		return nil, mapCompactError(err)
	}
	if !target.Missing && target.Entry.Kind == meta.KindDirectory {
		f.writerMu.Unlock()
		return nil, syscall.EISDIR
	}
	if !target.Missing && target.Entry.Kind != meta.KindFile {
		f.writerMu.Unlock()
		return nil, syscall.EINVAL
	}
	if options.Exclusive && !target.Missing {
		f.writerMu.Unlock()
		return nil, os.ErrExist
	}
	if options.RequireExisting && target.Missing {
		f.writerMu.Unlock()
		return nil, os.ErrNotExist
	}
	key := writerKey(target)
	if f.writers[key] != nil {
		f.writerMu.Unlock()
		if options.Exclusive {
			return nil, os.ErrExist
		}
		return nil, syscall.EBUSY
	}
	tempDir, err := f.lookupTempDirectory(ctx, true)
	if err != nil {
		f.writerMu.Unlock()
		return nil, err
	}
	id, err := randomID()
	if err != nil {
		f.writerMu.Unlock()
		return nil, err
	}
	tempName := "upload-" + id
	mode := uint32(options.Mode.Perm())
	if mode == 0 {
		mode = 0o644
	}
	createMode, createUID, createGID := mode, uint32(0), uint32(0)
	preserve := !target.Missing && (options.PreserveExisting || options.Append)
	if preserve {
		createMode, createUID, createGID = target.Entry.Mode, target.Entry.UID, target.Entry.GID
	}
	// Create the namespace entry with its final initial attributes, then open
	// the inode directly. CreateData would perform an additional lookup and a
	// zero-size quota/metadata update; a new SFTP upload needs neither.
	created, err := f.access.Create(ctx, tempDir.Inode, tempName, meta.KindFile, createMode, createUID, createGID)
	if err != nil {
		f.writerMu.Unlock()
		return nil, mapCompactError(err)
	}
	var file core.DataFile
	if opener, ok := f.access.(interface {
		OpenCreatedData(context.Context, meta.Entry) (core.DataFile, error)
	}); ok {
		file, err = opener.OpenCreatedData(ctx, created)
	} else {
		file, err = f.access.OpenData(ctx, created.Inode)
	}
	if err != nil {
		cleanupErr := f.access.Unlink(ctx, tempDir.Inode, tempName, meta.UnlinkNonDirectory)
		if cleanupErr == nil {
			cleanupErr = f.access.SyncMetadata(ctx)
		}
		f.writerMu.Unlock()
		return nil, errors.Join(mapCompactError(err), mapCompactError(cleanupErr))
	}

	writer := &writer{
		owner:          f,
		reservationKey: key,
		access:         f.access,
		file:           file,
		tempParent:     tempDir.Inode,
		tempName:       tempName,
		targetParent:   target.Parent,
		targetName:     target.Name,
		exclusive:      options.Exclusive,
		appendOnly:     options.Append,
	}
	f.writers[key] = writer
	writer.mu.Lock()
	f.writerMu.Unlock()

	setupErr := func() error {
		if preserve {
			source, openErr := f.access.OpenData(ctx, target.Entry.Inode)
			if openErr != nil {
				return mapCompactError(openErr)
			}
			if err := copyFile(ctx, source, file, target.Entry.Size); err != nil {
				_ = source.CloseLocal(ctx)
				return err
			}
			if err := source.CloseLocal(ctx); err != nil {
				return mapCompactError(err)
			}
			mode = target.Entry.Mode
			uid, gid := target.Entry.UID, target.Entry.GID
			modTime, accessTime := target.Entry.ModTime, target.Entry.AccessTime
			if _, err := file.SetAttr(ctx, core.AttrUpdate{Mode: &mode, UID: &uid, GID: &gid, ModTime: &modTime, AccessTime: &accessTime}); err != nil {
				return mapCompactError(err)
			}
		}
		return nil
	}()
	writer.mu.Unlock()
	if setupErr != nil {
		_ = writer.Abort()
		return nil, setupErr
	}
	return writer, nil
}

func (f *Filesystem) lookupTempDirectory(ctx context.Context, create bool) (meta.Entry, error) {
	f.tempDirMu.Lock()
	defer f.tempDirMu.Unlock()
	if f.tempDirReady {
		return meta.Entry{Inode: f.tempDirInode, Kind: meta.KindDirectory}, nil
	}
	entry, err := f.access.Lookup(ctx, RootInode, privateTempDirectory)
	if err == nil {
		if entry.Kind != meta.KindDirectory {
			return meta.Entry{}, syscall.ENOTDIR
		}
		f.tempDirInode, f.tempDirReady = entry.Inode, true
		return entry, nil
	}
	if errors.Is(err, meta.ErrNotFound) && !create {
		return meta.Entry{}, meta.ErrNotFound
	}
	if !errors.Is(err, meta.ErrNotFound) {
		return meta.Entry{}, mapCompactError(err)
	}
	entry, err = f.access.Create(ctx, RootInode, privateTempDirectory, meta.KindDirectory, 0o700, 0, 0)
	if errors.Is(err, meta.ErrExists) {
		entry, err = f.access.Lookup(ctx, RootInode, privateTempDirectory)
	}
	if err != nil {
		return meta.Entry{}, mapCompactError(err)
	}
	if entry.Kind != meta.KindDirectory {
		return meta.Entry{}, syscall.ENOTDIR
	}
	f.tempDirInode, f.tempDirReady = entry.Inode, true
	return entry, nil
}

func (f *Filesystem) resolve(ctx context.Context, name string, followFinal, allowMissing bool) (core.PathResult, error) {
	clean, err := cleanStoragePath(name)
	if err != nil {
		return core.PathResult{}, err
	}
	if clean == "" {
		entry, err := f.access.GetAttr(ctx, RootInode)
		if err != nil {
			return core.PathResult{}, err
		}
		return core.PathResult{Entry: entry}, nil
	}
	return core.ResolvePath(ctx, f.access, clean, core.PathOptions{FollowFinal: followFinal, AllowMissingFinal: allowMissing})
}

func writerKey(result core.PathResult) string {
	if result.Missing {
		return "path:" + strconv.FormatUint(result.Parent, 10) + ":" + result.Name
	}
	return "inode:" + strconv.FormatUint(result.Entry.Inode, 10)
}

func cleanStoragePath(name string) (string, error) {
	if strings.IndexByte(name, 0) >= 0 {
		return "", syscall.EINVAL
	}
	for _, component := range strings.Split(name, "/") {
		if component == ".." {
			return "", syscall.EPERM
		}
	}
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	if clean == "." {
		clean = ""
	}
	if clean == privateTempDirectory || strings.HasPrefix(clean, privateTempDirectory+"/") {
		return "", syscall.ENOENT
	}
	return clean, nil
}

func randomID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

func copyFile(ctx context.Context, source, destination core.DataFile, size int64) error {
	buffer := make([]byte, copyBufferSize)
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		want := int64(len(buffer))
		if remaining := size - offset; remaining < want {
			want = remaining
		}
		n, readErr := source.ReadAt(ctx, buffer[:int(want)], offset)
		if n > 0 {
			written, writeErr := destination.WriteAt(ctx, buffer[:n], offset)
			if writeErr != nil {
				return mapCompactError(writeErr)
			}
			if written != n {
				return io.ErrShortWrite
			}
		}
		if readErr != nil && readErr != io.EOF {
			return mapCompactError(readErr)
		}
		if int64(n) != want {
			return io.ErrUnexpectedEOF
		}
		offset += int64(n)
	}
	return nil
}

func toStorageMetadata(entry meta.Entry) storage.Metadata {
	return toStorageMetadataWithParent(entry, strconv.FormatUint(entry.Parent, 10))
}

func toStorageMetadataWithParent(entry meta.Entry, parentID string) storage.Metadata {
	mode := os.FileMode(entry.Mode & 0o7777)
	switch entry.Kind {
	case meta.KindDirectory:
		mode |= os.ModeDir
	case meta.KindSymlink:
		mode |= os.ModeSymlink
	}
	return storage.Metadata{
		ID:         strconv.FormatUint(entry.Inode, 10),
		ParentID:   parentID,
		Name:       entry.Name,
		Directory:  entry.Kind == meta.KindDirectory,
		Mode:       mode,
		UID:        entry.UID,
		GID:        entry.GID,
		Size:       entry.Size,
		ModTime:    entry.ModTime,
		AccessTime: entry.AccessTime,
		ChangeTime: entry.ChangeTime,
	}
}

func mapCompactError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, meta.ErrNotFound), errors.Is(err, syscall.ENOENT):
		return os.ErrNotExist
	case errors.Is(err, meta.ErrExists), errors.Is(err, syscall.EEXIST):
		return os.ErrExist
	default:
		return err
	}
}

type reader struct {
	file     core.DataFile
	metadata storage.Metadata
	mu       sync.RWMutex
	closed   bool

	// Sequential SFTP reads commonly arrive as many small ReadAt requests.
	// Keep one bounded window per open reader so the immutable CompactFS
	// chunk/namespace lookup is not repeated for every packet.
	cacheMu       sync.Mutex
	cacheStart    int64
	cacheEnd      int64
	cache         []byte
	lastReadEnd   int64
	lastReadValid bool
}

func (r *reader) ReadAt(p []byte, off int64) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 {
		return 0, syscall.EINVAL
	}
	if off >= r.metadata.Size {
		return 0, io.EOF
	}

	r.cacheMu.Lock()
	defer r.cacheMu.Unlock()

	if len(r.cache) != 0 && off >= r.cacheStart && off+int64(len(p)) <= r.cacheEnd {
		start := int(off - r.cacheStart)
		n := copy(p, r.cache[start:start+len(p)])
		end := off + int64(n)
		if !r.lastReadValid || end > r.lastReadEnd {
			r.lastReadEnd = end
		}
		r.lastReadValid = true
		if n < len(p) {
			return n, io.EOF
		}
		return n, nil
	}

	if r.lastReadValid && off == r.lastReadEnd && len(p) <= readerReadAheadSize {
		want := int64(readerReadAheadSize)
		if remaining := r.metadata.Size - off; remaining < want {
			want = remaining
		}
		buffer := make([]byte, int(want))
		n, err := r.file.ReadAt(context.Background(), buffer, off)
		if err != nil && err != io.EOF {
			r.cache, r.lastReadValid = nil, false
			return n, err
		}
		r.cacheStart, r.cacheEnd = off, off+int64(n)
		r.cache = buffer[:n]
		copied := copy(p, r.cache)
		r.lastReadEnd, r.lastReadValid = off+int64(copied), copied > 0
		if copied < len(p) {
			return copied, io.EOF
		}
		return copied, nil
	}

	// Random and oversized reads retain the direct path; only a confirmed
	// sequential stream earns the extra bounded read-ahead allocation.
	r.cache = nil
	r.cacheStart, r.cacheEnd = 0, 0
	// Do not serialize unrelated/random reads behind a single per-handle
	// cache lock. Concurrent direct reads remain parallel; completion order
	// only advances the sequential frontier and can never move it backwards.
	r.cacheMu.Unlock()
	n, err := r.file.ReadAt(context.Background(), p, off)
	r.cacheMu.Lock()
	end := off + int64(n)
	if n > 0 && (!r.lastReadValid || end > r.lastReadEnd) {
		r.lastReadEnd, r.lastReadValid = end, true
	}
	return n, err
}

func (r *reader) Metadata() storage.Metadata { return r.metadata }

func (r *reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	if err := r.file.CloseLocal(context.Background()); err != nil {
		return mapCompactError(err)
	}
	r.cacheMu.Lock()
	r.cache = nil
	r.cacheStart, r.cacheEnd, r.lastReadEnd = 0, 0, 0
	r.lastReadValid = false
	r.cacheMu.Unlock()
	r.closed = true
	return nil
}

type writer struct {
	mu sync.Mutex

	owner          *Filesystem
	reservationKey string
	access         core.Access
	file         core.DataFile
	tempParent   uint64
	tempName     string
	targetParent uint64
	targetName   string
	exclusive    bool
	appendOnly   bool

	dataClosed bool
	committed  bool
	aborted    bool
	publishErr error
	metadata   storage.Metadata
}

func (w *writer) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dataClosed || w.aborted || w.committed {
		return 0, os.ErrClosed
	}
	if w.appendOnly {
		entry, err := w.file.Stat(context.Background())
		if err != nil {
			return 0, mapCompactError(err)
		}
		off = entry.Size
	}
	return w.file.WriteAt(context.Background(), p, off)
}

func (w *writer) ReadAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dataClosed || w.aborted || w.committed {
		return 0, os.ErrClosed
	}
	return w.file.ReadAt(context.Background(), p, off)
}

func (w *writer) Append(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dataClosed || w.aborted || w.committed {
		return 0, os.ErrClosed
	}
	entry, err := w.file.Stat(context.Background())
	if err != nil {
		return 0, mapCompactError(err)
	}
	return w.file.WriteAt(context.Background(), p, entry.Size)
}

func (w *writer) Truncate(size int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dataClosed || w.aborted || w.committed {
		return os.ErrClosed
	}
	return mapCompactError(w.file.Truncate(context.Background(), size))
}

func (w *writer) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dataClosed || w.aborted || w.committed {
		return os.ErrClosed
	}
	return mapCompactError(w.file.Sync(context.Background(), false))
}

func (w *writer) SetMetadata(update storage.MetadataUpdate) error {
	if update.UID != nil || update.GID != nil {
		return storage.ErrUnsupportedMetadata
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dataClosed || w.aborted || w.committed {
		return os.ErrClosed
	}
	if update.Size != nil {
		if err := w.file.Truncate(context.Background(), *update.Size); err != nil {
			return mapCompactError(err)
		}
	}
	attributes := core.AttrUpdate{}
	if update.Mode != nil {
		mode := uint32(update.Mode.Perm())
		attributes.Mode = &mode
	}
	attributes.UID = update.UID
	attributes.GID = update.GID
	attributes.ModTime = update.ModTime
	attributes.AccessTime = update.AccessTime
	if attributes.Mode != nil || attributes.UID != nil || attributes.GID != nil || attributes.ModTime != nil || attributes.AccessTime != nil {
		_, err := w.file.SetAttr(context.Background(), attributes)
		return mapCompactError(err)
	}
	return nil
}

func (w *writer) State() storage.WriterState {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.aborted || w.committed {
		return storage.WriterState{Active: false}
	}
	if !w.dataClosed {
		if entry, err := w.file.Stat(context.Background()); err == nil {
			w.metadata = toStorageMetadata(entry)
			w.metadata.ParentID = strconv.FormatUint(w.targetParent, 10)
			w.metadata.Name = w.targetName
		}
	}
	return storage.WriterState{Metadata: w.metadata, Active: true}
}

func (w *writer) Abort() error {
	if w.owner != nil {
		w.owner.writerMu.Lock()
		defer w.owner.writerMu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.committed || w.aborted {
		return nil
	}
	if !w.dataClosed {
		if err := w.file.CloseLocal(context.Background()); err != nil {
			return mapCompactError(err)
		}
		w.dataClosed = true
	}
	err := w.access.Unlink(context.Background(), w.tempParent, w.tempName, meta.UnlinkNonDirectory)
	if err != nil && !errors.Is(err, meta.ErrNotFound) {
		return mapCompactError(err)
	}
	w.aborted = true
	if w.owner != nil && w.owner.writers[w.reservationKey] == w {
		delete(w.owner.writers, w.reservationKey)
	}
	return nil
}

func (w *writer) Close() error {
	if w.owner != nil {
		w.owner.writerMu.Lock()
		defer w.owner.writerMu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.committed {
		return w.publishErr
	}
	if w.aborted {
		return nil
	}
	if w.owner != nil && w.owner.closed {
		if !w.dataClosed {
			if err := w.file.CloseLocal(context.Background()); err != nil {
				return mapCompactError(err)
			}
			w.dataClosed = true
		}
		err := w.access.Unlink(context.Background(), w.tempParent, w.tempName, meta.UnlinkNonDirectory)
		if err != nil && !errors.Is(err, meta.ErrNotFound) {
			return mapCompactError(err)
		}
		w.aborted = true
		if w.owner.writers[w.reservationKey] == w {
			delete(w.owner.writers, w.reservationKey)
		}
		return nil
	}
	if !w.dataClosed {
		entry, err := w.file.Stat(context.Background())
		if err != nil {
			return mapCompactError(err)
		}
		w.metadata = toStorageMetadata(entry)
		w.metadata.ParentID = strconv.FormatUint(w.targetParent, 10)
		w.metadata.Name = w.targetName
		if err := w.file.CloseLocal(context.Background()); err != nil {
			return mapCompactError(err)
		}
		w.dataClosed = true
	}
	if w.owner != nil { w.owner.directoryCache.InvalidateAll() }
	flags := meta.RenameFlags(0)
	if w.exclusive {
		flags = meta.RenameNoReplace
	}
	if err := w.access.RenameEntryFlags(context.Background(), w.tempParent, w.tempName, w.targetParent, w.targetName, flags); err != nil {
		return mapCompactError(err)
	}
	w.committed = true
	if w.owner != nil { w.owner.directoryCache.InvalidateAll() }
	if w.owner != nil && w.owner.writers[w.reservationKey] == w {
		delete(w.owner.writers, w.reservationKey)
	}
	// Namespace mutations are queued by CompactFS. Make the dentry rename
	// durable before acknowledging Close; otherwise a process crash can roll
	// back a successfully returned replacement to its previous inode.
	if err := w.access.SyncMetadata(context.Background()); err != nil {
		w.publishErr = mapCompactError(err)
	}
	return w.publishErr
}

var (
	_ storage.Filesystem = (*Filesystem)(nil)
	_ storage.Reader     = (*reader)(nil)
	_ storage.Writer     = (*writer)(nil)
	_ storage.Durability  = (*Filesystem)(nil)
)
