//go:build linux

package main

import (
	"bytes"
	"context"
	"syscall"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
)

// TestCompactFSFuseAdapterSharesStorageWithSFTPHandler proves FUSE and SFTP share one CompactFS account volume.
func TestValidFuseNameUsesPOSIXPathSeparators(t *testing.T) {
	if !validFuseName("literal\\backslash.txt") {
		t.Fatal("backslash should be a valid POSIX filename character")
	}
	for _, name := range []string{"", ".", "..", "nested/name", "bad\x00name"} {
		if validFuseName(name) {
			t.Errorf("invalid FUSE entry name %q was accepted", name)
		}
	}
}

func TestCompactFSFuseAdapterSharesStorageWithSFTPHandler(t *testing.T) {
	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{BaseDir:t.TempDir()})
	if err != nil { t.Fatal(err) }
	defer manager.Close()
	ctx := context.Background()
	filesystem, err := manager.ForUser(ctx, 71)
	if err != nil { t.Fatal(err) }

	user := &User{ID:71, Username:"shared-adapter", Perms:PermRead|PermList|PermWrite|PermDelete}
	sftpHandler := &SftpHandler{user:user, fs:filesystem, logger:zap.NewNop().Sugar()}

	// O_CREAT without O_TRUNC must open an existing file without discarding
	// its contents. The FUSE Create callback handles both missing and existing
	// paths, so this catches accidental truncation in that path.
	seedExisting, err := filesystem.BeginWrite(ctx, "create-preserves.bin", storage.WriteOptions{Mode: 0600})
	if err != nil { t.Fatal(err) }
	if _, err := seedExisting.WriteAt([]byte("preserve-me"), 0); err != nil { t.Fatal(err) }
	if err := seedExisting.Close(); err != nil { t.Fatal(err) }
	fuseRoot := &couchbaseFuseNode{store: filesystem, name: "", perms: user.Perms}
	_, createdHandle, _, errno := fuseRoot.Create(ctx, "create-preserves.bin", uint32(syscall.O_CREAT|syscall.O_RDWR), 0600, &fuse.EntryOut{})
	if errno != 0 { t.Fatalf("FUSE O_CREAT existing file: %v", errno) }
	createdWriter := createdHandle.(*couchbaseFuseHandle)
	if n, errno := createdWriter.Write(ctx, []byte("!"), int64(len("preserve-me"))); errno != 0 || n != 1 {
		t.Fatalf("FUSE O_CREAT write: n=%d errno=%v", n, errno)
	}
	if errno := createdWriter.Release(ctx); errno != 0 { t.Fatalf("FUSE O_CREAT release: %v", errno) }
	preserved, err := filesystem.Read(ctx, "create-preserves.bin")
	if err != nil { t.Fatal(err) }
	preservedBytes := make([]byte, len("preserve-me!"))
	if n, err := preserved.ReadAt(preservedBytes, 0); err != nil || n != len(preservedBytes) {
		_ = preserved.Close()
		t.Fatalf("read FUSE O_CREAT result: n=%d err=%v", n, err)
	}
	if err := preserved.Close(); err != nil { t.Fatal(err) }
	if string(preservedBytes) != "preserve-me!" { t.Fatalf("FUSE O_CREAT changed existing content to %q", preservedBytes) }

	// Seed a database node, then exercise FUSE's actual random-access writer.
	seed, err := filesystem.BeginWrite(ctx, "from-fuse.bin", storage.WriteOptions{Mode:0600})
	if err != nil { t.Fatal(err) }
	if _, err := seed.WriteAt([]byte("seed"), 0); err != nil { t.Fatal(err) }
	if err := seed.Close(); err != nil { t.Fatal(err) }

	fuseFile := &couchbaseFuseNode{store:filesystem, name:"from-fuse.bin", perms:user.Perms}
	fh, _, errno := fuseFile.Open(ctx, uint32(syscall.O_RDWR))
	if errno != 0 { t.Fatalf("FUSE Open for write: %v", errno) }
	fuseHandle := fh.(*couchbaseFuseHandle)
	fusePayload := []byte("written through FUSE adapter")
	if n, errno := fuseHandle.Write(ctx, fusePayload, 0); errno != 0 || int(n) != len(fusePayload) {
		t.Fatalf("FUSE Write: n=%d errno=%v", n, errno)
	}
	if errno := fuseHandle.Flush(ctx); errno != 0 { t.Fatalf("FUSE Flush: %v", errno) }
	if errno := fuseHandle.Release(ctx); errno != 0 { t.Fatalf("FUSE Release: %v", errno) }

	sftpReader, err := sftpHandler.Fileread(&sftp.Request{Filepath:"from-fuse.bin"})
	if err != nil { t.Fatalf("SFTP read FUSE-written file: %v", err) }
	got := make([]byte, len(fusePayload))
	if n, err := sftpReader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("SFTP read: n=%d err=%v", n, err) }
	if !bytes.Equal(got, fusePayload) { t.Fatalf("SFTP observed %q, want %q", got, fusePayload) }
	if closer, ok := sftpReader.(interface{ Close() error }); ok { _ = closer.Close() }

	// Publish through SFTP and open the same document through FUSE.
	sftpPayload := []byte("written through SFTP handler")
	writer, err := sftpHandler.openWriter(&sftp.Request{Filepath:"from-sftp.bin"}, sftp.FileOpenFlags{Write:true, Creat:true})
	if err != nil { t.Fatalf("SFTP open writer: %v", err) }
	if n, err := writer.WriteAt(sftpPayload, 0); err != nil || n != len(sftpPayload) { t.Fatalf("SFTP write: n=%d err=%v", n, err) }
	if err := writer.Close(); err != nil { t.Fatalf("SFTP close: %v", err) }

	fuseReaderNode := &couchbaseFuseNode{store:filesystem, name:"from-sftp.bin", perms:user.Perms}
	fh, _, errno = fuseReaderNode.Open(ctx, uint32(syscall.O_RDONLY))
	if errno != 0 { t.Fatalf("FUSE Open SFTP-created file: %v", errno) }
	readerHandle := fh.(*couchbaseFuseHandle)
	defer readerHandle.reader.Close()
	got = make([]byte, len(sftpPayload))
	result, errno := readerHandle.Read(ctx, got, 0)
	if errno != 0 { t.Fatalf("FUSE Read: %v", errno) }
	data, _ := result.Bytes(nil)
	if !bytes.Equal(data, sftpPayload) { t.Fatalf("FUSE observed %q, want %q", data, sftpPayload) }
}
