package couchbase

import (
	"context"
	"os"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestDirectoryListingCacheRejectsStaleFillAndCopiesValues(t *testing.T) {
	cache := newDirectoryListingCache()
	entries, epoch, found := cache.Get("acct", "root")
	if found || epoch != 0 {
		t.Fatalf("initial cache lookup: found=%t epoch=%d", found, epoch)
	}
	value := []storage.Entry{{Name: "before"}}
	if !cache.SetIfUnchanged("acct", "root", epoch, value) {
		t.Fatal("initial cache fill was rejected")
	}
	value[0].Name = "mutated"
	cached, _, found := cache.Get("acct", "root")
	if !found || len(cached) != 1 || cached[0].Name != "before" {
		t.Fatalf("cache did not retain an independent snapshot: %#v found=%t", cached, found)
	}

	cache.InvalidateAccount("acct")
	if cache.SetIfUnchanged("acct", "root", epoch, []storage.Entry{{Name: "stale"}}) {
		t.Fatal("stale in-flight fill was accepted after invalidation")
	}
	cached, nextEpoch, found := cache.Get("acct", "root")
	if found || nextEpoch != epoch+1 {
		t.Fatalf("invalidated lookup: found=%t epoch=%d", found, nextEpoch)
	}
}

func TestFilesystemListCacheInvalidatesOnMutation(t *testing.T) {
	ctx := context.Background()
	engine, err := Open(t.TempDir(), "directory-list-cache")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	fs := engine.ForUser(7)
	if err := fs.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := fs.Mkdir(ctx, "dir", 0755); err != nil {
		t.Fatal(err)
	}

	writer, err := fs.BeginWrite(ctx, "dir/file", storage.WriteOptions{Mode: 0644})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt([]byte("one"), 0); err != nil || n != 3 {
		t.Fatalf("initial write: n=%d err=%v", n, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.List(ctx, "dir")
	if err != nil || len(entries) != 1 || entries[0].Metadata.Size != 3 {
		t.Fatalf("initial listing: entries=%#v err=%v", entries, err)
	}
	// Populate and then exercise the warm cache path.
	if entries, err = fs.List(ctx, "dir"); err != nil || len(entries) != 1 {
		t.Fatalf("warm listing: entries=%#v err=%v", entries, err)
	}

	writer, err = fs.BeginWrite(ctx, "dir/file", storage.WriteOptions{PreserveExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := writer.WriteAt([]byte("updated"), 0); err != nil || n != 7 {
		t.Fatalf("replacement write: n=%d err=%v", n, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err = fs.List(ctx, "dir")
	if err != nil || len(entries) != 1 || entries[0].Metadata.Size != 7 {
		t.Fatalf("listing after content update: entries=%#v err=%v", entries, err)
	}

	if err := fs.Rename(ctx, "dir/file", "dir/renamed"); err != nil {
		t.Fatal(err)
	}
	entries, err = fs.List(ctx, "dir")
	if err != nil || len(entries) != 1 || entries[0].Name != "renamed" {
		t.Fatalf("listing after rename: entries=%#v err=%v", entries, err)
	}
	if err := fs.Remove(ctx, "dir/renamed", false); err != nil {
		t.Fatal(err)
	}
	entries, err = fs.List(ctx, "dir")
	if err != nil || len(entries) != 0 {
		t.Fatalf("listing after remove: entries=%#v err=%v", entries, err)
	}
	_ = os.ErrNotExist
}
