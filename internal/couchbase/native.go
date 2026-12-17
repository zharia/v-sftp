//go:build linux && cgo

package couchbase

/*
#cgo LDFLAGS: -lcblite
#include <stdlib.h>
#include "native.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"unsafe"
)

type Database struct {
	handle *C.vs_cbl_db
}


type DirectoryEntry struct {
    Name string `json:"name"`
    NodeID string `json:"nodeId"`
}

type DirectoryNodeEntry struct {
	Name string `json:"name"`
	NodeID string `json:"nodeId"`
	Node json.RawMessage `json:"node"`
}

func (db *Database) GetChildID(parentDocumentID, entryDocumentID, childName string) (string, bool, bool, error) {
    parent := C.CString(parentDocumentID); entry := C.CString(entryDocumentID); name := C.CString(childName)
    defer C.free(unsafe.Pointer(parent)); defer C.free(unsafe.Pointer(entry)); defer C.free(unsafe.Pointer(name))
    var output *C.char; var outputLen C.size_t; var isDirectory C.int; var message [1024]C.char
    rc := C.vs_cbl_get_child_id(db.handle, parent, entry, name, &output, &outputLen, &isDirectory, &message[0], C.size_t(len(message)))
    if rc == 1 { return "", false, false, nil } // parent document is absent
    if rc == 2 { return "", false, false, nil } // parent exists but is not a directory
    if rc == 3 { return "", false, true, nil }  // child is absent; parent is a directory
    if rc != 0 { return "", false, false, nativeError(&message) }
    defer C.vs_cbl_free(unsafe.Pointer(output))
    return C.GoStringN(output, C.int(outputLen)), true, true, nil
}


func (db *Database) GetEntryID(entryDocumentID string) (string, bool, error) {
    entry := C.CString(entryDocumentID)
    defer C.free(unsafe.Pointer(entry))
    var output *C.char
    var outputLen C.size_t
    var message [1024]C.char
    rc := C.vs_cbl_get_entry_id(db.handle, entry, &output, &outputLen, &message[0], C.size_t(len(message)))
    if rc == 1 { return "", false, nil }
    if rc != 0 { return "", false, nativeError(&message) }
    defer C.vs_cbl_free(unsafe.Pointer(output))
    return C.GoStringN(output, C.int(outputLen)), true, nil
}


func (db *Database) GetChildNodeJSON(parentDocumentID, entryDocumentID, childName string) (string, []byte, bool, bool, error) {
	parent := C.CString(parentDocumentID)
	entry := C.CString(entryDocumentID)
	name := C.CString(childName)
	defer C.free(unsafe.Pointer(parent))
	defer C.free(unsafe.Pointer(entry))
	defer C.free(unsafe.Pointer(name))
	var nodeDocumentID *C.char
	var nodeDocumentIDLen C.size_t
	var body *C.char
	var bodyLen C.size_t
	var isDirectory C.int
	var message [1024]C.char
	rc := C.vs_cbl_get_child_node_json(db.handle, parent, entry, name,
		&nodeDocumentID, &nodeDocumentIDLen, &body, &bodyLen, &isDirectory,
		&message[0], C.size_t(len(message)))
	if rc == 1 || rc == 2 || rc == 3 {
		return "", nil, false, isDirectory != 0, nil
	}
	if rc != 0 {
		return "", nil, false, isDirectory != 0, nativeError(&message)
	}
	defer C.vs_cbl_free(unsafe.Pointer(nodeDocumentID))
	defer C.vs_cbl_free(unsafe.Pointer(body))
	return C.GoStringN(nodeDocumentID, C.int(nodeDocumentIDLen)), C.GoBytes(unsafe.Pointer(body), C.int(bodyLen)), true, isDirectory != 0, nil
}

func (db *Database) GetLegacyChildID(parentDocumentID, childName string) (string, bool, bool, error) {
    parent := C.CString(parentDocumentID)
    name := C.CString(childName)
    defer C.free(unsafe.Pointer(parent))
    defer C.free(unsafe.Pointer(name))
    var output *C.char
    var outputLen C.size_t
    var isDirectory C.int
    var message [1024]C.char
    rc := C.vs_cbl_get_legacy_child_id(db.handle, parent, name, &output, &outputLen, &isDirectory, &message[0], C.size_t(len(message)))
    if rc == 1 { return "", false, false, nil }
    if rc == 2 { return "", false, false, nil }
    if rc == 3 { return "", false, true, nil }
    if rc != 0 { return "", false, false, nativeError(&message) }
    defer C.vs_cbl_free(unsafe.Pointer(output))
    return C.GoStringN(output, C.int(outputLen)), true, true, nil
}

func (db *Database) ListChildrenWithNodes(account, parentID string) ([]DirectoryNodeEntry, error) {
	caccount := C.CString(account)
	cparent := C.CString(parentID)
	defer C.free(unsafe.Pointer(caccount))
	defer C.free(unsafe.Pointer(cparent))
	var output *C.char
	var outputLen C.size_t
	var message [1024]C.char
	if C.vs_cbl_list_children_with_nodes(db.handle, caccount, cparent, &output, &outputLen, &message[0], C.size_t(len(message))) != 0 {
		return nil, nativeError(&message)
	}
	defer C.vs_cbl_free(unsafe.Pointer(output))
	body := C.GoBytes(unsafe.Pointer(output), C.int(outputLen))
	var entries []DirectoryNodeEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, fmt.Errorf("decode Couchbase Lite directory nodes: %w", err)
	}
	return entries, nil
}

func (db *Database) ListChildrenJoin(account, parentID string) ([]DirectoryNodeEntry, error) {
	caccount := C.CString(account)
	cparent := C.CString(parentID)
	defer C.free(unsafe.Pointer(caccount))
	defer C.free(unsafe.Pointer(cparent))
	var output *C.char
	var outputLen C.size_t
	var message [1024]C.char
	if C.vs_cbl_list_children_join(db.handle, caccount, cparent, &output, &outputLen, &message[0], C.size_t(len(message))) != 0 {
		return nil, nativeError(&message)
	}
	defer C.vs_cbl_free(unsafe.Pointer(output))
	body := C.GoBytes(unsafe.Pointer(output), C.int(outputLen))
	var entries []DirectoryNodeEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, fmt.Errorf("decode joined Couchbase Lite directory query: %w", err)
	}
	return entries, nil
}

func (db *Database) ListChildren(account, parentID string) ([]DirectoryEntry, error) {
    caccount := C.CString(account); cparent := C.CString(parentID)
    defer C.free(unsafe.Pointer(caccount)); defer C.free(unsafe.Pointer(cparent))
    var output *C.char; var outputLen C.size_t; var message [1024]C.char
    if C.vs_cbl_list_children(db.handle, caccount, cparent, &output, &outputLen, &message[0], C.size_t(len(message))) != 0 {
        return nil, nativeError(&message)
    }
    defer C.vs_cbl_free(unsafe.Pointer(output))
    body := C.GoBytes(unsafe.Pointer(output), C.int(outputLen))
    var entries []DirectoryEntry
    if err := json.Unmarshal(body, &entries); err != nil { return nil, fmt.Errorf("decode Couchbase Lite directory query: %w", err) }
    return entries, nil
}

type Reader struct {
	handle *C.vs_cbl_reader
}

type BlobWriter struct {
	db *Database
	handle *C.vs_cbl_blob_writer
}

type Blob struct { handle *C.vs_cbl_blob }

func nativeError(buf *[1024]C.char) error {
	message := C.GoString(&buf[0])
	if message == "" {
		message = "unknown Couchbase Lite C API failure"
	}
	return errors.New(message)
}

func Open(directory, name string) (*Database, error) {
	return OpenWithFullSync(directory, name, true)
}

// OpenWithFullSync opens a database with an explicit Full Sync durability
// setting. Production callers use Open; the storage benchmark uses this only
// to quantify the durability cost on disposable benchmark databases.
func OpenWithFullSync(directory, name string, fullSync bool) (*Database, error) {
	dir := C.CString(directory)
	dbName := C.CString(name)
	defer C.free(unsafe.Pointer(dir))
	defer C.free(unsafe.Pointer(dbName))
	var handle *C.vs_cbl_db
	var message [1024]C.char
	fullSyncFlag := C.int(0)
	if fullSync {
		fullSyncFlag = 1
	}
	if C.vs_cbl_open(dir, dbName, fullSyncFlag, &handle, &message[0], C.size_t(len(message))) != 0 {
		return nil, nativeError(&message)
	}
	return &Database{handle: handle}, nil
}

func (db *Database) Close() error {
	if db == nil || db.handle == nil {
		return nil
	}
	var message [1024]C.char
	rc := C.vs_cbl_close(db.handle, &message[0], C.size_t(len(message)))
	db.handle = nil
	if rc != 0 {
		return nativeError(&message)
	}
	return nil
}

func (db *Database) Begin() error {
	var message [1024]C.char
	if C.vs_cbl_begin(db.handle, &message[0], C.size_t(len(message))) != 0 {
		return nativeError(&message)
	}
	return nil
}

func (db *Database) End(commit bool) error {
	var message [1024]C.char
	flag := C.int(0)
	if commit {
		flag = 1
	}
	if C.vs_cbl_end(db.handle, flag, &message[0], C.size_t(len(message))) != 0 {
		return nativeError(&message)
	}
	return nil
}

func (db *Database) GetJSON(id string) ([]byte, bool, error) {
	cid := C.CString(id)
	defer C.free(unsafe.Pointer(cid))
	var output *C.char
	var outputLen C.size_t
	var message [1024]C.char
	rc := C.vs_cbl_get_json(db.handle, cid, &output, &outputLen, &message[0], C.size_t(len(message)))
	if rc == 1 {
		return nil, false, nil
	}
	if rc != 0 {
		return nil, false, nativeError(&message)
	}
	defer C.vs_cbl_free(unsafe.Pointer(output))
	return C.GoBytes(unsafe.Pointer(output), C.int(outputLen)), true, nil
}

func (db *Database) PutJSON(id string, body []byte) error {
	cid := C.CString(id)
	defer C.free(unsafe.Pointer(cid))
	var ptr *C.char
	if len(body) > 0 {
		ptr = (*C.char)(unsafe.Pointer(&body[0]))
	}
	var message [1024]C.char
	if C.vs_cbl_put_json(db.handle, cid, ptr, C.size_t(len(body)), &message[0], C.size_t(len(message))) != 0 {
		return nativeError(&message)
	}
	runtime.KeepAlive(body)
	return nil
}


func (db *Database) PutJSONWithBlobs(id string, body []byte, blobs []*Blob) error {
    if len(blobs) == 0 { return db.PutJSON(id, body) }
    cid := C.CString(id)
    defer C.free(unsafe.Pointer(cid))
    var bodyPtr *C.char
    if len(body) > 0 { bodyPtr = (*C.char)(unsafe.Pointer(&body[0])) }

    arrayBytes := C.size_t(len(blobs)) * C.size_t(unsafe.Sizeof(uintptr(0)))
    raw := C.malloc(arrayBytes)
    if raw == nil { return errors.New("allocate native blob pointer array") }
    defer C.free(raw)
    nativeBlobs := unsafe.Slice((**C.vs_cbl_blob)(raw), len(blobs))
    for i, blob := range blobs {
        if blob == nil || blob.handle == nil { return fmt.Errorf("prepared Couchbase Lite blob %d is closed", i) }
        nativeBlobs[i] = blob.handle
    }

    var message [1024]C.char
    if C.vs_cbl_put_json_with_blobs(db.handle, cid, bodyPtr, C.size_t(len(body)),
        (**C.vs_cbl_blob)(raw), C.size_t(len(blobs)), &message[0], C.size_t(len(message))) != 0 {
        return nativeError(&message)
    }
    runtime.KeepAlive(body)
    runtime.KeepAlive(blobs)
    return nil
}

func (db *Database) Delete(id string) (bool, error) {
	cid := C.CString(id)
	defer C.free(unsafe.Pointer(cid))
	var message [1024]C.char
	rc := C.vs_cbl_delete(db.handle, cid, &message[0], C.size_t(len(message)))
	if rc == 1 {
		return false, nil
	}
	if rc != 0 {
		return false, nativeError(&message)
	}
	return true, nil
}

func (db *Database) CreateBlob(data []byte) ([]byte, error) {
	var ptr unsafe.Pointer
	if len(data) > 0 {
		ptr = unsafe.Pointer(&data[0])
	}
	var output *C.char
	var outputLen C.size_t
	var message [1024]C.char
	if C.vs_cbl_blob_create(db.handle, ptr, C.size_t(len(data)), &output, &outputLen, &message[0], C.size_t(len(message))) != 0 {
		return nil, nativeError(&message)
	}
	defer C.vs_cbl_free(unsafe.Pointer(output))
	runtime.KeepAlive(data)
	return C.GoBytes(unsafe.Pointer(output), C.int(outputLen)), nil
}

func (db *Database) NewBlobWriter() (*BlobWriter, error) {
	var handle *C.vs_cbl_blob_writer
	var message [1024]C.char
	if C.vs_cbl_blob_writer_open(db.handle, &handle, &message[0], C.size_t(len(message))) != 0 {
		return nil, nativeError(&message)
	}
	return &BlobWriter{db:db,handle:handle},nil
}

func (w *BlobWriter) Write(data []byte) error {
	if w==nil||w.handle==nil{return errors.New("Couchbase Lite blob writer is closed")}
	var ptr unsafe.Pointer
	if len(data)>0{ptr=unsafe.Pointer(&data[0])}
	var message [1024]C.char
	if C.vs_cbl_blob_writer_write(w.handle,ptr,C.size_t(len(data)),&message[0],C.size_t(len(message)))!=0{return nativeError(&message)}
	runtime.KeepAlive(data)
	return nil
}

func (w *BlobWriter) Finish() ([]byte,error) {
	if w==nil||w.handle==nil||w.db==nil{return nil,errors.New("Couchbase Lite blob writer is closed")}
	var output *C.char
	var outputLen C.size_t
	var message [1024]C.char
	handle:=w.handle
	w.handle=nil
	if C.vs_cbl_blob_writer_finish(w.db.handle,handle,&output,&outputLen,&message[0],C.size_t(len(message)))!=0{return nil,nativeError(&message)}
	defer C.vs_cbl_free(unsafe.Pointer(output))
	return C.GoBytes(unsafe.Pointer(output),C.int(outputLen)),nil
}


func (w *BlobWriter) FinishObject() (*Blob, error) {
    if w == nil || w.handle == nil { return nil, errors.New("Couchbase Lite blob writer is closed") }
    handle := w.handle
    w.handle = nil
    var blob *C.vs_cbl_blob
    var message [1024]C.char
    if C.vs_cbl_blob_writer_finish_object(handle, &blob, &message[0], C.size_t(len(message))) != 0 {
        return nil, nativeError(&message)
    }
    return &Blob{handle:blob}, nil
}

func (blob *Blob) Retain() (*Blob, error) {
    if blob == nil || blob.handle == nil {
        return nil, errors.New("Couchbase Lite blob is closed")
    }
    handle := C.vs_cbl_blob_retain(blob.handle)
    if handle == nil {
        return nil, errors.New("could not retain Couchbase Lite blob")
    }
    return &Blob{handle:handle}, nil
}

func (blob *Blob) Close() {
    if blob == nil || blob.handle == nil { return }
    C.vs_cbl_blob_release(blob.handle)
    blob.handle = nil
}

func (w *BlobWriter) Close() {
	if w==nil||w.handle==nil{return}
	C.vs_cbl_blob_writer_close(w.handle)
	w.handle=nil
}

func (db *Database) OpenReader(id string) (*Reader, []byte, bool, error) {
	cid := C.CString(id)
	defer C.free(unsafe.Pointer(cid))
	var handle *C.vs_cbl_reader
	var output *C.char
	var outputLen C.size_t
	var message [1024]C.char
	rc := C.vs_cbl_reader_open(db.handle, cid, &handle, &output, &outputLen, &message[0], C.size_t(len(message)))
	if rc == 1 {
		return nil, nil, false, nil
	}
	if rc != 0 {
		return nil, nil, false, nativeError(&message)
	}
	defer C.vs_cbl_free(unsafe.Pointer(output))
	return &Reader{handle: handle}, C.GoBytes(unsafe.Pointer(output), C.int(outputLen)), true, nil
}

func (r *Reader) ReadChunk(index, offset uint64, dst []byte) (int, error) {
	var ptr unsafe.Pointer
	if len(dst) > 0 {
		ptr = unsafe.Pointer(&dst[0])
	}
	var message [1024]C.char
	n := C.vs_cbl_reader_read(r.handle, C.uint64_t(index), C.uint64_t(offset), ptr, C.size_t(len(dst)), &message[0], C.size_t(len(message)))
	runtime.KeepAlive(dst)
	if n < 0 {
		return 0, fmt.Errorf("read Couchbase Lite blob chunk: %w", nativeError(&message))
	}
	return int(n), nil
}

func (r *Reader) Close() {
	if r == nil || r.handle == nil {
		return
	}
	C.vs_cbl_reader_close(r.handle)
	r.handle = nil
}
