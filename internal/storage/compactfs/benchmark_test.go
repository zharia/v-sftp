package compactfs

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync/atomic"
	"time"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
	"github.com/lfhy/compactfs/fs/meta"
)

func newAdapterBenchmark(b *testing.B) *Filesystem {
	b.Helper()
	engine, err := Open(Config{BaseDir: b.TempDir(), AccountID: "benchmark", RawCacheBytes: 512 << 20})
	if err != nil { b.Fatal(err) }
	fs, err := NewFilesystem(engine)
	if err != nil { _ = engine.Close(); b.Fatal(err) }
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { _ = fs.Close(); b.Fatal(err) }
	if err := fs.Recover(ctx); err != nil { _ = fs.Close(); b.Fatal(err) }
	b.Cleanup(func() { if err := fs.Close(); err != nil { b.Errorf("close CompactFS benchmark filesystem: %v", err) } })
	return fs
}

func benchmarkWrite(b *testing.B, fs *Filesystem, name string, payload []byte) {
	b.Helper()
	writer, err := fs.BeginWrite(context.Background(), name, storage.WriteOptions{Mode: 0o644})
	if err != nil { b.Fatal(err) }
	for offset := 0; offset < len(payload); {
		end := offset + (256 << 10)
		if end > len(payload) { end = len(payload) }
		n, err := writer.WriteAt(payload[offset:end], int64(offset))
		if err != nil { _ = writer.Abort(); b.Fatal(err) }
		if n != end-offset { _ = writer.Abort(); b.Fatalf("short write: got %d, want %d", n, end-offset) }
		offset = end
	}
	// Include the adapter's declared local-recoverable acknowledgement
	// boundary. Close alone only publishes the private inode; it is not the
	// same measurement as Couchbase's production Full Sync close.
	if err := writer.Sync(); err != nil {
		_ = writer.Abort()
		b.Fatal(err)
	}
	if err := writer.Close(); err != nil { b.Fatal(err) }
}

func BenchmarkCompactFSAdapterWrite(b *testing.B) {
	for _, size := range []struct{name string; n int}{{"4KiB",4<<10},{"64KiB",64<<10},{"1MiB",1<<20},{"16MiB",16<<20}} {
		b.Run(size.name, func(b *testing.B) {
			fs := newAdapterBenchmark(b)
			if err := fs.Mkdir(context.Background(), "bench", 0o755); err != nil { b.Fatal(err) }
			payload := make([]byte,size.n)
			for i := range payload { payload[i] = byte((i*31+17)%251) }
			b.SetBytes(int64(len(payload))); b.ReportAllocs(); b.ResetTimer()
			for i:=0;i<b.N;i++ { benchmarkWrite(b,fs,"bench/payload.bin",payload) }
		})
	}
}

func benchmarkWriteBackendSync(b *testing.B, fs *Filesystem, name string, payload []byte) {
	b.Helper()
	benchmarkWrite(b, fs, name, payload)
	// Drain staged chunks through the immutable-object backend before the
	// benchmark iteration is acknowledged. This is the stronger CompactFS
	// boundary, beyond local recoverable raw writeback.
	if err := fs.engine.SyncBackend(context.Background()); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkCompactFSAdapterWriteBackendSync(b *testing.B) {
	for _, size := range []struct{name string; n int}{{"4KiB",4<<10},{"1MiB",1<<20}} {
		b.Run(size.name, func(b *testing.B) {
			fs := newAdapterBenchmark(b)
			if err := fs.Mkdir(context.Background(), "bench", 0o755); err != nil { b.Fatal(err) }
			payload := make([]byte, size.n)
			for i := range payload { payload[i] = byte((i*31+17)%251) }
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchmarkWriteBackendSync(b, fs, "bench/payload.bin", payload)
			}
		})
	}
}

func BenchmarkCompactFSAdapterRead(b *testing.B) {
	for _, size := range []struct{name string; n int}{{"4KiB",4<<10},{"64KiB",64<<10},{"1MiB",1<<20},{"16MiB",16<<20}} {
		b.Run(size.name, func(b *testing.B) {
			fs := newAdapterBenchmark(b)
			if err := fs.Mkdir(context.Background(),"bench",0o755); err != nil { b.Fatal(err) }
			payload := make([]byte,size.n)
			benchmarkWrite(b,fs,"bench/payload.bin",payload)
			reader,err:=fs.Read(context.Background(),"bench/payload.bin"); if err!=nil { b.Fatal(err) }
			defer reader.Close()
			buffer:=make([]byte,len(payload)); b.SetBytes(int64(len(buffer))); b.ReportAllocs(); b.ResetTimer()
			for i:=0;i<b.N;i++ {
				n,err:=reader.ReadAt(buffer,0)
				if err!=nil && err!=io.EOF { b.Fatal(err) }
				if n!=len(buffer) { b.Fatalf("short read: got %d, want %d",n,len(buffer)) }
			}
		})
	}
}

