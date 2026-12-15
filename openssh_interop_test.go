//go:build e2e

package main

import (
	"context"
	"fmt"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"go.uber.org/zap"
)

func TestOpenSSHClientSFTPInterop(t *testing.T) {
	sftpBinary, err := exec.LookPath("sftp")
	if err != nil { t.Skip("OpenSSH sftp client is not installed") }
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "user-root")
	if err := os.MkdirAll(userRoot, 0750); err != nil { t.Fatal(err) }
	user := &User{Username: "interop", RootPath: userRoot, Perms: PermRead | PermList | PermWrite | PermDelete}
	root, err := openUserFilesystemRoot(user)
	if err != nil { t.Fatal(err) }
	defer root.Close()
	handler := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), storageBackend: "filesystem", root: root}

	_, clientPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	clientSigner, err := ssh.NewSignerFromKey(clientPrivate)
	if err != nil { t.Fatal(err) }
	privateBlock, err := ssh.MarshalPrivateKey(clientPrivate, "v-sftp OpenSSH acceptance key")
	if err != nil { t.Fatal(err) }
	clientKeyPath := filepath.Join(base, "client_key")
	if err := os.WriteFile(clientKeyPath, pem.EncodeToMemory(privateBlock), 0600); err != nil { t.Fatal(err) }
	hostSigner, err := loadOrCreateHostKey(filepath.Join(base, "host_key"))
	if err != nil { t.Fatal(err) }

	serverConfig := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != user.Username || string(key.Marshal()) != string(clientSigner.PublicKey().Marshal()) { return nil, os.ErrPermission }
		return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil
	}}
	serverConfig.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil { serverDone <- err; return }
		defer conn.Close()
		sshConn, channels, requests, err := ssh.NewServerConn(conn, serverConfig)
		if err != nil { serverDone <- err; return }
		defer sshConn.Close()
		go ssh.DiscardRequests(requests)
		for newChannel := range channels {
			if newChannel.ChannelType() != "session" { _ = newChannel.Reject(ssh.UnknownChannelType, "unsupported channel"); continue }
			channel, channelRequests, err := newChannel.Accept()
			if err != nil { serverDone <- err; return }
			for request := range channelRequests {
				if request.Type != "subsystem" { _ = request.Reply(false, nil); continue }
				var payload struct { Name string }
				if err := ssh.Unmarshal(request.Payload, &payload); err != nil || payload.Name != "sftp" { _ = request.Reply(false, nil); continue }
				if err := request.Reply(true, nil); err != nil { _ = channel.Close(); serverDone <- err; return }
				sftpServer := sftp.NewRequestServer(channel, sftp.Handlers{FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler})
				serveErr := sftpServer.Serve()
				_ = sftpServer.Close()
				serverDone <- serveErr
				return
			}
			_ = channel.Close()
		}
		serverDone <- nil
	}()

	localFile := filepath.Join(base, "upload.txt")
	payload := []byte("OpenSSH SFTP interoperability acceptance\nsecond line\n")
	if err := os.WriteFile(localFile, payload, 0600); err != nil { t.Fatal(err) }
	downloaded := filepath.Join(base, "downloaded.txt")
	batch := strings.Join([]string{
		"mkdir remote-dir",
		"put " + localFile + " remote-dir/upload.txt",
		"get remote-dir/upload.txt " + downloaded,
		"rename remote-dir/upload.txt remote-dir/renamed.txt",
		"rm remote-dir/renamed.txt",
		"rmdir remote-dir",
	}, "\n") + "\n"
	batchPath := filepath.Join(base, "batch.txt")
	if err := os.WriteFile(batchPath, []byte(batch), 0600); err != nil { t.Fatal(err) }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	port := listener.Addr().(*net.TCPAddr).Port
	cmd := exec.CommandContext(ctx, sftpBinary, "-b", batchPath, "-P", fmt.Sprint(port), "-i", clientKeyPath, "-oBatchMode=yes", "-oIdentitiesOnly=yes", "-oStrictHostKeyChecking=no", "-oUserKnownHostsFile=/dev/null", "-oLogLevel=ERROR", "interop@127.0.0.1")
	output, err := cmd.CombinedOutput()
	if err != nil { t.Fatalf("OpenSSH sftp failed: %v\n%s", err, output) }
	if ctx.Err() != nil { t.Fatalf("OpenSSH sftp timed out: %v", ctx.Err()) }
	got, err := os.ReadFile(downloaded)
	if err != nil { t.Fatalf("read downloaded file: %v", err) }
	if string(got) != string(payload) { t.Fatalf("OpenSSH downloaded %q, want %q", got, payload) }
	select { case <-serverDone: case <-time.After(5*time.Second): t.Error("SFTP server did not stop after OpenSSH client exited") }
}


