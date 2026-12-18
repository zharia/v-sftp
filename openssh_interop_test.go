//go:build e2e

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

func TestOpenSSHClientSFTPInterop(t *testing.T) {
	sftpBinary, err := exec.LookPath("sftp")
	if err != nil { t.Skip("OpenSSH sftp client is not installed") }
	base := t.TempDir()
	manager, err := compactstorage.NewManager(compactstorage.ManagerConfig{BaseDir: filepath.Join(base, "filesystems")})
	if err != nil { t.Fatal(err) }
	defer manager.Close()
	user := &User{ID: 1, Username: "interop", Perms: PermRead | PermList | PermWrite | PermDelete}
	filesystem, err := manager.ForUser(context.Background(), user.ID)
	if err != nil { t.Fatal(err) }
	handler := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), fs: filesystem}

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
				sftpServer := sftp.NewRequestServer(&abortOnDisconnectConn{ReadWriteCloser: channel, handler: handler}, sftp.Handlers{FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler})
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
	fixedMtime := time.Unix(1700000000, 0)
	if err := os.Chtimes(localFile, fixedMtime, fixedMtime); err != nil { t.Fatal(err) }
	replacementFile := filepath.Join(base, "replacement.txt")
	replacementPayload := []byte("atomic overwrite through OpenSSH SFTP\n")
	if err := os.WriteFile(replacementFile, replacementPayload, 0600); err != nil { t.Fatal(err) }
	appendFile := filepath.Join(base, "append.txt")
	appendPayload := []byte("appended through OpenSSH SFTP\n")
	appendSource := append(append([]byte(nil), replacementPayload...), appendPayload...)
	if err := os.WriteFile(appendFile, appendSource, 0600); err != nil { t.Fatal(err) }
	downloaded := filepath.Join(base, "downloaded.txt")
	replacementDownloaded := filepath.Join(base, "replacement-downloaded.txt")
	appendedDownloaded := filepath.Join(base, "appended-downloaded.txt")
	// OpenSSH sends FSETSTAT against the still-open staged writer for put -p.
	batch := strings.Join([]string{
		"mkdir remote-dir",
		"put -p " + localFile + " remote-dir/upload.txt",
		"get remote-dir/upload.txt " + downloaded,
		"put " + replacementFile + " remote-dir/upload.txt",
		"get remote-dir/upload.txt " + replacementDownloaded,
		"put -a " + appendFile + " remote-dir/upload.txt",
		"get remote-dir/upload.txt " + appendedDownloaded,
		"put -p " + localFile + " remote-dir/timestamp.txt",
		"chmod 0640 remote-dir/upload.txt",
		"ls -l remote-dir",
		"rename remote-dir/upload.txt remote-dir/renamed.txt",
		"rm remote-dir/renamed.txt",
	}, "\n") + "\n"
	batchPath := filepath.Join(base, "batch.txt")
	if err := os.WriteFile(batchPath, []byte(batch), 0600); err != nil { t.Fatal(err) }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	port := listener.Addr().(*net.TCPAddr).Port
	cmd := exec.CommandContext(ctx, sftpBinary, "-b", batchPath, "-P", fmt.Sprint(port), "-i", clientKeyPath, "-oBatchMode=yes", "-oIdentitiesOnly=yes", "-oStrictHostKeyChecking=no", "-oUserKnownHostsFile=/dev/null", "-oLogLevel=ERROR", "interop@127.0.0.1")
	output, err := cmd.CombinedOutput()
	if err != nil {
		select {
		case serverErr := <-serverDone:
			t.Fatalf("OpenSSH sftp failed: %v; SFTP server returned: %v\n%s", err, serverErr, output)
		case <-time.After(5 * time.Second):
			t.Fatalf("OpenSSH sftp failed: %v; SFTP server did not report completion\n%s", err, output)
		}
	}
	if ctx.Err() != nil { t.Fatalf("OpenSSH sftp timed out: %v", ctx.Err()) }
	got, err := os.ReadFile(downloaded)
	if err != nil { t.Fatalf("read downloaded file: %v", err) }
	if string(got) != string(payload) { t.Fatalf("OpenSSH downloaded %q, want %q", got, payload) }
	gotReplacement, err := os.ReadFile(replacementDownloaded)
	if err != nil { t.Fatalf("read downloaded replacement: %v", err) }
	if string(gotReplacement) != string(replacementPayload) {
		t.Fatalf("OpenSSH downloaded replacement %q, want %q", gotReplacement, replacementPayload)
	}
	gotAppended, err := os.ReadFile(appendedDownloaded)
	if err != nil { t.Fatalf("read downloaded appended file: %v", err) }
	wantAppended := append(append([]byte(nil), replacementPayload...), appendPayload...)
	if string(gotAppended) != string(wantAppended) {
		t.Fatalf("OpenSSH append result %q, want %q", gotAppended, wantAppended)
	}
	if !strings.Contains(string(output), "-rw-r-----") && !strings.Contains(string(output), "0640") {
		t.Fatalf("OpenSSH stat/list output did not expose chmod 0640: %s", output)
	}
	metadata, err := filesystem.Stat(context.Background(), "remote-dir/timestamp.txt")
	if err != nil { t.Fatalf("stat timestamp fixture after OpenSSH put -p: %v", err) }
	if !metadata.ModTime.Equal(fixedMtime) {
		t.Fatalf("OpenSSH put -p modification time = %s, want %s", metadata.ModTime, fixedMtime)
	}
	if metadata.Mode.Perm() != 0o600 {
		t.Fatalf("OpenSSH put -p mode = %04o, want 0600", metadata.Mode.Perm())
	}
	if err := filesystem.Remove(context.Background(), "remote-dir/timestamp.txt", false); err != nil {
		t.Fatalf("remove timestamp fixture: %v", err)
	}
	if err := filesystem.Remove(context.Background(), "remote-dir", true); err != nil {
		t.Fatalf("remove remote directory: %v", err)
	}
	select { case <-serverDone: case <-time.After(5*time.Second): t.Error("SFTP server did not stop after OpenSSH client exited") }
}
