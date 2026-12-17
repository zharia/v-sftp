package compactfs

import (
	"context"
	"fmt"
	"io"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func newAdapterBenchmark(b *testing.B) *Filesystem {
	b.Helper()
	engine, err := Open(Config{
		BaseDir:       b.TempDir(),
		AccountID:     "benchmark",
		RawCacheBytes: 512 << 20,
	})
	if err != nil {
		b.Fatal(err)
	}
	fs, err := NewFilesystem(engine)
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
			b.Errorf("close CompactFS benchmark filesystem: %v", err)
		}
	})
	return fs
}

func benchmarkWrite(b *testing.B, fs *Filesystem, name string, payload []byte) {
	b.Helper()
	writer, err := fs.BeginWrite(context.Background(), name, storage.WriteOptions{Mode: 0o644})
	if err != nil {
		b.Fatal(err)
	}
	for offset := 0; offset < len(payload); {
		end := offset + 256<<10
		if end > len(payload) {
			end = len(payload)
		}
		n, err := writer.WriteAt(payload[offset:end], int64(offset))
		if err != nil {
			_ = writer.Abort()
			b.Fatal(err)
		}
		if n != end-offset {
			_ = writer.Abort()
			b.Fatalf("short write: got %d, want %d", n, end-offset)
		}
		offset = end
	}
	if err := writer.Close(); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkCompactFSAdapterWrite(b *testing.B) {
	for _, size := range []struct {
		name string
		n    int
	}{{"4KiB", 4 << 10}, {"64KiB", 64 << 10}, {"1MiB", 1 << 20}, {"16MiB", 16 << 20}} {
		b.Run(size.name, func(b *testing.B) {
			fs := newAdapterBenchmark(b)
			if err := fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			payload := make([]byte, size.n)
			for i := range payload {
				payload[i] = byte((i*31 + 17) % 251)
			}
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchmarkWrite(b, fs, "bench/payload.bin", payload)
			}
		})
	}
}

func BenchmarkCompactFSAdapterRead(b *testing.B) {
	for _, size := range []struct {
		name string
		n    int
	}{{"4KiB", 4 << 10}, {"64KiB", 64 << 10}, {"1MiB", 1 << 20}, {"16MiB", 16 << 20}} {
		b.Run(size.name, func(b *testing.B) {
			fs := newAdapterBenchmark(b)
			if err := fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
				b.Fatal(err)
			}
			payload := make([]byte, size.n)
			benchmarkWrite(b, fs, "bench/payload.bin", payload)
			reader, err := fs.Read(context.Background(), "bench/payload.bin")
			if err != nil {
				b.Fatal(err)
			}
			defer reader.Close()
			buffer := make([]byte, len(payload))
			b.SetBytes(int64(len(buffer)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				n, err := reader.ReadAt(buffer, 0)
				if err != nil && err != io.EOF {
					b.Fatal(err)
				}
				if n != len(buffer) {
					b.Fatalf("short read: got %d, want %d", n, len(buffer))
				}
			}
		})
	}
}

func BenchmarkCompactFSAdapterNamespace(b *testing.B) {
	fs := newAdapterBenchmark(b)
	if err := fs.Mkdir(context.Background(), "bench", 0o755); err != nil {
		b.Fatal(err)
	}
	payload := []byte("namespace benchmark")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		name := fmt.Sprintf("bench/item-%d", i)
		benchmarkWrite(b, fs, name, payload)
		if _, err := fs.Stat(context.Background(), name); err != nil {
			b.Fatal(err)
		}
		if err := fs.Rename(context.Background(), name, name+".renamed"); err != nil {
			b.Fatal(err)
		}
		if err := fs.Remove(context.Background(), name+".renamed", false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCompactFSAdapterConcurrentUpload(b *testing.B) {
	fs := newAdapterBenchmark(b)
	if err := fs.Mkdir(context.Background(), "parallel", 0o755); err != nil {
		b.Fatal(err)
	}
	payload := make([]byte, 64<<10)
	var sequence atomic.Uint64
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			name := fmt.Sprintf("parallel/item-%d", sequence.Add(1))
			benchmarkWrite(b, fs, name, payload)
		}
	})
}
