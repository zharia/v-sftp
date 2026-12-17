// Package storage defines the application-facing contract for v-sftp's
// database-resident virtual filesystem. Implementations own persistence and
// engine-specific semantics; protocol and mount adapters depend on these
// domain types rather than SQL rows or database-specific handles.
package storage

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
)

var ErrUnsupportedMetadata = errors.New("filesystem metadata attribute is unsupported")

// Metadata describes a filesystem node. ID and ParentID are opaque, stable
// identities within the account-scoped filesystem; they are not paths.
type Metadata struct {
	ID         string
	ParentID   string
	Name       string
	Directory  bool
	Mode       os.FileMode
	UID        uint32
	GID        uint32
	Size       int64
	ModTime    time.Time
	AccessTime time.Time
	ChangeTime time.Time
	Revision   uint64
}

// Entry is one direct child of a directory.
type Entry struct {
	Name     string
	Metadata Metadata
}

// WriteOptions expresses filesystem intent. Exclusive is an atomic namespace
// reservation, not a check-then-create performed by the caller. RequireExisting
// rejects a missing path, allowing protocol adapters to avoid a racy Stat preflight.
type WriteOptions struct {
	Mode             os.FileMode
	PreserveExisting bool
	Exclusive        bool
	RequireExisting  bool
	Append           bool
}

// MetadataUpdate contains only attributes explicitly requested by the caller.
// A backend must reject attributes it cannot persist; silently ignoring them
// would make SFTP/FUSE report false success.
type MetadataUpdate struct {
	Mode       *os.FileMode
	UID        *uint32
	GID        *uint32
	Size       *int64
	ModTime    *time.Time
	AccessTime *time.Time
}

// Reader is a stable random-access view of one committed file. Metadata and
// bytes must describe the same committed revision.
type Reader interface {
	io.ReaderAt
	Metadata() Metadata
	Close() error
}

// WriterState describes the current uncommitted view of an open writer.
type WriterState struct {
	Metadata Metadata
	Active   bool
}

// Writer represents one logical file update. Implementations may buffer and
// stage data internally, but must not expose an incomplete replacement as the
// committed file. Close is the commit boundary; Abort never publishes.
type Writer interface {
	io.WriterAt
	io.ReaderAt
	Append([]byte) (int, error)
	Truncate(int64) error
	Sync() error
	SetMetadata(MetadataUpdate) error
	State() WriterState
	Abort() error
	Close() error
}

// Filesystem is the persistence surface required by the virtual filesystem.
// It is scoped to one account/root. Path cleaning, protocol error mapping and
// permission policy remain application responsibilities; namespace integrity,
// exclusive creation and concurrent-writer rules belong to the backend.
type Filesystem interface {
	EnsureRoot(context.Context) error
	Recover(context.Context) error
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

// Durability describes the configured backend guarantee. Sync must make all
// accepted bytes durable in recoverable staging without publishing the new
// file. Writer.Close must atomically publish complete content and metadata and
// satisfy the backend's configured durability policy. A failed Close must not
// expose a partial replacement. Backends must state the exact durability boundary they provide, including
// whether a successful commit has reached stable local media.
type Durability interface {
	DurabilityPolicy() string
}
