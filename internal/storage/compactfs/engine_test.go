package compactfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/lfhy/compactfs/fs/meta"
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

func TestRenameReplacementPreservesOpenReaderAndNoReplaceIsAtomic(t *testing.T) {
	ctx := context.Background()
	engine, err := Open(Config{BaseDir: t.TempDir(), AccountID: "rename-test", RawCacheBytes: 64 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	access := engine.Access()

	writeFile := func(name string, content []byte) {
		t.Helper()
		file, err := access.CreateData(ctx, RootInode, name, 0)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := file.WriteAt(ctx, content, 0); err != nil || n != len(content) {
			t.Fatalf("write %s: n=%d err=%v", name, n, err)
		}
		if err := file.Sync(ctx, false); err != nil {
			t.Fatalf("sync %s: %v", name, err)
		}
		if err := file.CloseLocal(ctx); err != nil {
			t.Fatalf("close %s: %v", name, err)
		}
	}
	readFile := func(name string) []byte {
		t.Helper()
		entry, err := access.Lookup(ctx, RootInode, name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := access.OpenData(ctx, entry.Inode)
		if err != nil {
			t.Fatal(err)
		}
		buffer := make([]byte, entry.Size)
		n, err := file.ReadAt(ctx, buffer, 0)
		closeErr := file.CloseLocal(ctx)
		if err != nil && err != io.EOF {
			t.Fatal(err)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		return buffer[:n]
	}

	oldBytes := []byte("old open inode remains readable")
	newBytes := []byte("new inode is atomically published")
	writeFile("destination", oldBytes)
	oldEntry, err := access.Lookup(ctx, RootInode, "destination")
	if err != nil {
		t.Fatal(err)
	}
	oldReader, err := access.OpenData(ctx, oldEntry.Inode)
	if err != nil {
		t.Fatal(err)
	}
	defer oldReader.CloseLocal(ctx)

	writeFile("replacement", newBytes)
	if err := access.RenameEntryFlags(ctx, RootInode, "replacement", RootInode, "destination", 0); err != nil {
		t.Fatalf("atomic replacement: %v", err)
	}
	oldBuffer := make([]byte, len(oldBytes))
	if n, err := oldReader.ReadAt(ctx, oldBuffer, 0); err != nil && err != io.EOF {
		t.Fatalf("read old open inode after replacement: %v", err)
	} else if n != len(oldBytes) || !bytes.Equal(oldBuffer, oldBytes) {
		t.Fatalf("open reader changed across rename: got %q, want %q", oldBuffer[:n], oldBytes)
	}
	if got := readFile("destination"); !bytes.Equal(got, newBytes) {
		t.Fatalf("published destination = %q, want %q", got, newBytes)
	}

	writeFile("contender", []byte("must remain unpublished"))
	if err := access.RenameEntryFlags(ctx, RootInode, "contender", RootInode, "destination", meta.RenameNoReplace); !errors.Is(err, meta.ErrExists) {
		t.Fatalf("no-replace rename error = %v, want meta.ErrExists", err)
	}
	if got := readFile("destination"); !bytes.Equal(got, newBytes) {
		t.Fatalf("no-replace attempt changed destination: got %q, want %q", got, newBytes)
	}
	if _, err := access.Lookup(ctx, RootInode, "contender"); err != nil {
		t.Fatalf("failed no-replace rename consumed source: %v", err)
	}
}


// TestCompactFSProcessCrashRecoveryHelper is launched as a subprocess by
// TestProcessCrashAfterLocalSyncRecovers. It deliberately exits without
// closing the DataFile, core or raw-writeback store.
func TestCompactFSProcessCrashRecoveryHelper(t *testing.T) {
	base := os.Getenv("V_SFTP_COMPACTFS_CRASH_ROOT")
	if base == "" {
		return
	}
	engine, err := Open(Config{BaseDir: base, AccountID: "process-crash", RawCacheBytes: 64 << 20})
	if err != nil {
		t.Fatal(err)
	}
	data, err := engine.Access().CreateData(context.Background(), RootInode, "acknowledged.bin", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("acknowledged before abrupt process termination")
	if n, err := data.WriteAt(context.Background(), want, 0); err != nil || n != len(want) {
		t.Fatalf("WriteAt() = %d, %v", n, err)
	}
	if err := data.Sync(context.Background(), false); err != nil {
		t.Fatalf("local durable sync: %v", err)
	}
	// Intentionally bypass all close and deferred cleanup paths.
	os.Exit(0)
}

func TestProcessCrashAfterLocalSyncRecovers(t *testing.T) {
	base := t.TempDir()
	command := exec.Command(os.Args[0], "-test.run=^TestCompactFSProcessCrashRecoveryHelper$")
	command.Env = append(os.Environ(), "V_SFTP_COMPACTFS_CRASH_ROOT="+base)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("crash-writer subprocess failed: %v\n%s", err, output)
	}

	engine, err := Open(Config{BaseDir: base, AccountID: "process-crash", RawCacheBytes: 64 << 20})
	if err != nil {
		t.Fatalf("open after abrupt process termination: %v", err)
	}
	defer engine.Close()
	entry, err := engine.Access().Lookup(context.Background(), RootInode, "acknowledged.bin")
	if err != nil {
		t.Fatalf("lookup acknowledged file after recovery: %v", err)
	}
	reader, err := engine.Access().OpenData(context.Background(), entry.Inode)
	if err != nil {
		t.Fatalf("open recovered file: %v", err)
	}
	defer reader.CloseLocal(context.Background())
	want := []byte("acknowledged before abrupt process termination")
	got := make([]byte, len(want))
	n, err := reader.ReadAt(context.Background(), got, 0)
	if err != nil && err != io.EOF {
		t.Fatalf("read recovered file: %v", err)
	}
	if n != len(want) || !bytes.Equal(got, want) {
		t.Fatalf("recovered bytes = %q (%d), want %q (%d)", got[:n], n, want, len(want))
	}
}
