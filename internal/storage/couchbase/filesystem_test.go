package couchbase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestFilesystemStagedWritesAndStableReaders(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "filesystem-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	fs := engine.ForUser(42)
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	if err := fs.Mkdir(ctx, "docs", 0750); err != nil { t.Fatal(err) }

	w, err := fs.BeginWrite(ctx, "docs/data.bin", storage.WriteOptions{Mode:0640})
	if err != nil { t.Fatal(err) }
	payload := []byte("database-resident-payload")
	if n, err := w.WriteAt(payload, 11); err != nil || n != len(payload) { t.Fatalf("WriteAt=%d err=%v",n,err) }
	if err := w.Sync(); err != nil { t.Fatal(err) }
	if _, err := fs.Stat(ctx,"docs/data.bin"); !os.IsNotExist(err) { t.Fatalf("staged file became visible: %v",err) }
	if err := w.Close(); err != nil { t.Fatal(err) }

	old, err := fs.Read(ctx,"docs/data.bin")
	if err != nil { t.Fatal(err) }
	defer old.Close()
	want := append(make([]byte,11),payload...)
	got := make([]byte,len(want))
	if n,err:=old.ReadAt(got,0);err!=nil&&err!=io.EOF{t.Fatal(err)}else if n!=len(got){t.Fatalf("read %d bytes",n)}
	if !bytes.Equal(got,want){t.Fatalf("initial content=%q want=%q",got,want)}

	replacement,err:=fs.BeginWrite(ctx,"docs/data.bin",storage.WriteOptions{Mode:0600})
	if err!=nil{t.Fatal(err)}
	if _,err=replacement.WriteAt([]byte("replacement"),0);err!=nil{t.Fatal(err)}
	if err=replacement.Close();err!=nil{t.Fatal(err)}

	clear(got)
	if _,err=old.ReadAt(got,0);err!=nil&&err!=io.EOF{t.Fatal(err)}
	if !bytes.Equal(got,want){t.Fatalf("old reader changed after replacement: %q",got)}
	current,err:=fs.Read(ctx,"docs/data.bin");if err!=nil{t.Fatal(err)};defer current.Close()
	buf:=make([]byte,len("replacement"));if _,err=current.ReadAt(buf,0);err!=nil{t.Fatal(err)}
	if string(buf)!="replacement"{t.Fatalf("new content=%q",buf)}
}

func TestOpenWriterFollowsRename(t *testing.T) {
	engine,err:=Open(privateStorageTempDir(t),"rename-test");if err!=nil{t.Fatal(err)};defer engine.Close()
	fs:=engine.ForUser(7);ctx:=context.Background()
	if err=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	if err=fs.Mkdir(ctx,"before",0755);err!=nil{t.Fatal(err)}
	if err=fs.Mkdir(ctx,"after",0755);err!=nil{t.Fatal(err)}
	w,err:=fs.BeginWrite(ctx,"before/file",storage.WriteOptions{Mode:0644});if err!=nil{t.Fatal(err)}
	if _,err=w.WriteAt([]byte("survives rename"),0);err!=nil{t.Fatal(err)}
	if err=fs.Rename(ctx,"before/file","after/moved");err!=nil{t.Fatal(err)}
	if err=w.Close();err!=nil{t.Fatal(err)}
	if _,err=fs.Stat(ctx,"before/file");!os.IsNotExist(err){t.Fatalf("old path still exists: %v",err)}
	r,err:=fs.Read(ctx,"after/moved");if err!=nil{t.Fatal(err)};defer r.Close()
	buf:=make([]byte,len("survives rename"));if _,err=r.ReadAt(buf,0);err!=nil{t.Fatal(err)}
	if string(buf)!="survives rename"{t.Fatalf("renamed file content=%q",buf)}
}

