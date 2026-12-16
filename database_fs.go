package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/pkg/sftp"
)

// databaseFileSystem stores each user's virtual tree and file payloads in the
// configured SQL database. Paths are always slash-separated and user-scoped.
const databaseFileChunkSize = 32 * 1024

type databaseFileSystem struct {
	db *sql.DB
	dbType string
	userID int

	readChunkOnce sync.Once
	readChunkStmt *sql.Stmt
	readChunkErr error
	writersMu sync.Mutex
	writers map[*dbWriter]struct{}
}

func (fs *databaseFileSystem) registerWriter(w *dbWriter) {
	fs.writersMu.Lock()
	defer fs.writersMu.Unlock()
	if fs.writers == nil { fs.writers = make(map[*dbWriter]struct{}) }
	fs.writers[w] = struct{}{}
}

func (fs *databaseFileSystem) unregisterWriter(w *dbWriter) {
	fs.writersMu.Lock()
	delete(fs.writers, w)
	fs.writersMu.Unlock()
}

// rebindWriters follows namespace moves for every live writer, including
// handles opened below a directory that is renamed while they remain open.
func (fs *databaseFileSystem) rebindWriters(oldName, newName string) {
	fs.writersMu.Lock()
	writers := make([]*dbWriter, 0, len(fs.writers))
	for w := range fs.writers { writers = append(writers, w) }
	fs.writersMu.Unlock()
	for _, w := range writers {
		w.mu.Lock()
		if !w.closed && (w.name == oldName || strings.HasPrefix(w.name, oldName+"/")) {
			w.name = newName + strings.TrimPrefix(w.name, oldName)
		}
		w.mu.Unlock()
	}
}

func (fs *databaseFileSystem) q(query string) string {
	if strings.EqualFold(fs.dbType, "postgres") {
		var b strings.Builder
		n := 1
		for _, r := range query {
			if r == '?' { fmt.Fprintf(&b, "$%d", n); n++ } else { b.WriteRune(r) }
		}
		return b.String()
	}
	return query
}

func (fs *databaseFileSystem) clean(name string) (string, error) {
	if strings.ContainsRune(name, 0) { return "", os.ErrInvalid }
	name = strings.ReplaceAll(name, "\\", "/")
	for _, segment := range strings.Split(name, "/") { if segment == ".." { return "", os.ErrPermission } }
	name = strings.TrimLeft(name, "/")
	clean := path.Clean("/" + name)
	if clean == "/.." || strings.HasPrefix(clean, "/../") { return "", os.ErrPermission }
	if clean == "/" { return "", nil }
	return strings.TrimPrefix(clean, "/"), nil
}

func (fs *databaseFileSystem) ensureRoot() error {
	_, err := fs.db.Exec(fs.q(`INSERT INTO sftp_files (user_id, path, parent_path, is_directory, content, mode, size, mod_time, access_time)
		VALUES (?, '', '', TRUE, NULL, 493, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		ON CONFLICT(user_id, path) DO NOTHING`), fs.userID)
	return err
}

// close releases session-scoped prepared statements. The underlying
// database/sql pool remains owned by UserStore.
func (fs *databaseFileSystem) close() {
	if fs.readChunkStmt != nil {
		_ = fs.readChunkStmt.Close()
	}
}

func (fs *databaseFileSystem) parent(name string) string { p := path.Dir(name); if p == "." { return "" }; return p }
func (fs *databaseFileSystem) mkdir(name string, mode os.FileMode) error {
	name, err := fs.clean(name); if err != nil { return err }
	if name == "" { return fs.ensureRoot() }
	parent := fs.parent(name)
	parentInfo, parentErr := fs.stat(parent); if parentErr != nil || !parentInfo.IsDir() { return os.ErrNotExist }
	if _, err = fs.db.Exec(fs.q(`INSERT INTO sftp_files(user_id,path,parent_path,is_directory,content,mode,size,mod_time,access_time)
		VALUES(?,?,?,TRUE,NULL,?,0,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`), fs.userID, name, parent, int64(mode.Perm())); err != nil { return err }
	return nil
}

type dbReadSnapshot struct {
	reader io.ReaderAt
	rowID int64
	size int64
	mode os.FileMode
	modTime time.Time
	accessTime time.Time
	revision uint64
}

// readSnapshot obtains the file identity and metadata from the same
// UPDATE..RETURNING statement. The row ID prevents a pathname race, but it is
// not a content snapshot: dbBlobReaderAt still reads mutable chunks by file ID.
// A replacement can therefore change bytes observed by an already-open reader.
func (fs *databaseFileSystem) readSnapshot(name string) (*dbReadSnapshot, error) {
	name, err := fs.clean(name)
	if err != nil { return nil, err }
	var rowID, size, mode, revision int64
	var isDirectory bool
	var modTime, accessTime time.Time
	err = fs.db.QueryRow(fs.q("UPDATE sftp_files SET access_time=CURRENT_TIMESTAMP WHERE user_id=? AND path=? RETURNING id,is_directory,size,mode,mod_time,access_time,revision"), fs.userID, name).
		Scan(&rowID, &isDirectory, &size, &mode, &modTime, &accessTime, &revision)
	if errors.Is(err, sql.ErrNoRows) { return nil, os.ErrNotExist }
	if err != nil { return nil, err }
	if isDirectory { return nil, errors.New("is a directory") }
	return &dbReadSnapshot{
		reader: &dbBlobReaderAt{fs:fs, rowID:rowID, size:size},
		rowID:rowID, size:size, mode:os.FileMode(mode), modTime:modTime,
		accessTime:accessTime, revision:uint64(revision),
	}, nil
}

func (fs *databaseFileSystem) read(name string) (io.ReaderAt, error) {
	snapshot, err := fs.readSnapshot(name)
	if err != nil { return nil, err }
	return snapshot.reader, nil
}

// dbBlobReaderAt reads only the independently stored chunks intersecting
// the requested range. Its memory and database I/O are bounded by the range
// plus at most one chunk of alignment overhead.
type dbBlobReaderAt struct {
	fs   *databaseFileSystem
	rowID int64
	size  int64
}

