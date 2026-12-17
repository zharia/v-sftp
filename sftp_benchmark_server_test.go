//go:build sftpbench && linux && cgo

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	cblstorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	"github.com/pkg/sftp"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

// startIsolatedSFTPBenchmarkServer launches the Go server in a separate
// process. The benchmark process owns only the SFTP client, matching the
// OpenSSH comparison's process and allocation accounting.
func startIsolatedSFTPBenchmarkServer(b *testing.B) *sftpBenchmarkServer {
	b.Helper()
	root := b.TempDir()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { b.Fatal(err) }
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil { b.Fatal(err) }

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil { b.Fatal(err) }
	listenerFile, err := listener.(*net.TCPListener).File()
	if err != nil { _ = listener.Close(); b.Fatal(err) }

	args := []string{"-test.run=^TestSFTPBenchmarkServerProcess$"}
	if profile := os.Getenv("V_SFTP_BENCH_SERVER_MEMPROFILE"); profile != "" {
		args = append(args, "-test.memprofile="+profile, "-test.memprofilerate=1")
	}
	if profile := os.Getenv("V_SFTP_BENCH_SERVER_CPUPROFILE"); profile != "" {
		args = append(args, "-test.cpuprofile="+profile)
	}
	cmd := exec.Command(os.Args[0], args...)
	cmd.ExtraFiles = []*os.File{listenerFile}
	cmd.Env = append(os.Environ(),
		"V_SFTP_BENCH_CHILD=1",
		"V_SFTP_BENCH_ROOT="+root,
		"V_SFTP_BENCH_READY="+filepath.Join(root, "server.ready"),
		"V_SFTP_BENCH_PUBLIC_KEY="+base64.StdEncoding.EncodeToString(ssh.MarshalAuthorizedKey(signer.PublicKey())),
	)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		_ = listenerFile.Close(); _ = listener.Close(); b.Fatal(err)
	}
	_ = listenerFile.Close()
	_ = listener.Close()

	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	readyPath := filepath.Join(root, "server.ready")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil { break }
		select {
		case waitErr := <-waitDone:
			b.Fatalf("isolated v-sftp benchmark server exited before readiness: %v", waitErr)
		default:
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			<-waitDone
			b.Fatal("isolated v-sftp benchmark server did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}

	result := &sftpBenchmarkServer{
		address: listener.Addr().String(),
		config: &ssh.ClientConfig{
			User: "benchmark",
			Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			Timeout: 5 * time.Second,
		},
	}
	var once sync.Once
	result.close = func() {
		once.Do(func() {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case waitErr := <-waitDone:
				if waitErr != nil { b.Errorf("isolated v-sftp benchmark server exited: %v", waitErr) }
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				waitErr := <-waitDone
				b.Errorf("isolated v-sftp benchmark server failed to stop cleanly: %v", waitErr)
			}
		})
	}
	b.Cleanup(result.close)
	return result
}

// TestSFTPBenchmarkServerProcess is the child-process entry point. It is
// inert during the normal benchmark run and activated only by the parent.
func TestSFTPBenchmarkServerProcess(t *testing.T) {
	if os.Getenv("V_SFTP_BENCH_CHILD") != "1" { t.Skip("benchmark server child process only") }
	root := os.Getenv("V_SFTP_BENCH_ROOT")
	readyPath := os.Getenv("V_SFTP_BENCH_READY")
	encodedKey := os.Getenv("V_SFTP_BENCH_PUBLIC_KEY")
	if root == "" || readyPath == "" || encodedKey == "" { t.Fatal("missing isolated benchmark server configuration") }
	publicKeyBytes, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil { t.Fatal(err) }
	clientKey, _, _, _, err := ssh.ParseAuthorizedKey(publicKeyBytes)
	if err != nil { t.Fatal(err) }

	listenerFile := os.NewFile(3, "sftp-benchmark-listener")
	if listenerFile == nil { t.Fatal("inherited listener descriptor is missing") }
	listener, err := net.FileListener(listenerFile)
	_ = listenerFile.Close()
	if err != nil { t.Fatal(err) }

	engine, err := cblstorage.Open(filepath.Join(root, "storage"), "sftp-benchmark")
	if err != nil { _ = listener.Close(); t.Fatal(err) }
	filesystem := engine.ForUser(1)
	if err := filesystem.EnsureRoot(context.Background()); err != nil {
		_ = listener.Close(); _ = engine.Close(); t.Fatal(err)
	}

	_, hostPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { _ = listener.Close(); _ = engine.Close(); t.Fatal(err) }
	hostSigner, err := ssh.NewSignerFromKey(hostPrivate)
	if err != nil { _ = listener.Close(); _ = engine.Close(); t.Fatal(err) }
	user := &User{ID: 1, Username: "benchmark", Perms: PermRead | PermList | PermWrite | PermDelete}
	serverConfig := &ssh.ServerConfig{PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if conn.User() != user.Username || !bytes.Equal(key.Marshal(), clientKey.Marshal()) { return nil, os.ErrPermission }
		return &ssh.Permissions{Extensions: map[string]string{"username": user.Username}}, nil
	}}
	serverConfig.AddHostKey(hostSigner)

	var sessions sync.WaitGroup
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil { return }
			sessions.Add(1)
			go func(conn net.Conn) {
				defer sessions.Done()
				defer conn.Close()
				sshConn, channels, requests, handshakeErr := ssh.NewServerConn(conn, serverConfig)
				if handshakeErr != nil { return }
				defer sshConn.Close()
				go ssh.DiscardRequests(requests)
				var channelsWG sync.WaitGroup
				for newChannel := range channels {
					if newChannel.ChannelType() != "session" {
						_ = newChannel.Reject(ssh.UnknownChannelType, "unsupported channel")
						continue
					}
					channel, channelRequests, channelErr := newChannel.Accept()
					if channelErr != nil { continue }
					channelsWG.Add(1)
					go func() {
						defer channelsWG.Done()
						defer channel.Close()
						for request := range channelRequests {
							if request.Type != "subsystem" { _ = request.Reply(false, nil); continue }
							var payload struct{ Name string }
							if ssh.Unmarshal(request.Payload, &payload) != nil || payload.Name != "sftp" { _ = request.Reply(false, nil); continue }
							if request.Reply(true, nil) != nil { return }
							handler := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), fs: filesystem}
						sftpServer := sftp.NewRequestServer(channel, sftp.Handlers{FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler})
							_ = sftpServer.Serve()
							_ = sftpServer.Close()
							return
						}
					}()
				}
				channelsWG.Wait()
			}(conn)
		}
	}()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	if err := os.WriteFile(readyPath, []byte(listener.Addr().String()), 0600); err != nil {
		_ = listener.Close(); <-stopped; sessions.Wait(); _ = engine.Close(); t.Fatal(err)
	}
	<-signals
	signal.Stop(signals)
	_ = listener.Close()
	<-stopped
	sessions.Wait()
	if err := engine.Close(); err != nil { t.Fatal(fmt.Errorf("close benchmark storage: %w", err)) }
}