func TestRecoverPreservesUnexpiredWriterStage(t *testing.T) {
	engine,err:=Open(privateStorageTempDir(t),"recover-active-test");if err!=nil{t.Fatal(err)};defer engine.Close()
	ctx:=context.Background();fs:=engine.ForUser(11);if err=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	w,err:=fs.BeginWrite(ctx,"active.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err=w.WriteAt([]byte("active"),0);err!=nil{t.Fatal(err)}
	if err=w.Sync();err!=nil{t.Fatal(err)}
	if err=fs.Recover(ctx);err!=nil{t.Fatal(err)}
	if err=w.Close();err!=nil{t.Fatalf("active writer was reclaimed: %v",err)}
	r,err:=fs.Read(ctx,"active.bin");if err!=nil{t.Fatal(err)};defer r.Close()
	got:=make([]byte,6);if _,err=r.ReadAt(got,0);err!=nil{t.Fatal(err)}
	if string(got)!="active"{t.Fatalf("published content=%q",got)}
}

func TestRecoverReclaimsExpiredWriterStage(t *testing.T) {
	dir:=privateStorageTempDir(t)
	engine,err:=Open(dir,"recover-expired-test");if err!=nil{t.Fatal(err)}
	ctx:=context.Background();fs:=engine.ForUser(12);if err=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	old,err:=fs.BeginWrite(ctx,"expired.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err=old.WriteAt([]byte("abandoned"),0);err!=nil{t.Fatal(err)}
	if err=old.Sync();err!=nil{t.Fatal(err)}
	parent,ok,err:=fs.get(fs.rootID());if err!=nil||!ok{t.Fatalf("load root: found=%v err=%v",ok,err)}
	reservation:=parent.Reservations["expired.bin"];reservation.Expires=time.Now().Add(-time.Minute).UnixNano();parent.Reservations["expired.bin"]=reservation
	if err=fs.put(fs.rootID(),parent);err!=nil{t.Fatal(err)}
	concrete:=old.(*Writer)
	if concrete.stageReader!=nil{concrete.stageReader.Close();concrete.stageReader=nil}
	// Simulate process loss: close the checked-out database handle without
	// running Writer.Abort, leaving the durable stage for startup recovery.
	writerDB:=concrete.db;concrete.db=nil
	if writerDB!=nil{if err=writerDB.Close();err!=nil{t.Fatal(err)}}
	if err=engine.Close();err==nil{t.Fatal("engine close did not report the simulated lost writer handle")}

	reopened,err:=Open(dir,"recover-expired-test");if err!=nil{t.Fatal(err)};defer reopened.Close()
	recovered:=reopened.ForUser(12)
	if err=recovered.Recover(ctx);err!=nil{t.Fatal(err)}
	if _,err=recovered.Stat(ctx,"expired.bin");!os.IsNotExist(err){t.Fatalf("abandoned stage became visible: %v",err)}
	replacement,err:=recovered.BeginWrite(ctx,"expired.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatalf("expired reservation not reclaimed: %v",err)}
	if _,err=replacement.WriteAt([]byte("fresh"),0);err!=nil{t.Fatal(err)}
	if err=replacement.Close();err!=nil{t.Fatal(err)}
	if err=old.Close();err!=nil{t.Fatalf("writer handle should be inert after simulated process loss: %v",err)}
}
func TestUnsupportedUIDGIDUpdatesFailExplicitly(t *testing.T) {
	engine,err:=Open(privateStorageTempDir(t),"unsupported-metadata-test");if err!=nil{t.Fatal(err)};defer engine.Close()
	ctx:=context.Background();fs:=engine.ForUser(19);if err=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	w,err:=fs.BeginWrite(ctx,"file",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err=w.WriteAt([]byte("content"),0);err!=nil{t.Fatal(err)}
	uid:=uint32(1000)
	if err=w.SetMetadata(storage.MetadataUpdate{UID:&uid});!errors.Is(err,storage.ErrUnsupportedMetadata){t.Fatalf("writer UID update error=%v",err)}
	if err=w.Abort();err!=nil{t.Fatal(err)}
	w,err=fs.BeginWrite(ctx,"file",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err=w.WriteAt([]byte("content"),0);err!=nil{t.Fatal(err)}
	if err=w.Close();err!=nil{t.Fatal(err)}
	gid:=uint32(1000)
	if err=fs.SetMetadata(ctx,"file",storage.MetadataUpdate{GID:&gid});!errors.Is(err,storage.ErrUnsupportedMetadata){t.Fatalf("filesystem GID update error=%v",err)}
}

func TestSparseExtensionAndTruncatePreserveZeroSemantics(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "sparse-truncate-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(31)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	w, err := fs.BeginWrite(ctx, "sparse.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if n, err := w.WriteAt([]byte("abc"), 2); err != nil || n != 3 { t.Fatalf("WriteAt=%d err=%v", n, err) }
	if err := w.Truncate(9); err != nil { t.Fatal(err) }
	if err := w.Close(); err != nil { t.Fatal(err) }

	assertBytes := func(label string, want []byte) {
		t.Helper()
		reader, err := fs.Read(ctx, "sparse.bin")
		if err != nil { t.Fatal(err) }
		defer reader.Close()
		got := make([]byte, len(want))
		n, err := reader.ReadAt(got, 0)
		if err != nil && err != io.EOF { t.Fatalf("%s ReadAt: %v", label, err) }
		if n != len(want) || !bytes.Equal(got, want) { t.Fatalf("%s content=%v n=%d want=%v", label, got, n, want) }
	}
	assertBytes("sparse extension", []byte{0, 0, 'a', 'b', 'c', 0, 0, 0, 0})

	w, err = fs.BeginWrite(ctx, "sparse.bin", storage.WriteOptions{PreserveExisting:true})
	if err != nil { t.Fatal(err) }
	if err := w.Truncate(3); err != nil { t.Fatal(err) }
	if err := w.Truncate(7); err != nil { t.Fatal(err) }
	if err := w.Close(); err != nil { t.Fatal(err) }
	assertBytes("shrink then re-extend", []byte{0, 0, 'a', 0, 0, 0, 0})
}

func TestOpenReaderSurvivesUnlink(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "reader-unlink-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(32)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	w, err := fs.BeginWrite(ctx, "unlink.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if _, err := w.WriteAt([]byte("reader survives unlink"), 0); err != nil { t.Fatal(err) }
	if err := w.Close(); err != nil { t.Fatal(err) }
	reader, err := fs.Read(ctx, "unlink.bin")
	if err != nil { t.Fatal(err) }
	defer reader.Close()
	if err := fs.Remove(ctx, "unlink.bin", false); err != nil { t.Fatal(err) }
	if _, err := fs.Stat(ctx, "unlink.bin"); !os.IsNotExist(err) { t.Fatalf("unlinked path still exists: %v", err) }
	got := make([]byte, len("reader survives unlink"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("open reader after unlink: n=%d err=%v", n, err) }
	if string(got) != "reader survives unlink" { t.Fatalf("reader content after unlink=%q", got) }
}

func TestRecoverReclaimsExpiredReplacementWithoutLosingPublishedFile(t *testing.T) {
	engine,err:=Open(privateStorageTempDir(t),"recover-replacement-test");if err!=nil{t.Fatal(err)};defer engine.Close()
	ctx:=context.Background();fs:=engine.ForUser(33);if err:=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	initial,err:=fs.BeginWrite(ctx,"existing.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err:=initial.WriteAt([]byte("published"),0);err!=nil{t.Fatal(err)}
	if err:=initial.Close();err!=nil{t.Fatal(err)}
	replacement,err:=fs.BeginWrite(ctx,"existing.bin",storage.WriteOptions{PreserveExisting:true});if err!=nil{t.Fatal(err)}
	if _,err:=replacement.WriteAt([]byte("unpublished"),0);err!=nil{t.Fatal(err)}
	if err:=replacement.Sync();err!=nil{t.Fatal(err)}
	nodeID,err:=fs.resolve("existing.bin");if err!=nil{t.Fatal(err)}
	nodeID.Writer.Expires=time.Now().Add(-time.Minute).UnixNano()
	if err:=fs.put(fs.docID(nodeID.ID),nodeID);err!=nil{t.Fatal(err)}
	if err:=fs.Recover(ctx);err!=nil{t.Fatal(err)}

	reader,err:=fs.Read(ctx,"existing.bin");if err!=nil{t.Fatal(err)}
	got:=make([]byte,len("published"));if n,err:=reader.ReadAt(got,0);err!=nil||n!=len(got){t.Fatalf("read published version: n=%d err=%v",n,err)};_ = reader.Close()
	if string(got)!="published"{t.Fatalf("recovery exposed staged bytes before Close: %q",got)}
	if _,err:=fs.BeginWrite(ctx,"existing.bin",storage.WriteOptions{PreserveExisting:true});err==nil{t.Fatal("Recover released an active in-process writer")}
	if err:=replacement.Close();err!=nil{t.Fatalf("active writer was reclaimed: %v",err)}
	reader,err=fs.Read(ctx,"existing.bin");if err!=nil{t.Fatal(err)};defer reader.Close()
	got=make([]byte,len("unpublished"));if n,err:=reader.ReadAt(got,0);err!=nil||n!=len(got){t.Fatalf("read published replacement: n=%d err=%v",n,err)}
	if string(got)!="unpublished"{t.Fatalf("replacement content=%q",got)}
}
func TestLargeSparseFileDoesNotAllocateIntermediateChunks(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "large-sparse-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(34)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	const logicalSize int64 = 1 << 40 // 1 TiB, represented by sparse chunk references.
	w, err := fs.BeginWrite(ctx, "large-sparse.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if err := w.Truncate(logicalSize); err != nil { t.Fatal(err) }
	if n, err := w.WriteAt([]byte("Z"), logicalSize-1); err != nil || n != 1 { t.Fatalf("tail WriteAt=%d err=%v", n, err) }
	if err := w.Close(); err != nil { t.Fatal(err) }

	reader, err := fs.Read(ctx, "large-sparse.bin")
	if err != nil { t.Fatal(err) }
	defer reader.Close()
	got := make([]byte, 8)
	if n, err := reader.ReadAt(got, logicalSize-8); err != nil || n != len(got) { t.Fatalf("tail read: n=%d err=%v", n, err) }
	want := []byte{0, 0, 0, 0, 0, 0, 0, 'Z'}
	if !bytes.Equal(got, want) { t.Fatalf("sparse tail=%v want=%v", got, want) }
}

func TestAbortNeverPublishesStagedContent(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "abort-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(35)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	created, err := fs.BeginWrite(ctx, "new.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if _, err := created.WriteAt([]byte("must not publish"), 0); err != nil { t.Fatal(err) }
	if err := created.Sync(); err != nil { t.Fatal(err) }
	if err := created.Abort(); err != nil { t.Fatal(err) }
	if _, err := fs.Stat(ctx, "new.bin"); !os.IsNotExist(err) { t.Fatalf("aborted create became visible: %v", err) }

	initial, err := fs.BeginWrite(ctx, "existing.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if _, err := initial.WriteAt([]byte("published"), 0); err != nil { t.Fatal(err) }
	if err := initial.Close(); err != nil { t.Fatal(err) }
	replacement, err := fs.BeginWrite(ctx, "existing.bin", storage.WriteOptions{PreserveExisting:true})
	if err != nil { t.Fatal(err) }
	if _, err := replacement.WriteAt([]byte("must not replace"), 0); err != nil { t.Fatal(err) }
	if err := replacement.Sync(); err != nil { t.Fatal(err) }
	if err := replacement.Abort(); err != nil { t.Fatal(err) }

	reader, err := fs.Read(ctx, "existing.bin")
	if err != nil { t.Fatal(err) }
	defer reader.Close()
	got := make([]byte, len("published"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read after abort: n=%d err=%v", n, err) }
	if string(got) != "published" { t.Fatalf("abort replaced published file: %q", got) }
}

func TestExpiredReplacementRecoveryAfterEngineRestart(t *testing.T) {
	dir := privateStorageTempDir(t)
	engine, err := Open(dir, "restart-recovery-test")
	if err != nil { t.Fatal(err) }
	ctx := context.Background()
	fs := engine.ForUser(36)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	initial, err := fs.BeginWrite(ctx, "restart.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if _, err := initial.WriteAt([]byte("durable old version"), 0); err != nil { t.Fatal(err) }
	if err := initial.Close(); err != nil { t.Fatal(err) }

	writer, err := fs.BeginWrite(ctx, "restart.bin", storage.WriteOptions{PreserveExisting:true})
	if err != nil { t.Fatal(err) }
	concrete, ok := writer.(*Writer)
	if !ok { t.Fatalf("unexpected writer implementation %T", writer) }
	if _, err := writer.WriteAt([]byte("unpublished new version"), 0); err != nil { t.Fatal(err) }
	if err := writer.Sync(); err != nil { t.Fatal(err) }
	nodeID, err := fs.resolve("restart.bin")
	if err != nil { t.Fatal(err) }
	nodeID.Writer.Expires = time.Now().Add(-time.Minute).UnixNano()
	if err := fs.put(fs.docID(nodeID.ID), nodeID); err != nil { t.Fatal(err) }

	if concrete.baseReader != nil { concrete.baseReader.Close(); concrete.baseReader = nil }
	if concrete.stageReader != nil { concrete.stageReader.Close(); concrete.stageReader = nil }
	if err := engine.Close(); err != nil { t.Fatal(err) }

	reopened, err := Open(dir, "restart-recovery-test")
	if err != nil { t.Fatal(err) }
	defer reopened.Close()
	recovered := reopened.ForUser(36)
	if err := recovered.Recover(ctx); err != nil { t.Fatal(err) }
	reader, err := recovered.Read(ctx, "restart.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len("durable old version"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read after restart recovery: n=%d err=%v", n, err) }
	_ = reader.Close()
	if string(got) != "durable old version" { t.Fatalf("restart recovery exposed staged bytes: %q", got) }

	next, err := recovered.BeginWrite(ctx, "restart.bin", storage.WriteOptions{PreserveExisting:true})
	if err != nil { t.Fatalf("restart recovery left writer lease: %v", err) }
	if err := next.Abort(); err != nil { t.Fatal(err) }
}

func TestTruncateRemovesReferencesFromOlderWriterSnapshots(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "truncate-snapshot-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(37)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	w, err := fs.BeginWrite(ctx, "snapshot.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	for index, value := range []byte{'A', 'B', 'C'} {
		if _, err := w.WriteAt([]byte{value}, int64(index)*chunkSize); err != nil { t.Fatal(err) }
	}
	if err := w.Sync(); err != nil { t.Fatal(err) }
	if err := w.Truncate(1); err != nil { t.Fatal(err) }
	if err := w.Truncate(3*chunkSize); err != nil { t.Fatal(err) }

	probe := make([]byte, 3)
	if n, err := w.ReadAt(probe, chunkSize); err != nil || n != len(probe) { t.Fatalf("read after truncate/extend: n=%d err=%v", n, err) }
	if !bytes.Equal(probe, []byte{0, 0, 0}) { t.Fatalf("old staged chunk data resurfaced: %v", probe) }
	if _, err := w.WriteAt([]byte("D"), int64(chunkSize)+1); err != nil { t.Fatal(err) }
	if err := w.Close(); err != nil { t.Fatal(err) }

	reader, err := fs.Read(ctx, "snapshot.bin")
	if err != nil { t.Fatal(err) }
	defer reader.Close()
	probe = make([]byte, 3)
	if n, err := reader.ReadAt(probe, chunkSize); err != nil || n != len(probe) { t.Fatalf("published sparse chunk read: n=%d err=%v", n, err) }
	if !bytes.Equal(probe, []byte{0, 'D', 0}) { t.Fatalf("published sparse chunk=%v", probe) }
}

func TestFailedPublicationConflictKeepsPreviousRevision(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "failed-publication-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(38)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	initial, err := fs.BeginWrite(ctx, "stable.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	original := []byte("stable published revision")
	if _, err := initial.WriteAt(original, 0); err != nil { t.Fatal(err) }
	if err := initial.Close(); err != nil { t.Fatal(err) }

	writer, err := fs.BeginWrite(ctx, "stable.bin", storage.WriteOptions{PreserveExisting:true})
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("uncommitted replacement"), 0); err != nil { t.Fatal(err) }
	if err := writer.Sync(); err != nil { t.Fatal(err) }

	// Simulate a competing namespace/document update between staging and
	// publication. Close must reject the stale base revision atomically.
	if err := engine.transact(func() error {
		current, err := fs.resolve("stable.bin")
		if err != nil { return err }
		current.Revision++
		return fs.put(fs.docID(current.ID), current)
	}); err != nil { t.Fatal(err) }

	if err := writer.Close(); err == nil { t.Fatal("stale writer unexpectedly published") }
	reader, err := fs.Read(ctx, "stable.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(original))
	n, readErr := reader.ReadAt(got, 0)
	_ = reader.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) { t.Fatal(readErr) }
	if n != len(original) || !bytes.Equal(got, original) {
		t.Fatalf("failed publication changed committed revision: n=%d bytes=%q", n, got)
	}
	if err := writer.Abort(); err != nil { t.Fatal(err) }
}

func TestWriterOwnershipIsProcessLocalUntilExplicitSync(t *testing.T) {
	engine,err:=Open(privateStorageTempDir(t),"writer-process-ownership");if err!=nil{t.Fatal(err)};defer engine.Close()
	ctx:=context.Background();fs:=engine.ForUser(92);if err:=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}

	newWriter,err:=fs.BeginWrite(ctx,"new-stage.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	parent,ok,err:=fs.get(fs.rootID());if err!=nil||!ok{t.Fatalf("load root: found=%v err=%v",ok,err)}
	if _,exists:=parent.Reservations["new-stage.bin"];exists{t.Fatal("BeginWrite persisted a reservation before Sync")}
	if _,err:=fs.BeginWrite(ctx,"new-stage.bin",storage.WriteOptions{Mode:0600});err==nil{t.Fatal("second in-process create was not rejected")}
	if err:=newWriter.Sync();err!=nil{t.Fatal(err)}
	parent,ok,err=fs.get(fs.rootID());if err!=nil||!ok{t.Fatalf("reload root: found=%v err=%v",ok,err)}
	if reservation,exists:=parent.Reservations["new-stage.bin"];!exists||reservation.ID!=newWriter.(*Writer).id{t.Fatal("explicit Sync did not persist the recoverable stage lease")}
	if err:=newWriter.Abort();err!=nil{t.Fatal(err)}
	parent,ok,err=fs.get(fs.rootID());if err!=nil||!ok{t.Fatalf("reload root after abort: found=%v err=%v",ok,err)}
	if _,exists:=parent.Reservations["new-stage.bin"];exists{t.Fatal("Abort did not clear the staged reservation")}

	seed,err:=fs.BeginWrite(ctx,"existing-stage.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err:=seed.WriteAt([]byte("committed"),0);err!=nil{t.Fatal(err)}
	if err:=seed.Close();err!=nil{t.Fatal(err)}
	replacement,err:=fs.BeginWrite(ctx,"existing-stage.bin",storage.WriteOptions{PreserveExisting:true});if err!=nil{t.Fatal(err)}
	current,err:=fs.resolve("existing-stage.bin");if err!=nil{t.Fatal(err)}
	if current.Writer!=nil{t.Fatal("BeginWrite persisted a writer lease before Sync")}
	if _,err:=fs.BeginWrite(ctx,"existing-stage.bin",storage.WriteOptions{PreserveExisting:true});err==nil{t.Fatal("second replacement writer was not rejected")}
	if err:=replacement.Sync();err!=nil{t.Fatal(err)}
	current,err=fs.resolve("existing-stage.bin");if err!=nil{t.Fatal(err)}
	if current.Writer==nil||current.Writer.ID!=replacement.(*Writer).id{t.Fatal("explicit Sync did not persist the replacement stage lease")}
	if err:=replacement.Abort();err!=nil{t.Fatal(err)}
	current,err=fs.resolve("existing-stage.bin");if err!=nil{t.Fatal(err)}
	if current.Writer!=nil{t.Fatal("Abort did not clear the replacement stage lease")}
}
func TestConcurrentAppendPublishesEveryRecordExactlyOnce(t *testing.T) {
	engine,err:=Open(privateStorageTempDir(t),"concurrent-append")
	if err!=nil{t.Fatal(err)}
	defer engine.Close()
	ctx:=context.Background()
	fs:=engine.ForUser(93)
	if err:=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	writer,err:=fs.BeginWrite(ctx,"append.log",storage.WriteOptions{Mode:0600})
	if err!=nil{t.Fatal(err)}
	const count=48
	var wg sync.WaitGroup
	errs:=make(chan error,count)
	for i:=0;i<count;i++{
		wg.Add(1)
		go func(value int){
			defer wg.Done()
			record:=[]byte(fmt.Sprintf("%02d|",value))
			n,err:=writer.Append(record)
			if err!=nil{errs<-err;return}
			if n!=len(record){errs<-io.ErrShortWrite}
		}(i)
	}
	wg.Wait();close(errs)
	for err:=range errs{t.Fatal(err)}
	if err:=writer.Close();err!=nil{t.Fatal(err)}
	reader,err:=fs.Read(ctx,"append.log")
	if err!=nil{t.Fatal(err)}
	defer reader.Close()
	got:=make([]byte,count*3)
	if n,err:=reader.ReadAt(got,0);err!=nil||n!=len(got){t.Fatalf("read append log: n=%d err=%v",n,err)}
	seen:=map[string]int{}
	for _,record:=range bytes.Split(got,[]byte("|")){if len(record)>0{seen[string(record)]++}}
	if len(seen)!=count{t.Fatalf("got %d distinct records, want %d: %q",len(seen),count,got)}
	for i:=0;i<count;i++{key:=fmt.Sprintf("%02d",i);if seen[key]!=1{t.Fatalf("record %s occurred %d times",key,seen[key])}}
}


func TestEngineEnforcesSingleProcessDatabaseOwnership(t *testing.T) {
	dir := privateStorageTempDir(t)
	first, err := Open(dir, "single-owner")
	if err != nil { t.Fatal(err) }
	if _, err := Open(dir, "single-owner"); err == nil {
		t.Fatal("second engine opened the same database directory while it was owned")
	}
	if err := first.Close(); err != nil { t.Fatal(err) }
	second, err := Open(dir, "single-owner")
	if err != nil { t.Fatalf("database lock was not released after close: %v", err) }
	if err := second.Close(); err != nil { t.Fatal(err) }
}

func TestProcessLockHelper(t *testing.T) {
	dir := os.Getenv("V_SFTP_PROCESS_LOCK_TEST_DIR")
	if dir == "" { t.Skip("subprocess helper") }
	wantLocked := os.Getenv("V_SFTP_PROCESS_LOCK_EXPECT_LOCKED") == "1"
	release, err := acquireProcessLock(dir)
	if wantLocked {
		if err == nil {
			_ = release()
			t.Fatal("separate process acquired a database directory already owned by another process")
		}
		return
	}
	if err != nil { t.Fatalf("separate process could not acquire released database directory: %v", err) }
	if err := release(); err != nil { t.Fatal(err) }
}

func TestProcessLockExcludesSeparateProcess(t *testing.T) {
	dir := privateStorageTempDir(t)
	engine, err := Open(dir, "process-lock")
	if err != nil { t.Fatal(err) }
	runHelper := func(wantLocked bool) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestProcessLockHelper$")
		cmd.Env = append(os.Environ(),
			"V_SFTP_PROCESS_LOCK_TEST_DIR="+dir,
			"V_SFTP_PROCESS_LOCK_EXPECT_LOCKED="+map[bool]string{true:"1",false:"0"}[wantLocked],
		)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("process lock helper (wantLocked=%t): %v\n%s", wantLocked, err, output)
		}
	}
	runHelper(true)
	if err := engine.Close(); err != nil { t.Fatal(err) }
	runHelper(false)
}


func TestFilesystemAccountIsolation(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "account-isolation-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()

	ctx := context.Background()
	first := engine.ForUser(101)
	second := engine.ForUser(202)
	for _, fs := range []*Filesystem{first, second} {
		if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	}

	write := func(fs *Filesystem, value string) {
		t.Helper()
		w, err := fs.BeginWrite(ctx, "shared/name.txt", storage.WriteOptions{Mode:0600})
		if err != nil { t.Fatal(err) }
		if _, err := w.WriteAt([]byte(value), 0); err != nil { _ = w.Abort(); t.Fatal(err) }
		if err := w.Close(); err != nil { t.Fatal(err) }
	}
	if err := first.Mkdir(ctx, "shared", 0700); err != nil { t.Fatal(err) }
	if err := second.Mkdir(ctx, "shared", 0700); err != nil { t.Fatal(err) }
	write(first, "account one")
	write(second, "account two")

	for _, check := range []struct{ fs *Filesystem; want string }{{first,"account one"},{second,"account two"}} {
		reader, err := check.fs.Read(ctx, "shared/name.txt")
		if err != nil { t.Fatal(err) }
		got := make([]byte, len(check.want))
		n, readErr := reader.ReadAt(got, 0)
		_ = reader.Close()
		if readErr != nil || n != len(got) || string(got) != check.want {
			t.Fatalf("account read got=%q n=%d err=%v, want=%q", got, n, readErr, check.want)
		}
	}
}

func TestFilesystemRejectsTraversalAndPreservesUnicodeNames(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "path-confinement-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(303)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	for _, name := range []string{"../escape", "nested/../../escape", "..\\\\escape"} {
		if _, err := fs.Stat(ctx, name); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Stat(%q) error=%v, want permission denial", name, err)
		}
	}
	if err := fs.Mkdir(ctx, "資料", 0700); err != nil { t.Fatal(err) }
	w, err := fs.BeginWrite(ctx, "資料/naïve-Δ.txt", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	payload := []byte("unicode path")
	if _, err := w.WriteAt(payload, 0); err != nil { _ = w.Abort(); t.Fatal(err) }
	if err := w.Close(); err != nil { t.Fatal(err) }
	if _, err := fs.Stat(ctx, "資料/naïve-Δ.txt"); err != nil {
		t.Fatalf("Unicode path was not preserved: %v", err)
	}
}


func TestDatabaseDirectoryBackupRestoresDocumentsAndBlobs(t *testing.T) {
	sourceDir := privateStorageTempDir(t)
	engine, err := Open(sourceDir, "backup-restore")
	if err != nil { t.Fatal(err) }
	ctx := context.Background()
	fs := engine.ForUser(404)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	if err := fs.Mkdir(ctx, "archive", 0700); err != nil { t.Fatal(err) }

	payload := make([]byte, 5*chunkSize+137)
	for i := range payload { payload[i] = byte((i*31 + 17) % 251) }
	writer, err := fs.BeginWrite(ctx, "archive/large.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
		_ = writer.Abort()
		t.Fatalf("write backup fixture: n=%d err=%v", n, err)
	}
	if err := writer.Close(); err != nil { t.Fatal(err) }
	if err := engine.Close(); err != nil { t.Fatal(err) }

	restoredDir := filepath.Join(t.TempDir(), "restored")
	if err := copyDatabaseDirectory(sourceDir, restoredDir); err != nil { t.Fatalf("copy closed database directory: %v", err) }

	restored, err := Open(restoredDir, "backup-restore")
	if err != nil { t.Fatalf("open restored database: %v", err) }
	defer restored.Close()
	restoredFS := restored.ForUser(404)
	reader, err := restoredFS.Read(ctx, "archive/large.bin")
	if err != nil { t.Fatalf("read restored blob: %v", err) }
	defer reader.Close()
	got := make([]byte, len(payload))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("read restored payload: n=%d err=%v", n, err)
	}
	if !bytes.Equal(got, payload) { t.Fatal("restored Couchbase Lite blob differs from original payload") }
	meta, err := restoredFS.Stat(ctx, "archive/large.bin")
	if err != nil { t.Fatal(err) }
	if meta.Size != int64(len(payload)) { t.Fatalf("restored metadata size=%d want=%d", meta.Size, len(payload)) }
}

func copyDatabaseDirectory(source, destination string) error {
	return filepath.WalkDir(source, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil { return walkErr }
		relative, err := filepath.Rel(source, current)
		if err != nil { return err }
		target := filepath.Join(destination, relative)
		info, err := entry.Info()
		if err != nil { return err }
		if entry.Type()&os.ModeSymlink != 0 { return fmt.Errorf("database backup contains unexpected symlink %q", current) }
		if entry.IsDir() { return os.MkdirAll(target, info.Mode().Perm()) }
		if !info.Mode().IsRegular() { return fmt.Errorf("database backup contains unsupported file type at %q", current) }
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil { return err }
		input, err := os.Open(current)
		if err != nil { return err }
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil { _ = input.Close(); return err }
		_, copyErr := io.Copy(output, input)
		syncErr := output.Sync()
		closeOutErr := output.Close()
		closeInErr := input.Close()
		for _, candidate := range []error{copyErr, syncErr, closeOutErr, closeInErr} {
			if candidate != nil { return candidate }
		}
		return nil
	})
}


func TestConcurrentExclusiveCreateHasSingleWinner(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "concurrent-exclusive-create")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	ctx := context.Background()
	fs := engine.ForUser(501)
	if err := fs.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}

	const contenders = 24
	start := make(chan struct{})
	writers := make(chan storage.Writer, contenders)
	errs := make(chan error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			writer, err := fs.BeginWrite(ctx, "exclusive.bin", storage.WriteOptions{
				Mode:      0600,
				Exclusive: true,
			})
			if err != nil {
				errs <- err
				return
			}
			// Keep the winning reservation alive until every contender has
			// attempted the same namespace operation.
			writers <- writer
		}()
	}

	close(start)
	wg.Wait()
	close(writers)
	close(errs)

	var winners []storage.Writer
	for writer := range writers {
		winners = append(winners, writer)
	}
	if len(winners) != 1 {
		for _, writer := range winners {
			_ = writer.Abort()
		}
		t.Fatalf("exclusive create winners=%d, want exactly one", len(winners))
	}
	errorCount := 0
	for err := range errs {
		if err == nil {
			t.Fatal("losing exclusive create returned a nil error")
		}
		errorCount++
	}
	if errorCount != contenders-1 {
		_ = winners[0].Abort()
		t.Fatalf("exclusive create conflicts=%d, want %d", errorCount, contenders-1)
	}
	if err := winners[0].Abort(); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ctx, "exclusive.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("aborted exclusive create became visible: %v", err)
	}
}

func TestConcurrentMkdirHasSingleNamespaceWinner(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "concurrent-mkdir")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	ctx := context.Background()
	fs := engine.ForUser(502)
	if err := fs.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}

	const contenders = 24
	start := make(chan struct{})
	errs := make(chan error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- fs.Mkdir(ctx, "one-directory", 0700)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)

	winners, conflicts := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, os.ErrExist):
			conflicts++
		default:
			t.Fatalf("unexpected concurrent mkdir error: %v", err)
		}
	}
	if winners != 1 || conflicts != contenders-1 {
		t.Fatalf("mkdir winners=%d conflicts=%d, want 1 and %d", winners, conflicts, contenders-1)
	}
	meta, err := fs.Stat(ctx, "one-directory")
	if err != nil || !meta.Directory {
		t.Fatalf("winning directory missing or invalid: metadata=%+v err=%v", meta, err)
	}
}