// TestOpenSSHScpInterop exercises the exact multi-source upload shape used by
// OpenSSH scp, including recursive directory transfer. Modern scp uses the
// SFTP subsystem by default, so this verifies the real client/server boundary.
func TestOpenSSHScpInterop(t *testing.T) {
	scpBinary, err := exec.LookPath("scp")
	if err != nil { t.Skip("OpenSSH scp client is not installed") }
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "user-root")
	if err := os.MkdirAll(userRoot, 0750); err != nil { t.Fatal(err) }
	user := &User{Username: "interop", RootPath: userRoot, Perms: PermRead | PermList | PermWrite | PermDelete}
	root, err := openUserFilesystemRoot(user)
	if err != nil { t.Fatal(err) }
	defer root.Close()
	handler := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), storageBackend: "filesystem", root: root}

	_, clientPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	clientSigner, err := ssh.NewSignerFromKey(clientPrivate)
	if err != nil { t.Fatal(err) }
	privateBlock, err := ssh.MarshalPrivateKey(clientPrivate, "v-sftp OpenSSH scp acceptance key")
	if err != nil { t.Fatal(err) }
	clientKeyPath := filepath.Join(base, "client_key")
	if err := os.WriteFile(clientKeyPath, pem.EncodeToMemory(privateBlock), 0600); err != nil { t.Fatal(err) }
	hostSigner, err := loadOrCreateHostKey(filepath.Join(base, "host_key"))
	if err != nil { t.Fatal(err) }

	serverConfig := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != user.Username || string(key.Marshal()) != string(clientSigner.PublicKey().Marshal()) { return nil, os.ErrPermission }
		return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil
	}}
	serverConfig.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { t.Fatal(err) }
	defer listener.Close()
	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil { serverDone <- err; return }
		defer conn.Close()
		sshConn, channels, requests, err := ssh.NewServerConn(conn, serverConfig)
		if err != nil { serverDone <- err; return }
		defer sshConn.Close()
		go ssh.DiscardRequests(requests)
		for newChannel := range channels {
			if newChannel.ChannelType() != "session" { _ = newChannel.Reject(ssh.UnknownChannelType, "unsupported channel"); continue }
			channel, channelRequests, err := newChannel.Accept()
			if err != nil { serverDone <- err; return }
			for request := range channelRequests {
				if request.Type != "subsystem" { _ = request.Reply(false, nil); continue }
				var payload struct { Name string }
				if err := ssh.Unmarshal(request.Payload, &payload); err != nil || payload.Name != "sftp" { _ = request.Reply(false, nil); continue }
				if err := request.Reply(true, nil); err != nil { _ = channel.Close(); serverDone <- err; return }
				sftpServer := sftp.NewRequestServer(channel, sftp.Handlers{FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler})
				serveErr := sftpServer.Serve()
				_ = sftpServer.Close()
				serverDone <- serveErr
				return
			}
			_ = channel.Close()
		}
		serverDone <- nil
	}()

	sourceDir := filepath.Join(base, "source-dir")
	if err := os.MkdirAll(filepath.Join(sourceDir, "nested"), 0750); err != nil { t.Fatal(err) }
	files := map[string]string{
		filepath.Join(base, "first.txt"): "first upload\n",
		filepath.Join(base, "second.txt"): "second upload\n",
		filepath.Join(sourceDir, "nested", "third.txt"): "recursive upload\n",
	}
	for path, contents := range files {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil { t.Fatal(err) }
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	port := listener.Addr().(*net.TCPAddr).Port
	cmd := exec.CommandContext(ctx, scpBinary, "-r", "-P", fmt.Sprint(port), "-i", clientKeyPath,
		"-oBatchMode=yes", "-oIdentitiesOnly=yes", "-oStrictHostKeyChecking=no",
		"-oUserKnownHostsFile=/dev/null", "-oLogLevel=ERROR",
		files[filepath.Join(base, "first.txt")], files[filepath.Join(base, "second.txt")],
		sourceDir, "interop@127.0.0.1:/")
	output, err := cmd.CombinedOutput()
	if err != nil { t.Fatalf("OpenSSH scp failed: %v\n%s", err, output) }
	if ctx.Err() != nil { t.Fatalf("OpenSSH scp timed out: %v", ctx.Err()) }

	for remotePath, expected := range map[string]string{
		filepath.Join(userRoot, "first.txt"): "first upload\n",
		filepath.Join(userRoot, "second.txt"): "second upload\n",
		filepath.Join(userRoot, "source-dir", "nested", "third.txt"): "recursive upload\n",
	} {
		got, err := os.ReadFile(remotePath)
		if err != nil { t.Fatalf("read uploaded file %s: %v", remotePath, err) }
		if string(got) != expected { t.Fatalf("uploaded %s = %q, want %q", remotePath, got, expected) }
	}
	select { case <-serverDone: case <-time.After(5*time.Second): t.Error("SFTP server did not stop after OpenSSH scp exited") }
}
