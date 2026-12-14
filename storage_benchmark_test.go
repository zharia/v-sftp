package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)


type memoryFilesystem struct {
	files map[string][]byte
	dirs  map[string]struct{}
}

func newMemoryFilesystem() *memoryFilesystem {
	return &memoryFilesystem{
		files: make(map[string][]byte),
		dirs:  map[string]struct{}{".": {}},
	}
}

func cleanMemoryPath(name string) string {
	return filepath.ToSlash(filepath.Clean(name))
}

func (m *memoryFilesystem) MkdirAll(name string) error {
	name = cleanMemoryPath(name)
	for current := name; current != "." && current != "/"; current = filepath.ToSlash(filepath.Dir(current)) {
		if _, exists := m.files[current]; exists {
			return fmt.Errorf("%s: not a directory", current)
		}
		m.dirs[current] = struct{}{}
		parent := filepath.ToSlash(filepath.Dir(current))
		if parent == current {
			break
		}
	}
	return nil
}

func (m *memoryFilesystem) WriteFile(name string, payload []byte) error {
	name = cleanMemoryPath(name)
	parent := filepath.ToSlash(filepath.Dir(name))
	if _, exists := m.dirs[parent]; !exists {
		return fmt.Errorf("%s: parent directory does not exist", parent)
	}
	m.files[name] = append([]byte(nil), payload...)
	return nil
}

func (m *memoryFilesystem) ReadFile(name string) ([]byte, error) {
	data, exists := m.files[cleanMemoryPath(name)]
	if !exists {
		return nil, os.ErrNotExist
	}
	return data, nil
}

func (m *memoryFilesystem) Stat(name string) error {
	name = cleanMemoryPath(name)
	if _, exists := m.files[name]; exists {
		return nil
	}
	if _, exists := m.dirs[name]; exists {
		return nil
	}
	return os.ErrNotExist
}

func (m *memoryFilesystem) ReadDir(name string) ([]string, error) {
	name = cleanMemoryPath(name)
	if _, exists := m.dirs[name]; !exists {
		return nil, os.ErrNotExist
	}
	prefix := strings.TrimSuffix(name, "/") + "/"
	children := make(map[string]struct{})
	for path := range m.files {
		if strings.HasPrefix(path, prefix) {
			remainder := strings.TrimPrefix(path, prefix)
			if remainder != "" {
				children[strings.SplitN(remainder, "/", 2)[0]] = struct{}{}
			}
		}
	}
	for path := range m.dirs {
		if strings.HasPrefix(path, prefix) && path != name {
			remainder := strings.TrimPrefix(path, prefix)
			if remainder != "" {
				children[strings.SplitN(remainder, "/", 2)[0]] = struct{}{}
			}
		}
	}
	entries := make([]string, 0, len(children))
	for child := range children {
		entries = append(entries, child)
	}
	sort.Strings(entries)
	return entries, nil
}// These benchmarks compare the storage operations beneath the SFTP protocol.
// Setup, schema creation, and fixture population are deliberately excluded
// from timed regions. Run with:
//
//	go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s
//
// Results are machine-, filesystem-, and SQLite-build-specific. In particular,
// SQLite :memory: measures an in-process database, not a remote SQL server.
type storageBenchmark struct {
	name string
	root string
	db   *sql.DB
	fs   *databaseFileSystem
	memFS *memoryFilesystem
	syncWrites bool
}