func TestConcurrentRenameHasSingleDestinationWinner(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "concurrent-rename")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	ctx := context.Background()
	fs := engine.ForUser(503)
	if err := fs.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := fs.Mkdir(ctx, "source", 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"first": "first source", "second": "second source"} {
		writer, err := fs.BeginWrite(ctx, "source/"+name, storage.WriteOptions{Mode: 0600})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.WriteAt([]byte(content), 0); err != nil {
			_ = writer.Abort()
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, source := range []string{"first", "second"} {
		wg.Add(1)
		go func(source string) {
			defer wg.Done()
			<-start
			errs <- fs.Rename(ctx, "source/"+source, "source/destination")
		}(source)
	}
	close(start)
	wg.Wait()
	close(errs)

	winners, conflicts := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			winners++
		case errors.Is(err, os.ErrExist):
			conflicts++
		default:
			t.Fatalf("unexpected concurrent rename error: %v", err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("rename winners=%d conflicts=%d, want one each", winners, conflicts)
	}
	reader, err := fs.Read(ctx, "source/destination")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	content := make([]byte, len("second source"))
	n, readErr := reader.ReadAt(content, 0)
	if readErr != nil && readErr != io.EOF {
		t.Fatalf("read winning rename: n=%d err=%v", n, readErr)
	}
	winningContent := string(content[:n])
	if winningContent != "first source" && winningContent != "second source" {
		t.Fatalf("destination contains unexpected source content: %q", winningContent)
	}
	_, firstErr := fs.Stat(ctx, "source/first")
	_, secondErr := fs.Stat(ctx, "source/second")
	if (firstErr == nil) == (secondErr == nil) {
		t.Fatalf("expected exactly one source path to remain; first=%v second=%v", firstErr, secondErr)
	}
}

func TestConcurrentReplacementWriterReservationHasSingleWinner(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "concurrent-replacement-writer")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	ctx := context.Background()
	fs := engine.ForUser(504)
	if err := fs.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	initial, err := fs.BeginWrite(ctx, "replace.bin", storage.WriteOptions{Mode: 0600})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := initial.WriteAt([]byte("published version"), 0); err != nil {
		t.Fatal(err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}

	const contenders = 2
	start := make(chan struct{})
	writers := make(chan storage.Writer, contenders)
	errs := make(chan error, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			writer, err := fs.BeginWrite(ctx, "replace.bin", storage.WriteOptions{PreserveExisting: true})
			if err != nil {
				errs <- err
				return
			}
			writers <- writer
		}()
	}
	close(start)
	wg.Wait()
	close(writers)
	close(errs)

	var winners []storage.Writer
	for writer := range writers {
		winners = append(winners, writer)
	}
	if len(winners) != 1 {
		for _, writer := range winners {
			_ = writer.Abort()
		}
		t.Fatalf("replacement writer winners=%d, want exactly one", len(winners))
	}
	errorCount := 0
	for err := range errs {
		if err == nil {
			t.Fatal("losing replacement writer returned a nil error")
		}
		errorCount++
	}
	if errorCount != 1 {
		_ = winners[0].Abort()
		t.Fatalf("replacement writer conflicts=%d, want 1", errorCount)
	}
	if err := winners[0].Abort(); err != nil {
		t.Fatal(err)
	}

	reader, err := fs.Read(ctx, "replace.bin")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got := make([]byte, len("published version"))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) {
		t.Fatalf("read preserved published version: n=%d err=%v", n, err)
	}
	if string(got) != "published version" {
		t.Fatalf("aborted competing replacement changed published data: %q", got)
	}
}