func (r *dbBlobReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, os.ErrInvalid
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.size {
		return 0, io.EOF
	}

	want := int64(len(p))
	if remaining := r.size - off; want > remaining {
		want = remaining
	}
	firstChunk := off / databaseFileChunkSize
	lastChunk := (off + want - 1) / databaseFileChunkSize
	clear(p[:want])

	// The common SFTP read is contained in one 32 KiB chunk. A cached prepared
	// query and RawBytes avoid reparsing SQL and avoid an extra payload copy.
	if firstChunk == lastChunk {
		r.fs.readChunkOnce.Do(func() {
			r.fs.readChunkStmt, r.fs.readChunkErr = r.fs.db.Prepare(r.fs.q(`SELECT content
				FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index=?`))
		})
		if r.fs.readChunkErr != nil {
			return 0, r.fs.readChunkErr
		}
		rows, err := r.fs.readChunkStmt.Query(r.fs.userID, r.rowID, firstChunk)
		if err != nil {
			return 0, err
		}
		if rows.Next() {
			var data sql.RawBytes
			if err := rows.Scan(&data); err != nil {
				rows.Close()
				return 0, err
			}
			start := off - firstChunk*databaseFileChunkSize
			if start < int64(len(data)) {
				copy(p[:want], data[start:])
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, err
		}
		if err := rows.Close(); err != nil {
			return 0, err
		}
	} else {
		rows, err := r.fs.db.Query(r.fs.q(`SELECT chunk_index,content FROM sftp_file_chunks
			WHERE user_id=? AND file_id=? AND chunk_index BETWEEN ? AND ? ORDER BY chunk_index`),
			r.fs.userID, r.rowID, firstChunk, lastChunk)
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var index int64
			var data sql.RawBytes
			if err := rows.Scan(&index, &data); err != nil {
				return 0, err
			}
			chunkStart := index * databaseFileChunkSize
			readStart := off
			if readStart < chunkStart {
				readStart = chunkStart
			}
			readEnd := off + want
			if chunkEnd := chunkStart + int64(len(data)); readEnd > chunkEnd {
				readEnd = chunkEnd
			}
			if readEnd > readStart {
				copy(p[readStart-off:readEnd-off], data[readStart-chunkStart:readEnd-chunkStart])
			}
		}
		if err := rows.Err(); err != nil {
			return 0, err
		}
	}
	if want < int64(len(p)) {
		return int(want), io.EOF
	}
	return int(want), nil
}

type dbWriter struct {
	mu sync.Mutex
	leaseMu sync.Mutex
	leaseErr error
	fs *databaseFileSystem
	name string
	stageID string
	chunks map[int64][]byte
	bufferedBytes int
	size int64
	mode os.FileMode
	modTime *time.Time
	accessTime *time.Time
	baseFileID int64
	baseRevision int64
	baseSize int64
	preserveBase bool
	exclusive bool
	appendOnly bool
	closed bool
	writeBytes int64
	writeAtDuration time.Duration
	flushCount int64
	flushedChunks int64
	flushBeginDuration time.Duration
	flushFenceDuration time.Duration
	flushExecDuration time.Duration
	flushCommitDuration time.Duration
	publishBeginDuration time.Duration
	publishFenceDuration time.Duration
	publishSQLDuration time.Duration
	publishCopyDuration time.Duration
	publishCopyChunks int64
	publishCommitDuration time.Duration
	leaseStop chan struct{}
	leaseDone chan struct{}
}

func databaseLeaseExpiryExpression(dbType string) string {
	seconds := int(databaseWriterLeaseDuration.Seconds())
	if strings.EqualFold(dbType, "postgres") { return fmt.Sprintf("CURRENT_TIMESTAMP + INTERVAL '%d seconds'", seconds) }
	return fmt.Sprintf("strftime('%%Y-%%m-%%d %%H:%%M:%%f','now','+%d seconds')", seconds)
}

func databaseLeaseValidityExpression(dbType string) string {
	if strings.EqualFold(dbType, "postgres") { return "lease_until>CURRENT_TIMESTAMP" }
	return "julianday(lease_until)>julianday('now')"
}

const databaseWriteBufferLimit = 1 << 20

const (
	databaseWriterLeaseDuration = 2 * time.Minute
	databaseWriterLeaseInterval = 30 * time.Second
)

func (w *dbWriter) renewLease() error {
	query := fmt.Sprintf("UPDATE sftp_file_writer_leases SET lease_until=%s WHERE user_id=? AND stage_id=? AND %s", databaseLeaseExpiryExpression(w.fs.dbType), databaseLeaseValidityExpression(w.fs.dbType))
	result, err := w.fs.db.Exec(w.fs.q(query), w.fs.userID, w.stageID)
	if err != nil { return err }
	changed, err := result.RowsAffected()
	if err != nil { return err }
	if changed != 1 { return errors.New("database writer lease was lost or expired") }
	return nil
}

// fenceLeaseTx renews and locks the writer's existing lease in the same
// transaction as a staging mutation or publication. It never recreates a
// missing/expired lease, so a writer paused beyond expiry cannot resurrect
// itself after a reaper has reclaimed its staging data.
func (w *dbWriter) fenceLeaseTx(tx *sql.Tx) error {
	query := fmt.Sprintf("UPDATE sftp_file_writer_leases SET lease_until=%s WHERE user_id=? AND stage_id=? AND %s", databaseLeaseExpiryExpression(w.fs.dbType), databaseLeaseValidityExpression(w.fs.dbType))
	result, err := tx.Exec(w.fs.q(query), w.fs.userID, w.stageID)
	if err != nil { w.recordLeaseFailure(err); return fmt.Errorf("fence database writer lease: %w", err) }
	changed, err := result.RowsAffected()
	if err != nil { w.recordLeaseFailure(err); return fmt.Errorf("verify database writer lease: %w", err) }
	if changed != 1 { err := errors.New("database writer lease is absent or expired"); w.recordLeaseFailure(err); return err }
	return nil
}
// TransferError is invoked by pkg/sftp when the transport fails before the
// client sends a successful CLOSE. Mark the writer terminal so cleanup cannot
// accidentally publish a partial upload.
func (w *dbWriter) TransferError(err error) {
	if err != nil { w.recordLeaseFailure(fmt.Errorf("SFTP transfer interrupted: %w", err)) }
}

func (w *dbWriter) recordLeaseFailure(err error) {
	if err == nil { return }
	w.leaseMu.Lock()
	if w.leaseErr == nil { w.leaseErr = err }
	w.leaseMu.Unlock()
}

func (w *dbWriter) checkLease() error {
	w.leaseMu.Lock()
	defer w.leaseMu.Unlock()
	if w.leaseErr != nil { return fmt.Errorf("database writer lease is no longer valid: %w", w.leaseErr) }
	return nil
}

func (w *dbWriter) startLeaseHeartbeat() {
	w.leaseStop = make(chan struct{})
	w.leaseDone = make(chan struct{})
	go func() {
		defer close(w.leaseDone)
		ticker := time.NewTicker(databaseWriterLeaseInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := w.renewLease(); err != nil { w.recordLeaseFailure(err); return }
			case <-w.leaseStop:
				return
			}
		}
	}()
}

func (w *dbWriter) stopLeaseHeartbeat() {
	if w.leaseStop == nil { return }
	close(w.leaseStop)
	<-w.leaseDone
	w.leaseStop = nil
	w.leaseDone = nil
}

