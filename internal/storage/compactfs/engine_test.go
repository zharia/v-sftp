package compactfs

import (
	"bytes"
	"context"
	"io"
	"testing"
)

func TestEngineAccountIsolationAndRawRecovery(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	const rawCapacity = 64 << 20

	first, err := Open(Config{BaseDir: base, AccountID: "account-alpha", RawCacheBytes: rawCapacity})
	if err != nil {
		t.Fatal(err)
	}
	alphaRoot := first.Root()
	data, err := first.Access().CreateData(ctx, RootInode, "payload.bin", 0)
	if err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	want := []byte("durable raw writeback survives a clean process restart")
	if n, err := data.WriteAt(ctx, want, 0); err != nil || n != len(want) {
		_ = first.Close()
		t.Fatalf("WriteAt() = %d, %v; want %d bytes", n, err, len(want))
	}
	if err := data.Sync(ctx, false); err != nil {
		_ = first.Close()
		t.Fatalf("local Sync(): %v", err)
	}
	if err := data.CloseLocal(ctx); err != nil {
		_ = first.Close()
		t.Fatalf("CloseLocal(): %v", err)
	}

	// A different account must receive a different metadata/cache/object root.
	beta, err := Open(Config{BaseDir: base, AccountID: "account-beta", RawCacheBytes: rawCapacity})
	if err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	if beta.Root() == alphaRoot {
		_ = beta.Close()
		_ = first.Close()
		t.Fatal("different accounts share a storage root")
	}
	if _, err := beta.Access().Lookup(ctx, RootInode, "payload.bin"); err == nil {
		_ = beta.Close()
		_ = first.Close()
		t.Fatal("account beta can see account alpha's file")
	}
	if err := beta.Close(); err != nil {
		_ = first.Close()
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(Config{BaseDir: base, AccountID: "account-alpha", RawCacheBytes: rawCapacity})
	if err != nil {
		t.Fatalf("reopen after local durable sync: %v", err)
	}
	defer reopened.Close()
	entry, err := reopened.Access().Lookup(ctx, RootInode, "payload.bin")
	if err != nil {
		t.Fatalf("lookup recovered file: %v", err)
	}
	reader, err := reopened.Access().OpenData(ctx, entry.Inode)
	if err != nil {
		t.Fatalf("open recovered file: %v", err)
	}
	defer reader.CloseLocal(ctx)
	got := make([]byte, len(want))
	n, err := reader.ReadAt(ctx, got, 0)
	if err != nil && err != io.EOF {
		t.Fatalf("ReadAt(): %v", err)
	}
	if n != len(want) || !bytes.Equal(got, want) {
		t.Fatalf("recovered bytes = %q (%d), want %q (%d)", got[:n], n, want, len(want))
	}
}
