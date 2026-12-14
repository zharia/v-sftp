package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"go.uber.org/zap"
)

func startSFTPProtocolPair(t *testing.T, handler *SftpHandler) *sftp.Client {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	server := sftp.NewRequestServer(serverConn, sftp.Handlers{FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler})
	serverDone := make(chan error, 1)
	go func() {
		err := server.Serve()
		_ = server.Close()
		serverDone <- err
	}()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		_ = clientConn.Close()
		_ = serverConn.Close()
		t.Fatalf("start SFTP client: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		_ = clientConn.Close()
		select {
		case <-serverDone:
		case <-time.After(5 * time.Second): t.Error("SFTP server did not stop after client close")
		}
	})
	return client
}

func TestSFTPProtocolDatabaseUploadDownloadAndNamespaceOperations(t *testing.T) {
	fs, db := testDatabaseFS(t)
	defer db.Close()
	handler := &SftpHandler{user: &User{Username: "protocol-user", Perms: PermRead | PermList | PermWrite | PermDelete}, logger: zap.NewNop().Sugar(), storageBackend: "database", dbFS: fs}
	client := startSFTPProtocolPair(t, handler)
	if err := client.Mkdir("protocol"); err != nil { t.Fatal(err) }
	payload := bytes.Repeat([]byte("sftp-protocol-acceptance-"), 8192)
	remote, err := client.Create("protocol/upload.bin")
	if err != nil { t.Fatalf("create remote file: %v", err) }
	if n, err := remote.Write(payload); err != nil || n != len(payload) { t.Fatalf("upload write = %d, %v", n, err) }
	if err := remote.Close(); err != nil { t.Fatalf("close uploaded file: %v", err) }
	info, err := client.Stat("protocol/upload.bin")
	if err != nil { t.Fatalf("stat uploaded file: %v", err) }
	if info.Size() != int64(len(payload)) { t.Fatalf("remote size = %d, want %d", info.Size(), len(payload)) }
	remote, err = client.Open("protocol/upload.bin")
	if err != nil { t.Fatalf("open uploaded file: %v", err) }
	got, err := io.ReadAll(remote)
	if err != nil { t.Fatalf("download file: %v", err) }
	if err := remote.Close(); err != nil { t.Fatal(err) }
	if !bytes.Equal(got, payload) { t.Fatal("downloaded payload differs from uploaded payload") }

	// Opening without O_TRUNC must preserve untouched ranges and support
	// read/write operations on the same SFTP handle.
	rw, err := client.OpenFile("protocol/upload.bin", os.O_RDWR)
	if err != nil { t.Fatalf("open read/write: %v", err) }
	patch := []byte("PATCH")
	if n, err := rw.WriteAt(patch, 7); err != nil || n != len(patch) { t.Fatalf("random-offset write = %d, %v", n, err) }
	readback := make([]byte, len(patch))
	if n, err := rw.ReadAt(readback, 7); err != nil || n != len(readback) { t.Fatalf("read staged write = %d, %v", n, err) }
	if !bytes.Equal(readback, patch) { t.Fatalf("read/write handle returned %q, want %q", readback, patch) }
	if err := rw.Close(); err != nil { t.Fatalf("close read/write handle: %v", err) }

	// APPEND ignores client-supplied offsets and appends atomically at EOF.
	appender, err := client.OpenFile("protocol/upload.bin", os.O_WRONLY|os.O_APPEND)
	if err != nil { t.Fatalf("open append: %v", err) }
	if _, err := appender.WriteAt([]byte("APPEND"), 0); err != nil { t.Fatalf("append write: %v", err) }
	if err := appender.Close(); err != nil { t.Fatalf("close append handle: %v", err) }
	if _, err := client.OpenFile("protocol/upload.bin", os.O_WRONLY|os.O_CREATE|os.O_EXCL); err == nil { t.Fatal("exclusive create opened an existing file") }
	if err := client.Truncate("protocol/upload.bin", 0); err != nil { t.Fatalf("zero-length truncate: %v", err) }
	info, err = client.Stat("protocol/upload.bin")
	if err != nil || info.Size() != 0 { t.Fatalf("stat after zero-length truncate: info=%v err=%v", info, err) }

	if err := client.Rename("protocol/upload.bin", "protocol/renamed.bin"); err != nil { t.Fatalf("rename: %v", err) }
	if _, err := client.Stat("protocol/renamed.bin"); err != nil { t.Fatalf("stat renamed file: %v", err) }
	if err := client.Remove("protocol/renamed.bin"); err != nil { t.Fatalf("remove: %v", err) }
	if err := client.RemoveDirectory("protocol"); err != nil { t.Fatalf("remove directory: %v", err) }
}

func TestSFTPProtocolFilesystemUploadDownloadAndConfinement(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := base + string(os.PathSeparator) + "protocol-user"
	if err := os.MkdirAll(userRoot, 0750); err != nil { t.Fatal(err) }
	user := &User{Username: "protocol-user", RootPath: userRoot, Perms: PermRead | PermList | PermWrite | PermDelete}
	root, err := openUserFilesystemRoot(user)
	if err != nil { t.Fatal(err) }
	defer root.Close()
	handler := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), storageBackend: "filesystem", root: root}
	client := startSFTPProtocolPair(t, handler)
	remote, err := client.Create("protocol.bin")
	if err != nil { t.Fatal(err) }
	if _, err := remote.Write([]byte("filesystem-sftp")); err != nil { t.Fatal(err) }
	if err := remote.Close(); err != nil { t.Fatal(err) }
	remote, err = client.Open("protocol.bin")
	if err != nil { t.Fatal(err) }
	got, err := io.ReadAll(remote)
	if err != nil { t.Fatal(err) }
	if err := remote.Close(); err != nil { t.Fatal(err) }
	if string(got) != "filesystem-sftp" { t.Fatalf("download = %q", got) }
	rw, err := client.OpenFile("protocol.bin", os.O_RDWR)
	if err != nil { t.Fatalf("filesystem read/write open: %v", err) }
	if _, err := rw.WriteAt([]byte("PATCH"), 2); err != nil { t.Fatalf("filesystem random write: %v", err) }
	if err := rw.Close(); err != nil { t.Fatal(err) }
	appender, err := client.OpenFile("protocol.bin", os.O_WRONLY|os.O_APPEND)
	if err != nil { t.Fatalf("filesystem append open: %v", err) }
	if _, err := appender.WriteAt([]byte("!"), 0); err != nil { t.Fatalf("filesystem append: %v", err) }
	if err := appender.Close(); err != nil { t.Fatal(err) }
	if _, err := client.OpenFile("protocol.bin", os.O_WRONLY|os.O_CREATE|os.O_EXCL); err == nil { t.Fatal("filesystem exclusive create opened existing file") }
	if err := client.Truncate("protocol.bin", 0); err != nil { t.Fatalf("filesystem zero-length truncate: %v", err) }
	info, err := client.Stat("protocol.bin")
	if err != nil || info.Size() != 0 { t.Fatalf("filesystem stat after zero-length truncate: info=%v err=%v", info, err) }
	if err := client.Rename("protocol.bin", "renamed.bin"); err != nil { t.Fatal(err) }
	if err := client.Remove("renamed.bin"); err != nil { t.Fatal(err) }
}