func newStorageBenchmark(b *testing.B, backend string) *storageBenchmark {
	b.Helper()
	root := b.TempDir()
	switch backend {
	case "filesystem", "filesystem-sync":
		if err := os.MkdirAll(root, 0o755); err != nil {
			b.Fatal(err)
		}
		return &storageBenchmark{name: backend, root: root, syncWrites: backend == "filesystem-sync"}
	case "filesystem-memory":
		return &storageBenchmark{name: backend, memFS: newMemoryFilesystem()}
	case "sqlite-disk", "sqlite-memory":
		dsn := filepath.Join(root, "bench.db")
		if backend == "sqlite-memory" {
			dsn = ":memory:"
		}
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			b.Fatal(err)
		}
		// A single connection makes :memory: semantics deterministic and
		// avoids benchmarking connection-pool contention instead of storage.
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		if _, err := db.Exec(`CREATE TABLE sftp_users (id INTEGER PRIMARY KEY)`); err != nil {
			db.Close()
			b.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO sftp_users(id) VALUES(1)`); err != nil {
			db.Close()
			b.Fatal(err)
		}
		if err := ensureFilesystemSchema(db, "sqlite"); err != nil {
			db.Close()
			b.Fatal(err)
		}
		fs := &databaseFileSystem{db: db, dbType: "sqlite", userID: 1}
		if err := fs.ensureRoot(); err != nil {
			db.Close()
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = db.Close() })
		return &storageBenchmark{name: backend, root: root, db: db, fs: fs}
	default:
		b.Fatalf("unknown benchmark backend %q", backend)
		return nil
	}
}

func (s *storageBenchmark) prepareDir(name string) error {
	if s.memFS != nil {
		return s.memFS.MkdirAll(name)
	}
	if s.fs != nil {
		if _, err := s.fs.get(name); err == nil {
			return nil
		} else if err != os.ErrNotExist {
			return err
		}
		return s.fs.mkdir(name, 0o755)
	}
	return os.MkdirAll(filepath.Join(s.root, filepath.FromSlash(name)), 0o755)
}

func (s *storageBenchmark) write(name string, payload []byte) error {
	if s.memFS != nil {
		return s.memFS.WriteFile(name, payload)
	}
	if s.fs != nil {
		w, err := s.fs.write(name)
		if err != nil {
			return err
		}
		for off := 0; off < len(payload); off += 32 * 1024 {
			end := off + 32*1024
			if end > len(payload) {
				end = len(payload)
			}
			if _, err := w.WriteAt(payload[off:end], int64(off)); err != nil {
				return err
			}
		}
		if c, ok := w.(io.Closer); ok {
			return c.Close()
		}
		return fmt.Errorf("database writer does not implement io.Closer")
	}
	file, err := os.OpenFile(filepath.Join(s.root, filepath.FromSlash(name)), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	for off := 0; off < len(payload); off += 32 * 1024 {
		end := off + 32*1024
		if end > len(payload) {
			end = len(payload)
		}
		if _, err := file.WriteAt(payload[off:end], int64(off)); err != nil {
			_ = file.Close()
			return err
		}
	}
	if s.syncWrites {
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return err
		}
	}
	return file.Close()
}

func (s *storageBenchmark) read(name string, dst []byte) error {
	var reader io.ReaderAt
	if s.memFS != nil {
		data, err := s.memFS.ReadFile(name)
		if err != nil { return err }
		reader = bytes.NewReader(data)
	} else if s.fs != nil {
		r, err := s.fs.read(name)
		if err != nil {
			return err
		}
		reader = r
	} else {
		file, err := os.Open(filepath.Join(s.root, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		defer file.Close()
		reader = file
	}
	n, err := reader.ReadAt(dst, 0)
	if err != nil && err != io.EOF {
		return err
	}
	if n != len(dst) {
		return fmt.Errorf("short read: got %d bytes, want %d", n, len(dst))
	}
	return nil
}

func (s *storageBenchmark) stat(name string) error {
	if s.memFS != nil {
		return s.memFS.Stat(name)
	}
	if s.fs != nil {
		_, err := s.fs.stat(name)
		return err
	}
	_, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(name)))
	return err
}

func (s *storageBenchmark) list(name string) error {
	if s.memFS != nil {
		entries, err := s.memFS.ReadDir(name)
		if err != nil {
			return err
		}
		if len(entries) != 100 {
			return fmt.Errorf("directory contains %d entries, want 100", len(entries))
		}
		return nil
	}
	if s.fs != nil {
		_, err := s.fs.list(name)
		return err
	}
	_, err := os.ReadDir(filepath.Join(s.root, filepath.FromSlash(name)))
	return err
}

func BenchmarkStorage(b *testing.B) {
	backends := []string{"filesystem", "filesystem-memory", "sqlite-disk", "sqlite-memory"}
	payloadSizes := []struct {
		name string
		size int
	}{
		{name: "4KiB", size: 4 * 1024},
		{name: "1MiB", size: 1024 * 1024},
	}

	for _, backend := range backends {
		for _, payloadSize := range payloadSizes {
			b.Run(backend+"/write/"+payloadSize.name, func(b *testing.B) {
				store := newStorageBenchmark(b, backend)
				if err := store.prepareDir("bench"); err != nil {
					b.Fatal(err)
				}
				payload := make([]byte, payloadSize.size)
				for i := range payload {
					payload[i] = byte(i)
				}
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if err := store.write("bench/payload.bin", payload); err != nil {
						b.Fatal(err)
					}
				}
			})

			b.Run(backend+"/read/"+payloadSize.name, func(b *testing.B) {
				store := newStorageBenchmark(b, backend)
				if err := store.prepareDir("bench"); err != nil {
					b.Fatal(err)
				}
				payload := make([]byte, payloadSize.size)
				for i := range payload {
					payload[i] = byte(i)
				}
				if err := store.write("bench/payload.bin", payload); err != nil {
					b.Fatal(err)
				}
				dst := make([]byte, len(payload))
				b.SetBytes(int64(len(payload)))
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					if err := store.read("bench/payload.bin", dst); err != nil {
						b.Fatal(err)
					}
				}
			})
		}

		b.Run(backend+"/stat", func(b *testing.B) {
			store := newStorageBenchmark(b, backend)
			if err := store.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			if err := store.write("bench/item", []byte("payload")); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := store.stat("bench/item"); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run(backend+"/stat-1MiB", func(b *testing.B) {
			store := newStorageBenchmark(b, backend)
			if err := store.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			payload := make([]byte, 1024*1024)
			if err := store.write("bench/large-item", payload); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := store.stat("bench/large-item"); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run(backend+"/list-100", func(b *testing.B) {
			store := newStorageBenchmark(b, backend)
			if err := store.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			for i := 0; i < 100; i++ {
				name := fmt.Sprintf("bench/file-%03d", i)
				if err := store.write(name, []byte("x")); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := store.list("bench"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	// The normal filesystem path mirrors the server's current Close-only
	// behaviour. This additional benchmark forces file data to stable storage
	// before Close, making its durability cost more comparable to a committed
	// SQLite transaction.
	for _, payloadSize := range payloadSizes {
		b.Run("filesystem-sync/write/"+payloadSize.name, func(b *testing.B) {
			store := newStorageBenchmark(b, "filesystem-sync")
			if err := store.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			payload := make([]byte, payloadSize.size)
			for i := range payload {
				payload[i] = byte(i)
			}
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := store.write("bench/payload.bin", payload); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
