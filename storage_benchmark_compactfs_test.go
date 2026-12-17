//go:build sftpbench && linux && cgo

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
)

const benchmarkWriteChunk = 32 << 10

type compactBenchmarkBackend struct {
	engine *compactstorage.Engine
	fs     *compactstorage.Filesystem
}

func newCompactBenchmarkBackend(b *testing.B) *compactBenchmarkBackend {
	b.Helper()
	engine, err := compactstorage.Open(compactstorage.Config{
		BaseDir:       b.TempDir(),
		AccountID:     "benchmark",
		RawCacheBytes: 1 << 30,
	})
	if err != nil {
		b.Fatal(err)
	}
	fs, err := compactstorage.NewFilesystem(engine)
	if err != nil {
		_ = engine.Close()
		b.Fatal(err)
	}
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil {
		_ = fs.Close()
		b.Fatal(err)
	}
	if err := fs.Recover(ctx); err != nil {
		_ = fs.Close()
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := fs.Close(); err != nil {
			b.Errorf("close CompactFS benchmark backend: %v", err)
		}
	})
	return &compactBenchmarkBackend{engine: engine, fs: fs}
}

func (s *compactBenchmarkBackend) write(name string, payload []byte) error {
	writer, err := s.fs.BeginWrite(context.Background(), name, storage.WriteOptions{Mode: 0o644})
	if err != nil {
		return err
	}
	for offset := 0; offset < len(payload); {
		end := offset + benchmarkWriteChunk
		if end > len(payload) {
			end = len(payload)
		}
		n, err := writer.WriteAt(payload[offset:end], int64(offset))
		if err != nil {
			_ = writer.Abort()
			return err
		}
		if n != end-offset {
			_ = writer.Abort()
			return io.ErrShortWrite
		}
		offset = end
	}
	return writer.Close()
}

func (s *compactBenchmarkBackend) randomOverwrite(name string, offset int64, payload []byte) error {
	writer, err := s.fs.BeginWrite(context.Background(), name, storage.WriteOptions{PreserveExisting: true})
	if err != nil {
		return err
	}
	if n, err := writer.WriteAt(payload, offset); err != nil {
		_ = writer.Abort()
		return err
	} else if n != len(payload) {
		_ = writer.Abort()
		return io.ErrShortWrite
	}
	return writer.Close()
}

func (s *compactBenchmarkBackend) append(name string, payload []byte) error {
	writer, err := s.fs.BeginWrite(context.Background(), name, storage.WriteOptions{Append: true})
	if err != nil {
		return err
	}
	if n, err := writer.Append(payload); err != nil {
		_ = writer.Abort()
		return err
	} else if n != len(payload) {
		_ = writer.Abort()
		return io.ErrShortWrite
	}
	return writer.Close()
}

type nativeBenchmarkBackend struct {
	root string
}

func newNativeBenchmarkBackend(b *testing.B) *nativeBenchmarkBackend {
	b.Helper()
	return &nativeBenchmarkBackend{root: b.TempDir()}
}

func (s *nativeBenchmarkBackend) fullPath(name string) string {
	return filepath.Join(s.root, filepath.FromSlash(name))
}

func (s *nativeBenchmarkBackend) write(name string, payload []byte) error {
	return nativeAtomicWrite(s.fullPath(name), payload)
}

func (s *nativeBenchmarkBackend) randomOverwrite(name string, offset int64, payload []byte) error {
	return nativeAtomicTransform(s.fullPath(name), func(source, destination *os.File) error {
		if _, err := io.Copy(destination, source); err != nil {
			return err
		}
		n, err := destination.WriteAt(payload, offset)
		if err != nil {
			return err
		}
		if n != len(payload) {
			return io.ErrShortWrite
		}
		return nil
	})
}

func (s *nativeBenchmarkBackend) append(name string, payload []byte) error {
	return nativeAtomicTransform(s.fullPath(name), func(source, destination *os.File) error {
		if _, err := io.Copy(destination, source); err != nil {
			return err
		}
		n, err := destination.Write(payload)
		if err != nil {
			return err
		}
		if n != len(payload) {
			return io.ErrShortWrite
		}
		return nil
	})
}

func nativeAtomicWrite(destination string, payload []byte) error {
	return nativeAtomicTransform(destination, func(_ *os.File, temp *os.File) error {
		for offset := 0; offset < len(payload); {
			end := offset + benchmarkWriteChunk
			if end > len(payload) {
				end = len(payload)
			}
			n, err := temp.WriteAt(payload[offset:end], int64(offset))
			if err != nil {
				return err
			}
			if n != end-offset {
				return io.ErrShortWrite
			}
			offset = end
		}
		return nil
	})
}