func BenchmarkCompactFSAdapterNamespace(b *testing.B) {
	fs:=newAdapterBenchmark(b)
	if err:=fs.Mkdir(context.Background(),"bench",0o755);err!=nil{b.Fatal(err)}
	payload:=[]byte("namespace benchmark")
	b.ReportAllocs();b.ResetTimer()
	for i:=0;i<b.N;i++ {
		name:=fmt.Sprintf("bench/item-%d",i)
		benchmarkWrite(b,fs,name,payload)
		if _,err:=fs.Stat(context.Background(),name);err!=nil{b.Fatal(err)}
		if err:=fs.Rename(context.Background(),name,name+".renamed");err!=nil{b.Fatal(err)}
		if err:=fs.Remove(context.Background(),name+".renamed",false);err!=nil{b.Fatal(err)}
	}
}

func BenchmarkCompactFSAdapterConcurrentUpload(b *testing.B) {
	fs:=newAdapterBenchmark(b)
	if err:=fs.Mkdir(context.Background(),"parallel",0o755);err!=nil{b.Fatal(err)}
	payload:=make([]byte,64<<10)
	var sequence atomic.Uint64
	b.SetBytes(int64(len(payload)));b.ReportAllocs();b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			name:=fmt.Sprintf("parallel/item-%d",sequence.Add(1))
			benchmarkWrite(b,fs,name,payload)
		}
	})
}

func BenchmarkCompactFSAdapterDirectoryList(b *testing.B) {
	for _, count := range []int{256, 5000} {
		b.Run(fmt.Sprintf("entries-%d", count), func(b *testing.B) {
			fmt.Fprintf(os.Stderr, "directory benchmark: entries=%d phase=engine-open\n", count)
			fs := newAdapterBenchmark(b)
			if err := fs.Mkdir(context.Background(), "listing", 0o755); err != nil {
				b.Fatal(err)
			}
			// Populate outside the timed region. Empty files exercise namespace
			// entries without conflating listing latency with payload durability.
			b.StopTimer()
			setupCtx, setupCancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer setupCancel()
			for i := 0; i < count; i++ {
				name := fmt.Sprintf("listing/entry-%06d", i)
				writer, err := fs.BeginWrite(setupCtx, name, storage.WriteOptions{Mode: 0o644})
				if err != nil {
					b.Fatalf("create listing entry %d/%d: %v", i, count, err)
				}
				if err := writer.Close(); err != nil {
					b.Fatalf("publish listing entry %d/%d: %v", i, count, err)
				}
				if (i+1)%32 == 0 || i+1 == count {
					fmt.Fprintf(os.Stderr, "directory benchmark: entries=%d phase=populate progress=%d/%d\n", count, i+1, count)
				}
			}
			fmt.Fprintf(os.Stderr, "directory benchmark: entries=%d phase=preflight-list\n", count)
			listCtx, listCancel := context.WithTimeout(context.Background(), 30*time.Second)
			entries, err := fs.List(listCtx, "listing")
			listCancel()
			if err != nil {
				b.Fatalf("preflight list %d entries: %v", count, err)
			}
			if len(entries) != count {
				b.Fatalf("preflight directory returned %d entries, want %d", len(entries), count)
			}
			fmt.Fprintf(os.Stderr, "directory benchmark: entries=%d phase=preflight-complete\n", count)
			// Fixture setup stopped the benchmark timer; B.Loop requires it to
			// be running when its first iteration is entered.
			b.StartTimer()
			b.ReportAllocs()
			// Go 1.24+ B.Loop keeps setup outside the measured loop and avoids
			// rerunning this fixture-building function during calibration.
			for b.Loop() {
				listCtx, listCancel := context.WithTimeout(context.Background(), 30*time.Second)
				entries, err := fs.List(listCtx, "listing")
				listCancel()
				if err != nil {
					b.Fatalf("timed list: %v", err)
				}
				if len(entries) != count {
					b.Fatalf("directory returned %d entries, want %d", len(entries), count)
				}
			}
		})
	}
}


