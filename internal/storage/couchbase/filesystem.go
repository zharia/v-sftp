// Package couchbase implements the application storage contract on Couchbase Lite C.
// File bytes are stored as Couchbase Lite blobs; filesystem nodes and chunk maps
// are Couchbase Lite documents.
package couchbase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	native "codelabs.co.zm/v-sftp/internal/couchbase"
	"codelabs.co.zm/v-sftp/internal/storage"
)

const chunkSize = 32 * 1024
const maxBlobRunSize = 16 * 1024 * 1024
const maxBlobRunChunks = maxBlobRunSize / chunkSize
const blobStreamSmallBufferSize = 128 * 1024
const blobStreamBufferSize = 1024 * 1024
const blobStreamLargeBufferSize = 4 * 1024 * 1024

var chunkBufferPool = sync.Pool{New:func()any{return make([]byte,chunkSize)}}
var blobStreamSmallBufferPool = sync.Pool{New:func()any{return make([]byte,0,blobStreamSmallBufferSize)}}
var blobStreamBufferPool = sync.Pool{New:func()any{return make([]byte,0,blobStreamBufferSize)}}
var blobStreamLargeBufferPool = sync.Pool{New:func()any{return make([]byte,0,blobStreamLargeBufferSize)}}

func acquireChunkBuffer()[]byte{
	// Buffers are scrubbed when returned to the pool. Do not clear them again
	// on acquisition; full-chunk writes overwrite every byte before use.
	return chunkBufferPool.Get().([]byte)[:chunkSize]
}
func releaseChunkBuffer(buffer []byte){
	if cap(buffer)!=chunkSize{return}
	clear(buffer)
	chunkBufferPool.Put(buffer[:chunkSize])
}
const writerLease = 24 * time.Hour

// Match the bounded writer pool to the coordinator's maximum batch so active
// SFTP writers are not artificially capped at four before commit batching.
const writerDBPoolSize = 16
const writerCommitBatchSize = 16
// With 8/16 benchmark clients, allow enough ready writers to accumulate into
// a durable transaction. This is intentionally tested against the same
// OpenSSH workload; revert if it worsens throughput or latency.
const writerCommitBatchWindow = 4 * time.Millisecond

type writerCommitRequest struct {
	writer *Writer
	result chan error
}

var (
	errConcurrentWriteConflict = errors.New("concurrent write conflict")
	errWriterStageLeaseLost = errors.New("writer stage lease lost")
)

type Engine struct {
	db *native.Database
	commitDB *native.Database
	fullSync bool
	commitQueue chan *writerCommitRequest
	commitDone chan struct{}
	writerPool chan *native.Database
	writerWG sync.WaitGroup
	dbWriteMu sync.RWMutex
	blobWriterMu sync.Mutex
	entryCacheMu sync.RWMutex
	entryCache map[string]string
	directoryCache *directoryListingCache
	maxCommitBatchSize int
	commitBatchCount uint64
	committedWriterCount uint64
	processLock func() error
	mu sync.Mutex
	recoveryMu sync.Mutex
	recoveredAccounts map[string]bool
	recoveryLocks map[string]*sync.Mutex
	closed bool
	closeErr error
	closeDone chan struct{}
	closedFlag atomic.Bool
	writers map[string]*Writer
}

type pendingParentUpdate struct {
	fs *Filesystem
	value *node
}

type Filesystem struct {
	engine *Engine
	account string
}

type node struct {
	Type string `json:"type"`
	Account string `json:"account"`
	ID string `json:"id"`
	ParentID string `json:"parentId,omitempty"`
	Name string `json:"name"`
	Directory bool `json:"directory"`
	Mode uint32 `json:"mode"`
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
	Size int64 `json:"size"`
	ModTime int64 `json:"modTime"`
	Expires int64 `json:"expires,omitempty"`
	AccessTime int64 `json:"accessTime"`
	ChangeTime int64 `json:"changeTime"`
	Revision uint64 `json:"revision"`
	Chunks map[uint64]json.RawMessage `json:"chunks,omitempty"`
	Extents []blobExtent `json:"extents,omitempty"`
	Children map[string]string `json:"children,omitempty"`
	Reservations map[string]writerReservation `json:"reservations,omitempty"`
	Writer *writerReservation `json:"writer,omitempty"`
}
type blobExtent struct {
	Start uint64 `json:"start"`
	Count uint64 `json:"count"`
	Blob json.RawMessage `json:"blob"`
	Offset int64 `json:"offset,omitempty"`
}

func findBlobExtent(extents []blobExtent, index uint64) (blobExtent, bool) {
	i := sort.Search(len(extents), func(i int) bool { return extents[i].Start+extents[i].Count > index })
	if i < len(extents) && extents[i].Start <= index { return extents[i], true }
	return blobExtent{}, false
}

func hasStoredChunk(chunks map[uint64]json.RawMessage, extents []blobExtent, index uint64) bool {
	if _, ok := chunks[index]; ok { return true }
	_, ok := findBlobExtent(extents, index)
	return ok
}

func storedChunkSpan(extents []blobExtent, index, within uint64) int64 {
	if extent, ok := findBlobExtent(extents, index); ok {
		remaining := extent.Count - (index - extent.Start)
		return int64(remaining)*chunkSize - int64(within)
	}
	return int64(chunkSize) - int64(within)
}

func nextStoredChunk(chunks map[uint64]json.RawMessage, extents []blobExtent, dirty map[int64][]byte, index uint64) (uint64, bool) {
	next := ^uint64(0)
	found := false
	for candidate := range chunks {
		if candidate > index && (!found || candidate < next) { next, found = candidate, true }
	}
	for candidate := range dirty {
		if candidate >= 0 && uint64(candidate) > index && (!found || uint64(candidate) < next) { next, found = uint64(candidate), true }
	}
	i := sort.Search(len(extents), func(i int) bool { return extents[i].Start > index })
	if i < len(extents) && (!found || extents[i].Start < next) { next, found = extents[i].Start, true }
	return next, found
}

// sortedChunkIndexes builds an immutable sparse-chunk index for committed
// readers. ReadAt may cross many holes; scanning the chunk map for the next
// populated chunk on every hole made sparse reads O(holes × populated chunks).
func sortedChunkIndexes(chunks map[uint64]json.RawMessage) []uint64 {
	indexes := make([]uint64, 0, len(chunks))
	for index := range chunks { indexes = append(indexes, index) }
	sort.Slice(indexes, func(i, j int) bool { return indexes[i] < indexes[j] })
	return indexes
}

func nextStoredChunkSorted(chunks []uint64, extents []blobExtent, index uint64) (uint64, bool) {
	next := ^uint64(0)
	found := false
	chunkAt := sort.Search(len(chunks), func(i int) bool { return chunks[i] > index })
	if chunkAt < len(chunks) { next, found = chunks[chunkAt], true }
	extentAt := sort.Search(len(extents), func(i int) bool { return extents[i].Start > index })
	if extentAt < len(extents) && (!found || extents[extentAt].Start < next) {
		next, found = extents[extentAt].Start, true
	}
	return next, found
}

func truncateExtents(extents []blobExtent, keep uint64) []blobExtent {
	out := make([]blobExtent, 0, len(extents))
	for _, extent := range extents {
		if extent.Start >= keep { continue }
		end := extent.Start + extent.Count
		if end > keep { extent.Count = keep - extent.Start }
		if extent.Count > 0 { out = append(out, extent) }
	}
	return out
}

func replaceExtentRange(extents []blobExtent, start, count uint64, replacement blobExtent) []blobExtent {
	if count == 0 { return extents }
	end := start + count
	out := make([]blobExtent, 0, len(extents)+1)
	for _, extent := range extents {
		extentEnd := extent.Start + extent.Count
		if extentEnd <= start || extent.Start >= end { out = append(out, extent); continue }
		if extent.Start < start {
			left := extent
			left.Count = start - extent.Start
			out = append(out, left)
		}
		if extentEnd > end {
			right := extent
			delta := end - extent.Start
			right.Start = end
			right.Count = extentEnd - end
			right.Offset += int64(delta) * chunkSize
			out = append(out, right)
		}
	}
	out = append(out, replacement)
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}


type directoryEntry struct {
    Type string `json:"type"`
    Account string `json:"account"`
    ParentID string `json:"parentId"`
    Name string `json:"name"`
    NodeID string `json:"nodeId"`
}

type writerReservation struct {
	ID string `json:"id"`
	Expires int64 `json:"expires"`
	StageID string `json:"stageId"`
	TargetParentID string `json:"targetParentId,omitempty"`
	TargetName string `json:"targetName,omitempty"`
}

func Open(directory, databaseName string) (*Engine, error) {
	return open(directory, databaseName, true)
}

func open(directory, databaseName string, fullSync bool) (*Engine, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("resolve Couchbase Lite directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0700); err != nil {
		return nil, fmt.Errorf("create Couchbase Lite directory: %w", err)
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, fmt.Errorf("canonicalise Couchbase Lite directory: %w", err)
	}
	directory = canonical
	release,err:=acquireProcessLock(directory);if err!=nil{return nil,err}
	db,err:=native.OpenWithFullSync(directory,databaseName,fullSync);if err!=nil{_ = release();return nil,err}
	commitDB,err:=native.OpenWithFullSync(directory,databaseName,fullSync);if err!=nil{_ = db.Close();_ = release();return nil,fmt.Errorf("open Couchbase Lite commit connection: %w",err)}
	pool:=make(chan *native.Database,writerDBPoolSize)
	for i:=0;i<writerDBPoolSize;i++{
		writerDB,openErr:=native.OpenWithFullSync(directory,databaseName,fullSync)
		if openErr!=nil{
			for len(pool)>0{if prior:=<-pool;prior!=nil{_ = prior.Close()}}
			_ = commitDB.Close();_ = db.Close();_ = release()
			return nil,fmt.Errorf("open Couchbase Lite writer connection %d: %w",i+1,openErr)
		}
		pool<-writerDB
	}
	e:=&Engine{db:db,commitDB:commitDB,commitQueue:make(chan *writerCommitRequest,128),commitDone:make(chan struct{}),writerPool:pool,processLock:release,closeDone:make(chan struct{}),writers:make(map[string]*Writer),recoveredAccounts:make(map[string]bool),recoveryLocks:make(map[string]*sync.Mutex),fullSync:fullSync,directoryCache:newDirectoryListingCache()}
	go e.runWriterCommitter()
	return e,nil
}

