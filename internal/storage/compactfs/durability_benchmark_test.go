package compactfs

import (
	"context"
	"fmt"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

// prepareDurabilityWriter performs setup and payload writes with the benchmark
// timer stopped. The caller chooses which durability boundary to time.
func prepareDurabilityWriter(b *testing.B, fs *Filesystem, name string, payload []byte) storage.Writer {
	b.Helper()
	writer, err := fs.BeginWrite(context.Background(), name, storage.WriteOptions{Mode: 0o644})
	if err != nil {
		b.Fatal(err)
	}
	for offset := 0; offset < len(payload); {
		end := min(offset+(256<<10), len(payload))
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
	return writer
}

// These benchmarks deliberately time distinct CompactFS boundaries. They
// must not be collapsed into one "write" number: local recoverable writeback,
// namespace publication, and immutable-object backend drain are different
// durability operations.
func BenchmarkCompactFSDurabilityBoundaries(b *testing.B) {
	const payloadSize = 1 << 20
	payload := make([]byte, payloadSize)
	for i := range payload {
		payload[i] = byte((i*31 + 17) % 251)
	}

	b.Run("local-recoverable-sync", func(b *testing.B) {
		fs := newAdapterBenchmark(b)
		if err := fs.Mkdir(context.Background(), "durability", 0o755); err != nil {
			b.Fatal(err)
		}
		b.SetBytes(payloadSize)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			writer := prepareDurabilityWriter(b, fs, fmt.Sprintf("durability/local-%d", i), payload)
			b.StartTimer()
			err := writer.Sync()
			b.StopTimer()
			if err != nil {
				_ = writer.Abort()
				b.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})

	b.Run("close-publication-after-local-sync", func(b *testing.B) {
		fs := newAdapterBenchmark(b)
		if err := fs.Mkdir(context.Background(), "durability", 0o755); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			writer := prepareDurabilityWriter(b, fs, fmt.Sprintf("durability/publish-%d", i), payload)
			if err := writer.Sync(); err != nil {
				_ = writer.Abort()
				b.Fatal(err)
			}
			b.StartTimer()
			err := writer.Close()
			b.StopTimer()
			if err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})

	b.Run("backend-drain-after-publication", func(b *testing.B) {
		fs := newAdapterBenchmark(b)
		if err := fs.Mkdir(context.Background(), "durability", 0o755); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			writer := prepareDurabilityWriter(b, fs, fmt.Sprintf("durability/backend-%d", i), payload)
			if err := writer.Sync(); err != nil {
				_ = writer.Abort()
				b.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			err := fs.engine.SyncBackend(context.Background())
			b.StopTimer()
			if err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})
}
