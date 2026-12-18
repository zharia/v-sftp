package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
	cblnative "codelabs.co.zm/v-sftp/internal/couchbase"
	cblstorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

type storageBenchmark struct {
	fs storage.Filesystem
}

func secureBenchmarkTempDir(b *testing.B) string {
	b.Helper()
	dir := b.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		b.Fatalf("secure benchmark storage directory: %v", err)
	}
	return dir
}

func newStorageBenchmark(b *testing.B) *storageBenchmark {
	b.Helper()
	engine, err := cblstorage.Open(secureBenchmarkTempDir(b), "benchmark")
	if err != nil { b.Fatal(err) }
	fs := engine.ForUser(1)
	if err := fs.EnsureRoot(b.Context()); err != nil { _ = engine.Close(); b.Fatal(err) }
	b.Cleanup(func(){ _ = engine.Close() })
	return &storageBenchmark{fs:fs}
}

func (s *storageBenchmark) prepareDir(name string) error {
	if _, err := s.fs.Stat(context.Background(), name); err == nil { return nil } else if !os.IsNotExist(err) { return err }
	return s.fs.Mkdir(context.Background(), name, 0755)
}

func (s *storageBenchmark) write(name string, payload []byte) error {
	w, err := s.fs.BeginWrite(context.Background(), name, storage.WriteOptions{Mode:0644})
	if err != nil { return err }
	for off:=0;off<len(payload); {
		n:=len(payload)-off
		if n>32*1024 { n=32*1024 }
		written,writeErr:=w.WriteAt(payload[off:off+n],int64(off))
		if writeErr!=nil { _=w.Abort(); return writeErr }
		off+=written
	}
	return w.Close()
}

func (s *storageBenchmark) openReader(name string) (storage.Reader, error) {
	return s.fs.Read(context.Background(),name)
}

func readExactAt(reader io.ReaderAt, dst []byte, offset int64) error {
	n,err:=reader.ReadAt(dst,offset)
	if err!=nil && err!=io.EOF { return err }
	if n!=len(dst) { return fmt.Errorf("short read: got %d bytes, want %d",n,len(dst)) }
	return nil
}