// nativeAtomicTransform mirrors the adapter's local durability boundary:
// write a private sibling inode, fsync it, atomically rename it, then fsync
// the containing directory. Existing open readers retain the old inode.
func nativeAtomicTransform(destination string, transform func(source, temp *os.File) error) error {
	dir := filepath.Dir(destination)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var source *os.File
	if file, err := os.Open(destination); err == nil {
		source = file
	} else if !os.IsNotExist(err) {
		return err
	}
	if source != nil {
		defer source.Close()
	}
	temp, err := os.CreateTemp(dir, ".v-sftp-benchmark-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tempName)
		}
	}()
	if err := temp.Chmod(0o644); err != nil {
		_ = temp.Close()
		return err
	}
	if err := transform(source, temp); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempName, destination); err != nil {
		return err
	}
	if err := syncBenchmarkDirectory(dir); err != nil {
		return err
	}
	keep = true
	return nil
}

func syncBenchmarkDirectory(directory string) error {
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func BenchmarkStorageComparison(b *testing.B) {
	sizes := []struct {
		name string
		size int
	}{
		{"4KiB", 4 << 10},
		{"64KiB", 64 << 10},
		{"1MiB", 1 << 20},
		{"16MiB", 16 << 20},
	}
	for _, size := range sizes {
		payload := make([]byte, size.size)
		for i := range payload {
			payload[i] = byte(i)
		}
		b.Run("couchbase/write/"+size.name, func(b *testing.B) {
			s := newStorageBenchmark(b)
			if err := s.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.write("bench/payload.bin", payload); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("compactfs/write-local-sync/"+size.name, func(b *testing.B) {
			s := newCompactBenchmarkBackend(b)
			if err := s.fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.write("bench/payload.bin", payload); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if b.N > 0 {
				metrics := s.engine.ChunkMetrics()
				b.ReportMetric(float64(metrics.BackendPutOps)/float64(b.N), "backend-puts/op")
				b.ReportMetric(float64(metrics.PutBytes)/float64(b.N), "chunk-put-bytes/op")
			}
		})
		b.Run("native/write-fsync-rename/"+size.name, func(b *testing.B) {
			s := newNativeBenchmarkBackend(b)
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.write("bench/payload.bin", payload); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run("couchbase/read/"+size.name, func(b *testing.B) {
			s := newStorageBenchmark(b)
			if err := s.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			if err := s.write("bench/payload.bin", payload); err != nil {
				b.Fatal(err)
			}
			reader, err := s.openReader("bench/payload.bin")
			if err != nil {
				b.Fatal(err)
			}
			defer reader.Close()
			dst := make([]byte, len(payload))
			b.SetBytes(int64(len(dst)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := readExactAt(reader, dst, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("compactfs/read/"+size.name, func(b *testing.B) {
			s := newCompactBenchmarkBackend(b)
			if err := s.fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			if err := s.write("bench/payload.bin", payload); err != nil {
				b.Fatal(err)
			}
			reader, err := s.fs.Read(context.Background(), "bench/payload.bin")
			if err != nil {
				b.Fatal(err)
			}
			defer reader.Close()
			dst := make([]byte, len(payload))
			b.SetBytes(int64(len(dst)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := readExactAt(reader, dst, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("native/read/"+size.name, func(b *testing.B) {
			s := newNativeBenchmarkBackend(b)
			if err := s.write("bench/payload.bin", payload); err != nil {
				b.Fatal(err)
			}
			reader, err := os.Open(s.fullPath("bench/payload.bin"))
			if err != nil {
				b.Fatal(err)
			}
			defer reader.Close()
			dst := make([]byte, len(payload))
			b.SetBytes(int64(len(dst)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := readExactAt(reader, dst, 0); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	b.Run("compactfs/backend-drain/4KiB", func(b *testing.B) {
		s := newCompactBenchmarkBackend(b)
		if err := s.fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
			b.Fatal(err)
		}
		payload := make([]byte, 4<<10)
		b.SetBytes(int64(len(payload)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := s.write("bench/payload.bin", payload); err != nil {
				b.Fatal(err)
			}
			if err := s.engine.SyncBackend(context.Background()); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("random-offset-overwrite/1MiB", func(b *testing.B) {
		initial := make([]byte, 1<<20)
		patch := make([]byte, 16<<10)
		b.Run("couchbase", func(b *testing.B) {
			s := newStorageBenchmark(b)
			if err := s.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			if err := s.write("bench/random.bin", initial); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				writer, err := s.fs.BeginWrite(context.Background(), "bench/random.bin", storage.WriteOptions{PreserveExisting: true})
				if err != nil {
					b.Fatal(err)
				}
				if n, err := writer.WriteAt(patch, 512<<10); err != nil || n != len(patch) {
					_ = writer.Abort()
					b.Fatalf("random write: n=%d err=%v", n, err)
				}
				if err := writer.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("compactfs", func(b *testing.B) {
			s := newCompactBenchmarkBackend(b)
			if err := s.fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			if err := s.write("bench/random.bin", initial); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.randomOverwrite("bench/random.bin", 512<<10, patch); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("native", func(b *testing.B) {
			s := newNativeBenchmarkBackend(b)
			if err := s.write("bench/random.bin", initial); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.randomOverwrite("bench/random.bin", 512<<10, patch); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("append/4KiB", func(b *testing.B) {
		initial := make([]byte, 1<<20)
		appendPayload := make([]byte, 4<<10)
		b.Run("couchbase", func(b *testing.B) {
			s := newStorageBenchmark(b)
			if err := s.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			if err := s.write("bench/append.bin", initial); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(appendPayload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				writer, err := s.fs.BeginWrite(context.Background(), "bench/append.bin", storage.WriteOptions{Append: true})
				if err != nil {
					b.Fatal(err)
				}
				if n, err := writer.Append(appendPayload); err != nil || n != len(appendPayload) {
					_ = writer.Abort()
					b.Fatalf("append: n=%d err=%v", n, err)
				}
				if err := writer.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("compactfs", func(b *testing.B) {
			s := newCompactBenchmarkBackend(b)
			if err := s.fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			if err := s.write("bench/append.bin", initial); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(appendPayload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.append("bench/append.bin", appendPayload); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("native", func(b *testing.B) {
			s := newNativeBenchmarkBackend(b)
			if err := s.write("bench/append.bin", initial); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(appendPayload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := s.append("bench/append.bin", appendPayload); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("namespace-create-stat-rename-remove/4KiB", func(b *testing.B) {
		payload := make([]byte, 4<<10)
		b.Run("couchbase", func(b *testing.B) {
			s := newStorageBenchmark(b)
			if err := s.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				name := fmt.Sprintf("bench/item-%d", i)
				if err := s.write(name, payload); err != nil {
					b.Fatal(err)
				}
				if _, err := s.fs.Stat(context.Background(), name); err != nil {
					b.Fatal(err)
				}
				if err := s.fs.Rename(context.Background(), name, name+"-renamed"); err != nil {
					b.Fatal(err)
				}
				if err := s.fs.Remove(context.Background(), name+"-renamed", false); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("compactfs", func(b *testing.B) {
			s := newCompactBenchmarkBackend(b)
			if err := s.fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				name := fmt.Sprintf("bench/item-%d", i)
				if err := s.write(name, payload); err != nil {
					b.Fatal(err)
				}
				if _, err := s.fs.Stat(context.Background(), name); err != nil {
					b.Fatal(err)
				}
				if err := s.fs.Rename(context.Background(), name, name+"-renamed"); err != nil {
					b.Fatal(err)
				}
				if err := s.fs.Remove(context.Background(), name+"-renamed", false); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("native", func(b *testing.B) {
			s := newNativeBenchmarkBackend(b)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				name := fmt.Sprintf("bench/item-%d", i)
				if err := s.write(name, payload); err != nil {
					b.Fatal(err)
				}
				if _, err := os.Stat(s.fullPath(name)); err != nil {
					b.Fatal(err)
				}
				renamed := s.fullPath(name + "-renamed")
				if err := os.Rename(s.fullPath(name), renamed); err != nil {
					b.Fatal(err)
				}
				if err := syncBenchmarkDirectory(filepath.Dir(renamed)); err != nil {
					b.Fatal(err)
				}
				if err := os.Remove(renamed); err != nil {
					b.Fatal(err)
				}
				if err := syncBenchmarkDirectory(filepath.Dir(renamed)); err != nil {
					b.Fatal(err)
				}
			}
		})
	})

	b.Run("directory-list-256", func(b *testing.B) {
		b.Run("couchbase", func(b *testing.B) {
			s := newStorageBenchmark(b)
			if err := s.prepareDir("bench"); err != nil {
				b.Fatal(err)
			}
			for i := 0; i < 256; i++ {
				if err := s.write(fmt.Sprintf("bench/item-%03d", i), []byte("payload")); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				entries, err := s.fs.List(context.Background(), "bench")
				if err != nil || len(entries) != 256 {
					b.Fatalf("list: entries=%d err=%v", len(entries), err)
				}
			}
		})
		b.Run("compactfs", func(b *testing.B) {
			s := newCompactBenchmarkBackend(b)
			if err := s.fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			for i := 0; i < 256; i++ {
				if err := s.write(fmt.Sprintf("bench/item-%03d", i), []byte("payload")); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				entries, err := s.fs.List(context.Background(), "bench")
				if err != nil || len(entries) != 256 {
					b.Fatalf("list: entries=%d err=%v", len(entries), err)
				}
			}
		})
		b.Run("native", func(b *testing.B) {
			s := newNativeBenchmarkBackend(b)
			for i := 0; i < 256; i++ {
				if err := s.write(fmt.Sprintf("bench/item-%03d", i), []byte("payload")); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				entries, err := os.ReadDir(s.fullPath("bench"))
				if err != nil || len(entries) != 256 {
					b.Fatalf("readdir: entries=%d err=%v", len(entries), err)
				}
			}
		})
	})
}