func (e *Engine) ForUser(userID int) *Filesystem {
	return &Filesystem{engine:e, account:fmt.Sprintf("%d", userID)}
}

func (e *Engine) Ping() error {
	return e.read(func() error { _, _, err := e.db.GetJSON("v-sftp:health"); return err })
}

func (e *Engine) Close() error {
	e.mu.Lock()
	if e.closed {
		done := e.closeDone
		e.mu.Unlock()
		if done != nil {
			<-done
		}
		e.mu.Lock()
		closeErr := e.closeErr
		e.mu.Unlock()
		return closeErr
	}
	e.closed = true
	e.closedFlag.Store(true)
	active := make([]*Writer, 0, len(e.writers))
	for _, writer := range e.writers {
		active = append(active, writer)
	}
	e.mu.Unlock()

	var closeErr error
	for _, writer := range active {
		if err := writer.Abort(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("abort active writer during engine close: %w", err))
			if forceErr := writer.forceClose(); forceErr != nil {
				closeErr = errors.Join(closeErr, fmt.Errorf("force-close active writer during engine close: %w", forceErr))
			}
		}
	}

	e.writerWG.Wait()
	close(e.commitQueue)
	<-e.commitDone

	e.mu.Lock()
	for {
		select {
		case writerDB := <-e.writerPool:
			if writerDB != nil {
				if err := writerDB.Close(); err != nil {
					closeErr = errors.Join(closeErr, fmt.Errorf("close Couchbase Lite writer connection: %w", err))
				}
			}
		default:
			goto writerPoolDrained
		}
	}

writerPoolDrained:
	if err := e.commitDB.Close(); err != nil {
		closeErr = errors.Join(closeErr, fmt.Errorf("close Couchbase Lite commit connection: %w", err))
	}
	if err := e.db.Close(); err != nil {
		closeErr = errors.Join(closeErr, fmt.Errorf("close Couchbase Lite read connection: %w", err))
	}
	if e.processLock != nil {
		if err := e.processLock(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("release Couchbase Lite process lock: %w", err))
		}
		e.processLock = nil
	}
	e.closeErr = closeErr
	if e.closeDone != nil {
		close(e.closeDone)
	}
	e.mu.Unlock()
	return closeErr
}

func writerNodeKey(account, nodeID string) string { return "node:"+account+":"+nodeID }
func writerNameKey(account, parentID, name string) string { return "name:"+account+":"+parentID+":"+name }

func (e *Engine) releaseWriter(writer *Writer) {
	e.mu.Lock()
	for key, active := range e.writers { if active == writer { delete(e.writers,key) } }
	e.mu.Unlock()
}

func(e *Engine) commitWriter(w *Writer)error{
	request:=&writerCommitRequest{writer:w,result:make(chan error,1)}
	e.commitQueue<-request
	return <-request.result
}

func(e *Engine) runWriterCommitter(){
	defer close(e.commitDone)
	for{
		first,ok:=<-e.commitQueue
		if !ok{return}
		batch:=[]*writerCommitRequest{first}
		e.mu.Lock();activeWriters:=len(e.writers);e.mu.Unlock()
		queueClosed:=false
		if activeWriters>1{
			timer:=time.NewTimer(writerCommitBatchWindow)
		collect:
			for len(batch)<writerCommitBatchSize{
				select{
				case request,ok:=<-e.commitQueue:
					if !ok{queueClosed=true;break collect}
					batch=append(batch,request)
				case <-timer.C:
					break collect
				}
			}
			if !timer.Stop(){select{case <-timer.C:default:}}
		}
		e.commitWriterBatch(batch)
		if queueClosed{return}
	}
}

type batchExtentUpdate struct {
    writer *Writer
    start uint64
    count uint64
    offset int64
}

// flushDirtyChunksBatch stores small concurrent uploads in one shared blob.
// Each file retains its own logical extents, pointing at disjoint byte ranges
// in that blob. This amortises blob creation/finalisation across the commit
// batch without changing file contents or weakening transaction durability.
func (e *Engine) flushDirtyChunksBatch(db *native.Database, writers []*Writer) error {
    totalBytes := 0
    for _, w := range writers {
        for range w.dirty { totalBytes += chunkSize }
    }
    if totalBytes == 0 { return nil }
    if totalBytes > maxBlobRunSize { return fmt.Errorf("batch blob size %d exceeds coalescing limit %d", totalBytes, maxBlobRunSize) }

    pool := &blobStreamSmallBufferPool
    if totalBytes > blobStreamLargeBufferSize { pool = &blobStreamLargeBufferPool
    } else if totalBytes > blobStreamBufferSize { pool = &blobStreamLargeBufferPool
    } else if totalBytes > blobStreamSmallBufferSize { pool = &blobStreamBufferPool }
    buffer := pool.Get().([]byte)[:0]
    if cap(buffer) < min(totalBytes, blobStreamLargeBufferSize) {
        buffer = make([]byte, 0, min(totalBytes, blobStreamLargeBufferSize))
    }
    highWater := 0
    defer func() { clear(buffer[:highWater]); pool.Put(buffer[:0]) }()

    e.blobWriterMu.Lock()
    blobWriter, err := db.NewBlobWriter()
    e.blobWriterMu.Unlock()
    if err != nil { return err }
    writerOpen := true
    defer func() { if writerOpen { blobWriter.Close() } }()

    flush := func() error {
        if len(buffer) == 0 { return nil }
        if err := blobWriter.Write(buffer); err != nil { return err }
        if len(buffer) > highWater { highWater = len(buffer) }
        buffer = buffer[:0]
        return nil
    }

    updates := make(map[*Writer][]batchExtentUpdate, len(writers))
    var blobOffset int64
    for _, w := range writers {
        if len(w.dirty) == 0 { continue }
        indices := make([]int64, 0, len(w.dirty))
        for index := range w.dirty { indices = append(indices, index) }
        sort.Slice(indices, func(i, j int) bool { return indices[i] < indices[j] })
        for first := 0; first < len(indices); {
            last := first + 1
            for last < len(indices) && indices[last] == indices[last-1]+1 { last++ }
            startOffset := blobOffset
            for i := first; i < last; i++ {
                chunk := w.dirty[indices[i]]
                if len(chunk) != chunkSize {
                    return fmt.Errorf("dirty chunk %d has length %d, expected %d", indices[i], len(chunk), chunkSize)
                }
                if len(buffer)+len(chunk) > cap(buffer) {
                    if err := flush(); err != nil { return err }
                }
                buffer = append(buffer, chunk...)
                if len(buffer) > highWater { highWater = len(buffer) }
                blobOffset += int64(len(chunk))
            }
            updates[w] = append(updates[w], batchExtentUpdate{
                writer: w, start: uint64(indices[first]), count: uint64(last-first), offset: startOffset,
            })
            first = last
        }
    }
    if err := flush(); err != nil { return err }

    e.blobWriterMu.Lock()
    sharedBlob, err := blobWriter.FinishObject()
    e.blobWriterMu.Unlock()
    writerOpen = false
    if err != nil { return err }

    retained := make(map[*Writer]*native.Blob, len(updates))
    for w := range updates {
        blob, retainErr := sharedBlob.Retain()
        if retainErr != nil {
            for _, prior := range retained { prior.Close() }
            sharedBlob.Close()
            return retainErr
        }
        retained[w] = blob
    }
    sharedBlob.Close()

    for _, w := range writers {
        if len(w.dirty) == 0 { continue }
        blobIndex := len(w.pendingBlobs)
        w.pendingBlobs = append(w.pendingBlobs, retained[w])
        blobJSON, marshalErr := json.Marshal(struct { Index int `json:"__v_sftp_blob_index"` }{Index: blobIndex})
        if marshalErr != nil { return marshalErr }
        for _, update := range updates[w] {
            w.extents = replaceExtentRange(w.extents, update.start, update.count, blobExtent{
                Start: update.start, Count: update.count, Blob: json.RawMessage(blobJSON), Offset: update.offset,
            })
        }
        for index := range w.dirty { delete(w.chunks, uint64(index)) }
        w.commitPrepared = true
    }
    return nil
}

