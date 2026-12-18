package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
	"codelabs.co.zm/v-sftp/internal/processlock"
	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
)

const transferBufferSize = 1 << 20

type migrationStats struct {
	Directories int
	Files       int
	Bytes       int64
	Skipped     int
}

func main() {
	if err := runMigration(); err != nil {
		fmt.Fprintf(os.Stderr, "migrate-filesystem: %v\n", err)
		os.Exit(1)
	}
}

func runMigration() (runErr error) {
	var (
		sourceDir  = flag.String("source-db-dir", "./data/storage", "Couchbase Lite source database directory")
		sourceName = flag.String("source-db-name", "v-sftp", "Couchbase Lite source database name")
		targetDir  = flag.String("destination-dir", "./data/filesystems", "CompactFS destination root")
		timeout    = flag.Duration("timeout", 24*time.Hour, "overall migration timeout")
	)
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	releaseProcessLock, err := processlock.Acquire(*sourceDir)
	if err != nil { return fmt.Errorf("refuse filesystem migration while storage is owned: %w", err) }
	defer func() {
		if err := releaseProcessLock(); err != nil { runErr = errors.Join(runErr, fmt.Errorf("release storage process lock: %w", err)) }
	}()
	source, err := couchbasestorage.Open(*sourceDir, *sourceName)
	if err != nil {
		return fmt.Errorf("open Couchbase Lite source: %w", err)
	}
	sourceClosed := false
	defer func() {
		if !sourceClosed {
			sourceClosed = true
			if err := source.Close(); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("close Couchbase Lite source: %w", err))
			}
		}
	}()

	accounts, err := source.Accounts().List(ctx)
	if err != nil {
		return fmt.Errorf("list source accounts: %w", err)
	}
	var total migrationStats
	for _, account := range accounts {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("migration interrupted: %w", err)
		}
		src := source.ForUser(account.ID)
		stats, err := migrateAccount(ctx, *targetDir, account.ID, src)
		if err != nil {
			return fmt.Errorf("migrate account %d (%s): %w", account.ID, account.Username, err)
		}
		total.Directories += stats.Directories
		total.Files += stats.Files
		total.Bytes += stats.Bytes
		total.Skipped += stats.Skipped
		fmt.Printf("account=%d username=%s directories=%d files=%d bytes=%d identical_existing=%d\n",
			account.ID, account.Username, stats.Directories, stats.Files, stats.Bytes, stats.Skipped)
	}

	// Report success only after the source account database has closed cleanly.
	sourceClosed = true
	if err := source.Close(); err != nil {
		return fmt.Errorf("close Couchbase Lite source: %w", err)
	}
	fmt.Printf("Migration complete: accounts=%d directories=%d files=%d bytes=%d identical_existing=%d\n",
		len(accounts), total.Directories, total.Files, total.Bytes, total.Skipped)
	return nil
}

func migrateAccount(ctx context.Context, targetDir string, accountID int, source storage.Filesystem) (stats migrationStats, runErr error) {
	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{BaseDir: targetDir})
	if err != nil {
		return stats, fmt.Errorf("open CompactFS destination: %w", err)
	}
	defer func() {
		if err := manager.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close CompactFS account %d destination: %w", accountID, err))
		}
	}()
	destination, err := manager.ForUser(ctx, accountID)
	if err != nil {
		return stats, fmt.Errorf("open destination volume: %w", err)
	}
	if err := migrateDirectory(ctx, source, destination, ".", &stats); err != nil {
		return stats, err
	}
	return stats, nil
}