// reserveExclusive atomically reserves a path for an O_EXCL create across
// independent processes. The reservation is attached to the lease, so expiry
// reclamation removes it together with abandoned staging.
func (w *dbWriter) reserveExclusive() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return os.ErrClosed }
	result, err := w.fs.db.Exec(w.fs.q("UPDATE sftp_file_writer_leases SET target_path=? WHERE user_id=? AND stage_id=? AND target_path IS NULL"), w.name, w.fs.userID, w.stageID)
	if err != nil {
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "unique") || strings.Contains(message, "duplicate") { return os.ErrExist }
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil { return err }
	if changed != 1 { return os.ErrExist }
	w.exclusive = true
	return nil
}

// abort discards a writer that has not been handed to a caller. It is used
// when FUSE cannot acquire an O_EXCL reservation.
func (w *dbWriter) abort() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.abortLocked()
}

func (w *dbWriter) abortLocked() error {
	if w.closed { return nil }
	w.stopLeaseHeartbeat()
	tx, err := w.fs.db.Begin()
	if err != nil { return err }
	defer tx.Rollback()
	if _, err := tx.Exec(w.fs.q("DELETE FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?"), w.fs.userID, w.stageID); err != nil { return err }
	if _, err := tx.Exec(w.fs.q("DELETE FROM sftp_file_writer_leases WHERE user_id=? AND stage_id=?"), w.fs.userID, w.stageID); err != nil { return err }
	if err := tx.Commit(); err != nil { return err }
	w.closed = true
	w.fs.unregisterWriter(w)
	return nil
}

func (w *dbWriter) flushStagedLocked() error {
	if err := w.checkLease(); err != nil { return err }
	if len(w.chunks) == 0 { return nil }
	beginStarted := time.Now()
	tx, err := w.fs.db.Begin()
	w.flushBeginDuration += time.Since(beginStarted)
	if err != nil { return err }
	defer tx.Rollback()
	fenceStarted := time.Now()
	if err := w.fenceLeaseTx(tx); err != nil { w.flushFenceDuration += time.Since(fenceStarted); return err }
	w.flushFenceDuration += time.Since(fenceStarted)
	indexes := make([]int64, 0, len(w.chunks))
	for index := range w.chunks { indexes = append(indexes, index) }
	execStarted := time.Now()
	for first := 0; first < len(indexes); first += 128 {
		last := first + 128
		if last > len(indexes) { last = len(indexes) }
		values := make([]string, last-first)
		args := make([]any, 0, (last-first)*4)
		for i := first; i < last; i++ {
			index := indexes[i]
			values[i-first] = "(?,?,?,?)"
			args = append(args, w.fs.userID, w.stageID, index, w.chunks[index])
		}
		query := "INSERT INTO sftp_file_write_staging(user_id,stage_id,chunk_index,content) VALUES " +
			strings.Join(values, ",") +
			" ON CONFLICT(user_id,stage_id,chunk_index) DO UPDATE SET content=excluded.content,updated_at=CURRENT_TIMESTAMP"
		if _, err := tx.Exec(w.fs.q(query), args...); err != nil { w.flushExecDuration += time.Since(execStarted); return err }
	}
	w.flushExecDuration += time.Since(execStarted)
	commitStarted := time.Now()
	if err := tx.Commit(); err != nil { w.flushCommitDuration += time.Since(commitStarted); return err }
	w.flushCommitDuration += time.Since(commitStarted)
	w.flushCount++
	w.flushedChunks += int64(len(indexes))
	w.chunks = make(map[int64][]byte)
	w.bufferedBytes = 0
	return nil
}

// ReadAt exposes the writer's current view: the original file contents
// overlaid with staged chunks. This allows FUSE O_RDWR handles to read their
// own uncommitted writes without publishing them.
func (w *dbWriter) ReadAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return 0, os.ErrClosed }
	if off < 0 { return 0, os.ErrInvalid }
	if len(p) == 0 { return 0, nil }
	if off >= w.size { return 0, io.EOF }

	want := int64(len(p))
	if remaining := w.size - off; want > remaining { want = remaining }
	clear(p[:want])

	if w.preserveBase && w.baseFileID != 0 && off < w.baseSize {
		baseWant := want
		if remaining := w.baseSize - off; baseWant > remaining { baseWant = remaining }
		base := &dbBlobReaderAt{fs:w.fs, rowID:w.baseFileID, size:w.baseSize}
		if _, err := base.ReadAt(p[:baseWant], off); err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
	}

	firstChunk := off / databaseFileChunkSize
	lastChunk := (off + want - 1) / databaseFileChunkSize
	overlay := func(index int64, chunk []byte) {
		chunkStart := index * databaseFileChunkSize
		readStart := off
		if readStart < chunkStart { readStart = chunkStart }
		readEnd := off + want
		if chunkEnd := chunkStart + int64(len(chunk)); readEnd > chunkEnd { readEnd = chunkEnd }
		if readEnd > readStart {
			copy(p[readStart-off:readEnd-off], chunk[readStart-chunkStart:readEnd-chunkStart])
		}
	}

	rows, err := w.fs.db.Query(w.fs.q(`SELECT chunk_index,content FROM sftp_file_write_staging
		WHERE user_id=? AND stage_id=? AND chunk_index BETWEEN ? AND ?`),
		w.fs.userID, w.stageID, firstChunk, lastChunk)
	if err != nil { return 0, err }
	for rows.Next() {
		var index int64
		var chunk []byte
		if err := rows.Scan(&index, &chunk); err != nil { rows.Close(); return 0, err }
		overlay(index, chunk)
	}
	if err := rows.Err(); err != nil { rows.Close(); return 0, err }
	if err := rows.Close(); err != nil { return 0, err }

	// In-memory chunks are newer than any previously flushed staging row.
	for index, chunk := range w.chunks {
		if index >= firstChunk && index <= lastChunk { overlay(index, chunk) }
	}
	if want < int64(len(p)) { return int(want), io.EOF }
	return int(want), nil
}

func (w *dbWriter) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writeAtLocked(p, off)
}

// Append serialises append writes on this open handle. Concurrent append
// handles use optimistic publication and reject stale writers rather than
// overwriting another append.
func (w *dbWriter) Append(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return 0, os.ErrClosed }
	w.appendOnly = true
	return w.writeAtLocked(p, w.size)
}