func TestConcurrentReaderAccessAndClosedReaderError(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "concurrent-reader-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(91)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	payload := make([]byte, 256*1024)
	for i := range payload { payload[i] = byte(i * 31) }
	writer, err := fs.BeginWrite(ctx, "concurrent.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) { t.Fatalf("write: n=%d err=%v", n, err) }
	if err := writer.Close(); err != nil { t.Fatal(err) }

	const readers = 8
	var wg sync.WaitGroup
	errs := make(chan error, readers)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			reader, err := fs.Read(ctx, "concurrent.bin")
			if err != nil { errs <- err; return }
			defer reader.Close()
			for j := 0; j < 32; j++ {
				offset := int64((seed*7919 + j*3571) % (len(payload)-4096))
				got := make([]byte, 4096)
				n, err := reader.ReadAt(got, offset)
				if err != nil || n != len(got) { errs <- fmt.Errorf("reader %d iteration %d: n=%d err=%v", seed, j, n, err); return }
				if !bytes.Equal(got, payload[offset:offset+int64(len(got))]) { errs <- fmt.Errorf("reader %d iteration %d returned incorrect bytes", seed, j); return }
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs { t.Error(err) }

	reader, err := fs.Read(ctx, "concurrent.bin")
	if err != nil { t.Fatal(err) }
	if err := reader.Close(); err != nil { t.Fatal(err) }
	if _, err := reader.ReadAt(make([]byte, 1), 0); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("ReadAt after Close error=%v, want os.ErrClosed", err)
	}
}


func TestEngineCloseAbortsActiveWriterConnections(t *testing.T) {
	dir:=privateStorageTempDir(t)
	engine,err:=Open(dir,"close-active-writer-test");if err!=nil{t.Fatal(err)}
	ctx:=context.Background();fs:=engine.ForUser(71);if err:=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	writer,err:=fs.BeginWrite(ctx,"unfinished.bin",storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
	if _,err:=writer.WriteAt([]byte("must-not-publish"),0);err!=nil{t.Fatal(err)}
	if err:=engine.Close();err!=nil{t.Fatal(err)}
	if err:=writer.Close();err!=nil{t.Fatalf("closed writer handle should be inert after engine shutdown: %v",err)}

	reopened,err:=Open(dir,"close-active-writer-test");if err!=nil{t.Fatal(err)}
	recovered:=reopened.ForUser(71)
	if _,err:=recovered.Stat(ctx,"unfinished.bin");!os.IsNotExist(err){t.Fatalf("engine shutdown published an unfinished writer: %v",err)}
	if err:=reopened.Close();err!=nil{t.Fatal(err)}
}

func TestIndependentWriterConnectionsCommitConcurrently(t *testing.T) {
	engine,err:=Open(privateStorageTempDir(t),"independent-writer-connections");if err!=nil{t.Fatal(err)};defer engine.Close()
	ctx:=context.Background();fs:=engine.ForUser(72);if err:=fs.EnsureRoot(ctx);err!=nil{t.Fatal(err)}
	const writersCount=16
	writers:=make([]*Writer,writersCount)
	for i:=0;i<writersCount;i++{
		writer,err:=fs.BeginWrite(ctx,fmt.Sprintf("parallel-%d.bin",i),storage.WriteOptions{Mode:0600});if err!=nil{t.Fatal(err)}
		writers[i]=writer.(*Writer)
		for j:=0;j<i;j++{if writers[i].db==writers[j].db{t.Fatal("writers share a Couchbase Lite database handle")}}
	}
	payloads:=make([][]byte,writersCount)
	var wg sync.WaitGroup
	errs:=make(chan error,writersCount)
	ready:=make(chan struct{},writersCount);startClose:=make(chan struct{})
	for i,writer:=range writers{
		payloads[i]=bytes.Repeat([]byte{byte(i+1)},256*1024)
		wg.Add(1)
		go func(i int,writer *Writer){
			defer wg.Done()
			n,writeErr:=writer.WriteAt(payloads[i],0)
			if writeErr==nil&&n!=len(payloads[i]){writeErr=io.ErrShortWrite}
			ready<-struct{}{};<-startClose
			if writeErr!=nil{errs<-writeErr;if err:=writer.Abort();err!=nil{errs<-err};return}
			if err:=writer.Close();err!=nil{errs<-err}
		}(i,writer)
	}
	for i:=0;i<writersCount;i++{<-ready};close(startClose)
	wg.Wait();close(errs);for err:=range errs{t.Fatal(err)}
	engine.mu.Lock();maxBatch:=engine.maxCommitBatchSize;engine.mu.Unlock()
	if maxBatch<2{t.Fatalf("concurrent writers were not committed as a batch; maximum batch size=%d",maxBatch)}
	sharedBlobCounts:=make(map[string]int)
	sharedBlobOffsets:=make(map[string]map[int64]struct{})
	for i,want:=range payloads{
		name:=fmt.Sprintf("parallel-%d.bin",i)
		reader,err:=fs.Read(ctx,name);if err!=nil{t.Fatal(err)}
		got:=make([]byte,len(want));if n,err:=reader.ReadAt(got,0);err!=nil||n!=len(got){t.Fatalf("parallel file %d read: n=%d err=%v",i,n,err)}
		if !bytes.Equal(got,want){t.Fatalf("parallel file %d content mismatch",i)}
		_ = reader.Close()
		meta,err:=fs.Stat(ctx,name);if err!=nil{t.Fatal(err)}
		body,exists,err:=engine.db.GetJSON(fs.nodeID(meta.ID));if err!=nil||!exists{t.Fatalf("read committed node %d: exists=%t err=%v",i,exists,err)}
		var stored node;if err:=json.Unmarshal(body,&stored);err!=nil{t.Fatal(err)}
		if len(stored.Extents)!=1{t.Fatalf("parallel file %d has %d extents, want one coalesced extent",i,len(stored.Extents))}
		blobKey:=string(stored.Extents[0].Blob)
		sharedBlobCounts[blobKey]++
		if sharedBlobOffsets[blobKey]==nil{sharedBlobOffsets[blobKey]=make(map[int64]struct{})}
		if _,duplicate:=sharedBlobOffsets[blobKey][stored.Extents[0].Offset];duplicate{t.Fatalf("two files share blob offset %d",stored.Extents[0].Offset)}
		sharedBlobOffsets[blobKey][stored.Extents[0].Offset]=struct{}{}
	}
	maxShared:=0
	for _,count:=range sharedBlobCounts{if count>maxShared{maxShared=count}}
	if maxShared<2{t.Fatalf("concurrent files did not share a batch blob; largest shared group=%d",maxShared)}
}

func TestSequentialWriteCoalescesAdjacentChunksIntoOneBlob(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "coalesced-write-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(92)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	payload := make([]byte, 1<<20)
	for i := range payload { payload[i] = byte(i * 17) }
	writer, err := fs.BeginWrite(ctx, "sequential.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) { t.Fatalf("write: n=%d err=%v", n, err) }
	if err := writer.Close(); err != nil { t.Fatal(err) }

	var stored *node
	if err := engine.read(func() error { var getErr error; stored, _, getErr = fs.get(fs.nodeID(mustResolveID(t, fs, "sequential.bin"))); return getErr }); err != nil {
		t.Fatal(err)
	}
	if len(stored.Chunks) != 0 { t.Fatalf("new file still has %d legacy chunk entries", len(stored.Chunks)) }
	if len(stored.Extents) != 1 { t.Fatalf("stored extents=%d, want 1", len(stored.Extents)) }
	extent := stored.Extents[0]
	if extent.Start != 0 || extent.Count != uint64(len(payload)/chunkSize) || extent.Offset != 0 { t.Fatalf("unexpected extent: %+v", extent) }
	var blobRef struct { Digest string `json:"digest"` }
	if err := json.Unmarshal(extent.Blob, &blobRef); err != nil { t.Fatal(err) }
	if blobRef.Digest == "" { t.Fatal("extent has no blob digest") }

	reader, err := fs.Read(ctx, "sequential.bin")
	if err != nil { t.Fatal(err) }
	got := make([]byte, len(payload))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read coalesced file: n=%d err=%v", n, err) }
	if !bytes.Equal(got, payload) { t.Fatal("coalesced file contents differ from uploaded payload") }
	if err := reader.Close(); err != nil { t.Fatal(err) }

	// Replacing one chunk in the middle must split the old extent without
	// losing the blob offsets for the unchanged left and right regions.
	patch := []byte("extent-patch")
	patchOffset := int64(16*chunkSize + 100)
	replacement, err := fs.BeginWrite(ctx, "sequential.bin", storage.WriteOptions{PreserveExisting:true})
	if err != nil { t.Fatal(err) }
	if n, err := replacement.WriteAt(patch, patchOffset); err != nil || n != len(patch) { t.Fatalf("patch write: n=%d err=%v", n, err) }
	if err := replacement.Close(); err != nil { t.Fatal(err) }

	var patched *node
	if err := engine.read(func() error { var getErr error; patched, _, getErr = fs.get(fs.nodeID(mustResolveID(t, fs, "sequential.bin"))); return getErr }); err != nil { t.Fatal(err) }
	if len(patched.Extents) != 3 { t.Fatalf("patched extent count=%d, want 3", len(patched.Extents)) }
	expected := append([]byte(nil), payload...)
	copy(expected[patchOffset:], patch)
	reader, err = fs.Read(ctx, "sequential.bin")
	if err != nil { t.Fatal(err) }
	got = make([]byte, len(expected))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("read patched file: n=%d err=%v", n, err) }
	if !bytes.Equal(got, expected) { t.Fatal("extent split changed bytes outside the patched range") }
	_ = reader.Close()
}

func mustResolveID(t *testing.T, fs *Filesystem, name string) string {
	t.Helper()
	n, err := fs.resolve(name)
	if err != nil { t.Fatal(err) }
	return n.ID
}


func TestConcurrentReadsDuringBatchedWriterCommits(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "concurrent-read-commit-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(404)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	seed, err := fs.BeginWrite(ctx, "stable.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if _, err := seed.WriteAt([]byte("stable"), 0); err != nil { t.Fatal(err) }
	if err := seed.Close(); err != nil { t.Fatal(err) }

	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error
	report := func(err error) {
		if err == nil { return }
		errMu.Lock()
		if firstErr == nil { firstErr = err }
		errMu.Unlock()
	}
	for readerID := 0; readerID < 4; readerID++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; iteration < 80; iteration++ {
				if _, err := fs.Stat(ctx, "stable.bin"); err != nil { report(err); return }
				reader, err := fs.Read(ctx, "stable.bin")
				if err != nil { report(err); return }
				data := make([]byte, len("stable"))
				n, readErr := reader.ReadAt(data, 0)
				closeErr := reader.Close()
				if readErr != nil || closeErr != nil || n != len(data) || string(data) != "stable" {
					report(fmt.Errorf("concurrent stable read: n=%d read=%v close=%v data=%q", n, readErr, closeErr, data))
					return
				}
			}
		}()
	}
	for index := 0; index < 24; index++ {
		name := fmt.Sprintf("batch-%02d.bin", index)
		writer, err := fs.BeginWrite(ctx, name, storage.WriteOptions{Mode:0600})
		if err != nil { t.Fatal(err) }
		payload := bytes.Repeat([]byte{byte(index)}, 64*1024)
		if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
			_ = writer.Abort()
			t.Fatalf("write %s: n=%d err=%v", name, n, err)
		}
		if err := writer.Close(); err != nil { t.Fatalf("commit %s: %v", name, err) }
	}
	wg.Wait()
	errMu.Lock()
	defer errMu.Unlock()
	if firstErr != nil { t.Fatal(firstErr) }
}