// BenchmarkCompactFSEngineOpenNamespaceScale isolates metadata-index loading
// and startup allocation cost from namespace population. The dataset is built
// once per sub-benchmark, closed cleanly, and then reopened under the timer.
// Reported allocs/bytes are Go heap allocations, not process RSS.
func BenchmarkCompactFSEngineOpenNamespaceScale(b *testing.B) {
	for _, count := range []int{1_000, 10_000, 100_000} {
		b.Run(fmt.Sprintf("entries-%d", count), func(b *testing.B) {
			base := b.TempDir()
			config := Config{BaseDir: base, AccountID: "namespace-open-scale", RawCacheBytes: 8 << 20, Workers: 1, WriteQueue: 8}
			engine, err := Open(config)
			if err != nil {
				b.Fatalf("initial open: %v", err)
			}
			ctx := context.Background()
			for i := 0; i < count; i++ {
				name := fmt.Sprintf("entry-%06d", i)
				if _, err := engine.Access().Create(ctx, RootInode, name, meta.KindFile, 0o644, 0, 0); err != nil {
					_ = engine.Close()
					b.Fatalf("populate namespace at entry %d: %v", i, err)
				}
			}
			if err := engine.Close(); err != nil {
				b.Fatalf("close populated namespace: %v", err)
			}

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				b.StartTimer()
				opened, err := Open(config)
				b.StopTimer()
				if err != nil {
					b.Fatalf("reopen namespace with %d entries: %v", count, err)
				}
				if err := opened.Close(); err != nil {
					b.Fatalf("close reopened namespace: %v", err)
				}
			}
		})
	}
}

// BenchmarkCompactFSDirectoryListStages separates namespace page traversal,
// adapter metadata conversion, and the complete public List operation. The
// fixture and flattened metadata entries are prepared before each timed loop.
func BenchmarkCompactFSDirectoryListStages(b *testing.B) {
	fs := newAdapterBenchmark(b)
	ctx := context.Background()
	if err := fs.Mkdir(ctx, "listing", 0o755); err != nil {
		b.Fatal(err)
	}
	const count = 5000
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("listing/entry-%06d", i)
		writer, err := fs.BeginWrite(ctx, name, storage.WriteOptions{Mode: 0o644})
		if err != nil {
			b.Fatalf("create listing entry %d/%d: %v", i, count, err)
		}
		if err := writer.Close(); err != nil {
			b.Fatalf("publish listing entry %d/%d: %v", i, count, err)
		}
	}

	dir, err := fs.access.Lookup(ctx, RootInode, "listing")
	if err != nil {
		b.Fatal(err)
	}
	var raw []meta.Entry
	cursor := ""
	for {
		page, err := fs.access.ReadDirectory(ctx, dir.Inode, cursor, directoryPageSize)
		if err != nil {
			b.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		raw = append(raw, page...)
		cursor = page[len(page)-1].Name
	}
	if len(raw) != count {
		b.Fatalf("fixture traversal returned %d entries, want %d", len(raw), count)
	}
	parentID := strconv.FormatUint(dir.Inode, 10)

	b.Run("RawPageTraversal", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			cursor := ""
			seen := 0
			for {
				page, err := fs.access.ReadDirectory(ctx, dir.Inode, cursor, directoryPageSize)
				if err != nil {
					b.Fatal(err)
				}
				if len(page) == 0 {
					break
				}
				seen += len(page)
				cursor = page[len(page)-1].Name
			}
			if seen != count {
				b.Fatalf("page traversal returned %d entries, want %d", seen, count)
			}
		}
	})

	b.Run("MetadataConversion", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			converted := make([]storage.Entry, 0, len(raw))
			for _, entry := range raw {
				converted = append(converted, storage.Entry{
					Name: entry.Name,
					Metadata: toStorageMetadataWithParent(entry, parentID),
				})
			}
			if len(converted) != count {
				b.Fatalf("metadata conversion returned %d entries, want %d", len(converted), count)
			}
		}
	})

	b.Run("FullAdapterList", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			entries, err := fs.List(ctx, "listing")
			if err != nil {
				b.Fatal(err)
			}
			if len(entries) != count {
				b.Fatalf("adapter list returned %d entries, want %d", len(entries), count)
			}
		}
	})
}


func BenchmarkCompactFSAdapterPathStat(b *testing.B) {
 fs:=newAdapterBenchmark(b);ctx:=context.Background()
 cases:=[]struct{name string;dirs []string}{
  {"depth-1",[]string{"d1"}},
  {"depth-3",[]string{"d3a","d3a/d3b","d3a/d3b/d3c"}},
  {"depth-6",[]string{"d6a","d6a/d6b","d6a/d6b/d6c","d6a/d6b/d6c/d6d","d6a/d6b/d6c/d6d/d6e","d6a/d6b/d6c/d6d/d6e/d6f"}},
 }
 for _,tc:=range cases {
  for _,dir:=range tc.dirs {if err:=fs.Mkdir(ctx,dir,0755);err!=nil{b.Fatal(err)}}
  leaf:=tc.dirs[len(tc.dirs)-1]+"/target"
  benchmarkWrite(b,fs,leaf,[]byte("lookup"))
  b.Run(tc.name,func(b *testing.B){b.ReportAllocs();b.ResetTimer();for i:=0;i<b.N;i++{if _,err:=fs.Stat(ctx,leaf);err!=nil{b.Fatal(err)}}})
 }
}