func migrateDirectory(ctx context.Context, source, destination storage.Filesystem, directory string, stats *migrationStats) error {
	entries, err := source.List(ctx, directory)
	if err != nil {
		if directory == "." && errors.Is(err, os.ErrNotExist) { return nil }
		return fmt.Errorf("list %q: %w", directory, err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Name == "" || entry.Name == "." || entry.Name == ".." || strings.ContainsAny(entry.Name, "/\x00") {
			return fmt.Errorf("source directory %q contains an unsafe entry name %q", directory, entry.Name)
		}
		name := entry.Name
		if directory != "." {
			name = path.Join(directory, entry.Name)
		}
		if entry.Metadata.Directory {
			existing, statErr := destination.Stat(ctx, name)
			switch {
			case statErr == nil:
				if !existing.Directory {
					return fmt.Errorf("destination path %q exists and is not a directory", name)
				}
				if existing.Mode.Perm() != entry.Metadata.Mode.Perm() {
					return fmt.Errorf("destination directory %q has mode %04o; source requires %04o", name, existing.Mode.Perm(), entry.Metadata.Mode.Perm())
				}
			case os.IsNotExist(statErr):
				if err := destination.Mkdir(ctx, name, entry.Metadata.Mode.Perm()); err != nil {
					return fmt.Errorf("create directory %q: %w", name, err)
				}
				stats.Directories++
			default:
				return fmt.Errorf("inspect destination directory %q: %w", name, statErr)
			}
			if err := migrateDirectory(ctx, source, destination, name, stats); err != nil {
				return err
			}
			continue
		}
		copied, skipped, size, err := migrateFile(ctx, source, destination, name, entry.Metadata)
		if err != nil {
			return err
		}
		if skipped {
			stats.Skipped++
		} else if copied {
			stats.Files++
			stats.Bytes += size
		}
	}
	return nil
}

func migrateFile(ctx context.Context, source, destination storage.Filesystem, name string, metadata storage.Metadata) (bool, bool, int64, error) {
	reader, err := source.Read(ctx, name)
	if err != nil {
		return false, false, 0, fmt.Errorf("open source file %q: %w", name, err)
	}
	defer reader.Close()
	metadata = reader.Metadata()

	existing, statErr := destination.Stat(ctx, name)
	if statErr == nil {
		if existing.Directory {
			return false, false, 0, fmt.Errorf("destination path %q is a directory", name)
		}
		sourceHash, err := hashReader(reader, metadata.Size)
		if err != nil {
			return false, false, 0, fmt.Errorf("hash source %q: %w", name, err)
		}
		targetReader, err := destination.Read(ctx, name)
		if err != nil {
			return false, false, 0, fmt.Errorf("open existing destination %q: %w", name, err)
		}
		targetHash, hashErr := hashReader(targetReader, targetReader.Metadata().Size)
		closeErr := targetReader.Close()
		if hashErr != nil {
			return false, false, 0, fmt.Errorf("hash existing destination %q: %w", name, hashErr)
		}
		if closeErr != nil {
			return false, false, 0, fmt.Errorf("close existing destination %q: %w", name, closeErr)
		}
		if metadata.Size != existing.Size || sourceHash != targetHash {
			return false, false, 0, fmt.Errorf("destination file %q exists with different content; refusing overwrite", name)
		}
		if !sameMigratedFileMetadata(metadata, existing) {
			return false, false, 0, fmt.Errorf("destination file %q has different mode or timestamps; refusing to treat it as migrated", name)
		}
		return false, true, 0, nil
	}
	if !os.IsNotExist(statErr) {
		return false, false, 0, fmt.Errorf("inspect destination file %q: %w", name, statErr)
	}

	writer, err := destination.BeginWrite(ctx, name, storage.WriteOptions{
		Mode: metadata.Mode.Perm(),
		Exclusive: true,
	})
	if err != nil {
		return false, false, 0, fmt.Errorf("begin destination write %q: %w", name, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = writer.Abort()
		}
	}()

	buffer := make([]byte, transferBufferSize)
	var offset int64
	hash := sha256.New()
	for offset < metadata.Size {
		if err := ctx.Err(); err != nil {
			return false, false, 0, err
		}
		want := int64(len(buffer))
		if remaining := metadata.Size - offset; remaining < want {
			want = remaining
		}
		n, readErr := reader.ReadAt(buffer[:want], offset)
		if n > 0 {
			chunk := buffer[:n]
			_, _ = hash.Write(chunk)
			written, writeErr := writer.WriteAt(chunk, offset)
			if writeErr != nil {
				return false, false, 0, fmt.Errorf("write destination %q at %d: %w", name, offset, writeErr)
			}
			if written != n {
				return false, false, 0, fmt.Errorf("short destination write for %q at %d: %d of %d", name, offset, written, n)
			}
			offset += int64(n)
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return false, false, 0, fmt.Errorf("read source %q at %d: %w", name, offset, readErr)
		}
		if n == 0 && errors.Is(readErr, io.EOF) {
			return false, false, 0, fmt.Errorf("source file %q ended at %d of %d bytes", name, offset, metadata.Size)
		}
		if n == 0 && readErr == nil {
			return false, false, 0, fmt.Errorf("source file %q returned an empty read at %d", name, offset)
		}
	}
	modTime, accessTime := metadata.ModTime, metadata.AccessTime
	mode := metadata.Mode.Perm()
	if err := writer.SetMetadata(storage.MetadataUpdate{Mode: &mode, ModTime: &modTime, AccessTime: &accessTime}); err != nil {
		return false, false, 0, fmt.Errorf("set metadata for %q: %w", name, err)
	}
	if err := writer.Sync(); err != nil {
		return false, false, 0, fmt.Errorf("sync destination %q: %w", name, err)
	}
	if err := writer.Close(); err != nil {
		return false, false, 0, fmt.Errorf("publish destination %q: %w", name, err)
	}
	committed = true

	targetReader, err := destination.Read(ctx, name)
	if err != nil {
		return false, false, 0, fmt.Errorf("verify destination %q: %w", name, err)
	}
	targetHash, hashErr := hashReader(targetReader, targetReader.Metadata().Size)
	targetSize := targetReader.Metadata().Size
	closeErr := targetReader.Close()
	if hashErr != nil {
		return false, false, 0, fmt.Errorf("verify destination content %q: %w", name, hashErr)
	}
	if closeErr != nil {
		return false, false, 0, fmt.Errorf("close destination verification reader %q: %w", name, closeErr)
	}
	if targetSize != metadata.Size || fmt.Sprintf("%x", hash.Sum(nil)) != targetHash {
		return false, false, 0, fmt.Errorf("destination content verification failed for %q", name)
	}
	verifiedMetadata, err := destination.Stat(ctx, name)
	if err != nil {
		return false, false, 0, fmt.Errorf("verify destination metadata %q: %w", name, err)
	}
	if !sameMigratedFileMetadata(metadata, verifiedMetadata) {
		return false, false, 0, fmt.Errorf("destination metadata verification failed for %q", name)
	}
	return true, false, metadata.Size, nil
}

func sameMigratedFileMetadata(source, destination storage.Metadata) bool {
	return source.Mode.Perm() == destination.Mode.Perm() &&
		source.ModTime.Equal(destination.ModTime) &&
		source.AccessTime.Equal(destination.AccessTime)
}

func hashReader(reader storage.Reader, size int64) (string, error) {
	hash := sha256.New()
	buffer := make([]byte, transferBufferSize)
	var offset int64
	for offset < size {
		want := int64(len(buffer))
		if remaining := size - offset; remaining < want {
			want = remaining
		}
		n, err := reader.ReadAt(buffer[:want], offset)
		if n > 0 {
			_, _ = hash.Write(buffer[:n])
			offset += int64(n)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if n == 0 {
			return "", io.ErrUnexpectedEOF
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