func TestDirectoryEntriesMigrateAndRemainSeparate(t *testing.T) {
    engine, err := Open(privateStorageTempDir(t), "directory-entry-index")
    if err != nil { t.Fatal(err) }
    defer engine.Close()
    fs := engine.ForUser(808)
    ctx := context.Background()
    if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
    if err := fs.Mkdir(ctx, "legacy", 0755); err != nil { t.Fatal(err) }

    parent, err := fs.resolve("legacy")
    if err != nil { t.Fatal(err) }
    childID, err := newID()
    if err != nil { t.Fatal(err) }
    now := time.Now().UnixNano()
    legacyChild := &node{Type:"fsnode",Account:fs.account,ID:childID,ParentID:parent.ID,Name:"old.txt",Mode:0600,Size:3,ModTime:now,AccessTime:now,ChangeTime:now,Revision:1}
    if err := fs.put(fs.nodeID(childID), legacyChild); err != nil { t.Fatal(err) }
    parent.Children["old.txt"] = fs.nodeID(childID)
    if err := fs.put(fs.docID(parent.ID), parent); err != nil { t.Fatal(err) }

    if err := fs.Recover(ctx); err != nil { t.Fatal(err) }
    migrated, ok, err := fs.get(fs.docID(parent.ID))
    if err != nil || !ok { t.Fatalf("read migrated directory: ok=%v err=%v",ok,err) }
    if len(migrated.Children) != 0 { t.Fatalf("legacy child map was not cleared: %d entries",len(migrated.Children)) }

    writer, err := fs.BeginWrite(ctx, "legacy/new.txt", storage.WriteOptions{Mode:0600})
    if err != nil { t.Fatal(err) }
    if n, err := writer.WriteAt([]byte("new"),0); err != nil || n != 3 { t.Fatalf("write n=%d err=%v",n,err) }
    if err := writer.Close(); err != nil { t.Fatal(err) }

    entries, err := fs.List(ctx,"legacy")
    if err != nil { t.Fatal(err) }
    if len(entries) != 2 { t.Fatalf("expected two directory entries, got %d",len(entries)) }

    if err := fs.Rename(ctx,"legacy/old.txt","legacy/moved.txt"); err != nil { t.Fatal(err) }
    if _, err := fs.Stat(ctx,"legacy/old.txt"); !errors.Is(err,os.ErrNotExist) { t.Fatalf("old path should not exist, got %v",err) }
    if _, err := fs.Stat(ctx,"legacy/moved.txt"); err != nil { t.Fatalf("renamed path missing: %v",err) }
    if err := fs.Remove(ctx,"legacy/moved.txt",false); err != nil { t.Fatal(err) }
    if err := fs.Remove(ctx,"legacy/new.txt",false); err != nil { t.Fatal(err) }
}
func TestLegacyDirectoryRenamePreservesDocumentIDAcrossParents(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "legacy-cross-parent-rename")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	fs := engine.ForUser(809)
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	if err := fs.Mkdir(ctx, "legacy", 0755); err != nil { t.Fatal(err) }
	if err := fs.Mkdir(ctx, "destination", 0755); err != nil { t.Fatal(err) }

	oldParent, err := fs.resolve("legacy")
	if err != nil { t.Fatal(err) }
	newParent, err := fs.resolve("destination")
	if err != nil { t.Fatal(err) }
	childID, err := newID()
	if err != nil { t.Fatal(err) }
	now := time.Now().UnixNano()
	child := &node{Type:"fsnode",Account:fs.account,ID:childID,ParentID:oldParent.ID,Name:"old.txt",Mode:0600,Size:3,ModTime:now,AccessTime:now,ChangeTime:now,Revision:1}
	if err := fs.put(fs.nodeID(childID), child); err != nil { t.Fatal(err) }
	oldParent.Children["old.txt"] = fs.nodeID(childID)
	if err := fs.put(fs.docID(oldParent.ID), oldParent); err != nil { t.Fatal(err) }

	if err := fs.Rename(ctx, "legacy/old.txt", "destination/moved.txt"); err != nil { t.Fatal(err) }
	movedParent, ok, err := fs.get(fs.docID(newParent.ID))
	if err != nil || !ok { t.Fatalf("read destination directory: ok=%v err=%v", ok, err) }
	if got, want := movedParent.Children["moved.txt"], fs.nodeID(childID); got != want {
		t.Fatalf("legacy destination map contains %q, want stable document ID %q", got, want)
	}
	if _, err := fs.Stat(ctx, "destination/moved.txt"); err != nil { t.Fatalf("stat moved legacy file: %v", err) }
	if err := fs.Recover(ctx); err != nil { t.Fatalf("recover renamed legacy namespace: %v", err) }
	if _, err := fs.Stat(ctx, "destination/moved.txt"); err != nil { t.Fatalf("stat migrated file: %v", err) }
	if _, err := fs.Stat(ctx, "legacy/old.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old legacy path should not exist, got %v", err)
	}
}