func (w *dbWriter) writeAtLocked(p []byte, off int64) (int, error) {
	writeStarted := time.Now()
	defer func() { w.writeAtDuration += time.Since(writeStarted) }()
	if w.closed { return 0, os.ErrClosed }
	if err := w.checkLease(); err != nil { return 0, err }
	if off < 0 || off > int64(^uint64(0)>>1)-int64(len(p)) { return 0, os.ErrInvalid }
	if len(p) == 0 { return 0, nil }
	if w.chunks == nil { w.chunks = make(map[int64][]byte) }

	for consumed := 0; consumed < len(p); {
		position := off + int64(consumed)
		chunkIndex := position / databaseFileChunkSize
		chunkOffset := int(position % databaseFileChunkSize)
		count := databaseFileChunkSize - chunkOffset
		if count > len(p)-consumed { count = len(p)-consumed }
		chunk, exists := w.chunks[chunkIndex]
		if !exists {
			chunk = make([]byte, databaseFileChunkSize)
			// A complete chunk overwrite needs no read. Partial writes must
			// preserve bytes staged by earlier random-offset writes.
			if chunkOffset != 0 || count != databaseFileChunkSize {
				var existing []byte
				err := w.fs.db.QueryRow(w.fs.q(`SELECT content FROM sftp_file_write_staging
					WHERE user_id=? AND stage_id=? AND chunk_index=?`), w.fs.userID, w.stageID, chunkIndex).Scan(&existing)
				if err != nil && !errors.Is(err, sql.ErrNoRows) { return 0, err }
				if err == nil {
					copy(chunk, existing)
				} else if w.preserveBase && chunkIndex*databaseFileChunkSize < w.baseSize {
					var base []byte
					baseErr := w.fs.db.QueryRow(w.fs.q(`SELECT content FROM sftp_file_chunks
						WHERE user_id=? AND file_id=? AND chunk_index=?`), w.fs.userID, w.baseFileID, chunkIndex).Scan(&base)
					if baseErr != nil && !errors.Is(baseErr, sql.ErrNoRows) { return 0, baseErr }
					if baseErr == nil { copy(chunk, base) }
				}
			}
			w.chunks[chunkIndex] = chunk
			w.bufferedBytes += len(chunk)
		}
		copy(chunk[chunkOffset:chunkOffset+count], p[consumed:consumed+count])
		consumed += count
		if w.bufferedBytes >= databaseWriteBufferLimit {
			if err := w.flushStagedLocked(); err != nil { return 0, err }
		}
	}
	end := off + int64(len(p))
	if end > w.size { w.size = end }
	w.writeBytes += int64(len(p))
	return len(p), nil
}

// Sync persists buffered chunks to the durable staging table without publishing
// the file. Publication remains an atomic operation performed by Close.
// Snapshot returns the current staged size and mode for FUSE getattr while
// a newly-created inode is not yet published in the namespace.
// SetName rebinds an open writer to the inode's current namespace path.
// FUSE permits renaming an open file; publication must follow the moved inode.
func (w *dbWriter) SetName(name string) error {
	name, err := w.fs.clean(name)
	if err != nil { return err }
	if name == "" { return errors.New("cannot publish root directory") }
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return os.ErrClosed }
	w.name = name
	return nil
}

func (w *dbWriter) SetMetadata(mode *os.FileMode, modTime, accessTime *time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return os.ErrClosed }
	if mode != nil { w.mode = mode.Perm() }
	if modTime != nil { value := *modTime; w.modTime = &value }
	if accessTime != nil { value := *accessTime; w.accessTime = &value }
	return nil
}

func (w *dbWriter) Snapshot() (int64, os.FileMode, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.size, w.mode, !w.closed
}

// TruncateZero converts an active staged update into a replacement of an
// empty file. It discards both inherited base chunks and staged writes.
// Truncate adjusts the staged file length without exposing a partial publication.
// Shrinking a base-backed update materialises and zeroes its final partial chunk
// so a later extension cannot reveal bytes from the old tail.
func (w *dbWriter) Truncate(size int64) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return os.ErrClosed }
	if size < 0 { return os.ErrInvalid }
	if err := w.checkLease(); err != nil { return err }
	if size == w.size { return nil }

	tx, err := w.fs.db.Begin()
	if err != nil { return err }
	defer tx.Rollback()
	if err := w.fenceLeaseTx(tx); err != nil { return err }

	if size < w.size {
		lastChunk := size / databaseFileChunkSize
		remainder := size % databaseFileChunkSize
		var tail []byte
		if remainder != 0 {
			tail = make([]byte, databaseFileChunkSize)
			chunkStart := lastChunk * databaseFileChunkSize
			if w.preserveBase && w.baseFileID != 0 && chunkStart < w.baseSize {
				var base []byte
				err := tx.QueryRow(w.fs.q("SELECT content FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index=?"), w.fs.userID, w.baseFileID, lastChunk).Scan(&base)
				if err != nil && !errors.Is(err, sql.ErrNoRows) { return err }
				copy(tail, base)
			}
			var staged []byte
			err := tx.QueryRow(w.fs.q("SELECT content FROM sftp_file_write_staging WHERE user_id=? AND stage_id=? AND chunk_index=?"), w.fs.userID, w.stageID, lastChunk).Scan(&staged)
			if err != nil && !errors.Is(err, sql.ErrNoRows) { return err }
			if err == nil { copy(tail, staged) }
			if current, ok := w.chunks[lastChunk]; ok { copy(tail, current) }
			clear(tail[remainder:])
		}
		operator := ">="
		boundary := lastChunk
		if remainder != 0 { operator = ">"; boundary = lastChunk }
		if _, err := tx.Exec(w.fs.q("DELETE FROM sftp_file_write_staging WHERE user_id=? AND stage_id=? AND chunk_index "+operator+" ?"), w.fs.userID, w.stageID, boundary); err != nil { return err }
		if err := tx.Commit(); err != nil { return err }

		for index, chunk := range w.chunks {
			if index > lastChunk || (remainder == 0 && index == lastChunk) {
				w.bufferedBytes -= len(chunk)
				delete(w.chunks, index)
			}
		}
		if remainder != 0 {
			if previous, ok := w.chunks[lastChunk]; ok { w.bufferedBytes -= len(previous) }
			w.chunks[lastChunk] = tail
			w.bufferedBytes += len(tail)
		}
		if w.preserveBase && w.baseSize > size { w.baseSize = size }
		w.size = size
		return nil
	}
	if err := tx.Commit(); err != nil { return err }
	w.size = size
	return nil
}

func (w *dbWriter) TruncateZero() error { return w.Truncate(0) }

func (w *dbWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return os.ErrClosed }
	if err := w.checkLease(); err != nil { return err }
	return w.flushStagedLocked()
}

