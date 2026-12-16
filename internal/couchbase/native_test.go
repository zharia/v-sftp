//go:build linux && cgo

package couchbase

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestDatabaseDocumentsAndBlobChunks(t *testing.T) {
	directory := t.TempDir()
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := Open(directory, "native-test")
	if err != nil {
		t.Fatalf("open Couchbase Lite: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close Couchbase Lite: %v", err)
		}
	}()

	if err := db.PutJSON("node-1", []byte(`{"type":"file","size":7,"chunks":{}}`)); err != nil {
		t.Fatalf("save document: %v", err)
	}
	blob, err := db.CreateBlob([]byte("payload"))
	if err != nil {
		t.Fatalf("create blob: %v", err)
	}
	var blobValue map[string]any
	if err := json.Unmarshal(blob, &blobValue); err != nil {
		t.Fatalf("blob metadata is not JSON: %v", err)
	}
	if blobValue["@type"] != "blob" {
		t.Fatalf("blob marker = %v, want blob", blobValue["@type"])
	}
	body, err := json.Marshal(map[string]any{"type":"file","size":7,"chunks":map[string]json.RawMessage{"0":blob}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutJSON("node-1", body); err != nil {
		t.Fatalf("save blob reference: %v", err)
	}
	got, exists, err := db.GetJSON("node-1")
	if err != nil || !exists {
		t.Fatalf("read document: exists=%t err=%v", exists, err)
	}
	if !json.Valid(got) {
		t.Fatalf("document JSON is invalid: %s", got)
	}

	reader, _, exists, err := db.OpenReader("node-1")
	if err != nil || !exists {
		t.Fatalf("open reader: exists=%t err=%v", exists, err)
	}
	defer reader.Close()
	buffer := make([]byte, 7)
	n, err := reader.ReadChunk(0, 0, buffer)
	if err != nil {
		t.Fatalf("read blob chunk: %v", err)
	}
	if n != len(buffer) || !bytes.Equal(buffer, []byte("payload")) {
		t.Fatalf("read blob = %q (%d bytes)", buffer[:n], n)
	}
}

func TestDatabaseTransactionRollback(t *testing.T) {
	db, err := Open(t.TempDir(), "rollback-test")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Begin(); err != nil {
		t.Fatal(err)
	}
	if err := db.PutJSON("temporary", []byte(`{"value":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := db.End(false); err != nil {
		t.Fatal(err)
	}
	if _, exists, err := db.GetJSON("temporary"); err != nil || exists {
		t.Fatalf("rolled-back document exists=%t err=%v", exists, err)
	}
}
