//go:build linux && cgo

package couchbase

import (
	"bytes"
	"encoding/json"
	"fmt"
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


func TestDatabaseReadsCoalescedBlobChunkOffsets(t *testing.T) {
	db, err := Open(t.TempDir(), "coalesced-blob-test")
	if err != nil { t.Fatal(err) }
	defer db.Close()

	blob, err := db.CreateBlob([]byte("alpha--beta"))
	if err != nil { t.Fatal(err) }
	chunks := map[string]json.RawMessage{
		"0": blob,
		"1": mustJSON(t, map[string]any{"blob": json.RawMessage(blob), "offset": 7}),
	}
	body, err := json.Marshal(map[string]any{"type":"file", "size":11, "chunks":chunks})
	if err != nil { t.Fatal(err) }
	if err := db.PutJSON("coalesced-node", body); err != nil { t.Fatal(err) }

	reader, _, exists, err := db.OpenReader("coalesced-node")
	if err != nil || !exists { t.Fatalf("open coalesced reader: exists=%t err=%v", exists, err) }
	defer reader.Close()

	first := make([]byte, 5)
	if n, err := reader.ReadChunk(0, 0, first); err != nil || n != 5 || !bytes.Equal(first, []byte("alpha")) {
		t.Fatalf("legacy direct blob reference: n=%d data=%q err=%v", n, first, err)
	}
	second := make([]byte, 4)
	if n, err := reader.ReadChunk(1, 0, second); err != nil || n != 4 || !bytes.Equal(second, []byte("beta")) {
		t.Fatalf("coalesced blob offset: n=%d data=%q err=%v", n, second, err)
	}
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil { t.Fatal(err) }
	return encoded
}


func TestDatabaseReadsAcrossBlobExtentBoundaries(t *testing.T) {
	db, err := Open(t.TempDir(), "blob-extent-read-test")
	if err != nil { t.Fatal(err) }
	defer db.Close()

	const chunkSize = 32 * 1024
	payload := make([]byte, chunkSize+4)
	copy(payload[chunkSize-4:], []byte("edgetail"))
	blob, err := db.CreateBlob(payload)
	if err != nil { t.Fatal(err) }
	body, err := json.Marshal(map[string]any{
		"type":"file", "size":chunkSize+4,
		"extents":[]any{map[string]any{"start":0,"count":2,"blob":json.RawMessage(blob),"offset":0}},
	})
	if err != nil { t.Fatal(err) }
	if err := db.PutJSON("extent-node", body); err != nil { t.Fatal(err) }
	reader, _, exists, err := db.OpenReader("extent-node")
	if err != nil || !exists { t.Fatalf("open extent reader: exists=%t err=%v", exists, err) }
	defer reader.Close()

	across := make([]byte, 8)
	if n, err := reader.ReadChunk(0, chunkSize-4, across); err != nil || n != 8 || !bytes.Equal(across, []byte("edgetail")) {
		t.Fatalf("cross-extent-range read: n=%d data=%q err=%v", n, across, err)
	}
	last := make([]byte, 4)
	if n, err := reader.ReadChunk(1, 0, last); err != nil || n != 4 || !bytes.Equal(last, []byte("tail")) {
		t.Fatalf("second logical chunk read: n=%d data=%q err=%v", n, last, err)
	}
}


func TestDatabaseGetChildIDResultSemantics(t *testing.T) {
    db, err := Open(t.TempDir(), "child-id-test")
    if err != nil { t.Fatal(err) }
    defer db.Close()

    if err := db.PutJSON("directory", []byte(`{"directory":true,"children":{}}`)); err != nil { t.Fatal(err) }
    if err := db.PutJSON("entry", []byte(`{"nodeId":"node-1"}`)); err != nil { t.Fatal(err) }
    if err := db.PutJSON("legacy-directory", []byte(`{"directory":true,"children":{"legacy":"node-legacy"}}`)); err != nil { t.Fatal(err) }
    if err := db.PutJSON("regular-file", []byte(`{"directory":false}`)); err != nil { t.Fatal(err) }

    id, found, isDirectory, err := db.GetChildID("directory", "entry", "file")
    if err != nil || !found || !isDirectory || id != "node-1" {
        t.Fatalf("indexed child: id=%q found=%t directory=%t err=%v", id, found, isDirectory, err)
    }
    id, found, isDirectory, err = db.GetChildID("directory", "missing-entry", "missing")
    if err != nil || found || !isDirectory || id != "" {
        t.Fatalf("missing child in directory: id=%q found=%t directory=%t err=%v", id, found, isDirectory, err)
    }
    id, found, isDirectory, err = db.GetChildID("legacy-directory", "legacy-entry", "legacy")
    if err != nil || !found || !isDirectory || id != "node-legacy" {
        t.Fatalf("legacy child: id=%q found=%t directory=%t err=%v", id, found, isDirectory, err)
    }
    id, found, isDirectory, err = db.GetChildID("regular-file", "missing-entry", "child")
    if err != nil || found || isDirectory || id != "" {
        t.Fatalf("child of regular file: id=%q found=%t directory=%t err=%v", id, found, isDirectory, err)
    }
    id, found, isDirectory, err = db.GetChildID("missing-parent", "missing-entry", "child")
    if err != nil || found || isDirectory || id != "" {
        t.Fatalf("missing parent: id=%q found=%t directory=%t err=%v", id, found, isDirectory, err)
    }
}


func TestPutJSONWithBlobsSupportsRepeatedSharedBlobReferences(t *testing.T) {
    db, err := Open(t.TempDir(), "shared-blob-reference-test")
    if err != nil { t.Fatal(err) }
    defer db.Close()

    const logicalChunkSize = 32 * 1024
    payload := make([]byte, logicalChunkSize*2)
    for i := range payload { payload[i] = byte(i*31 + 7) }
    writer, err := db.NewBlobWriter()
    if err != nil { t.Fatal(err) }
    if err := writer.Write(payload); err != nil { writer.Close(); t.Fatal(err) }
    blob, err := writer.FinishObject()
    if err != nil { t.Fatal(err) }
    defer blob.Close()

    placeholder := json.RawMessage(`{"__v_sftp_blob_index":0}`)
    body, err := json.Marshal(map[string]any{
        "type":"file",
        "size":logicalChunkSize*3,
        "extents":[]any{
            map[string]any{"start":0,"count":1,"blob":placeholder,"offset":0},
            map[string]any{"start":2,"count":1,"blob":placeholder,"offset":logicalChunkSize},
        },
    })
    if err != nil { t.Fatal(err) }
    if err := db.Begin(); err != nil { t.Fatal(err) }
    if err := db.PutJSONWithBlobs("shared-blob-file", body, []*Blob{blob}); err != nil {
        _ = db.End(false)
        t.Fatal(err)
    }
    if err := db.End(true); err != nil { t.Fatal(err) }

    reader, _, exists, err := db.OpenReader("shared-blob-file")
    if err != nil || !exists { t.Fatalf("open shared-blob reader: exists=%t err=%v", exists, err) }
    defer reader.Close()
    first := make([]byte, logicalChunkSize)
    if n, err := reader.ReadChunk(0, 0, first); err != nil || n != len(first) || !bytes.Equal(first, payload[:logicalChunkSize]) {
        t.Fatalf("first shared extent: n=%d err=%v", n, err)
    }
    second := make([]byte, logicalChunkSize)
    if n, err := reader.ReadChunk(2, 0, second); err != nil || n != len(second) || !bytes.Equal(second, payload[logicalChunkSize:]) {
        t.Fatalf("second shared extent: n=%d err=%v", n, err)
    }
    hole := make([]byte, 1)
    if n, err := reader.ReadChunk(1, 0, hole); err != nil || n != 0 {
        t.Fatalf("sparse hole read: n=%d err=%v", n, err)
    }
}


func TestDatabaseGetChildNodeJSON(t *testing.T) {
	db, err := Open(t.TempDir(), "child-node-json-test")
	if err != nil { t.Fatal(err) }
	defer db.Close()

	parentID := "root::account-1"
	nodeID := "node::account-1::node-1"
	if err := db.PutJSON(parentID, []byte(`{"type":"fsnode","account":"account-1","id":"root","directory":true,"children":{}}`)); err != nil { t.Fatal(err) }
	if err := db.PutJSON(nodeID, []byte(`{"type":"fsnode","account":"account-1","id":"node-1"}`)); err != nil { t.Fatal(err) }
	if err := db.PutJSON("entry-1", []byte(`{"type":"fsentry","nodeId":"node::account-1::node-1"}`)); err != nil { t.Fatal(err) }

	gotID, body, found, isDirectory, err := db.GetChildNodeJSON(parentID, "entry-1", "file")
	if err != nil || !found || !isDirectory { t.Fatalf("entry/node lookup: id=%q found=%t dir=%t err=%v", gotID, found, isDirectory, err) }
	if gotID != nodeID { t.Fatalf("node document ID=%q, want %q", gotID, nodeID) }
	if !json.Valid(body) || !bytes.Contains(body, []byte(`"account":"account-1"`)) {
		t.Fatalf("node JSON is invalid or incomplete: %s", body)
	}

	if _, _, found, isDirectory, err := db.GetChildNodeJSON(parentID, "missing-entry", "missing"); err != nil || found || !isDirectory {
		t.Fatalf("missing entry: found=%t dir=%t err=%v", found, isDirectory, err)
	}

	if err := db.PutJSON("legacy-parent", []byte(`{"type":"fsnode","account":"account-1","id":"legacy-parent","directory":true,"children":{"legacy":"node::account-1::node-1"}}`)); err != nil { t.Fatal(err) }
	if _, _, found, isDirectory, err := db.GetChildNodeJSON("legacy-parent", "missing-legacy-entry", "legacy"); err != nil || !found || !isDirectory {
		t.Fatalf("legacy fallback: found=%t dir=%t err=%v", found, isDirectory, err)
	}

	if err := db.PutJSON("file-parent", []byte(`{"type":"fsnode","account":"account-1","id":"file-parent","directory":false,"children":{}}`)); err != nil { t.Fatal(err) }
	if _, _, found, isDirectory, err := db.GetChildNodeJSON("file-parent", "missing-entry", "child"); err != nil || found || isDirectory {
		t.Fatalf("non-directory parent: found=%t dir=%t err=%v", found, isDirectory, err)
	}

	if err := db.PutJSON("dangling-entry", []byte(`{"type":"fsentry","nodeId":"node::account-1::missing"}`)); err != nil { t.Fatal(err) }
	if _, _, found, _, err := db.GetChildNodeJSON(parentID, "dangling-entry", "dangling"); err == nil || found {
		t.Fatalf("dangling entry: found=%t err=%v, want an error", found, err)
	}
}


func TestDirectoryQueriesReuseBoundParametersAcrossParents(t *testing.T) {
	db, err := Open(t.TempDir(), "directory-query-parameters")
	if err != nil { t.Fatal(err) }
	defer db.Close()

	fixtures := []struct {
		account, parent, name, nodeID string
	}{
		{"account-a", "parent-a", "alpha", "node-a"},
		{"account-b", "parent-b", "beta", "node-b"},
	}
	for _, fixture := range fixtures {
		entryID := "entry-" + fixture.nodeID
		entry, err := json.Marshal(map[string]string{
			"type": "fsentry", "account": fixture.account,
			"parentId": fixture.parent, "name": fixture.name, "nodeId": fixture.nodeID,
		})
		if err != nil { t.Fatal(err) }
		if err := db.PutJSON(entryID, entry); err != nil { t.Fatal(err) }
		node, err := json.Marshal(map[string]any{
			"type": "fsnode", "account": fixture.account, "id": fixture.nodeID,
			"name": fixture.name, "directory": false, "mode": 420,
			"uid": 1000, "gid": 1000, "size": 7, "modTime": 1,
			"accessTime": 1, "changeTime": 1, "revision": 1,
		})
		if err != nil { t.Fatal(err) }
		if err := db.PutJSON(fixture.nodeID, node); err != nil { t.Fatal(err) }
	}

	// Alternate parameters on the same compiled query to prove bindings are
	// replaced for each execution rather than leaking from the previous call.
	for _, fixture := range fixtures {
		entries, err := db.ListChildren(fixture.account, fixture.parent)
		if err != nil { t.Fatalf("ListChildren(%q, %q): %v", fixture.account, fixture.parent, err) }
		if len(entries) != 1 || entries[0].Name != fixture.name || entries[0].NodeID != fixture.nodeID {
			t.Fatalf("ListChildren(%q, %q) = %#v", fixture.account, fixture.parent, entries)
		}
	}
	entries, err := db.ListChildren(fixtures[0].account, fixtures[0].parent)
	if err != nil || len(entries) != 1 || entries[0].Name != fixtures[0].name {
		t.Fatalf("repeated ListChildren binding: entries=%#v err=%v", entries, err)
	}

	for _, fixture := range fixtures {
		entries, err := db.ListChildrenWithNodes(fixture.account, fixture.parent)
		if err != nil { t.Fatalf("ListChildrenWithNodes(%q, %q): %v", fixture.account, fixture.parent, err) }
		if len(entries) != 1 || entries[0].Name != fixture.name || entries[0].NodeID != fixture.nodeID {
			t.Fatalf("ListChildrenWithNodes(%q, %q) = %#v", fixture.account, fixture.parent, entries)
		}
		var node map[string]any
		if err := json.Unmarshal(entries[0].Node, &node); err != nil || node["account"] != fixture.account {
			t.Fatalf("node metadata for %q = %v, err=%v", fixture.nodeID, node, err)
		}
	}
	joined, err := db.ListChildrenJoin(fixtures[0].account, fixtures[0].parent)
	if err != nil { t.Fatalf("joined directory query: %v", err) }
	if len(joined) != 1 || joined[0].Name != fixtures[0].name || joined[0].NodeID != fixtures[0].nodeID {
		t.Fatalf("joined directory result = %#v", joined)
	}
	var joinedNode map[string]any
	if err := json.Unmarshal(joined[0].Node, &joinedNode); err != nil || joinedNode["account"] != fixtures[0].account {
		t.Fatalf("joined node metadata = %v, err=%v", joinedNode, err)
	}

}

func BenchmarkDirectoryListingQueryVariants(b *testing.B) {
	db, err := Open(b.TempDir(), "directory-query-variants")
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
	for _, variant := range []struct{name string; run func() ([]DirectoryNodeEntry,error)}{
		{"native-projection", func() ([]DirectoryNodeEntry,error) { return db.ListChildrenWithNodes("bench","root") }},
		{"sqlpp-join", func() ([]DirectoryNodeEntry,error) { return db.ListChildrenJoin("bench","root") }},
	} {
		b.Run(variant.name, func(b *testing.B) {
			b.ReportAllocs()
			for i:=0;i<b.N;i++ {
				entries, err := variant.run()
				if err != nil { b.Fatal(err) }
				if len(entries)!=count { b.Fatalf("got %d entries, want %d",len(entries),count) }
			}
		})
	}
}

