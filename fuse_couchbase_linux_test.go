//go:build linux

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"syscall"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
	cblstorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	"github.com/pkg/sftp"
)

func TestCouchbaseFuseAdapterSharesStorageWithSFTPHandler(t *testing.T) {
	engine, err := cblstorage.Open(t.TempDir(), "fuse-sftp-shared")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	ctx := context.Background()
	filesystem := engine.ForUser(71)
	if err := filesystem.EnsureRoot(ctx); err != nil { t.Fatal(err) }

	user := &User{ID:71, Username:"shared-adapter", Perms:PermRead|PermList|PermWrite|PermDelete}
	sftpHandler := &SftpHandler{user:user, fs:filesystem}
	fuseRoot := &couchbaseFuseNode{store:filesystem, name:"", perms:user.Perms}

	// Publish through the FUSE adapter, then read through the SFTP handler.
	fusePayload := []byte("written through FUSE adapter")
	_, handle, _, errno := fuseRoot.Create(ctx, "from-fuse.bin", uint32(syscall.O_EXCL), 0600, &fuse.EntryOut{})
	if errno != 0 { t.Fatalf("FUSE Create: %v", errno) }
	fuseHandle := handle.(*couchbaseFuseHandle)
	if n, errno := fuseHandle.Write(ctx, fusePayload, 0); errno != 0 || int(n) != len(fusePayload) {
		t.Fatalf("FUSE Write: n=%d errno=%v", n, errno)
	}
	if errno := fuseHandle.Flush(ctx); errno != 0 { t.Fatalf("FUSE Flush: %v", errno) }
	if errno := fuseHandle.Release(ctx); errno != 0 { t.Fatalf("FUSE Release: %v", errno) }

	sftpReader, err := sftpHandler.Fileread(&sftp.Request{Filepath:"from-fuse.bin"})
	if err != nil { t.Fatalf("SFTP read FUSE-created file: %v", err) }
	got := make([]byte, len(fusePayload))
	if n, err := sftpReader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("SFTP read: n=%d err=%v", n, err) }
	if !bytes.Equal(got, fusePayload) { t.Fatalf("SFTP observed %q, want %q", got, fusePayload) }
	if closer, ok := sftpReader.(io.Closer); ok { _ = closer.Close() }

	// Publish through the SFTP handler, then open the same document through FUSE.
	sftpPayload := []byte("written through SFTP handler")
	writer, err := sftpHandler.openWriter(&sftp.Request{Filepath:"from-sftp.bin"}, sftp.FileOpenFlags{Write:true, Creat:true})
	if err != nil { t.Fatalf("SFTP open writer: %v", err) }
	if n, err := writer.WriteAt(sftpPayload, 0); err != nil || n != len(sftpPayload) { t.Fatalf("SFTP write: n=%d err=%v", n, err) }
	if err := writer.Close(); err != nil { t.Fatalf("SFTP close: %v", err) }

	fuseFile := &couchbaseFuseNode{store:filesystem, name:"from-sftp.bin", perms:user.Perms}
	fh, _, errno := fuseFile.Open(ctx, uint32(syscall.O_RDONLY))
	if errno != 0 { t.Fatalf("FUSE Open SFTP-created file: %v", errno) }
	opened := fh.(*couchbaseFuseHandle)
	defer opened.reader.Close()
	got = make([]byte, len(sftpPayload))
	if n, err := opened.reader.ReadAt(got, 0); err != nil || n != len(got) { t.Fatalf("FUSE reader: n=%d err=%v", n, err) }
	if !bytes.Equal(got, sftpPayload) { t.Fatalf("FUSE observed %q, want %q", got, sftpPayload) }

	// A shared adapter must not silently substitute a host path for database data.
	if _, err := os.Stat("from-sftp.bin"); err == nil { t.Fatal("unexpected host filesystem payload created") }
	_ = storage.ErrUnsupportedMetadata
}