func(e *Engine) commitWriterBatch(batch []*writerCommitRequest){
	// CBLBlob objects are database-instance-bound. Create and finish their
	// streams on commitDB so they can be attached in the same atomic transaction.
	// Database-handle calls are serialized; independent stream writes run in parallel.
	prepareErrors:=make([]error,len(batch))
	var prepareWG sync.WaitGroup
	for i,request:=range batch{
		prepareWG.Add(1)
		go func(index int,request *writerCommitRequest){
			defer prepareWG.Done()
			prepareErrors[index]=request.writer.prepareCommit()
		}(i,request)
	}
	prepareWG.Wait()
	prepared:=make([]*writerCommitRequest,0,len(batch))
	for i,request:=range batch{
		if prepareErrors[i]!=nil{request.result<-prepareErrors[i];continue}
		prepared=append(prepared,request)
	}
	if len(prepared)==0{
		e.mu.Lock();e.commitBatchCount++;e.mu.Unlock()
		return
	}

	// Small concurrent uploads share one content-addressed blob. Larger
	// batches retain the parallel per-writer streaming path to cap memory and
	// blob size. Every file still publishes its own extent metadata atomically.
	dirtyWriters:=make([]*Writer,0,len(prepared))
	totalDirtyBytes:=0
	for _,request:=range prepared{
		w:=request.writer
		if w.commitPrepared{continue}
		if len(w.dirty)>0{
			dirtyWriters=append(dirtyWriters,w)
			totalDirtyBytes+=len(w.dirty)*chunkSize
		}
	}
	if totalDirtyBytes<=maxBlobRunSize{
		if err:=e.flushDirtyChunksBatch(e.commitDB,dirtyWriters);err!=nil{
			for _,request:=range prepared{request.result<-err}
			return
		}
		for _,request:=range prepared{if !request.writer.commitPrepared{request.writer.commitPrepared=true}}
	}else{
		blobErrors:=make([]error,len(prepared))
		var blobWG sync.WaitGroup
		for i,request:=range prepared{
			if request.writer.commitPrepared{continue}
			blobWG.Add(1)
			go func(index int,request *writerCommitRequest){
				defer blobWG.Done()
				err:=request.writer.flushDirtyChunksWithDB(e.commitDB,&e.blobWriterMu)
				blobErrors[index]=err
				if err==nil{request.writer.commitPrepared=true}
			}(i,request)
		}
		blobWG.Wait()
		ready:=make([]*writerCommitRequest,0,len(prepared))
		for i,request:=range prepared{
			if blobErrors[i]!=nil{request.result<-blobErrors[i];continue}
			ready=append(ready,request)
		}
		prepared=ready
		if len(prepared)==0{return}
	}

	// dbWriteMu serializes the atomic namespace publication transaction.
	e.mu.Lock()
	if len(prepared)>e.maxCommitBatchSize{e.maxCommitBatchSize=len(prepared)}
	e.commitBatchCount++
	e.committedWriterCount+=uint64(len(prepared))
	e.mu.Unlock()
	e.dbWriteMu.Lock();defer e.dbWriteMu.Unlock()
	// Evict before publication so readers cannot hit a pre-commit listing;
	// evict again after commit to reject fills that raced the transaction.
	for _,request:=range prepared{request.writer.fs.engine.directoryCache.InvalidateAll()}
	if err:=e.commitDB.Begin();err!=nil{for _,request:=range prepared{request.result<-err};return}
	finished:=false
	defer func(){if !finished{_ = e.commitDB.End(false)}}()
	succeeded:=make([]*writerCommitRequest,0,len(prepared))
	parents:=make(map[string]pendingParentUpdate)
	changedParents:=make(map[string]struct{})
	for i,request:=range prepared{
		err:=request.writer.publishInTransaction(e.commitDB,parents,changedParents)
		if err!=nil{
			if isWriterCommitConflict(err){request.result<-err;continue}
			request.result<-err
			for _,done:=range succeeded{done.result<-err}
			for _,pending:=range prepared[i+1:]{pending.result<-err}
			return
		}
		succeeded=append(succeeded,request)
	}
	if len(succeeded)==0{return}
	parentIDs:=make([]string,0,len(changedParents))
	for id:=range changedParents{parentIDs=append(parentIDs,id)}
	sort.Strings(parentIDs)
	for _,id:=range parentIDs{
		update:=parents[id]
		if err:=update.fs.putTo(e.commitDB,id,update.value);err!=nil{
			for _,request:=range succeeded{request.result<-err}
			return
		}
	}
	if err:=e.commitDB.End(true);err!=nil{for _,request:=range succeeded{request.result<-err};return}
	finished=true
	for _,request:=range succeeded{request.writer.fs.engine.directoryCache.InvalidateAll()}
	for _,request:=range succeeded{request.writer.clearDirtyChunksLocked();request.result<-nil}
}

func isWriterCommitConflict(err error)bool{
	return errors.Is(err,os.ErrExist)||errors.Is(err,os.ErrNotExist)||errors.Is(err,errConcurrentWriteConflict)||errors.Is(err,errWriterStageLeaseLost)
}

func (e *Engine) transact(fn func() error) (err error) {
	// Database write ownership precedes the engine state lock. BeginWrite
	// takes a shared database lock while resolving paths on its leased handle,
	// allowing concurrent opens without racing namespace mutations.
	e.dbWriteMu.Lock()
	defer e.dbWriteMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed { return errors.New("Couchbase Lite engine is closed") }
	if err := e.db.Begin(); err != nil { return err }
	finished := false
	defer func() {
		if !finished {
			if rollbackErr := e.db.End(false); rollbackErr != nil && err != nil {
				err = fmt.Errorf("%w (rollback failed: %v)", err, rollbackErr)
			}
		}
	}()
	if err = fn(); err != nil { return err }
	if err = e.db.End(true); err != nil { return err }
	finished = true
	return nil
}

func (e *Engine) read(fn func() error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed { return errors.New("Couchbase Lite engine is closed") }
	return fn()
}

// closeReader serializes release of CBL document handles with every other
// operation on the shared database and its derived objects.
func (e *Engine) closeReader(reader *native.Reader) {
	if reader == nil { return }
	e.mu.Lock()
	defer e.mu.Unlock()
	reader.Close()
}

const maxCachedDirectoryEntries = 65536

func (e *Engine) cachedEntry(key string) (string, bool) {
    e.entryCacheMu.RLock()
    id, ok := e.entryCache[key]
    e.entryCacheMu.RUnlock()
    return id, ok
}

func (e *Engine) cacheEntry(key, id string) {
    e.entryCacheMu.Lock()
    if e.entryCache == nil {
        e.entryCache = make(map[string]string)
    }
    if len(e.entryCache) >= maxCachedDirectoryEntries {
        // A bounded reset avoids retaining an unbounded namespace index.
        clear(e.entryCache)
    }
    e.entryCache[key] = id
    e.entryCacheMu.Unlock()
}

func (e *Engine) invalidateEntry(key string) {
    e.entryCacheMu.Lock()
    delete(e.entryCache, key)
    e.entryCacheMu.Unlock()
}

func (f *Filesystem) entryDocID(parentID, name string) string {
    digest := sha256.Sum256([]byte(name))
    return fmt.Sprintf("entry::%s::%s::%x", f.account, parentID, digest[:])
}
func (f *Filesystem) childIDFrom(db *native.Database, parentID, name string) (string, bool, error) {
    // The entry cache is safe because the engine holds an exclusive process
    // lock for the database lifetime; all namespace mutations invalidate it.
    key := f.entryDocID(parentID, name)
    if cached, ok := f.engine.cachedEntry(key); ok {
        return cached, true, nil
    }
    // Resolve the indexed entry and legacy fallback in one native call.
    // This avoids two cgo crossings for missing children while old namespaces
    // are being migrated.
    id, found, isDirectory, err := db.GetChildID(f.docID(parentID), key, name)
    if err != nil { return "", false, err }
    if !isDirectory { return "", false, errors.New("not a directory") }
    if found { f.engine.cacheEntry(key, id) }
    return id, found, nil
}

// childIDFromParent reuses a parent node that the caller has already loaded.
// The legacy inline map is therefore a memory lookup, not another native DB
// round trip. This is the normal create/rename/remove path after migration.
func (f *Filesystem) childIDFromParent(db *native.Database, parent *node, name string) (string, bool, error) {
    if parent == nil || !parent.Directory { return "", false, errors.New("not a directory") }
    key := f.entryDocID(parent.ID, name)
    if cached, ok := f.engine.cachedEntry(key); ok {
        return cached, true, nil
    }
    id, found, err := db.GetEntryID(key)
    if err != nil { return "", false, err }
    if found {
        f.engine.cacheEntry(key, id)
        return id, true, nil
    }
    if legacyID := parent.Children[name]; legacyID != "" { return legacyID, true, nil }
    return "", false, nil
}
func (f *Filesystem) putEntryTo(db *native.Database, parentID, name, nodeID string) error {
    entry := directoryEntry{Type:"fsentry", Account:f.account, ParentID:parentID, Name:name, NodeID:nodeID}
    body, err := json.Marshal(entry); if err != nil { return err }
    key := f.entryDocID(parentID, name)
    if err := db.PutJSON(key, body); err != nil { return err }
    f.engine.directoryCache.InvalidateAll()
    // Invalidate rather than eagerly publish: this may be inside a transaction
    // which can still roll back. A subsequent read repopulates committed state.
    f.engine.invalidateEntry(key)
    return nil
}
func (f *Filesystem) deleteEntryFrom(db *native.Database, parentID, name string) error {
    key := f.entryDocID(parentID, name)
    if _, err := db.Delete(key); err != nil { return err }
    f.engine.directoryCache.InvalidateAll()
    f.engine.invalidateEntry(key)
    return nil
}

func (f *Filesystem) rootID() string { return "root::" + f.account }
func (f *Filesystem) nodeID(id string) string { return "node::" + f.account + "::" + id }
func (f *Filesystem) docID(id string) string { if id == f.rootID() { return f.rootID() }; return f.nodeID(id) }
func (f *Filesystem) stageID(id string) string { return "stage::" + f.account + "::" + id }