func BenchmarkStorage(b *testing.B) {
	for _,size:=range []struct{name string;size int}{{"4KiB",4*1024},{"1MiB",1024*1024}} {
		b.Run("couchbase/write/"+size.name,func(b *testing.B){
			s:=newStorageBenchmark(b); if err:=s.prepareDir("bench");err!=nil{b.Fatal(err)}
			payload:=make([]byte,size.size);for i:=range payload{payload[i]=byte(i)}
			b.SetBytes(int64(len(payload)));b.ReportAllocs();b.ResetTimer()
			for i:=0;i<b.N;i++{if err:=s.write("bench/payload.bin",payload);err!=nil{b.Fatal(err)}}
		})
		b.Run("couchbase/read/"+size.name,func(b *testing.B){
			s:=newStorageBenchmark(b);if err:=s.prepareDir("bench");err!=nil{b.Fatal(err)}
			payload:=make([]byte,size.size);for i:=range payload{payload[i]=byte(i)}
			if err:=s.write("bench/payload.bin",payload);err!=nil{b.Fatal(err)}
			reader,err:=s.openReader("bench/payload.bin");if err!=nil{b.Fatal(err)};defer reader.Close()
			dst:=make([]byte,len(payload));b.SetBytes(int64(len(dst)));b.ReportAllocs();b.ResetTimer()
			for i:=0;i<b.N;i++{if err:=readExactAt(reader,dst,0);err!=nil{b.Fatal(err)}}
		})
	}
	b.Run("couchbase/range-read-1MiB",func(b *testing.B){
		s:=newStorageBenchmark(b);if err:=s.prepareDir("bench");err!=nil{b.Fatal(err)}
		payload:=make([]byte,1024*1024);if err:=s.write("bench/blob",payload);err!=nil{b.Fatal(err)}
		reader,err:=s.openReader("bench/blob");if err!=nil{b.Fatal(err)};defer reader.Close()
		dst:=make([]byte,16*1024);b.SetBytes(int64(len(dst)));b.ReportAllocs();b.ResetTimer()
		for i:=0;i<b.N;i++{if err:=readExactAt(reader,dst,512*1024);err!=nil{b.Fatal(err)}}
	})
	b.Run("couchbase/namespace",func(b *testing.B){
		s:=newStorageBenchmark(b);if err:=s.prepareDir("bench");err!=nil{b.Fatal(err)}
		b.ResetTimer()
		for i:=0;i<b.N;i++{
			name:=fmt.Sprintf("bench/item-%d",i)
			if err:=s.write(name,[]byte("payload"));err!=nil{b.Fatal(err)}
			if _,err:=s.fs.Stat(context.Background(),name);err!=nil{b.Fatal(err)}
			if err:=s.fs.Rename(context.Background(),name,name+"-renamed");err!=nil{b.Fatal(err)}
			if err:=s.fs.Remove(context.Background(),name+"-renamed",false);err!=nil{b.Fatal(err)}
		}
	})
	b.Run("couchbase/entry-node-lookup",func(b *testing.B){
		db,err:=cblnative.Open(secureBenchmarkTempDir(b),"entry-node-lookup")
		if err!=nil{b.Fatal(err)}
		b.Cleanup(func(){_ = db.Close()})
		parentDocID:="root::1"
		entryDocID:="entry::1::root::lookup"
		nodeDocID:="node::1::lookup"
		if err:=db.PutJSON(parentDocID,[]byte(`{"type":"fsnode","account":"1","id":"root","directory":true,"children":{}}`));err!=nil{b.Fatal(err)}
		if err:=db.PutJSON(nodeDocID,[]byte(`{"type":"fsnode","account":"1","id":"lookup"}`));err!=nil{b.Fatal(err)}
		if err:=db.PutJSON(entryDocID,[]byte(fmt.Sprintf(`{"type":"fsentry","nodeId":%q}`,nodeDocID)));err!=nil{b.Fatal(err)}
		b.Run("existing/two-cgo-calls",func(b *testing.B){
			b.ReportAllocs();b.ResetTimer()
			for i:=0;i<b.N;i++{
				id,found,isDir,err:=db.GetChildID(parentDocID,entryDocID,"lookup");if err!=nil||!found||!isDir{b.Fatalf("entry lookup: found=%t dir=%t err=%v",found,isDir,err)}
				body,found,err:=db.GetJSON(id);if err!=nil||!found||len(body)==0{b.Fatalf("node lookup: found=%t err=%v",found,err)}
			}
		})
		b.Run("existing/combined-cgo-call",func(b *testing.B){
			b.ReportAllocs();b.ResetTimer()
			for i:=0;i<b.N;i++{
				id,body,found,isDir,err:=db.GetChildNodeJSON(parentDocID,entryDocID,"lookup");if err!=nil||!found||!isDir||id!=nodeDocID||len(body)==0{b.Fatalf("combined lookup: id=%q found=%t dir=%t err=%v",id,found,isDir,err)}
			}
		})
		missingEntryID:="entry::1::root::missing"
		b.Run("missing/two-cgo-calls",func(b *testing.B){
			b.ReportAllocs();b.ResetTimer()
			for i:=0;i<b.N;i++{
				_,found,err:=db.GetEntryID(missingEntryID);if err!=nil||found{b.Fatalf("entry lookup: found=%t err=%v",found,err)}
				_,found,isDir,err:=db.GetChildID(parentDocID,missingEntryID,"missing");if err!=nil||found||!isDir{b.Fatalf("legacy fallback: found=%t dir=%t err=%v",found,isDir,err)}
			}
		})
		b.Run("missing/combined-cgo-call",func(b *testing.B){
			b.ReportAllocs();b.ResetTimer()
			for i:=0;i<b.N;i++{
				_,body,found,isDir,err:=db.GetChildNodeJSON(parentDocID,missingEntryID,"missing");if err!=nil||found||!isDir||len(body)!=0{b.Fatalf("combined missing lookup: found=%t dir=%t err=%v",found,isDir,err)}
			}
		})
	})

}