func TestRecoverOnceSerializesConcurrentSessions(t *testing.T) {
    engine, err := Open(privateStorageTempDir(t), "recover-once")
    if err != nil { t.Fatal(err) }
    defer engine.Close()
    fs := engine.ForUser(919)
    ctx := context.Background()
    if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

    const clients = 12
    start := make(chan struct{})
    errs := make(chan error, clients)
    var wg sync.WaitGroup
    for i := 0; i < clients; i++ {
        wg.Add(1)
        go func() {
            defer wg.Done()
            <-start
            errs <- fs.RecoverOnce(ctx)
        }()
    }
    close(start)
    wg.Wait()
    close(errs)
    for err := range errs { if err != nil { t.Fatal(err) } }

    root, err := fs.resolve("")
    if err != nil { t.Fatal(err) }
    id, err := newID()
    if err != nil { t.Fatal(err) }
    stageID := "stage::recover-once"
    if err := engine.db.PutJSON(stageID, []byte(`{"type":"fsstage"}`)); err != nil { t.Fatal(err) }
    now := time.Now().UnixNano()
    stale := &node{Type:"fsnode",Account:fs.account,ID:id,ParentID:root.ID,Name:"stale",Mode:0600,ModTime:now,AccessTime:now,ChangeTime:now,Revision:1,Writer:&writerReservation{ID:"expired",StageID:stageID,Expires:now-1}}
    if err := fs.put(fs.nodeID(id), stale); err != nil { t.Fatal(err) }
    if err := fs.putEntryTo(engine.db,root.ID,"stale",fs.nodeID(id)); err != nil { t.Fatal(err) }

    if err := fs.RecoverOnce(ctx); err != nil { t.Fatal(err) }
    unchanged, ok, err := fs.get(fs.nodeID(id))
    if err != nil || !ok { t.Fatalf("read stale node: ok=%v err=%v",ok,err) }
    if unchanged.Writer == nil { t.Fatal("RecoverOnce unexpectedly rescanned an already recovered account") }

    if err := fs.Recover(ctx); err != nil { t.Fatal(err) }
    recovered, ok, err := fs.get(fs.nodeID(id))
    if err != nil || !ok { t.Fatalf("read recovered node: ok=%v err=%v",ok,err) }
    if recovered.Writer != nil { t.Fatal("explicit recovery did not reclaim expired writer") }
}


