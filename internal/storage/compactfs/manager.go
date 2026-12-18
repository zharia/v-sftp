package compactfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"codelabs.co.zm/v-sftp/internal/storage"
)

// Manager owns one CompactFS volume per account for the lifetime of the
// daemon. Sharing the volume is essential: CompactFS enforces a process lock
// on each account's raw writeback store, so opening a new engine per session
// would conflict with other sessions for the same account.
type Manager struct {
	mu            sync.Mutex
	baseDir       string
	rawCacheBytes int64
	maxOpenVolumes int
	volumes       map[int]*Filesystem
	closed        bool
	closeErr      error
}

type ManagerConfig struct {
	BaseDir       string
	RawCacheBytes int64
	// MaxOpenVolumes bounds retained per-account engines and their associated
	// metadata/cache/file-descriptor footprint. Zero selects the safe default.
	MaxOpenVolumes int
}

func NewManager(config ManagerConfig) (*Manager, error) {
	if config.BaseDir == "" {
		return nil, errors.New("CompactFS base directory is required")
	}
	if config.RawCacheBytes < 0 || config.MaxOpenVolumes < 0 {
		return nil, errors.New("CompactFS cache capacity and open-volume limit cannot be negative")
	}
	absoluteRoot, err := filepath.Abs(config.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve CompactFS storage root: %w", err)
	}
	if err := os.MkdirAll(absoluteRoot, 0o700); err != nil {
		return nil, fmt.Errorf("create CompactFS storage root: %w", err)
	}
	baseDir, err := filepath.EvalSymlinks(absoluteRoot)
	if err != nil {
		return nil, fmt.Errorf("canonicalise CompactFS storage root: %w", err)
	}
	rootInfo, err := os.Lstat(baseDir)
	if err != nil {
		return nil, fmt.Errorf("inspect CompactFS storage root: %w", err)
	}
	if !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("CompactFS storage root is not a real directory: %s", baseDir)
	}
	if rootInfo.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("CompactFS storage root %q has insecure permissions %04o; require 0700", baseDir, rootInfo.Mode().Perm())
	}
	if config.RawCacheBytes <= 0 {
		config.RawCacheBytes = 4 << 20
	}
	if config.MaxOpenVolumes <= 0 {
		config.MaxOpenVolumes = 32
	}
	return &Manager{
		baseDir: baseDir,
		rawCacheBytes: config.RawCacheBytes,
		maxOpenVolumes: config.MaxOpenVolumes,
		volumes: make(map[int]*Filesystem),
	}, nil
}

// ForUser returns the shared account-scoped filesystem, opening and recovering
// its CompactFS volume on first access.
func (m *Manager) ForUser(ctx context.Context, accountID int) (storage.Filesystem, error) {
	if accountID <= 0 {
		return nil, errors.New("account ID must be positive")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("CompactFS manager is closed")
	}
	if filesystem := m.volumes[accountID]; filesystem != nil {
		return filesystem, nil
	}
	if len(m.volumes) >= m.maxOpenVolumes {
		return nil, fmt.Errorf("CompactFS open-volume limit reached (%d); increase FILESYSTEM_MAX_OPEN_VOLUMES after capacity review or restart the daemon to release idle volumes", m.maxOpenVolumes)
	}

	engine, err := Open(Config{
		BaseDir: m.baseDir,
		AccountID: fmt.Sprintf("%d", accountID),
		RawCacheBytes: m.rawCacheBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("open CompactFS volume for account %d: %w", accountID, err)
	}
	filesystem, err := NewFilesystem(engine)
	if err != nil {
		primary := fmt.Errorf("create CompactFS filesystem for account %d: %w", accountID, err)
		if closeErr := engine.Close(); closeErr != nil {
			primary = errors.Join(primary, fmt.Errorf("close failed CompactFS engine for account %d: %w", accountID, closeErr))
		}
		return nil, primary
	}
	if err := filesystem.EnsureRoot(ctx); err != nil {
		primary := fmt.Errorf("ensure CompactFS root for account %d: %w", accountID, err)
		if closeErr := filesystem.Close(); closeErr != nil {
			primary = errors.Join(primary, fmt.Errorf("close failed CompactFS filesystem for account %d: %w", accountID, closeErr))
		}
		return nil, primary
	}
	if err := filesystem.Recover(ctx); err != nil {
		primary := fmt.Errorf("recover CompactFS filesystem for account %d: %w", accountID, err)
		if closeErr := filesystem.Close(); closeErr != nil {
			primary = errors.Join(primary, fmt.Errorf("close failed CompactFS filesystem for account %d: %w", accountID, closeErr))
		}
		return nil, primary
	}
	m.volumes[accountID] = filesystem
	return filesystem, nil
}

// Close shuts down all account volumes after the daemon has drained its SFTP
// sessions. It is idempotent and returns every volume shutdown error.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return m.closeErr
	}
	m.closed = true
	var errs []error
	for accountID, filesystem := range m.volumes {
		if err := filesystem.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close CompactFS account %d: %w", accountID, err))
		}
	}
	m.volumes = nil
	m.closeErr = errors.Join(errs...)
	return m.closeErr
}


// Check verifies that the manager is open and that every retained account
// volume can still read its root metadata. It deliberately does not open new
// volumes or mutate filesystem state.
func (m *Manager) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return os.ErrClosed
	}
	info, err := os.Lstat(m.baseDir)
	if err != nil {
		return fmt.Errorf("stat CompactFS storage root: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("CompactFS storage root is not a real directory: %s", m.baseDir)
	}
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("CompactFS storage root has insecure permissions %04o; require 0700", info.Mode().Perm())
	}
	for accountID, filesystem := range m.volumes {
		if err := filesystem.EnsureRoot(ctx); err != nil {
			return fmt.Errorf("check CompactFS account %d: %w", accountID, err)
		}
	}
	return nil
}
