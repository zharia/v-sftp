//go:build integration

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"codelabs.co.zm/v-sftp/internal/storage/compactfs"
	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// TestSFTPDaemonSIGTERMAbortsActiveUploadBeforeStorageClose exercises the
// real daemon process: authenticated upload, SIGTERM, bounded drain, forced
// transport closure, handler exit, storage close and post-restart recovery.
func TestSFTPDaemonSIGTERMAbortsActiveUploadBeforeStorageClose(t *testing.T) {
	moduleRoot, err := os.Getwd()
	if err != nil { t.Fatal(err) }
	workDir := t.TempDir()
	binary := filepath.Join(workDir, "v-sftp")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Dir = moduleRoot
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build daemon: %v\n%s", err, output)
	}

	reserve := func() string {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil { t.Fatal(err) }
		address := listener.Addr().String()
		_ = listener.Close()
		return address
	}
	listenAddr, healthAddr := reserve(), reserve()
	dataDir := filepath.Join(workDir, "data")
	logDir := filepath.Join(workDir, "logs")
	if err := os.MkdirAll(logDir, 0700); err != nil { t.Fatal(err) }
	logFile, err := os.Create(filepath.Join(logDir, "daemon.log"))
	if err != nil { t.Fatal(err) }
	defer logFile.Close()

	env := append(os.Environ(),
		"LISTEN_ADDR="+listenAddr,
		"HEALTH_ADDR="+healthAddr,
		"HOST_KEY_PATH="+filepath.Join(dataDir, "host_key"),
		"STORAGE_DB_DIR="+filepath.Join(dataDir, "storage"),
		"FILESYSTEM_STORAGE_DIR="+filepath.Join(dataDir, "filesystems"),
		"ADMIN_SOCKET_PATH="+filepath.Join(dataDir, "admin.sock"),
		"LOG_PATH="+filepath.Join(logDir, "sftp.log"),
		"SFTP_SHUTDOWN_GRACE_SECONDS=1",
	)
	daemon := exec.Command(binary)
	daemon.Dir = workDir // isolate godotenv from the repository's .env
	daemon.Env = env
	daemon.Stdout, daemon.Stderr = logFile, logFile
	if err := daemon.Start(); err != nil { t.Fatal(err) }
	waited := make(chan error, 1)
	go func() { waited <- daemon.Wait() }()
	processExited := false
	defer func() {
		if !processExited && daemon.Process != nil { _ = daemon.Process.Kill(); <-waited }
	}()

	readyURL := "http://" + healthAddr + "/readyz"
	deadline := time.Now().Add(25 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		select {
		case err := <-waited:
			processExited = true
			logFile.Sync()
			logBytes, _ := os.ReadFile(logFile.Name())
			t.Fatalf("daemon exited before readiness: %v\n%s", err, logBytes)
		default:
		}
		response, requestErr := http.Get(readyURL)
		if requestErr == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK { ready = true; break }
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		logFile.Sync()
		logBytes, _ := os.ReadFile(logFile.Name())
		t.Fatalf("daemon did not become ready\n%s", logBytes)
	}

	const username, password = "shutdown.integration", "correct horse battery staple 2026"
	create := exec.Command(binary, "--json", "users", "create",
		"--username", username, "--display-name", "Shutdown Integration",
		"--group", "integration", "--permissions", "r,l,w,x",
		"--password-stdin", "--yes")
	create.Dir, create.Env = workDir, env
	create.Stdin = strings.NewReader(password + "\n")
	if output, err := create.CombinedOutput(); err != nil {
		t.Fatalf("create integration account: %v: %s", err, output)
	}

	sshClient, err := ssh.Dial("tcp", listenAddr, &ssh.ClientConfig{
		User: username,
		Auth: []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout: 5 * time.Second,
	})
	if err != nil { t.Fatal(err) }
	client, err := sftp.NewClient(sshClient)
	if err != nil { _ = sshClient.Close(); t.Fatal(err) }

	original := []byte("the previously committed complete file")
	file, err := client.Create("shutdown-proof.bin")
	if err != nil { t.Fatal(err) }
	if n, err := file.Write(original); err != nil || n != len(original) {
		t.Fatalf("write original=%d err=%v", n, err)
	}
	if err := file.Close(); err != nil { t.Fatal(err) }

	active, err := client.OpenFile("shutdown-proof.bin", os.O_WRONLY|os.O_TRUNC)
	if err != nil { t.Fatal(err) }
	partial := bytes.Repeat([]byte("uncommitted replacement payload"), 4096)
	if n, err := active.Write(partial); err != nil || n != len(partial) {
		t.Fatalf("stage active replacement=%d err=%v", n, err)
	}

	if err := daemon.Process.Signal(syscall.SIGTERM); err != nil { t.Fatal(err) }
	select {
	case err := <-waited:
		processExited = true
		if err != nil { t.Fatalf("daemon SIGTERM exit: %v", err) }
	case <-time.After(12 * time.Second):
		t.Fatal("daemon failed to exit after SIGTERM and bounded session drain")
	}
	_ = client.Close()
	_ = sshClient.Close()

	// Re-open the durable stores only after the daemon process has exited.
	accountEngine, err := couchbasestorage.Open(filepath.Join(dataDir, "storage"), "v-sftp")
	if err != nil { t.Fatalf("reopen account store after shutdown: %v", err) }
	account, err := accountEngine.Accounts().GetByUsername(context.Background(), username)
	if err != nil { _ = accountEngine.Close(); t.Fatal(err) }
	if err := accountEngine.Close(); err != nil { t.Fatal(err) }

	manager, err := compactfs.NewManager(compactfs.ManagerConfig{BaseDir: filepath.Join(dataDir, "filesystems")})
	if err != nil { t.Fatal(err) }
	filesystem, err := manager.ForUser(context.Background(), account.ID)
	if err != nil { _ = manager.Close(); t.Fatal(err) }
	reader, err := filesystem.Read(context.Background(), "shutdown-proof.bin")
	if err != nil { _ = manager.Close(); t.Fatal(err) }
	got, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil { _ = manager.Close(); t.Fatal(err) }
	if err := manager.Close(); err != nil { t.Fatal(err) }
	if !bytes.Equal(got, original) {
		t.Fatalf("daemon shutdown published incomplete replacement: got %d bytes, expected original %d bytes", len(got), len(original))
	}
	logFile.Sync()
	logBytes, _ := os.ReadFile(logFile.Name())
	if !bytes.Contains(logBytes, []byte("All SFTP sessions stopped after forced transport close")) {
		t.Fatalf("daemon did not record forced session drain completion; log:\n%s", logBytes)
	}
	_ = fmt.Sprintf("%s", listenAddr) // keep the reserved endpoint explicit in failure diagnostics
}