func (f *Filesystem) decodeNode(id string,body []byte) (*node,error) {
	var n node
	if err:=json.Unmarshal(body,&n);err!=nil{return nil,fmt.Errorf("decode filesystem document %q: %w",id,err)}
	if n.Children==nil{n.Children=map[string]string{}}
	if n.Reservations==nil{n.Reservations=map[string]writerReservation{}}
	if n.Account!=f.account{return nil,os.ErrPermission}
	return &n,nil
}
func (f *Filesystem) getFrom(db *native.Database,id string) (*node, bool, error) {
	body,ok,err:=db.GetJSON(id)
	if err!=nil||!ok{return nil,ok,err}
	n,err:=f.decodeNode(id,body)
	if err!=nil{return nil,false,err}
	return n,true,nil
}
func (f *Filesystem) validNodeDocumentID(id string) bool {
	return strings.HasPrefix(id,"node::"+f.account+"::")
}
func (f *Filesystem) getChildNodeFromParentID(db *native.Database,parentID,name string) (*node,string,bool,error) {
	key:=f.entryDocID(parentID,name)
	if cached,ok:=f.engine.cachedEntry(key);ok {
		if !f.validNodeDocumentID(cached){return nil,cached,false,fmt.Errorf("directory entry %q contains an invalid node ID",name)}
		n,found,err:=f.getFrom(db,cached)
		return n,cached,found,err
	}
	docID,body,found,isDirectory,err:=db.GetChildNodeJSON(f.docID(parentID),key,name)
	if err!=nil{return nil,"",false,err}
	if !isDirectory{return nil,"",false,errors.New("not a directory")}
	if !found{return nil,"",false,nil}
	if !f.validNodeDocumentID(docID){return nil,docID,false,fmt.Errorf("directory entry %q contains an invalid node ID",name)}
	f.engine.cacheEntry(key,docID)
	n,err:=f.decodeNode(docID,body)
	return n,docID,err==nil,err
}
func (f *Filesystem) getChildNodeFromParent(db *native.Database,parent *node,name string) (*node,string,bool,error) {
	if parent==nil||!parent.Directory{return nil,"",false,errors.New("not a directory")}
	key:=f.entryDocID(parent.ID,name)
	if cached,ok:=f.engine.cachedEntry(key);ok {
		if !f.validNodeDocumentID(cached){return nil,cached,false,fmt.Errorf("directory entry %q contains an invalid node ID",name)}
		n,found,err:=f.getFrom(db,cached)
		return n,cached,found,err
	}
	docID,body,found,isDirectory,err:=db.GetChildNodeJSON(f.docID(parent.ID),key,name)
	if err!=nil{return nil,"",false,err}
	if !isDirectory{return nil,"",false,errors.New("not a directory")}
	if !found{return nil,"",false,nil}
	if !f.validNodeDocumentID(docID){return nil,docID,false,fmt.Errorf("directory entry %q contains an invalid node ID",name)}
	f.engine.cacheEntry(key,docID)
	n,err:=f.decodeNode(docID,body)
	return n,docID,err==nil,err
}
func(f *Filesystem)get(id string)(*node,bool,error){return f.getFrom(f.engine.db,id)}
func(f *Filesystem)putTo(db *native.Database,id string,n *node)error{body,err:=json.Marshal(n);if err!=nil{return err};if err=db.PutJSON(id,body);err!=nil{return err};f.engine.directoryCache.InvalidateAll();return nil}
func(f *Filesystem)put(id string,n *node)error{return f.putTo(f.engine.db,id,n)}

func (f *Filesystem) EnsureRoot(ctx context.Context) error {
	if err := ctx.Err(); err != nil { return err }
	return f.engine.transact(func() error {
		if _, ok, err := f.get(f.rootID()); err != nil { return err } else if ok { return nil }
		now := time.Now().UnixNano()
		root := &node{Type:"fsnode",Account:f.account,ID:f.rootID(),Name:"",Directory:true,Mode:0755,ModTime:now,AccessTime:now,ChangeTime:now,Revision:1,Children:map[string]string{},Reservations:map[string]writerReservation{}}
		return f.put(f.rootID(),root)
	})
}

// RecoverOnce performs crash recovery at most once per account in this
// engine process. SFTP sessions share the same filesystem namespace; rescanning
// it for every SSH connection turns login into O(namespace-size) work.
func (f *Filesystem) RecoverOnce(ctx context.Context) error {
    if err := ctx.Err(); err != nil { return err }
    e := f.engine
    e.recoveryMu.Lock()
    if e.recoveredAccounts[f.account] { e.recoveryMu.Unlock(); return nil }
    lock := e.recoveryLocks[f.account]
    if lock == nil { lock = &sync.Mutex{}; e.recoveryLocks[f.account] = lock }
    e.recoveryMu.Unlock()

    lock.Lock()
    defer lock.Unlock()
    e.recoveryMu.Lock()
    if e.recoveredAccounts[f.account] { e.recoveryMu.Unlock(); return nil }
    e.recoveryMu.Unlock()

    if err := f.Recover(ctx); err != nil { return err }
    e.recoveryMu.Lock()
    e.recoveredAccounts[f.account] = true
    e.recoveryMu.Unlock()
    return nil
}

func (f *Filesystem) Recover(ctx context.Context) error {
	if err:=ctx.Err();err!=nil{return err}
	return f.engine.transact(func()error{
		root,ok,err:=f.get(f.rootID());if err!=nil{return err};if !ok{return os.ErrNotExist}
		var walk func(*node)error
		walk=func(n *node)error{
			changed:=false
			now := time.Now().UnixNano()
			if n.Writer != nil && n.Writer.Expires <= now {
				if f.engine.writers[writerNodeKey(f.account,n.ID)] == nil {
					if _, deleteErr := f.engine.db.Delete(n.Writer.StageID); deleteErr != nil { return deleteErr }
					n.Writer = nil
					changed = true
				}
			}
			for name, reservation := range n.Reservations {
				if reservation.Expires > now { continue }
				if f.engine.writers[writerNameKey(f.account,n.ID,name)] != nil { continue }
				if _, deleteErr := f.engine.db.Delete(reservation.StageID); deleteErr != nil { return deleteErr }
				delete(n.Reservations, name)
				changed = true
			}
			if !n.Directory {
				if changed { return f.put(f.docID(n.ID),n) }
				return nil
			}
			legacyChildren:=n.Children
			childSet:=make(map[string]struct{},len(legacyChildren))
			for name,childID:=range legacyChildren{
				childSet[childID]=struct{}{}
				entry:=directoryEntry{Type:"fsentry",Account:f.account,ParentID:n.ID,Name:name,NodeID:childID}
				body,e:=json.Marshal(entry);if e!=nil{return e}
				if e=f.engine.db.PutJSON(f.entryDocID(n.ID,name),body);e!=nil{return e}
			}
			if len(legacyChildren)>0{n.Children=map[string]string{};changed=true}
			indexedChildren,e:=f.engine.db.ListChildren(f.account,n.ID);if e!=nil{return e}
			for _,entry:=range indexedChildren{childSet[entry.NodeID]=struct{}{}}
			for childID:=range childSet{
				child,found,e:=f.get(childID);if e!=nil{return e};if !found{return fmt.Errorf("directory references missing node %q",childID)}
				if e=walk(child);e!=nil{return e}
			}
			if changed{return f.put(f.docID(n.ID),n)}
			return nil
		}
		return walk(root)
	})
}

func cleanPath(name string) (string,error) {
	if strings.ContainsRune(name,0) { return "",os.ErrInvalid }
	name = strings.ReplaceAll(name,"\\","/")
	for _,part := range strings.Split(name,"/") { if part==".." { return "",os.ErrPermission } }
	name = strings.TrimLeft(name,"/")
	clean := path.Clean("/"+name)
	if clean=="/" { return "",nil }
	if strings.HasPrefix(clean,"/../") { return "",os.ErrPermission }
	return strings.TrimPrefix(clean,"/"),nil
}

func (f *Filesystem) resolve(name string) (*node,error) {
	return f.resolveFrom(f.engine.db,name)
}

func (f *Filesystem) resolveFrom(db *native.Database,name string) (*node,error) {
	clean,err:=cleanPath(name);if err!=nil{return nil,err}
	if clean=="" {
		current,ok,err:=f.getFrom(db,f.rootID())
		if err!=nil{return nil,err}
		if !ok{return nil,os.ErrNotExist}
		return current,nil
	}
	currentID:=f.rootID()
	parts:=strings.Split(clean,"/")
	prefix:="node::"+f.account+"::"
	for i,part:=range parts {
		if i==len(parts)-1 {
			current,_,found,e:=f.getChildNodeFromParentID(db,currentID,part)
			if e!=nil{return nil,e}
			if !found{return nil,os.ErrNotExist}
			return current,nil
		}
		id,found,e:=f.childIDFrom(db,currentID,part);if e!=nil{return nil,e};if !found{return nil,os.ErrNotExist}
		if !strings.HasPrefix(id,prefix){return nil,fmt.Errorf("directory entry %q contains an invalid node ID",part)}
		currentID=strings.TrimPrefix(id,prefix)
	}
	return nil,os.ErrNotExist
}

func (f *Filesystem) parent(name string) (*node,string,error) {
	return f.parentFrom(f.engine.db,name)
}

func (f *Filesystem) parentFrom(db *native.Database,name string) (*node,string,error) {
	clean,err:=cleanPath(name);if err!=nil{return nil,"",err}
	if clean=="" { return nil,"",os.ErrPermission }
	parentName,base:=path.Dir(clean),path.Base(clean)
	if parentName=="." { parentName="" }
	p,err:=f.resolveFrom(db,parentName);if err!=nil{return nil,"",err}
	if !p.Directory{return nil,"",errors.New("not a directory")}
	return p,base,nil
}

func metadata(n *node) storage.Metadata {
	return storage.Metadata{ID:n.ID,ParentID:n.ParentID,Name:n.Name,Directory:n.Directory,Mode:os.FileMode(n.Mode),UID:n.UID,GID:n.GID,Size:n.Size,ModTime:time.Unix(0,n.ModTime),AccessTime:time.Unix(0,n.AccessTime),ChangeTime:time.Unix(0,n.ChangeTime),Revision:n.Revision}
}

func (f *Filesystem) Stat(ctx context.Context,name string)(storage.Metadata,error){
	if err:=ctx.Err();err!=nil{return storage.Metadata{},err}
	var result storage.Metadata
	err:=f.engine.read(func()error{n,e:=f.resolve(name);if e!=nil{return e};result=metadata(n);return nil})
	return result,err
}

func (f *Filesystem) List(ctx context.Context,name string)([]storage.Entry,error){
	if err:=ctx.Err();err!=nil{return nil,err}
	var entries []storage.Entry
	err:=f.engine.read(func()error{
		dir,e:=f.resolve(name);if e!=nil{return e};if !dir.Directory{return errors.New("not a directory")}
		cached,epoch,ok:=f.engine.directoryCache.Get(f.account,dir.ID)
		if ok { entries=cached; return nil }
		children,e:=f.engine.db.ListChildrenWithNodes(f.account,dir.ID);if e!=nil{return e}
		seen:=make(map[string]struct{},len(children)+len(dir.Children))
		entries=make([]storage.Entry,0,len(children)+len(dir.Children))
		for _,child:=range children{
			if !f.validNodeDocumentID(child.NodeID){return fmt.Errorf("directory entry %q contains an invalid node ID",child.Name)}
			n,e:=f.decodeNode(child.NodeID,child.Node);if e!=nil{return e}
			seen[child.Name]=struct{}{};entries=append(entries,storage.Entry{Name:child.Name,Metadata:metadata(n)})
		}
		for child,id:=range dir.Children{
			if _,ok:=seen[child];ok{continue}
			n,found,e:=f.get(id);if e!=nil{return e};if !found{return fmt.Errorf("legacy directory entry %q references a missing node",child)}
			entries=append(entries,storage.Entry{Name:child,Metadata:metadata(n)})
		}
		sort.Slice(entries,func(i,j int)bool{return entries[i].Name<entries[j].Name})
		f.engine.directoryCache.SetIfUnchanged(f.account,dir.ID,epoch,entries)
		return nil
	})
	return entries,err
}

