//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"syscall"
	"testing"

	"codelabs.co.zm/v-sftp/internal/storage"
	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
)

// TestCompactFSFuseAdapterSharesStorageWithSFTPHandler proves FUSE and SFTP share one CompactFS account volume.
func TestFuseErrPreservesFilesystemErrnos(t *testing.T) {
	cases := []struct { err error; want syscall.Errno }{
		{syscall.EBUSY, syscall.EBUSY},
		{syscall.EAGAIN, syscall.EAGAIN},
		{syscall.ENOTEMPTY, syscall.ENOTEMPTY},
		{syscall.EISDIR, syscall.EISDIR},
		{syscall.ENOTDIR, syscall.ENOTDIR},
		{storage.ErrUnsupportedMetadata, syscall.EOPNOTSUPP},
	}
	for _, test := range cases {
		if got := fuseErr(test.err); got != test.want {
			t.Errorf("fuseErr(%v) = %v, want %v", test.err, got, test.want)
		}
	}
}

func TestFUSECreateWriteOptionsHonorOpenFlags(t *testing.T) {
	preserving := fuseCreateWriteOptions(uint32(syscall.O_CREAT|syscall.O_RDWR), 0600)
	if !preserving.PreserveExisting || preserving.Exclusive || preserving.Mode.Perm() != 0600 {
		t.Fatalf("O_CREAT without O_TRUNC options = %+v", preserving)
	}
	truncating := fuseCreateWriteOptions(uint32(syscall.O_CREAT|syscall.O_RDWR|syscall.O_TRUNC), 0600)
	if truncating.PreserveExisting {
		t.Fatalf("O_TRUNC unexpectedly preserves existing content: %+v", truncating)
	}
	exclusive := fuseCreateWriteOptions(uint32(syscall.O_CREAT|syscall.O_EXCL|syscall.O_RDWR), 0600)
	if !exclusive.Exclusive {
		t.Fatalf("O_EXCL was not propagated: %+v", exclusive)
	}
}

type failedReleaseWriter struct { abortCalled bool }

func (w *failedReleaseWriter) WriteAt([]byte, int64) (int, error) { return 0, nil }
func (w *failedReleaseWriter) ReadAt([]byte, int64) (int, error) { return 0, nil }
func (w *failedReleaseWriter) Append([]byte) (int, error) { return 0, nil }
func (w *failedReleaseWriter) Truncate(int64) error { return nil }
func (w *failedReleaseWriter) Sync() error { return nil }
func (w *failedReleaseWriter) SetMetadata(storage.MetadataUpdate) error { return nil }
func (w *failedReleaseWriter) State() storage.WriterState { return storage.WriterState{Active: true} }
func (w *failedReleaseWriter) Abort() error { w.abortCalled = true; return nil }
func (w *failedReleaseWriter) Close() error { return errors.New("simulated publication failure") }

func TestFUSEReleaseAbortsWriterAfterPublicationFailure(t *testing.T) {
	writer := &failedReleaseWriter{}
	handle := &couchbaseFuseHandle{writer: writer}
	if errno := handle.Release(context.Background()); errno != syscall.EIO {
		t.Fatalf("FUSE Release errno = %v, want EIO", errno)
	}
	if !writer.abortCalled {
		t.Fatal("FUSE Release did not abort the failed staged writer")
	}
}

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
	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{BaseDir:privateTestStorageDir(t)})
	if err != nil { t.Fatal(err) }
	defer manager.Close()
	ctx := context.Background()
	filesystem, err := manager.ForUser(ctx, 71)
	if err != nil { t.Fatal(err) }

	user := &User{ID:71, Username:"shared-adapter", Perms:PermRead|PermList|PermWrite|PermDelete}
	sftpHandler := &SftpHandler{user:user, fs:filesystem, logger:zap.NewNop().Sugar()}

	// FUSE exposes every node as owned by the mounting service account,
	// matching default_permissions and the documented no-chown model.
	seedOwner, err := filesystem.BeginWrite(ctx, "owner.bin", storage.WriteOptions{Mode: 0600})
	if err != nil { t.Fatal(err) }
	if _, err := seedOwner.WriteAt([]byte("owner"), 0); err != nil { t.Fatal(err) }
	if err := seedOwner.Close(); err != nil { t.Fatal(err) }
	ownerNode := &couchbaseFuseNode{store: filesystem, name: "owner.bin", perms: user.Perms}
	ownerAttr := &fuse.AttrOut{}
	if errno := ownerNode.Getattr(ctx, nil, ownerAttr); errno != 0 { t.Fatalf("FUSE Getattr: %v", errno) }
	if ownerAttr.Uid != uint32(os.Getuid()) || ownerAttr.Gid != uint32(os.Getgid()) {
		t.Fatalf("FUSE owner = %d:%d, want mounting process %d:%d", ownerAttr.Uid, ownerAttr.Gid, os.Getuid(), os.Getgid())
	}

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
