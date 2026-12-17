package compactfs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/lfhy/compactfs/codec"
	"github.com/lfhy/compactfs/fs/backend"
	rawwriter "github.com/lfhy/compactfs/fs/cache/writer"
	"github.com/lfhy/compactfs/fs/chunk"
	"github.com/lfhy/compactfs/fs/core"
	"github.com/lfhy/compactfs/fs/meta"
	"github.com/lfhy/compactfs/fs/option"
)

const (
	RootInode      uint64 = 1
	ChunkSize             = 4 << 20
	defaultWorkers        = 4
	defaultWriteQueue     = 32
)

// Config describes one isolated CompactFS account volume. BaseDir is shared
// by the application; AccountID is hashed before it is used in paths or cache
// ownership metadata.
type Config struct {
	BaseDir       string
	AccountID     string
	RawCacheBytes int64
	Workers       int
	WriteQueue    int
}

// Engine owns one CompactFS core and its externally-created raw writeback
// store. The metadata database and local object directory are account-scoped.
type Engine struct {
	mu      sync.Mutex
	root    string
	core    *core.FileSystem
	chunks  *chunk.Store
	raw     *rawwriter.Store
	closed  bool
	closeErr error
}

// Open creates or reopens an account-isolated local CompactFS volume. core.New
// validates persisted chunk references and performs raw-cache Recover before
// returning, so a successful Open is the point at which requests may be served.
func Open(config Config) (*Engine, error) {
	if config.BaseDir == "" || config.AccountID == "" || config.RawCacheBytes <= 0 {
		return nil, errors.New("base directory, account ID and positive raw-cache capacity are required")
	}
	if config.Workers < 0 || config.WriteQueue < 0 {
		return nil, errors.New("worker and write-queue values cannot be negative")
	}
	base, err := filepath.Abs(config.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve CompactFS base directory: %w", err)
	}
	digest := sha256.Sum256([]byte(config.AccountID))
	accountRoot := filepath.Join(base, hex.EncodeToString(digest[:]))
	if err := os.MkdirAll(accountRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create account storage root: %w", err)
	}
	if err := os.Chmod(accountRoot, 0o700); err != nil {
		return nil, fmt.Errorf("secure account storage root: %w", err)
	}

	objects, err := backend.NewLocal(filepath.Join(accountRoot, "objects"))
	if err != nil {
		return nil, fmt.Errorf("open CompactFS local backend: %w", err)
	}
	owner := "v-sftp-account:" + hex.EncodeToString(digest[:])
	raw, err := rawwriter.Open(filepath.Join(accountRoot, "raw-writeback"), config.RawCacheBytes, owner)
	if err != nil {
		return nil, fmt.Errorf("open CompactFS raw writeback: %w", err)
	}
	cleanupRaw := true
	defer func() {
		if cleanupRaw {
			_ = raw.Close()
		}
	}()

	workers := config.Workers
	if workers == 0 {
		workers = defaultWorkers
	}
	queue := config.WriteQueue
	if queue == 0 {
		queue = defaultWriteQueue
	}
	chunks := &chunk.Store{Backend: objects, Codec: codec.Raw{}}
	storage, err := core.New(core.Config{Chunks: chunks},
		option.WithMetadata(meta.Options{
			Path:       filepath.Join(accountRoot, "metadata.db"),
			Engine:     meta.EngineBolt,
			SyncPolicy: meta.SyncAlways,
		}),
		option.WithChunkSize(ChunkSize),
		option.WithChunking(chunk.ChunkingOptions{Mode: chunk.Fixed}),
		option.WithStaging(raw),
		option.WithRead(core.ReadConfig{}),
		option.WithWorkers(workers),
		option.WithWriteQueue(queue),
		option.WithSyncBackend(false),
		option.WithoutHistory(),
	)
	if err != nil {
		return nil, fmt.Errorf("open CompactFS core (including writeback recovery): %w", err)
	}
	cleanupRaw = false
	return &Engine{root: accountRoot, core: storage, chunks: chunks, raw: raw}, nil
}

// Access returns the protocol-neutral CompactFS namespace API. It is intended
// for the adapter spike; it does not expose a FUSE or Afero filesystem.
func (e *Engine) Access() core.Access {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	return e.core
}

// Root returns the account's private storage directory for diagnostics only.
func (e *Engine) Root() string { return e.root }


 // ChunkMetrics returns cumulative chunk-store counters for benchmark and
 // diagnostic reporting. It does not reset counters or alter storage behaviour.
func (e *Engine) ChunkMetrics() chunk.Metrics {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.chunks == nil {
		return chunk.Metrics{}
	}
	return e.chunks.Metrics()
}

// SyncBackend drains staged chunks to the local immutable-object backend and
// confirms the metadata retirements. Ordinary SFTP fsync should instead use
// DataFile.Sync(ctx, false) and follow the configured local-durability policy.
func (e *Engine) SyncBackend(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return os.ErrClosed
	}
	return e.core.Sync(ctx)
}

// Close drains mutable data into recoverable local writeback, stops core
// workers, and then releases the raw-cache process lock. It does not force all
// staged chunks through the immutable-object backend; use SyncBackend when
// that stronger boundary is required.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return e.closeErr
	}
	e.closed = true
	coreErr := e.core.Close()
	rawErr := e.raw.Close()
	e.closeErr = errors.Join(coreErr, rawErr)
	return e.closeErr
}