func newID()(string,error){var b [16]byte;if _,err:=rand.Read(b[:]);err!=nil{return "",err};return hex.EncodeToString(b[:]),nil}

func (f *Filesystem) Mkdir(ctx context.Context,name string,mode os.FileMode)error{
	if err:=ctx.Err();err!=nil{return err}
	id,err:=newID();if err!=nil{return err}
	return f.engine.transact(func()error{
		parent,base,e:=f.parent(name);if e!=nil{return e}
		if _,found,e:=f.childIDFromParent(f.engine.db,parent,base);e!=nil{return e}else if found{return os.ErrExist}
		if reservation,ok:=parent.Reservations[base];ok&&reservation.Expires>time.Now().UnixNano(){return os.ErrExist}
		now:=time.Now().UnixNano()
		child:=&node{Type:"fsnode",Account:f.account,ID:id,ParentID:parent.ID,Name:base,Directory:true,Mode:uint32(mode.Perm()),ModTime:now,AccessTime:now,ChangeTime:now,Revision:1,Children:map[string]string{},Reservations:map[string]writerReservation{}}
		if e=f.put(f.nodeID(id),child);e!=nil{return e}
		if e=f.putEntryTo(f.engine.db,parent.ID,base,f.nodeID(id));e!=nil{return e}
		parent.Revision++;parent.ChangeTime=now
		return f.put(f.docID(parent.ID),parent)
	})
}

func (f *Filesystem) Remove(ctx context.Context,name string,directory bool)error{
	if err:=ctx.Err();err!=nil{return err}
	return f.engine.transact(func()error{
		parent,base,e:=f.parent(name);if e!=nil{return e}
		child,docID,found,e:=f.getChildNodeFromParent(f.engine.db,parent,base);if e!=nil{return e};if !found{return os.ErrNotExist}
		if child.Directory!=directory {if child.Directory{return errors.New("is a directory")};return errors.New("not a directory")}
		if child.Directory{
			children,e:=f.engine.db.ListChildren(f.account,child.ID);if e!=nil{return e}
			if len(children)>0||len(child.Children)>0||len(child.Reservations)>0{return errors.New("directory not empty")}
		}
		if child.Writer!=nil&&child.Writer.Expires>time.Now().UnixNano(){return errConcurrentWriteConflict}
		if f.engine.writers[writerNodeKey(f.account,child.ID)]!=nil{return errConcurrentWriteConflict}
		if e=f.deleteEntryFrom(f.engine.db,parent.ID,base);e!=nil{return e}
		delete(parent.Children,base)
		parent.Revision++;parent.ChangeTime=time.Now().UnixNano()
		if e=f.put(f.docID(parent.ID),parent);e!=nil{return e}
		_,e=f.engine.db.Delete(docID);return e
	})
}

func (f *Filesystem) Rename(ctx context.Context,oldName,newName string)error{
	if err:=ctx.Err();err!=nil{return err}
	return f.engine.transact(func()error{
		oldClean,e:=cleanPath(oldName);if e!=nil{return e}
		newClean,e:=cleanPath(newName);if e!=nil{return e}
		oldParentPath,newParentPath:=path.Dir(oldClean),path.Dir(newClean)
		if oldParentPath=="."{oldParentPath=""};if newParentPath=="."{newParentPath=""}
		oldParent,oldBase,e:=f.parent(oldClean);if e!=nil{return e}
		var newParent *node
		newBase:=path.Base(newClean)
		if oldParentPath==newParentPath{newParent=oldParent}else{newParent,_,e=f.parent(newClean);if e!=nil{return e}}
		child,docID,entryFound,e:=f.getChildNodeFromParent(f.engine.db,oldParent,oldBase);if e!=nil{return e}
		if !entryFound {
			activeKey:=writerNameKey(f.account,oldParent.ID,oldBase)
			active:=f.engine.writers[activeKey]
			if active!=nil{
				if _,found,e:=f.childIDFromParent(f.engine.db,newParent,newBase);e!=nil{return e}else if found{return os.ErrExist}
				newKey:=writerNameKey(f.account,newParent.ID,newBase)
				if other:=f.engine.writers[newKey];other!=nil&&other!=active{return os.ErrExist}
				if reservation,exists:=oldParent.Reservations[oldBase];exists{
					if other,exists:=newParent.Reservations[newBase];exists&&other.ID!=reservation.ID&&other.Expires>time.Now().UnixNano(){return os.ErrExist}
					delete(oldParent.Reservations,oldBase)
					now:=time.Now().UnixNano()
					if oldParent.ID==newParent.ID{
						oldParent.Reservations[newBase]=reservation
						oldParent.Revision++;oldParent.ChangeTime=now
						if e=f.put(f.docID(oldParent.ID),oldParent);e!=nil{return e}
					}else{
						newParent.Reservations[newBase]=reservation
						oldParent.Revision++;oldParent.ChangeTime=now;newParent.Revision++;newParent.ChangeTime=now
						if e=f.put(f.docID(oldParent.ID),oldParent);e!=nil{return e}
						if e=f.put(f.docID(newParent.ID),newParent);e!=nil{return e}
					}
				}
				delete(f.engine.writers,activeKey)
				f.engine.writers[newKey]=active
				active.setPath(newParent.ID,newBase,newKey)
				return nil
			}
			reservation,exists:=oldParent.Reservations[oldBase]
			if !exists||reservation.Expires<=time.Now().UnixNano(){return os.ErrNotExist}
			if _,found,e:=f.childIDFromParent(f.engine.db,newParent,newBase);e!=nil{return e}else if found{return os.ErrExist}
			if other,exists:=newParent.Reservations[newBase];exists&&other.Expires>time.Now().UnixNano(){return os.ErrExist}
			reservation.TargetParentID=newParent.ID
			reservation.TargetName=newBase
			oldParent.Reservations[oldBase]=reservation
			now:=time.Now().UnixNano();oldParent.Revision++;oldParent.ChangeTime=now
			if e=f.put(f.docID(oldParent.ID),oldParent);e!=nil{return e}
			if oldParent.ID!=newParent.ID {newParent.Revision++;newParent.ChangeTime=now;return f.put(f.docID(newParent.ID),newParent)}
			return nil
		}
		if _,found,e:=f.childIDFromParent(f.engine.db,newParent,newBase);e!=nil{return e}else if found{return os.ErrExist}
		if child.Directory {
			for p:=newParent;p!=nil;{
				if p.ID==child.ID{return os.ErrInvalid}
				if p.ParentID==""{break}
				p,_,e=f.get(f.docID(p.ParentID));if e!=nil{return e}
			}
		}
		if e=f.deleteEntryFrom(f.engine.db,oldParent.ID,oldBase);e!=nil{return e}
		if e=f.putEntryTo(f.engine.db,newParent.ID,newBase,docID);e!=nil{return e}
		if _,legacy:=oldParent.Children[oldBase];legacy{
			delete(oldParent.Children,oldBase)
			if oldParent.ID==newParent.ID{oldParent.Children[newBase]=docID}else{newParent.Children[newBase]=docID}
		}
		now:=time.Now().UnixNano();oldParent.Revision++;oldParent.ChangeTime=now
		if oldParent.ID==newParent.ID {newParent=oldParent} else {newParent.Revision++;newParent.ChangeTime=now}
		child.ParentID=newParent.ID;child.Name=newBase;child.ChangeTime=now;child.Revision++
		if active:=f.engine.writers[writerNodeKey(f.account,child.ID)];active!=nil{active.setPath(newParent.ID,newBase,writerNodeKey(f.account,child.ID))}
		if e=f.put(docID,child);e!=nil{return e}
		if e=f.put(f.docID(oldParent.ID),oldParent);e!=nil{return e}
		if oldParent.ID!=newParent.ID{return f.put(f.docID(newParent.ID),newParent)}
		return nil
	})
}

func (f *Filesystem) SetMetadata(ctx context.Context,name string,update storage.MetadataUpdate)error{
	if err:=ctx.Err();err!=nil{return err}
	if update.UID!=nil || update.GID!=nil { return storage.ErrUnsupportedMetadata }
	if update.Size!=nil {
		w,err:=f.BeginWrite(ctx,name,storage.WriteOptions{PreserveExisting:true})
		if err!=nil{return err}
		if err=w.Truncate(*update.Size);err!=nil{_ = w.Abort();return err}
		if err=w.SetMetadata(update);err!=nil{_ = w.Abort();return err}
		return w.Close()
	}
	return f.engine.transact(func()error{
		n,e:=f.resolve(name);if e!=nil{return e}
		if update.Mode!=nil{n.Mode=uint32(update.Mode.Perm())}
		if update.UID!=nil{n.UID=*update.UID};if update.GID!=nil{n.GID=*update.GID}
		if update.ModTime!=nil&&!update.ModTime.IsZero(){n.ModTime=update.ModTime.UnixNano()}
		if update.AccessTime!=nil&&!update.AccessTime.IsZero(){n.AccessTime=update.AccessTime.UnixNano()}
		n.ChangeTime=time.Now().UnixNano();n.Revision++
		return f.put(f.docID(n.ID),n)
	})
}

