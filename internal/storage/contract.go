// Package storage defines the application-facing contract for v-sftp's
// database-resident virtual filesystem. Implementations own all persistence
// and engine-specific semantics; SFTP and FUSE code should depend only on
// these interfaces and domain types.
package storage

import (
	"context"
	"io"
	"os"
	"time"
)

// Metadata is the application-level description of a filesystem node.
// It deliberately contains no SQL rows, database IDs, or engine-specific types.
type Metadata struct {
	ID        string
	ParentID  string
	Name      string
	Directory bool
	Mode      os.FileMode
	UID       uint32
	GID       uint32
	Size      int64
	ModTime   time.Time
	AccessTime time.Time
	ChangeTime time.Time
	Revision  uint64
}

// Entry is one direct child of a directory.
type Entry struct {
	Name     string
	Metadata Metadata
}

// WriteOptions describes filesystem intent, not a database transaction.
// PreserveExisting retains untouched ranges of an existing file;
// Exclusive rejects an existing destination; Append serialises append
// semantics for this writer.
type WriteOptions struct {
	Mode             os.FileMode
	PreserveExisting bool
	Exclusive        bool
	Append           bool
}

// MetadataUpdate contains only attributes explicitly requested by the caller.
type MetadataUpdate struct {
	Mode       *os.FileMode
	UID        *uint32
	GID        *uint32
	Size       *int64
	ModTime    *time.Time
	AccessTime *time.Time
}

// Reader is a stable random-access view of a committed file.
type Reader interface {
	io.ReaderAt
	Metadata() Metadata
	Close() error
}

// Writer represents one logical file update. Implementations may buffer and
// stage data internally, but must not expose an incomplete replacement as the
// committed file.
type Writer interface {
	io.WriterAt
	io.ReaderAt
	Append([]byte) (int, error)
	Truncate(int64) error
	Sync() error
	SetMetadata(MetadataUpdate) error
	SetName(string) error
	Snapshot() (size int64, mode os.FileMode, active bool)
	ReserveExclusive() error
	TransferError(error)
	Abort() error
	// Close commits content and metadata atomically and returns only after the
	// implementation's documented durability boundary has been satisfied.
	Close() error
}

// Filesystem is the complete persistence surface required by the virtual
// filesystem. Implementations are scoped to one account/root. Path cleaning,
// permissions enforcement and protocol error mapping remain application
// responsibilities; storage enforces namespace integrity and concurrency.
type Filesystem interface {
	EnsureRoot(context.Context) error
	Stat(context.Context, string) (Metadata, error)
	Read(context.Context, string) (Reader, error)
	List(context.Context, string) ([]Entry, error)
	Mkdir(context.Context, string, os.FileMode) error
	Remove(context.Context, string, bool) error
	Rename(context.Context, string, string) error
	SetMetadata(context.Context, string, MetadataUpdate) error
	BeginWrite(context.Context, string, WriteOptions) (Writer, error)
	Close() error
}

// Durability documents the minimum guarantees expected from an implementation:
//
//   - A successful Sync makes all bytes accepted before the call durable in
//     recoverable staging, without making the replacement visible.
//   - A successful Writer.Close makes the complete file contents and metadata
//     visible together and durable according to the configured backend's
//     advertised durability policy.
//   - A failed Close must not expose a partial replacement. The previous
//     committed file remains readable unless the operation was a new create.
//   - Abort never publishes the writer's staged content.
//   - A process restart must recover committed data and safely reclaim or
//     retain abandoned staging without mistaking it for a completed file.
//
// Backends must document whether durability means local stable media, a
// replicated quorum, or completion of remote object-store persistence.
type Durability interface {
	DurabilityPolicy() string
}