// BenchmarkStorageDirectoryQueryVariants isolates the indexed entry scan plus
// node metadata projection at a fixed 256-entry directory size. It is separate
// from the end-to-end SFTP suite.
func BenchmarkStorageDirectoryQueryVariants(b *testing.B) {
	db, err := cblnative.Open(secureBenchmarkTempDir(b), "directory-query-variants")
	if err != nil { b.Fatal(err) }
	defer db.Close()
	const count = 256
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("entry-%03d", i)
		nodeID := fmt.Sprintf("node-%03d", i)
		entry, _ := json.Marshal(map[string]string{"type":"fsentry","account":"bench","parentId":"root","name":name,"nodeId":nodeID})
		node, _ := json.Marshal(map[string]any{"type":"fsnode","account":"bench","id":nodeID,"name":name,"directory":false,"mode":420,"uid":1000,"gid":1000,"size":4096,"modTime":1,"accessTime":1,"changeTime":1,"revision":1})
		if err := db.PutJSON("entry-"+nodeID, entry); err != nil { b.Fatal(err) }
		if err := db.PutJSON(nodeID, node); err != nil { b.Fatal(err) }
	}
	b.Run("native-projection", func(b *testing.B) {
		b.ReportAllocs()
		for i:=0;i<b.N;i++ {
			entries, err := db.ListChildrenWithNodes("bench","root")
			if err != nil { b.Fatal(err) }
			if len(entries)!=count { b.Fatalf("got %d entries, want %d",len(entries),count) }
		}
	})
}


// BenchmarkStorageDirectoryListCached measures the warm SFTP filesystem
// directory-list path after the first Couchbase Lite query has populated the
// process-local listing cache.
func BenchmarkStorageDirectoryListCached(b *testing.B) {
	s := newStorageBenchmark(b)
	ctx := context.Background()
	if err := s.fs.Mkdir(ctx, "cached-dir", 0755); err != nil { b.Fatal(err) }
	for i := 0; i < 256; i++ {
		name := fmt.Sprintf("cached-dir/file-%03d", i)
		if err := s.write(name, []byte("payload")); err != nil { b.Fatal(err) }
	}
	if _, err := s.fs.List(ctx, "cached-dir"); err != nil { b.Fatal(err) }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entries, err := s.fs.List(ctx, "cached-dir")
		if err != nil { b.Fatal(err) }
		if len(entries) != 256 { b.Fatalf("got %d entries, want 256", len(entries)) }
	}
}

func BenchmarkStoragePathStat(b *testing.B) {
 s:=newStorageBenchmark(b); ctx:=context.Background()
 cases:=[]struct{name string; dirs []string}{
  {"depth-1",[]string{"d1"}},
  {"depth-3",[]string{"d3a","d3a/d3b","d3a/d3b/d3c"}},
  {"depth-6",[]string{"d6a","d6a/d6b","d6a/d6b/d6c","d6a/d6b/d6c/d6d","d6a/d6b/d6c/d6d/d6e","d6a/d6b/d6c/d6d/d6e/d6f"}},
 }
 for _,tc:=range cases {
  for _,dir:=range tc.dirs { if err:=s.fs.Mkdir(ctx,dir,0755);err!=nil{b.Fatal(err)} }
  leaf:=tc.dirs[len(tc.dirs)-1]+"/target"
  if err:=s.write(leaf,[]byte("lookup"));err!=nil{b.Fatal(err)}
  b.Run(tc.name,func(b *testing.B){ b.ReportAllocs();b.ResetTimer();for i:=0;i<b.N;i++{if _,err:=s.fs.Stat(ctx,leaf);err!=nil{b.Fatal(err)}} })
 }
}