func (f *Filesystem) Read(ctx context.Context,name string)(storage.Reader,error){
	if err:=ctx.Err();err!=nil{return nil,err}
	var reader *Reader
	err:=f.engine.read(func()error{
		n,e:=f.resolve(name);if e!=nil{return e};if n.Directory{return errors.New("is a directory")}
		nativeReader,body,ok,e:=f.engine.db.OpenReader(f.docID(n.ID));if e!=nil{return e};if !ok{return os.ErrNotExist}
		var snapshot node;if e=json.Unmarshal(body,&snapshot);e!=nil{nativeReader.Close();return e}
		reader=&Reader{engine:f.engine,reader:nativeReader,meta:metadata(&snapshot),chunks:snapshot.Chunks,chunkIndexes:sortedChunkIndexes(snapshot.Chunks),extents:snapshot.Extents}
		return nil
	})
	return reader,err
}

type Reader struct{mu sync.Mutex;engine *Engine;reader *native.Reader;meta storage.Metadata;chunks map[uint64]json.RawMessage;chunkIndexes []uint64;extents []blobExtent}
func(r *Reader)Metadata()storage.Metadata{return r.meta}
func(r *Reader)Close()error{r.mu.Lock();defer r.mu.Unlock();if r.reader!=nil{r.engine.closeReader(r.reader);r.reader=nil};return nil}
func(r *Reader)ReadAt(p []byte,off int64)(int,error){
	r.mu.Lock();defer r.mu.Unlock()
	if r.reader==nil||r.engine.closedFlag.Load(){return 0,os.ErrClosed}
	if off<0{return 0,os.ErrInvalid};if len(p)==0{return 0,nil};if off>=r.meta.Size{return 0,io.EOF}
	want:=int64(len(p));if rem:=r.meta.Size-off;want>rem{want=rem};done:=int64(0)
	for done<want{
		absolute:=off+done;index:=uint64(absolute/chunkSize);within:=uint64(absolute%chunkSize)
		if !hasStoredChunk(r.chunks,r.extents,index){
			next,found:=nextStoredChunkSorted(r.chunkIndexes,r.extents,index)
			skip:=want-done
			if found{distance:=int64(next-index)*chunkSize-int64(within);if distance<skip{skip=distance}}
			if skip<=0{return int(done),io.ErrUnexpectedEOF}
			clear(p[done:done+skip])
			done+=skip;continue
		}
		amount:=storedChunkSpan(r.extents,index,within);if amount>want-done{amount=want-done}
		n,err:=r.reader.ReadChunk(index,within,p[done:done+amount])
		if err!=nil{return int(done),err}
		if int64(n)<amount{return int(done+int64(n)),io.ErrUnexpectedEOF}
		done+=amount
	}
	if done<int64(len(p)){return int(done),io.EOF};return int(done),nil
}

func (f *Filesystem) BeginWrite(ctx context.Context, name string, options storage.WriteOptions) (storage.Writer, error) {
	if err:=ctx.Err();err!=nil{return nil,err}
	id,err:=newID();if err!=nil{return nil,err}
	e:=f.engine
	e.mu.Lock()
	if e.closed{e.mu.Unlock();return nil,errors.New("Couchbase Lite engine is closed")}
	e.writerWG.Add(1)
	e.mu.Unlock()

	writerDB:=<-e.writerPool
	if writerDB==nil{e.writerWG.Done();return nil,errors.New("Couchbase Lite writer connection is unavailable")}
	e.dbWriteMu.RLock()
	fail:=func(err error,reader *native.Reader)(storage.Writer,error){
		if reader!=nil{reader.Close()}
		e.dbWriteMu.RUnlock()
		e.writerPool<-writerDB
		e.writerWG.Done()
		return nil,err
	}
	if e.closedFlag.Load(){return fail(errors.New("Couchbase Lite engine is closed"),nil)}
	parent,base,err:=f.parentFrom(writerDB,name)
	if err!=nil{return fail(err,nil)}
	current,_,found,lookupErr:=f.getChildNodeFromParent(writerDB,parent,base)
	if lookupErr!=nil{return fail(lookupErr,nil)}
	if found&&current.Directory{return fail(errors.New("cannot open a directory for writing"),nil)}
	if options.Exclusive&&current!=nil{return fail(os.ErrExist,nil)}
	newFile:=current==nil
	if newFile&&options.RequireExisting{return fail(os.ErrNotExist,nil)}
	leaseKey:=writerNameKey(f.account,parent.ID,base)
	if current!=nil{leaseKey=writerNodeKey(f.account,current.ID)}
	nodeID:=""
	mode,uid,gid:=uint32(options.Mode.Perm()),uint32(0),uint32(0)
	var size int64
	baseRevision:=uint64(0)
	chunks:=make(map[uint64]json.RawMessage)
	var extents []blobExtent
	var baseReader *native.Reader
	if current!=nil{
		nodeID=current.ID
		baseRevision=current.Revision
		mode,uid,gid=current.Mode,current.UID,current.GID
		if options.PreserveExisting{
			size=current.Size
			for index,ref:=range current.Chunks{chunks[index]=append(json.RawMessage(nil),ref...)}
			extents=append([]blobExtent(nil),current.Extents...)
			reader,_,exists,openErr:=writerDB.OpenReader(f.nodeID(current.ID))
			if openErr!=nil{return fail(openErr,nil)}
			if !exists{return fail(os.ErrNotExist,reader)}
			baseReader=reader
		}
	}else{nodeID=id}

	e.mu.Lock()
	if e.closed{
		e.mu.Unlock()
		return fail(errors.New("Couchbase Lite engine is closed"),baseReader)
	}
	if _,exists:=e.writers[leaseKey];exists{
		e.mu.Unlock()
		return fail(errConcurrentWriteConflict,baseReader)
	}
	stageID:=f.docID("stage:"+id)
	w:=&Writer{fs:f,db:writerDB,id:id,stageID:stageID,nodeID:nodeID,parentID:parent.ID,name:base,baseRevision:baseRevision,mode:mode,uid:uid,gid:gid,size:size,chunks:chunks,extents:extents,dirty:make(map[int64][]byte),appendOnly:options.Append,newFile:newFile,baseReader:baseReader,leaseKey:leaseKey}
	if e.writers==nil{e.writers=make(map[string]*Writer)}
	e.writers[leaseKey]=w
	e.mu.Unlock()
	e.dbWriteMu.RUnlock()
	return w,nil
}

type Writer struct{
	fs *Filesystem
	db *native.Database
	mu sync.Mutex
	pathMu sync.RWMutex
	id,stageID,nodeID,parentID,name string
	baseRevision uint64
	mode,uid,gid uint32
	size int64
	chunks map[uint64]json.RawMessage
	extents []blobExtent
	pendingBlobs []*native.Blob
	dirty map[int64][]byte
	baseReader,stageReader *native.Reader
	appendOnly,newFile,closed bool
	stageValid, stagePersisted bool
	commitPrepared bool
	leaseKey string
	modTime,accessTime time.Time
}

func(w *Writer) transact(fn func()error)(err error){
	w.fs.engine.dbWriteMu.Lock();defer w.fs.engine.dbWriteMu.Unlock()
	if w.db==nil{return os.ErrClosed};if err=w.db.Begin();err!=nil{return err}
	finished:=false
	defer func(){if !finished{if rollbackErr:=w.db.End(false);rollbackErr!=nil&&err!=nil{err=fmt.Errorf("%w (rollback failed: %v)",err,rollbackErr)}}}()
	if err=fn();err!=nil{return err};if err=w.db.End(true);err!=nil{return err};finished=true;return nil
}

func(w *Writer) pathSnapshot() (string,string,string) {
	w.pathMu.RLock();defer w.pathMu.RUnlock()
	return w.parentID,w.name,w.leaseKey
}
func(w *Writer) setPath(parentID,name,key string) {
	w.pathMu.Lock();w.parentID=parentID;w.name=name;w.leaseKey=key;w.pathMu.Unlock()
}

func(w *Writer) readChunk(index int64)([]byte,error){
	chunk:=acquireChunkBuffer()
	if !hasStoredChunk(w.chunks,w.extents,uint64(index)){clear(chunk);return chunk,nil}
	if w.stageReader!=nil{
		n,err:=w.stageReader.ReadChunk(uint64(index),0,chunk)
		if err!=nil{releaseChunkBuffer(chunk);return nil,fmt.Errorf("read staged chunk %d: %w",index,err)}
		if n!=len(chunk){releaseChunkBuffer(chunk);return nil,io.ErrUnexpectedEOF};return chunk,nil
	}
	if w.baseReader!=nil{
		n,err:=w.baseReader.ReadChunk(uint64(index),0,chunk)
		if err!=nil{releaseChunkBuffer(chunk);return nil,fmt.Errorf("read base chunk %d: %w",index,err)}
		if n!=len(chunk){releaseChunkBuffer(chunk);return nil,io.ErrUnexpectedEOF};return chunk,nil
	}
	releaseChunkBuffer(chunk)
	return nil,fmt.Errorf("chunk %d is referenced but no backing reader is available",index)
}