func (w *dbWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed { return nil }
	w.stopLeaseHeartbeat()
	if err := w.checkLease(); err != nil {
		cleanupErr := w.abortLocked()
		if cleanupErr != nil { return fmt.Errorf("%w (staging cleanup failed: %v)", err, cleanupErr) }
		return err
	}
	beginStarted := time.Now()
	tx, err := w.fs.db.Begin()
	w.publishBeginDuration += time.Since(beginStarted)
	if err != nil { return err }
	defer tx.Rollback()
	fenceStarted := time.Now()
	if err := w.fenceLeaseTx(tx); err != nil { w.publishFenceDuration += time.Since(fenceStarted); return fmt.Errorf("refusing publication without a valid writer lease: %w", err) }
	w.publishFenceDuration += time.Since(fenceStarted)
	publishSQLStarted := time.Now()
	parent := w.fs.parent(w.name)
	var parentOK int
	if err = tx.QueryRow(w.fs.q("SELECT 1 FROM sftp_files WHERE user_id=? AND path=? AND is_directory=TRUE"), w.fs.userID, parent).Scan(&parentOK); err != nil {
		return os.ErrNotExist
	}
	var fileID int64
	if w.preserveBase {
		var currentSize, currentRevision int64
		err = tx.QueryRow(w.fs.q("SELECT id,size,revision FROM sftp_files WHERE user_id=? AND path=? AND is_directory=FALSE"), w.fs.userID, w.name).Scan(&fileID, &currentSize, &currentRevision)
		if errors.Is(err, sql.ErrNoRows) { return os.ErrNotExist }
		if err != nil { return err }
		if fileID != w.baseFileID { return os.ErrExist }
		if w.appendOnly && currentSize != w.baseSize { return errors.New("append conflict") }
		if currentRevision != w.baseRevision { return errors.New("concurrent write conflict: base file revision changed") }
		chunkLimit := w.size / databaseFileChunkSize
		if w.size%databaseFileChunkSize != 0 { chunkLimit++ }
		if _, err := tx.Exec(w.fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index>=?"), w.fs.userID, fileID, chunkLimit); err != nil { return err }
		updated, err := tx.Exec(w.fs.q("UPDATE sftp_files SET mode=?,size=?,mod_time=COALESCE(?,CURRENT_TIMESTAMP),access_time=COALESCE(?,access_time),revision=revision+1 WHERE user_id=? AND id=? AND revision=?"),
			int64(w.mode.Perm()), w.size, w.modTime, w.accessTime, w.fs.userID, fileID, w.baseRevision)
		if err != nil { return err }
		changed, err := updated.RowsAffected()
		if err != nil { return err }
		if changed != 1 { return errors.New("concurrent write conflict: file revision changed during publication") }
		copyStarted := time.Now()
		copyResult, copyErr := tx.Exec(w.fs.q(`INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content)
			SELECT user_id,?,chunk_index,content FROM sftp_file_write_staging
			WHERE user_id=? AND stage_id=?
			ON CONFLICT(user_id,file_id,chunk_index) DO UPDATE SET content=excluded.content`), fileID, w.fs.userID, w.stageID)
		w.publishCopyDuration += time.Since(copyStarted)
		if copyErr != nil { return copyErr }
		copiedChunks, copyErr := copyResult.RowsAffected()
		if copyErr != nil { return copyErr }
		w.publishCopyChunks += copiedChunks
	} else {
		insert := `INSERT INTO sftp_files(user_id,path,parent_path,is_directory,content,mode,size,mod_time,access_time)
			VALUES(?,?,?,FALSE,NULL,?,?,COALESCE(?,CURRENT_TIMESTAMP),COALESCE(?,CURRENT_TIMESTAMP))
			ON CONFLICT(user_id,path) DO UPDATE SET parent_path=excluded.parent_path,is_directory=FALSE,content=NULL,mode=excluded.mode,size=excluded.size,mod_time=excluded.mod_time,access_time=excluded.access_time,revision=sftp_files.revision+1
			WHERE sftp_files.is_directory=FALSE
			RETURNING id`
		if w.exclusive {
			insert = `INSERT INTO sftp_files(user_id,path,parent_path,is_directory,content,mode,size,mod_time,access_time)
				VALUES(?,?,?,FALSE,NULL,?,?,COALESCE(?,CURRENT_TIMESTAMP),COALESCE(?,CURRENT_TIMESTAMP))
				ON CONFLICT(user_id,path) DO NOTHING RETURNING id`
		}
		err = tx.QueryRow(w.fs.q(insert), w.fs.userID, w.name, parent, int64(w.mode.Perm()), w.size, w.modTime, w.accessTime).Scan(&fileID)
		if errors.Is(err, sql.ErrNoRows) {
			if w.exclusive { return os.ErrExist }
			return errors.New("cannot replace a directory with a file")
		}
		if err != nil { return err }
		if _, err = tx.Exec(w.fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=?"), w.fs.userID, fileID); err != nil { return err }
		copyStarted := time.Now()
		copyResult, copyErr := tx.Exec(w.fs.q(`INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content)
			SELECT user_id,?,chunk_index,content FROM sftp_file_write_staging
			WHERE user_id=? AND stage_id=?`), fileID, w.fs.userID, w.stageID)
		w.publishCopyDuration += time.Since(copyStarted)
		if copyErr != nil { return copyErr }
		copiedChunks, copyErr := copyResult.RowsAffected()
		if copyErr != nil { return copyErr }
		w.publishCopyChunks += copiedChunks
	}
	// Publish the remaining bounded in-memory chunks in the same transaction.
	finalChunks := len(w.chunks)
	indexes := make([]int64, 0, len(w.chunks))
	for index := range w.chunks { indexes = append(indexes, index) }
	for first := 0; first < len(indexes); first += 128 {
		last := first + 128
		if last > len(indexes) { last = len(indexes) }
		values := make([]string, last-first)
		args := make([]any, 0, (last-first)*4)
		for i := first; i < last; i++ {
			index := indexes[i]
			values[i-first] = "(?,?,?,?)"
			args = append(args, w.fs.userID, fileID, index, w.chunks[index])
		}
		query := "INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content) VALUES " +
			strings.Join(values, ",") +
			" ON CONFLICT(user_id,file_id,chunk_index) DO UPDATE SET content=excluded.content"
		if _, err = tx.Exec(w.fs.q(query), args...); err != nil { return err }
	}
	if _, err = tx.Exec(w.fs.q("DELETE FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?"), w.fs.userID, w.stageID); err != nil { return err }
	if _, err = tx.Exec(w.fs.q("DELETE FROM sftp_file_writer_leases WHERE user_id=? AND stage_id=?"), w.fs.userID, w.stageID); err != nil { return err }
	// Stop SQL-phase accounting before measuring commit latency.
	w.publishSQLDuration += time.Since(publishSQLStarted)
	commitStarted := time.Now()
	if err = tx.Commit(); err != nil { w.publishCommitDuration += time.Since(commitStarted); return err }
	w.publishCommitDuration += time.Since(commitStarted)
	w.chunks = nil
	w.bufferedBytes = 0
	w.closed = true
	w.fs.unregisterWriter(w)
	if os.Getenv("SFTP_DB_WRITE_DIAGNOSTICS") == "1" {
		poolStats := w.fs.db.Stats()
		log.Printf("DB_WRITE_DIAGNOSTICS bytes=%d write_at_ms=%.3f flushes=%d flushed_chunks=%d flush_begin_ms=%.3f flush_fence_ms=%.3f flush_exec_ms=%.3f flush_commit_ms=%.3f publish_begin_ms=%.3f publish_fence_ms=%.3f publish_sql_ms=%.3f publish_copy_ms=%.3f publish_copy_chunks=%d publish_commit_ms=%.3f final_chunks=%d pool_open=%d pool_in_use=%d pool_idle=%d pool_max_open=%d pool_wait_count=%d pool_wait_duration_ms=%.3f",
			w.writeBytes, float64(w.writeAtDuration)/float64(time.Millisecond), w.flushCount, w.flushedChunks,
			float64(w.flushBeginDuration)/float64(time.Millisecond), float64(w.flushFenceDuration)/float64(time.Millisecond),
			float64(w.flushExecDuration)/float64(time.Millisecond), float64(w.flushCommitDuration)/float64(time.Millisecond),
			float64(w.publishBeginDuration)/float64(time.Millisecond), float64(w.publishFenceDuration)/float64(time.Millisecond),
			float64(w.publishSQLDuration)/float64(time.Millisecond), float64(w.publishCopyDuration)/float64(time.Millisecond), w.publishCopyChunks, float64(w.publishCommitDuration)/float64(time.Millisecond), finalChunks,
			poolStats.OpenConnections, poolStats.InUse, poolStats.Idle, poolStats.MaxOpenConnections, poolStats.WaitCount,
			float64(poolStats.WaitDuration)/float64(time.Millisecond))
	}
	return nil
}
func (fs *databaseFileSystem) write(name string) (io.WriterAt, error) {
	return fs.writeMode(name, 0644)
}

func (fs *databaseFileSystem) newWriter(name string, mode os.FileMode, baseFileID int64, baseRevision int64, baseSize int64, preserveBase bool) (*dbWriter, error) {
	stageToken := make([]byte, 16)
	if _, err := rand.Read(stageToken); err != nil { return nil, err }
	writer := &dbWriter{fs:fs, name:name, stageID:hex.EncodeToString(stageToken), chunks:make(map[int64][]byte),
		mode:mode.Perm(), size:baseSize, baseFileID:baseFileID, baseRevision:baseRevision, baseSize:baseSize, preserveBase:preserveBase}
	leaseInsert := fmt.Sprintf("INSERT INTO sftp_file_writer_leases(user_id,stage_id,lease_until) VALUES(?,?,%s)", databaseLeaseExpiryExpression(fs.dbType))
	_, err := fs.db.Exec(fs.q(leaseInsert), fs.userID, writer.stageID)
	if err != nil { return nil, err }
	fs.registerWriter(writer)
	writer.startLeaseHeartbeat()
	return writer, nil
}

func (fs *databaseFileSystem) writeMode(name string, mode os.FileMode) (*dbWriter, error) {
	name, err := fs.clean(name); if err != nil { return nil, err }
	if name == "" { return nil, errors.New("cannot write root directory") }
	var isDirectory bool
	err = fs.db.QueryRow(fs.q("SELECT is_directory FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, name).Scan(&isDirectory)
	if err == nil && isDirectory { return nil, errors.New("is a directory") }
	if err != nil && !errors.Is(err, sql.ErrNoRows) { return nil, err }
	parent := fs.parent(name)
	parentInfo, parentErr := fs.stat(parent); if parentErr != nil || !parentInfo.IsDir() { return nil, os.ErrNotExist }
	return fs.newWriter(name, mode, 0, 0, 0, false)
}

// writeExistingMode opens an existing regular file for a non-truncating
// update. Unmodified chunks remain in place; staged chunks atomically overlay
// them at publication, so memory use remains bounded by the write buffer.
func (fs *databaseFileSystem) writeExistingMode(name string) (*dbWriter, error) {
	name, err := fs.clean(name); if err != nil { return nil, err }
	if name == "" { return nil, errors.New("cannot write root directory") }
	var fileID, revision, size, mode int64
	var isDirectory bool
	err = fs.db.QueryRow(fs.q("SELECT id,is_directory,size,mode,revision FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, name).
		Scan(&fileID, &isDirectory, &size, &mode, &revision)
	if errors.Is(err, sql.ErrNoRows) { return nil, os.ErrNotExist }
	if err != nil { return nil, err }
	if isDirectory { return nil, errors.New("is a directory") }
	return fs.newWriter(name, os.FileMode(mode), fileID, revision, size, true)
}

func (fs *databaseFileSystem) list(name string) ([]os.FileInfo, error) {
	name, err := fs.clean(name)
	if err != nil {
		return nil, err
	}
	// Fetch the directory metadata and its direct children in one query.
	// The path unique index serves the directory lookup; the parent-path
	// index serves the child lookup. No file payloads are selected.
	rows, err := fs.db.Query(fs.q(`SELECT path,is_directory,mode,size,mod_time
		FROM sftp_files WHERE user_id=? AND (path=? OR parent_path=?)`),
		fs.userID, name, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	foundDirectory := false
	isDirectory := false
	var out []os.FileInfo
	for rows.Next() {
		var p string
		var dir bool
		var mode, size int64
		var mod time.Time
		if err := rows.Scan(&p, &dir, &mode, &size, &mod); err != nil {
			return nil, err
		}
		if p == name {
			foundDirectory = true
			isDirectory = dir
			continue
		}
		fileMode := os.FileMode(mode)
		if dir {
			fileMode |= os.ModeDir
		}
		out = append(out, dbFileInfo{name: path.Base(p), size: size, mode: fileMode, mod: mod})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !foundDirectory {
		return nil, os.ErrNotExist
	}
	if !isDirectory {
		return nil, errors.New("not a directory")
	}
	return out, nil
}

func (fs *databaseFileSystem) remove(name string, directory bool) error {
	name, err := fs.clean(name); if err != nil { return err }; if name == "" { return os.ErrPermission }
	var isDirectory bool
	err = fs.db.QueryRow(fs.q("SELECT is_directory FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, name).Scan(&isDirectory)
	if errors.Is(err, sql.ErrNoRows) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	if directory && !isDirectory { return errors.New("not a directory") }
	if !directory && isDirectory { return errors.New("is a directory") }
	if directory {
		var child int
		err = fs.db.QueryRow(fs.q("SELECT 1 FROM sftp_files WHERE user_id=? AND parent_path=? LIMIT 1"), fs.userID, name).Scan(&child)
		if err == nil {
			return errors.New("directory not empty")
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	tx, err := fs.db.Begin()
	if err != nil { return err }
	defer tx.Rollback()
	var fileID int64
	if err := tx.QueryRow(fs.q("SELECT id FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, name).Scan(&fileID); err != nil {
		return err
	}
	if _, err := tx.Exec(fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=?"), fs.userID, fileID); err != nil {
		return err
	}
	if _, err := tx.Exec(fs.q("DELETE FROM sftp_files WHERE user_id=? AND id=?"), fs.userID, fileID); err != nil {
		return err
	}
	return tx.Commit()
}

func (fs *databaseFileSystem) rename(oldName, newName string) error {
	oldName, err := fs.clean(oldName); if err != nil { return err }
	newName, err = fs.clean(newName); if err != nil { return err }
	if oldName == "" || newName == "" || strings.HasPrefix(newName, oldName+"/") { return os.ErrInvalid }
	if _, err = fs.stat(oldName); err != nil { return err }
	if _, err = fs.stat(newName); err == nil { return os.ErrExist } else if !errors.Is(err, os.ErrNotExist) { return err }
	parent := fs.parent(newName)
	parentInfo, parentErr := fs.stat(parent)
	if parentErr != nil || !parentInfo.IsDir() { return os.ErrNotExist }
	tx, err := fs.db.Begin(); if err != nil { return err }; defer tx.Rollback()
	// Moving a subtree changes only path metadata. A single set-based UPDATE
	// avoids reading or rewriting any file BLOB and avoids one SQL round trip
	// per descendant. SQL substr is character-indexed, so use rune count.
	prefixLength := utf8.RuneCountInString(oldName) + 1
	result, err := tx.Exec(fs.q(`UPDATE sftp_files
		SET path=? || substr(path, ?),
		    parent_path=CASE WHEN path=? THEN ? ELSE ? || substr(parent_path, ?) END
		WHERE user_id=? AND (path=? OR substr(path,1,?)=?)`),
		newName, prefixLength, oldName, fs.parent(newName), newName, prefixLength,
		fs.userID, oldName, prefixLength, oldName+"/")
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated == 0 {
		return os.ErrNotExist
	}

	return tx.Commit()
}

// renameReplace implements POSIX-style rename replacement for FUSE. The
// destination is removed and the source subtree is rebound in one transaction;
// file payload chunks belonging to the source are never copied.
func (fs *databaseFileSystem) renameReplace(oldName, newName string) error {
	oldName, err := fs.clean(oldName)
	if err != nil { return err }
	newName, err = fs.clean(newName)
	if err != nil { return err }
	if oldName == "" || newName == "" || strings.HasPrefix(newName, oldName+"/") { return os.ErrInvalid }
	if oldName == newName { return nil }
	tx, err := fs.db.Begin()
	if err != nil { return err }
	defer tx.Rollback()

	var sourceID int64
	var sourceDir bool
	if err := tx.QueryRow(fs.q("SELECT id,is_directory FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, oldName).Scan(&sourceID, &sourceDir); err != nil {
		if errors.Is(err, sql.ErrNoRows) { return os.ErrNotExist }
		return err
	}
	parent := fs.parent(newName)
	var parentIsDir bool
	if err := tx.QueryRow(fs.q("SELECT is_directory FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, parent).Scan(&parentIsDir); err != nil || !parentIsDir { return os.ErrNotExist }

	var destinationID int64
	var destinationDir bool
	destErr := tx.QueryRow(fs.q("SELECT id,is_directory FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, newName).Scan(&destinationID, &destinationDir)
	if destErr != nil && !errors.Is(destErr, sql.ErrNoRows) { return destErr }
	if destErr == nil {
		if sourceDir && !destinationDir { return errors.New("not a directory") }
		if !sourceDir && destinationDir { return errors.New("is a directory") }
		if destinationDir {
			var child int
			err := tx.QueryRow(fs.q("SELECT 1 FROM sftp_files WHERE user_id=? AND parent_path=? LIMIT 1"), fs.userID, newName).Scan(&child)
			if err == nil { return errors.New("directory not empty") }
			if !errors.Is(err, sql.ErrNoRows) { return err }
		} else {
			if _, err := tx.Exec(fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=?"), fs.userID, destinationID); err != nil { return err }
		}
		if _, err := tx.Exec(fs.q("DELETE FROM sftp_files WHERE user_id=? AND id=?"), fs.userID, destinationID); err != nil { return err }
	}

	prefixLength := utf8.RuneCountInString(oldName) + 1
	result, err := tx.Exec(fs.q(`UPDATE sftp_files
		SET path=? || substr(path, ?),
		    parent_path=CASE WHEN path=? THEN ? ELSE ? || substr(parent_path, ?) END
		WHERE user_id=? AND (path=? OR substr(path,1,?)=?)`),
		newName, prefixLength, oldName, parent, newName, prefixLength,
		fs.userID, oldName, prefixLength, oldName+"/")
	if err != nil { return err }
	updated, err := result.RowsAffected()
	if err != nil { return err }
	if updated == 0 { return os.ErrNotExist }
	return tx.Commit()
}

func (fs *databaseFileSystem) stat(name string) (os.FileInfo, error) {
	name, err := fs.clean(name)
	if err != nil {
		return nil, err
	}

	var filePath string
	var isDirectory bool
	var mode, size int64
	var modTime time.Time
	err = fs.db.QueryRow(fs.q("SELECT path,is_directory,mode,size,mod_time FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, name).
		Scan(&filePath, &isDirectory, &mode, &size, &modTime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}

	fileMode := os.FileMode(mode)
	if isDirectory {
		fileMode |= os.ModeDir
		size = 0
	}
	return dbFileInfo{name: path.Base(filePath), size: size, mode: fileMode, mod: modTime}, nil
}
// setattr applies FUSE metadata changes in one transaction. Unlike the SFTP
// FileStat contract, the pointer fields distinguish an omitted size from an
// explicit zero-length truncate.
func (fs *databaseFileSystem) setattr(name string, mode *os.FileMode, size *int64, modTime, accessTime *time.Time) error {
	name, err := fs.clean(name)
	if err != nil { return err }
	tx, err := fs.db.Begin()
	if err != nil { return err }
	defer tx.Rollback()

	var fileID, storedMode, storedSize int64
	var isDirectory bool
	var storedModTime, storedAccessTime time.Time
	err = tx.QueryRow(fs.q("SELECT id,is_directory,mode,size,mod_time,access_time FROM sftp_files WHERE user_id=? AND path=?"),
		fs.userID, name).Scan(&fileID, &isDirectory, &storedMode, &storedSize, &storedModTime, &storedAccessTime)
	if errors.Is(err, sql.ErrNoRows) { return os.ErrNotExist }
	if err != nil { return err }
	if size != nil && isDirectory { return errors.New("is a directory") }
	if size != nil && *size < 0 { return os.ErrInvalid }

	if mode != nil { storedMode = int64(mode.Perm()) }
	if modTime != nil { storedModTime = *modTime } else if size != nil { storedModTime = time.Now() }
	if accessTime != nil { storedAccessTime = *accessTime }
	if size != nil {
		storedSize = *size
		lastChunk := storedSize / databaseFileChunkSize
		lastRemainder := storedSize % databaseFileChunkSize
		if lastRemainder == 0 {
			if _, err := tx.Exec(fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index>=?"),
				fs.userID, fileID, lastChunk); err != nil { return err }
		} else {
			if _, err := tx.Exec(fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index>?"),
				fs.userID, fileID, lastChunk); err != nil { return err }
			var tail []byte
			tailErr := tx.QueryRow(fs.q("SELECT content FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index=?"),
				fs.userID, fileID, lastChunk).Scan(&tail)
			if tailErr != nil && !errors.Is(tailErr, sql.ErrNoRows) { return tailErr }
			if len(tail) > int(lastRemainder) {
				if _, err := tx.Exec(fs.q("UPDATE sftp_file_chunks SET content=? WHERE user_id=? AND file_id=? AND chunk_index=?"),
					tail[:int(lastRemainder)], fs.userID, fileID, lastChunk); err != nil { return err }
			}
		}
	}
	if _, err := tx.Exec(fs.q("UPDATE sftp_files SET mode=?,size=?,mod_time=?,access_time=?,content=NULL,revision=revision+1 WHERE user_id=? AND id=?"),
		storedMode, storedSize, storedModTime, storedAccessTime, fs.userID, fileID); err != nil { return err }
	return tx.Commit()
}

func (fs *databaseFileSystem) setstat(name string, attrs *sftp.FileStat, attrFlags sftp.FileAttrFlags) error {
	if attrs == nil {
		return nil
	}
	name, err := fs.clean(name)
	if err != nil {
		return err
	}
	var isDirectory bool
	var mode, size int64
	var modTime, accessTime time.Time
	err = fs.db.QueryRow(fs.q("SELECT is_directory,mode,size,mod_time,access_time FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, name).
		Scan(&isDirectory, &mode, &size, &modTime, &accessTime)
	if errors.Is(err, sql.ErrNoRows) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	if attrFlags.Permissions { mode = int64(attrs.Mode & 0777) }
	if attrFlags.Acmodtime { modTime = time.Unix(int64(attrs.Mtime), 0); accessTime = time.Unix(int64(attrs.Atime), 0) }
	if attrFlags.Size && attrs.Size > uint64(1<<63-1) { return os.ErrInvalid }

	if isDirectory || !attrFlags.Size || int64(attrs.Size) == size {
		_, err = fs.db.Exec(fs.q("UPDATE sftp_files SET mode=?,mod_time=?,access_time=?,revision=revision+1 WHERE user_id=? AND path=?"),
			mode, modTime, accessTime, fs.userID, name)
		return err
	}

	// Resize chunk rows without reassembling the complete payload. Truncation
	// removes chunks beyond EOF and trims the final partial chunk; extension
	// leaves absent ranges as zero-filled bytes when read.
	tx, err := fs.db.Begin()
	if err != nil { return err }
	defer tx.Rollback()
	var fileID int64
	if err := tx.QueryRow(fs.q("SELECT id FROM sftp_files WHERE user_id=? AND path=?"), fs.userID, name).Scan(&fileID); err != nil {
		return err
	}
	targetSize := int64(attrs.Size)
	lastChunk := targetSize / databaseFileChunkSize
	lastRemainder := targetSize % databaseFileChunkSize
	if lastRemainder == 0 {
		if _, err := tx.Exec(fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index>=?"), fs.userID, fileID, lastChunk); err != nil { return err }
	} else {
		if _, err := tx.Exec(fs.q("DELETE FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index>?"), fs.userID, fileID, lastChunk); err != nil { return err }
		var tail []byte
		queryErr := tx.QueryRow(fs.q("SELECT content FROM sftp_file_chunks WHERE user_id=? AND file_id=? AND chunk_index=?"), fs.userID, fileID, lastChunk).Scan(&tail)
		if queryErr != nil && !errors.Is(queryErr, sql.ErrNoRows) { return queryErr }
		if len(tail) > int(lastRemainder) {
			tail = tail[:int(lastRemainder)]
			if _, err := tx.Exec(fs.q("UPDATE sftp_file_chunks SET content=? WHERE user_id=? AND file_id=? AND chunk_index=?"), tail, fs.userID, fileID, lastChunk); err != nil { return err }
		}
	}
	_, err = tx.Exec(fs.q("UPDATE sftp_files SET mode=?,content=NULL,size=?,mod_time=?,access_time=?,revision=revision+1 WHERE user_id=? AND id=?"),
		mode, targetSize, modTime, accessTime, fs.userID, fileID)
	if err != nil { return err }
	return tx.Commit()
}
type dbFileInfo struct { name string; size int64; mode os.FileMode; mod time.Time }
func (i dbFileInfo) Name() string { return i.name }
func (i dbFileInfo) Size() int64 { return i.size }
func (i dbFileInfo) Mode() os.FileMode { return i.mode }
func (i dbFileInfo) ModTime() time.Time { return i.mod }
func (i dbFileInfo) IsDir() bool { return i.mode.IsDir() }
func (i dbFileInfo) Sys() any { return nil }


type databaseSQLExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// insertDatabaseFileChunks batches chunk rows to avoid one database round trip
// per SFTP-sized block, particularly important for PostgreSQL deployments.
func insertDatabaseFileChunks(exec databaseSQLExecer, fs *databaseFileSystem, fileID int64, data []byte) error {
	const maxChunksPerBatch = 128 // 512 bind parameters; safely below PostgreSQL's limit.
	for first := 0; first < len(data); first += maxChunksPerBatch*databaseFileChunkSize {
		last := first + maxChunksPerBatch*databaseFileChunkSize
		if last > len(data) { last = len(data) }
		count := (last-first+databaseFileChunkSize-1)/databaseFileChunkSize
		values := make([]string, count)
		args := make([]any, 0, count*4)
		for i, offset := 0, first; offset < last; i, offset = i+1, offset+databaseFileChunkSize {
			end := offset+databaseFileChunkSize
			if end > last { end = last }
			values[i] = "(?,?,?,?)"
			args = append(args, fs.userID, fileID, int64(offset/databaseFileChunkSize), data[offset:end])
		}
		query := "INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content) VALUES "+strings.Join(values,",")
		if _, err := exec.Exec(fs.q(query), args...); err != nil { return err }
	}
	return nil
}