func TestDirectoryEntryCacheTracksNamespaceMutations(t *testing.T) {
    engine, err := Open(privateStorageTempDir(t), "directory-entry-cache")
    if err != nil { t.Fatal(err) }
    defer engine.Close()

    fs := engine.ForUser(909)
    ctx := context.Background()
    if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
    if err := fs.Mkdir(ctx, "cached", 0755); err != nil { t.Fatal(err) }

    writer, err := fs.BeginWrite(ctx, "cached/file.txt", storage.WriteOptions{Mode:0600})
    if err != nil { t.Fatal(err) }
    if n, err := writer.WriteAt([]byte("cache"), 0); err != nil || n != 5 {
        t.Fatalf("write n=%d err=%v", n, err)
    }
    if err := writer.Close(); err != nil { t.Fatal(err) }

    parent, err := fs.resolve("cached")
    if err != nil { t.Fatal(err) }
    oldKey := fs.entryDocID(parent.ID, "file.txt")
    if _, err := fs.resolve("cached/file.txt"); err != nil { t.Fatal(err) }
    if cached, ok := engine.cachedEntry(oldKey); !ok || cached == "" {
        t.Fatal("directory entry lookup did not populate cache")
    }

    if err := fs.Rename(ctx, "cached/file.txt", "cached/renamed.txt"); err != nil { t.Fatal(err) }
    if _, ok := engine.cachedEntry(oldKey); ok {
        t.Fatal("rename left stale source entry in cache")
    }
    newKey := fs.entryDocID(parent.ID, "renamed.txt")
    if _, err := fs.resolve("cached/renamed.txt"); err != nil { t.Fatal(err) }
    if _, ok := engine.cachedEntry(newKey); !ok {
        t.Fatal("renamed entry was not cached after lookup")
    }

    if err := fs.Remove(ctx, "cached/renamed.txt", false); err != nil { t.Fatal(err) }
    if _, ok := engine.cachedEntry(newKey); ok {
        t.Fatal("remove left stale entry in cache")
    }
    if _, err := fs.Stat(ctx, "cached/renamed.txt"); !errors.Is(err, os.ErrNotExist) {
        t.Fatalf("removed path should not exist, got %v", err)
    }
}


func TestDirectoryEntryCacheRemainsBounded(t *testing.T) {
    engine := &Engine{}
    firstKey := "entry::first"
    engine.cacheEntry(firstKey, "node-first")
    for i := 0; i < maxCachedDirectoryEntries; i++ {
        engine.cacheEntry(fmt.Sprintf("entry::%d", i), fmt.Sprintf("node-%d", i))
    }
    engine.entryCacheMu.RLock()
    count := len(engine.entryCache)
    engine.entryCacheMu.RUnlock()
    if count > maxCachedDirectoryEntries {
        t.Fatalf("entry cache exceeded limit: %d > %d", count, maxCachedDirectoryEntries)
    }
    if _, ok := engine.cachedEntry(firstKey); ok {
        t.Fatal("cache did not evict old entries when reaching its bound")
    }
    if _, ok := engine.cachedEntry(fmt.Sprintf("entry::%d", maxCachedDirectoryEntries-1)); !ok {
        t.Fatal("most recent cache entry was not retained")
    }
}


func TestBeginWriteRequireExistingAndAtomicExclusiveSemantics(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "require-existing-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	fs := engine.ForUser(77)
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	if _, err := fs.BeginWrite(ctx, "missing.bin", storage.WriteOptions{RequireExisting: true}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open without create on missing path returned %v, want os.ErrNotExist", err)
	}

	created, err := fs.BeginWrite(ctx, "existing.bin", storage.WriteOptions{Mode: 0600})
	if err != nil { t.Fatal(err) }
	if _, err := created.WriteAt([]byte("seed"), 0); err != nil { t.Fatal(err) }
	if err := created.Close(); err != nil { t.Fatal(err) }

	reopened, err := fs.BeginWrite(ctx, "existing.bin", storage.WriteOptions{RequireExisting: true, PreserveExisting: true})
	if err != nil { t.Fatalf("open existing path without create: %v", err) }
	if err := reopened.Abort(); err != nil { t.Fatal(err) }

	if _, err := fs.BeginWrite(ctx, "existing.bin", storage.WriteOptions{Exclusive: true}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create on existing path returned %v, want os.ErrExist", err)
	}
}