func(w *Writer) WriteAt(p []byte,off int64)(int,error){
	w.mu.Lock();defer w.mu.Unlock()
	return w.writeAtLocked(p,off)
}
func(w *Writer) writeAtLocked(p []byte,off int64)(int,error){
	if w.closed{return 0,os.ErrClosed};if w.commitPrepared{return 0,errors.New("writer publication is pending; retry Close or Abort")};if off<0{return 0,os.ErrInvalid}
	if w.appendOnly{off=w.size}
	if len(p)==0{return 0,nil}
	if off>int64(^uint64(0)>>1)-int64(len(p)){return 0,os.ErrInvalid}
	done:=0
	for done<len(p){absolute:=off+int64(done);idx:=absolute/chunkSize;within:=int(absolute%chunkSize);n:=chunkSize-within;if n>len(p)-done{n=len(p)-done}
		buf:=w.dirty[idx];if buf==nil{
			var err error
			if within==0&&n==chunkSize{buf=acquireChunkBuffer()}else{buf,err=w.readChunk(idx)}
			if err!=nil{return done,err}
			w.dirty[idx]=buf
		}
		copy(buf[within:within+n],p[done:done+n]);done+=n
	}
	if end:=off+int64(done);end>w.size{w.size=end}
	if done>0{w.stageValid=false}
	return done,nil
}
func(w *Writer) Append(p []byte)(int,error){w.mu.Lock();defer w.mu.Unlock();return w.writeAtLocked(p,w.size)}
func(w *Writer) ReadAt(p []byte,off int64)(int,error){
	w.mu.Lock();defer w.mu.Unlock()
	if w.closed{return 0,os.ErrClosed}
	if off<0{return 0,os.ErrInvalid};if len(p)==0{return 0,nil};if off>=w.size{return 0,io.EOF}
	want:=int64(len(p));if rem:=w.size-off;want>rem{want=rem};done:=int64(0)
	for done<want{
		absolute:=off+done;idx:=absolute/chunkSize;within:=int(absolute%chunkSize);amount:=int64(chunkSize-within);if amount>want-done{amount=want-done}
		if dirty:=w.dirty[idx];dirty!=nil{
			copy(p[done:done+amount],dirty[within:within+int(amount)])
		}else if hasStoredChunk(w.chunks,w.extents,uint64(idx)){
			var n int;var readErr error
			if w.stageReader!=nil{n,readErr=w.stageReader.ReadChunk(uint64(idx),uint64(within),p[done:done+amount])}else if w.baseReader!=nil{n,readErr=w.baseReader.ReadChunk(uint64(idx),uint64(within),p[done:done+amount])}else{return int(done),fmt.Errorf("chunk %d has no backing reader",idx)}
			if readErr!=nil{return int(done),readErr}
			if int64(n)<amount{return int(done+int64(n)),io.ErrUnexpectedEOF}
		}else{
			next,found:=nextStoredChunk(w.chunks,w.extents,w.dirty,uint64(idx))
			skip:=want-done
			if found{distance:=int64(next-uint64(idx))*chunkSize-int64(within);if distance<skip{skip=distance}}
			if skip<=0{return int(done),io.ErrUnexpectedEOF}
			clear(p[done:done+skip])
			done+=skip;continue
		}
		done+=amount
	}
	if done<int64(len(p)){return int(done),io.EOF};return int(done),nil
}
func(w *Writer) Truncate(size int64)error{
	w.mu.Lock();defer w.mu.Unlock();if w.closed{return os.ErrClosed};if w.commitPrepared{return errors.New("writer publication is pending; retry Close or Abort")};if size<0{return os.ErrInvalid};if size==w.size{return nil}
	if size<w.size{
		last:=uint64(size/chunkSize);within:=size%chunkSize;keep:=last
		if within>0{buf,err:=w.readChunk(int64(last));if err!=nil{return err};clear(buf[within:]);w.dirty[int64(last)]=buf;keep++}
		for idx:=range w.chunks{if idx>=keep{delete(w.chunks,idx)}}
		w.extents=truncateExtents(w.extents,keep)
		for idx:=range w.dirty{if idx>=int64(keep){delete(w.dirty,idx)}}
	}
	w.size=size;w.stageValid=false;return nil
}
func(w *Writer) SetMetadata(u storage.MetadataUpdate)error{
	w.mu.Lock();defer w.mu.Unlock();if w.closed{return os.ErrClosed};if w.commitPrepared{return errors.New("writer publication is pending; retry Close or Abort")}
	if u.UID!=nil || u.GID!=nil { return storage.ErrUnsupportedMetadata }
	if u.Mode!=nil{w.mode=uint32(u.Mode.Perm());w.stageValid=false};if u.UID!=nil{w.uid=*u.UID;w.stageValid=false};if u.GID!=nil{w.gid=*u.GID;w.stageValid=false}
	if u.ModTime!=nil{w.modTime=*u.ModTime;w.stageValid=false};if u.AccessTime!=nil{w.accessTime=*u.AccessTime;w.stageValid=false}
	if u.Size!=nil{return w.truncateLocked(*u.Size)};return nil
}
func(w *Writer) truncateLocked(size int64)error{
	if size<0{return os.ErrInvalid};if size==w.size{return nil}
	if size<w.size{last:=uint64(size/chunkSize);within:=size%chunkSize;keep:=last;if within>0{buf,err:=w.readChunk(int64(last));if err!=nil{return err};clear(buf[within:]);w.dirty[int64(last)]=buf;keep++};for idx:=range w.chunks{if idx>=keep{delete(w.chunks,idx)}};w.extents=truncateExtents(w.extents,keep);for i:=range w.dirty{if i>=int64(keep){delete(w.dirty,i)}}}
	w.size=size;w.stageValid=false;return nil
}
func(w *Writer) State()storage.WriterState{
	w.mu.Lock();defer w.mu.Unlock()
	now:=time.Now();parentID,name,_:=w.pathSnapshot()
	meta:=storage.Metadata{ID:w.nodeID,ParentID:parentID,Name:name,Mode:os.FileMode(w.mode),UID:w.uid,GID:w.gid,Size:w.size,ModTime:w.modTime,AccessTime:w.accessTime,Revision:w.baseRevision}
	if meta.ModTime.IsZero(){meta.ModTime=now};return storage.WriterState{Metadata:meta,Active:!w.closed}
}
func(w *Writer) Sync()error{
	w.mu.Lock();defer w.mu.Unlock()
	return w.syncLocked()
}
func(w *Writer) flushDirtyChunksWithDB(db *native.Database, nativeMu *sync.Mutex) (err error) {
	if len(w.dirty)==0{return nil}
	originalExtents:=append([]blobExtent(nil),w.extents...)
	originalChunks:=make(map[uint64]json.RawMessage,len(w.chunks))
	for index,ref:=range w.chunks{originalChunks[index]=ref}
	pendingStart:=len(w.pendingBlobs)
	defer func(){if err!=nil{w.extents=originalExtents;w.chunks=originalChunks;for _,blob:=range w.pendingBlobs[pendingStart:]{blob.Close()};w.pendingBlobs=w.pendingBlobs[:pendingStart]}}()

	if len(w.dirty)==0{return nil}
	indices:=make([]int64,0,len(w.dirty))
	for idx:=range w.dirty{indices=append(indices,idx)}
	sort.Slice(indices,func(i,j int)bool{return indices[i]<indices[j]})
	if w.chunks==nil{w.chunks=map[uint64]json.RawMessage{}}
	var streamBuffer []byte
	var streamBufferPool *sync.Pool
	streamBufferHighWater:=0
	defer func(){if streamBuffer!=nil{clear(streamBuffer[:streamBufferHighWater]);streamBufferPool.Put(streamBuffer[:0])}}()
	for first:=0;first<len(indices);{
		last:=first+1
		for last<len(indices)&&indices[last]==indices[last-1]+1&&last-first<maxBlobRunChunks{last++}
		runChunks:=last-first
		if nativeMu!=nil{nativeMu.Lock()}
		blobWriter,err:=db.NewBlobWriter()
		if nativeMu!=nil{nativeMu.Unlock()}
		if err!=nil{return err}
		writeErr:=error(nil)
		if runChunks==1{
			chunk:=w.dirty[indices[first]]
			if len(chunk)!=chunkSize{blobWriter.Close();return fmt.Errorf("dirty chunk %d has length %d, expected %d",indices[first],len(chunk),chunkSize)}
			writeErr=blobWriter.Write(chunk)
		}else{
			bufferCap:=runChunks*chunkSize;if bufferCap>blobStreamLargeBufferSize{bufferCap=blobStreamLargeBufferSize}
			if streamBuffer==nil||cap(streamBuffer)<bufferCap{
				if streamBuffer!=nil{clear(streamBuffer[:streamBufferHighWater]);streamBufferPool.Put(streamBuffer[:0])}
				if bufferCap<=blobStreamSmallBufferSize{streamBufferPool=&blobStreamSmallBufferPool}else if bufferCap>blobStreamBufferSize{streamBufferPool=&blobStreamLargeBufferPool}else{streamBufferPool=&blobStreamBufferPool}
				streamBuffer=streamBufferPool.Get().([]byte)
				streamBufferHighWater=0
				if cap(streamBuffer)<bufferCap{streamBuffer=make([]byte,0,bufferCap)}
			}
			buffer:=streamBuffer[:0]
			for i:=first;i<last;i++{
				chunk:=w.dirty[indices[i]]
				if len(chunk)!=chunkSize{writeErr=fmt.Errorf("dirty chunk %d has length %d, expected %d",indices[i],len(chunk),chunkSize);break}
				if len(buffer)+len(chunk)>cap(buffer){
					if writeErr=blobWriter.Write(buffer);writeErr!=nil{break}
					buffer=buffer[:0]
				}
				buffer=append(buffer,chunk...)
				if len(buffer)>streamBufferHighWater{streamBufferHighWater=len(buffer)}
			}
			if writeErr==nil&&len(buffer)>0{writeErr=blobWriter.Write(buffer)}
			streamBuffer=buffer[:0]
		}
		if writeErr!=nil{blobWriter.Close();return writeErr}
		if nativeMu!=nil{nativeMu.Lock()}
		prepared,finishErr:=blobWriter.FinishObject()
		if nativeMu!=nil{nativeMu.Unlock()}
		if finishErr!=nil{return finishErr}
		blobIndex:=len(w.pendingBlobs);w.pendingBlobs=append(w.pendingBlobs,prepared)
		blobJSON,err:=json.Marshal(struct{Index int `json:"__v_sftp_blob_index"`}{Index:blobIndex})
		if err!=nil{return err}
		start:=uint64(indices[first])
		w.extents=replaceExtentRange(w.extents,start,uint64(runChunks),blobExtent{Start:start,Count:uint64(runChunks),Blob:json.RawMessage(blobJSON)})
		for i:=first;i<last;i++{delete(w.chunks,uint64(indices[i]))}
		first=last
	}
	return nil
}
func(w *Writer) clearDirtyChunksLocked(){
	for _,chunk:=range w.dirty{releaseChunkBuffer(chunk)}
	w.dirty=make(map[int64][]byte)
}
func(w *Writer) releasePendingBlobs(){
	for _,blob:=range w.pendingBlobs{blob.Close()}
	w.pendingBlobs=nil
}

