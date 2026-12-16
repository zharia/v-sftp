package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strconv"

	"codelabs.co.zm/v-sftp/internal/storage"
)

// sqlFilesystemAdapter isolates the existing SQL filesystem from application
// callers. The adapter remains provisional until reader snapshots, stable
// identities and cancellation are implemented by the SQL backend itself.
type sqlFilesystemAdapter struct {
	backend *databaseFileSystem
}

var _ storage.Filesystem = (*sqlFilesystemAdapter)(nil)
var _ storage.Durability = (*sqlFilesystemAdapter)(nil)

type sqlStorageReader struct {
	reader io.ReaderAt
	meta   storage.Metadata
}

func (r *sqlStorageReader) ReadAt(p []byte, off int64) (int, error) { return r.reader.ReadAt(p, off) }
func (r *sqlStorageReader) Metadata() storage.Metadata             { return r.meta }
// Close is intentionally a no-op: dbBlobReaderAt is a lazy value and holds
// no open rows, transactions or pooled connections between ReadAt calls.
func (r *sqlStorageReader) Close() error { return nil }

type sqlStorageWriter struct{ writer *dbWriter }

var _ storage.Writer = (*sqlStorageWriter)(nil)

func (w *sqlStorageWriter) WriteAt(p []byte, off int64) (int, error) { return w.writer.WriteAt(p, off) }
func (w *sqlStorageWriter) ReadAt(p []byte, off int64) (int, error)  { return w.writer.ReadAt(p, off) }
func (w *sqlStorageWriter) Append(p []byte) (int, error)              { return w.writer.Append(p) }
func (w *sqlStorageWriter) Truncate(size int64) error                { return w.writer.Truncate(size) }
func (w *sqlStorageWriter) Sync() error                              { return w.writer.Sync() }
func (w *sqlStorageWriter) Abort() error                             { return w.writer.abort() }
func (w *sqlStorageWriter) Close() error                             { return w.writer.Close() }
func (w *sqlStorageWriter) SetMetadata(update storage.MetadataUpdate) error {
	if update.UID != nil || update.GID != nil {
		return errors.New("SQL filesystem does not support ownership changes")
	}
	if update.Size != nil {
		if err := w.writer.Truncate(*update.Size); err != nil { return err }
	}
	return w.writer.SetMetadata(update.Mode, update.ModTime, update.AccessTime)
}
func (w *sqlStorageWriter) State() storage.WriterState {
	size, mode, active := w.writer.Snapshot()
	return storage.WriterState{Metadata: storage.Metadata{Size:size, Mode:mode}, Active:active}
}

func metadataFromFileInfo(name string, info os.FileInfo) storage.Metadata {
	parent := path.Dir(name)
	if parent == "." { parent = "" }
	return storage.Metadata{
		ID: name, ParentID: parent, Name: path.Base(name),
		Directory: info.IsDir(), Mode: info.Mode(), Size: info.Size(),
		ModTime: info.ModTime(),
	}
}

func (a *sqlFilesystemAdapter) EnsureRoot(ctx context.Context) error {
	if err := ctx.Err(); err != nil { return err }
	return a.backend.ensureRoot()
}
func (a *sqlFilesystemAdapter) Stat(ctx context.Context, name string) (storage.Metadata, error) {
	if err := ctx.Err(); err != nil { return storage.Metadata{}, err }
	info, err := a.backend.stat(name)
	if err != nil { return storage.Metadata{}, err }
	return metadataFromFileInfo(name, info), nil
}
func (a *sqlFilesystemAdapter) Read(ctx context.Context, name string) (storage.Reader, error) {
	if err := ctx.Err(); err != nil { return nil, err }
	snapshot, err := a.backend.readSnapshot(name)
	if err != nil { return nil, err }
	clean, err := a.backend.clean(name)
	if err != nil { return nil, err }
	meta := storage.Metadata{
		ID: strconv.FormatInt(snapshot.rowID, 10),
		Name: path.Base(clean),
		Mode: snapshot.mode,
		Size: snapshot.size,
		ModTime: snapshot.modTime,
		AccessTime: snapshot.accessTime,
		Revision: snapshot.revision,
	}
	if clean == "" { meta.Name = "" }
	return &sqlStorageReader{reader:snapshot.reader, meta:meta}, nil
}
func (a *sqlFilesystemAdapter) List(ctx context.Context, name string) ([]storage.Entry, error) {
	if err := ctx.Err(); err != nil { return nil, err }
	infos, err := a.backend.list(name)
	if err != nil { return nil, err }
	entries := make([]storage.Entry, 0, len(infos))
	for _, info := range infos {
		child := path.Join(name, info.Name())
		if name == "" { child = info.Name() }
		entries = append(entries, storage.Entry{Name:info.Name(), Metadata:metadataFromFileInfo(child, info)})
	}
	return entries, nil
}
func (a *sqlFilesystemAdapter) Mkdir(ctx context.Context, name string, mode os.FileMode) error {
	if err := ctx.Err(); err != nil { return err }
	return a.backend.mkdir(name, mode)
}
func (a *sqlFilesystemAdapter) Remove(ctx context.Context, name string, directory bool) error {
	if err := ctx.Err(); err != nil { return err }
	return a.backend.remove(name, directory)
}
func (a *sqlFilesystemAdapter) Rename(ctx context.Context, oldName, newName string) error {
	if err := ctx.Err(); err != nil { return err }
	if err := a.backend.rename(oldName, newName); err != nil { return err }
	oldClean, err := a.backend.clean(oldName)
	if err != nil { return err }
	newClean, err := a.backend.clean(newName)
	if err != nil { return err }
	a.backend.rebindWriters(oldClean, newClean)
	return nil
}
func (a *sqlFilesystemAdapter) SetMetadata(ctx context.Context, name string, update storage.MetadataUpdate) error {
	if err := ctx.Err(); err != nil { return err }
	if update.UID != nil || update.GID != nil {
		return errors.New("SQL filesystem does not support ownership changes")
	}
	return a.backend.setattr(name, update.Mode, update.Size, update.ModTime, update.AccessTime)
}
func (a *sqlFilesystemAdapter) BeginWrite(ctx context.Context, name string, options storage.WriteOptions) (storage.Writer, error) {
	if err := ctx.Err(); err != nil { return nil, err }
	var writer *dbWriter
	var err error
	if options.PreserveExisting {
		writer, err = a.backend.writeExistingMode(name)
		if errors.Is(err, os.ErrNotExist) { writer, err = a.backend.writeMode(name, options.Mode) }
	} else {
		writer, err = a.backend.writeMode(name, options.Mode)
	}
	if err != nil { return nil, err }
	if options.Append { writer.appendOnly = true }
	if options.Exclusive {
		if err := writer.reserveExclusive(); err != nil {
			_ = writer.abort()
			return nil, err
		}
	}
	return &sqlStorageWriter{writer:writer}, nil
}
func (a *sqlFilesystemAdapter) Close() error {
	a.backend.close()
	return nil
}
func (a *sqlFilesystemAdapter) DurabilityPolicy() string {
	return "SQL transaction commit; effective durability is determined by the configured SQLite journal/synchronous settings or PostgreSQL commit policy"
}