func TestResolveRejectsCrossAccountNodeDocumentReference(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "cross-account-entry-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	fs := engine.ForUser(77)
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	if err := engine.db.PutJSON("node::88::foreign", []byte(`{"type":"fsnode","account":"88","id":"foreign"}`)); err != nil {
		t.Fatal(err)
	}
	if err := engine.db.PutJSON(fs.entryDocID(fs.rootID(), "escape"), []byte(`{"type":"fsentry","nodeId":"node::88::foreign"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ctx, "escape"); err == nil {
		t.Fatal("cross-account directory entry resolved successfully")
	}
}


func TestFilesystemListUsesJoinedNodeSnapshots(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "list-joined-nodes-test")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(73)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	for _, name := range []string{"alpha.txt", "beta.txt", "gamma.txt"} {
		writer, err := fs.BeginWrite(ctx, name, storage.WriteOptions{Mode:0640})
		if err != nil { t.Fatal(err) }
		if _, err := writer.WriteAt([]byte(name), 0); err != nil { t.Fatal(err) }
		if err := writer.Close(); err != nil { t.Fatal(err) }
	}
	entries, err := fs.List(ctx, "")
	if err != nil { t.Fatal(err) }
	if len(entries) != 3 { t.Fatalf("listed %d entries, want 3: %#v", len(entries), entries) }
	for i, want := range []string{"alpha.txt", "beta.txt", "gamma.txt"} {
		if entries[i].Name != want { t.Fatalf("entry[%d]=%q want %q", i, entries[i].Name, want) }
		if entries[i].Metadata.Size != int64(len(want)) { t.Fatalf("entry %q size=%d want %d", want, entries[i].Metadata.Size, len(want)) }
	}
}


func TestFilesystemListMetadataProjectionMatchesStat(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "directory-metadata-projection")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	fs := engine.ForUser(9106)
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }
	if err := fs.Mkdir(ctx, "listing", 0750); err != nil { t.Fatal(err) }
	if err := fs.Mkdir(ctx, "listing/subdir", 0710); err != nil { t.Fatal(err) }
	writer, err := fs.BeginWrite(ctx, "listing/alpha.bin", storage.WriteOptions{Mode:0640})
	if err != nil { t.Fatal(err) }
	payload := []byte("metadata projection")
	if n, err := writer.WriteAt(payload, 0); err != nil || n != len(payload) {
		_ = writer.Abort()
		t.Fatalf("write metadata fixture: n=%d err=%v", n, err)
	}
	if err := writer.Close(); err != nil { t.Fatal(err) }

	entries, err := fs.List(ctx, "listing")
	if err != nil { t.Fatal(err) }
	if len(entries) != 2 { t.Fatalf("listed %d entries, want 2", len(entries)) }
	for _, entry := range entries {
		want, err := fs.Stat(ctx, "listing/"+entry.Name)
		if err != nil { t.Fatalf("stat %q: %v", entry.Name, err) }
		if entry.Metadata != want {
			t.Errorf("listed metadata for %q differs from Stat:\nlist: %#v\nstat: %#v", entry.Name, entry.Metadata, want)
		}
	}
	if entries[0].Name != "alpha.bin" || entries[1].Name != "subdir" {
		t.Fatalf("directory entries are not sorted: %#v", entries)
	}
}

func benchmarkDirectoryListingFixture(b *testing.B, count int) (*Engine, *Filesystem) {
	b.Helper()
	dir := b.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { b.Fatalf("secure directory-list benchmark root: %v", err) }
	engine, err := Open(dir, "directory-list-benchmark")
	if err != nil { b.Fatal(err) }
	fs := engine.ForUser(9107)
	ctx := context.Background()
	if err := fs.EnsureRoot(ctx); err != nil { b.Fatal(err) }
	if err := fs.Mkdir(ctx, "listing", 0750); err != nil { b.Fatal(err) }
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("listing/entry-%04d.dat", i)
		writer, err := fs.BeginWrite(ctx, name, storage.WriteOptions{Mode:0640})
		if err != nil { b.Fatalf("create %s: %v", name, err) }
		if _, err := writer.WriteAt([]byte("x"), 0); err != nil { _ = writer.Abort(); b.Fatalf("write %s: %v", name, err) }
		if err := writer.Close(); err != nil { b.Fatalf("publish %s: %v", name, err) }
	}
	b.Cleanup(func() { if err := engine.Close(); err != nil { b.Errorf("close listing benchmark engine: %v", err) } })
	return engine, fs
}

// BenchmarkFilesystemDirectoryList compares native C document retrieval
// against the former per-child GetJSON path on the same 256-entry namespace.
func BenchmarkFilesystemDirectoryList(b *testing.B) {
	const entryCount = 256
	b.Run("native-c-document-fetch", func(b *testing.B) {
		_, fs := benchmarkDirectoryListingFixture(b, entryCount)
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			entries, err := fs.List(ctx, "listing")
			if err != nil { b.Fatal(err) }
			if len(entries) != entryCount { b.Fatalf("listed %d entries, want %d", len(entries), entryCount) }
		}
	})
	b.Run("per-child-document-fetch", func(b *testing.B) {
		engine, fs := benchmarkDirectoryListingFixture(b, entryCount)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			err := engine.read(func() error {
				dir, err := fs.resolve("listing")
				if err != nil { return err }
				children, err := engine.db.ListChildren(fs.account, dir.ID)
				if err != nil { return err }
				seen := make(map[string]struct{}, len(children)+len(dir.Children))
				entries := make([]storage.Entry, 0, len(children)+len(dir.Children))
				for _, child := range children {
					node, ok, err := fs.get(child.NodeID)
					if err != nil { return err }
					if !ok { return fmt.Errorf("directory entry %q references a missing node", child.Name) }
					seen[child.Name] = struct{}{}
					entries = append(entries, storage.Entry{Name:child.Name, Metadata:metadata(node)})
				}
				for child, id := range dir.Children {
					if _, ok := seen[child]; ok { continue }
					node, found, err := fs.get(id)
					if err != nil { return err }
					if !found { return fmt.Errorf("legacy directory entry %q references a missing node", child) }
					entries = append(entries, storage.Entry{Name:child, Metadata:metadata(node)})
				}
				sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
				if len(entries) != entryCount { return fmt.Errorf("listed %d entries, want %d", len(entries), entryCount) }
				return nil
			})
			if err != nil { b.Fatal(err) }
		}
	})
}


func TestSortedChunkIndexFindsNextSparseChunkAndBlobExtent(t *testing.T) {
	chunks := map[uint64]json.RawMessage{
		9: json.RawMessage(`{}`),
		2: json.RawMessage(`{}`),
		7: json.RawMessage(`{}`),
	}
	indexes := sortedChunkIndexes(chunks)
	want := []uint64{2, 7, 9}
	if len(indexes) != len(want) {
		t.Fatalf("chunk index length=%d want=%d", len(indexes), len(want))
	}
	for i := range want {
		if indexes[i] != want[i] {
			t.Fatalf("chunk indexes=%v want=%v", indexes, want)
		}
	}

	extents := []blobExtent{{Start: 5, Count: 2}, {Start: 12, Count: 3}}
	for _, tc := range []struct {
		index uint64
		want uint64
		found bool
	}{
		{index: 0, want: 2, found: true},
		{index: 2, want: 5, found: true},
		{index: 5, want: 7, found: true},
		{index: 9, want: 12, found: true},
		{index: 12, want: ^uint64(0), found: false},
	} {
		got, found := nextStoredChunkSorted(indexes, extents, tc.index)
		if got != tc.want || found != tc.found {
			t.Errorf("nextStoredChunkSorted(%d)=(%d,%t), want (%d,%t)", tc.index, got, found, tc.want, tc.found)
		}
	}
}


func TestConcurrentRecoverAndWriterCloseSynchronizeRegistry(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "recover-writer-registry-race")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	fs := engine.ForUser(91)
	if err := fs.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	writer, err := fs.BeginWrite(ctx, "pending.bin", storage.WriteOptions{Mode: 0600})
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("pending"), 0); err != nil { t.Fatal(err) }
	if err := writer.Sync(); err != nil { t.Fatal(err) }

	parent, found, err := fs.get(fs.rootID())
	if err != nil || !found { t.Fatalf("load root: found=%t err=%v", found, err) }
	reservation := parent.Reservations["pending.bin"]
	reservation.Expires = time.Now().Add(-time.Minute).UnixNano()
	parent.Reservations["pending.bin"] = reservation
	if err := fs.put(fs.rootID(), parent); err != nil { t.Fatal(err) }

	start := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-start; results <- fs.Recover(ctx) }()
	go func() { <-start; results <- writer.Close() }()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil { t.Fatalf("concurrent operation: %v", err) }
	}
	if _, err := fs.Stat(ctx, "pending.bin"); err != nil {
		t.Fatalf("published file missing after concurrent recovery/close: %v", err)
	}
}


func BenchmarkNextStoredChunkLookup(b *testing.B) {
	chunks := make(map[uint64]json.RawMessage, 4096)
	for i := uint64(0); i < 4096; i++ {
		chunks[i*2] = json.RawMessage(`{}`)
	}
	indexes := sortedChunkIndexes(chunks)
	b.Run("map-scan", func(b *testing.B) {
		b.ReportAllocs()
		var sum uint64
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			next, found := nextStoredChunk(chunks, nil, nil, uint64((i%4096)*2+1))
			if found { sum += next }
		}
		_ = sum
	})
	b.Run("sorted-index", func(b *testing.B) {
		b.ReportAllocs()
		var sum uint64
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			next, found := nextStoredChunkSorted(indexes, nil, uint64((i%4096)*2+1))
			if found { sum += next }
		}
		_ = sum
	})
}