func(w *Writer) syncLocked()error{
	if w.closed{return os.ErrClosed}
	if w.commitPrepared{return errors.New("writer publication is pending; retry Close or Abort")}
	if w.stageValid{return nil}
	expires:=time.Now().Add(writerLease).UnixNano()
	err:=w.transact(func()error{
		w.pathMu.RLock();defer w.pathMu.RUnlock()
		parentID,name:=w.parentID,w.name
		if w.newFile{
			parent,ok,err:=w.fs.getFrom(w.db,w.fs.docID(parentID));if err!=nil{return err};if !ok{return os.ErrNotExist}
			if _,found,e:=w.fs.childIDFromParent(w.db,parent,name);e!=nil{return e}else if found{return os.ErrExist}
			if parent.Reservations==nil{parent.Reservations=map[string]writerReservation{}}
			parent.Reservations[name]=writerReservation{ID:w.id,StageID:w.stageID,Expires:expires}
			if err:=w.fs.putTo(w.db,w.fs.docID(parent.ID),parent);err!=nil{return err}
		}else{
			current,ok,err:=w.fs.getFrom(w.db,w.fs.nodeID(w.nodeID));if err!=nil{return err};if !ok{return os.ErrNotExist}
			if current.Revision!=w.baseRevision{return errConcurrentWriteConflict}
			current.Writer=&writerReservation{ID:w.id,StageID:w.stageID,Expires:expires}
			if err:=w.fs.putTo(w.db,w.fs.nodeID(current.ID),current);err!=nil{return err}
		}
		if err:=w.flushDirtyChunksWithDB(w.db,nil);err!=nil{return err}
		stage:=node{Type:"fsstage",Account:w.fs.account,ID:w.nodeID,Size:w.size,Mode:w.mode,UID:w.uid,GID:w.gid,Revision:w.baseRevision,Expires:expires,Chunks:w.chunks,Extents:w.extents}
		body,err:=json.Marshal(stage);if err!=nil{return err}
		if len(w.pendingBlobs)>0{return w.db.PutJSONWithBlobs(w.stageID,body,w.pendingBlobs)}
		return w.db.PutJSON(w.stageID,body)
	})
	if err!=nil{return err}
	w.clearDirtyChunksLocked()
	w.stagePersisted=true
	reader,body,ok,err:=w.db.OpenReader(w.stageID);if err!=nil{return err};if !ok{return os.ErrNotExist}
	var persisted node
	if err=json.Unmarshal(body,&persisted);err!=nil{reader.Close();return fmt.Errorf("decode persisted writer stage: %w",err)}
	w.chunks=persisted.Chunks
	w.extents=persisted.Extents
	w.releasePendingBlobs()
	if w.stageReader!=nil{w.stageReader.Close()}
	w.stageReader=reader
	w.stageValid=true
	return nil
}
func(w *Writer) prepareCommit()error{
	// Existing-file revision conflicts can be rejected before creating blobs.
	// New-file name and reservation checks are performed against the shared
	// parent snapshot in the atomic publication transaction.
	if !w.newFile{
		current,ok,err:=w.fs.getFrom(w.db,w.fs.nodeID(w.nodeID))
		if err!=nil{return err}
		if !ok{return os.ErrNotExist}
		if current.Revision!=w.baseRevision{return errConcurrentWriteConflict}
		if w.stagePersisted&&(current.Writer==nil||current.Writer.ID!=w.id){return errWriterStageLeaseLost}
	}
	// This phase only validates the current revision and writer lease.
	// The commit coordinator creates and attaches blobs using the publication
	// database handle so the blob and file document share one transaction.
	return nil
}

func(w *Writer) publishInTransaction(db *native.Database,parents map[string]pendingParentUpdate,changedParents map[string]struct{})error{
	w.pathMu.RLock();defer w.pathMu.RUnlock()
	parentID,name:=w.parentID,w.name
	var current *node
	var ok bool
	var err error
	nodeDocID:=w.fs.nodeID(w.nodeID)
	targetParentID,targetName:=parentID,name
	if !w.newFile{
		current,ok,err=w.fs.getFrom(db,nodeDocID);if err!=nil{return err};if !ok{return os.ErrNotExist}
		if current.Revision!=w.baseRevision{return errConcurrentWriteConflict}
		if w.stagePersisted&&(current.Writer==nil||current.Writer.ID!=w.id){return errWriterStageLeaseLost}
		targetParentID,targetName=current.ParentID,current.Name
	}
	var parentUpdate pendingParentUpdate
	var parentDocID string
	if w.newFile{
		parentDocID=w.fs.docID(targetParentID)
		parentUpdate,ok=parents[parentDocID]
		if !ok{
			var parent *node
			parent,ok,err=w.fs.getFrom(db,parentDocID);if err!=nil{return err};if !ok{return os.ErrNotExist}
			parentUpdate=pendingParentUpdate{fs:w.fs,value:parent}
		}
		parent:=parentUpdate.value
		if _,found,e:=w.fs.childIDFromParent(db,parentUpdate.value,targetName);e!=nil{return e}else if found{return os.ErrExist}
		if w.stagePersisted{reservation,found:=parent.Reservations[targetName];if !found||reservation.ID!=w.id{return errWriterStageLeaseLost}}
	}
	now:=time.Now().UnixNano();revision:=uint64(1);if current!=nil{revision=current.Revision+1}
	n:=&node{Type:"fsnode",Account:w.fs.account,ID:w.nodeID,ParentID:targetParentID,Name:targetName,Mode:w.mode,UID:w.uid,GID:w.gid,Size:w.size,ModTime:now,AccessTime:now,ChangeTime:now,Revision:revision,Chunks:w.chunks,Extents:w.extents}
	if current!=nil{n.Directory=false;if w.modTime.IsZero(){n.ModTime=current.ModTime};if w.accessTime.IsZero(){n.AccessTime=current.AccessTime}}
	if !w.modTime.IsZero(){n.ModTime=w.modTime.UnixNano()}
	if !w.accessTime.IsZero(){n.AccessTime=w.accessTime.UnixNano()}
	if len(w.pendingBlobs)>0 {
		body,marshalErr:=json.Marshal(n);if marshalErr!=nil{return marshalErr}
		if err=db.PutJSONWithBlobs(nodeDocID,body,w.pendingBlobs);err!=nil{return err}
	}else if err=w.fs.putTo(db,nodeDocID,n);err!=nil{return err}
	if w.newFile{
		if err=w.fs.putEntryTo(db,targetParentID,targetName,nodeDocID);err!=nil{return err}
		parent:=parentUpdate.value
		delete(parent.Reservations,targetName)
		parent.Revision++;parent.ChangeTime=now
		parents[parentDocID]=parentUpdate
		changedParents[parentDocID]=struct{}{}
	}
	_,err=db.Delete(w.stageID);return err
}
func(w *Writer) Close()error{
	w.mu.Lock();defer w.mu.Unlock();if w.closed{return nil}
	if err:=w.fs.engine.commitWriter(w);err!=nil{return err}
	w.closed=true
	w.clearDirtyChunksLocked()
	w.releasePendingBlobs()
	if w.baseReader!=nil{w.baseReader.Close();w.baseReader=nil}
	if w.stageReader!=nil{w.stageReader.Close();w.stageReader=nil}
	w.fs.engine.releaseWriter(w)
	writerDB:=w.db;w.db=nil;if writerDB!=nil{w.fs.engine.writerPool<-writerDB}
	w.fs.engine.writerWG.Done()
	return nil
}
func(w *Writer) Abort()error{
	w.mu.Lock();defer w.mu.Unlock();if w.closed{return nil}
	if w.stagePersisted{
		err:=w.transact(func()error{
			w.pathMu.RLock();defer w.pathMu.RUnlock()
			parentID,name:=w.parentID,w.name
			if w.newFile{
				parent,ok,e:=w.fs.getFrom(w.db,w.fs.docID(parentID));if e!=nil{return e}
				if ok{if reservation,found:=parent.Reservations[name];found&&reservation.ID==w.id{delete(parent.Reservations,name);if e=w.fs.putTo(w.db,w.fs.docID(parent.ID),parent);e!=nil{return e}}}
			}else{
				current,ok,e:=w.fs.getFrom(w.db,w.fs.nodeID(w.nodeID));if e!=nil{return e}
				if ok&&current.Writer!=nil&&current.Writer.ID==w.id{current.Writer=nil;if e=w.fs.putTo(w.db,w.fs.nodeID(current.ID),current);e!=nil{return e}}
			}
			_,e:=w.db.Delete(w.stageID);return e
		})
		if err!=nil{return err}
	}
	w.clearDirtyChunksLocked()
	w.releasePendingBlobs()
	w.closed=true
	if w.baseReader!=nil{w.baseReader.Close();w.baseReader=nil}
	if w.stageReader!=nil{w.stageReader.Close();w.stageReader=nil}
	w.fs.engine.releaseWriter(w)
	writerDB:=w.db;w.db=nil;if writerDB!=nil{w.fs.engine.writerPool<-writerDB};w.fs.engine.writerWG.Done()
	return nil
}
func(w *Writer) forceClose()error{
	w.mu.Lock();if w.closed{w.mu.Unlock();return nil}
	if w.baseReader!=nil{w.baseReader.Close();w.baseReader=nil};if w.stageReader!=nil{w.stageReader.Close();w.stageReader=nil}
	w.clearDirtyChunksLocked()
	w.releasePendingBlobs()
	writerDB:=w.db;w.db=nil;w.closed=true;w.mu.Unlock()
	var err error;if writerDB!=nil{err=writerDB.Close()}
	w.fs.engine.releaseWriter(w);w.fs.engine.writerPool<-nil;w.fs.engine.writerWG.Done();return err
}
func(f *Filesystem) DurabilityPolicy()string{
	if f.engine.fullSync{return "Couchbase Lite C fullSync=true; transaction commit uses full synchronous durability on local stable media"}
	return "Couchbase Lite C fullSync=false; benchmark-only comparison on disposable data, not a production durability policy"
}
func(f *Filesystem) Close()error{return nil}
