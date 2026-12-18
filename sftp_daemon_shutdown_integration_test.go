//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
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
	for _, args := range [][]string{{"--json", "status"}, {"--json", "storage", "inspect"}} {
		command := exec.Command(binary, args...)
		command.Dir, command.Env = workDir, env
		output, err := command.CombinedOutput()
		if err != nil { t.Fatalf("read-only diagnostic %v: %v: %s", args, err, output) }
		var envelope map[string]any
		if err := json.Unmarshal(output, &envelope); err != nil { t.Fatalf("diagnostic %v returned invalid JSON: %v: %s", args, err, output) }
		if envelope["ok"] != true { t.Fatalf("diagnostic %v failed: %#v", args, envelope) }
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
	// Readiness must be withdrawn before the daemon stops accepting new SSH
	// connections. The listener is closed synchronously by the signal path.
	readinessWithdrawn := false
	readinessDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(readinessDeadline) {
		response, requestErr := http.Get(readyURL)
		if requestErr != nil {
			readinessWithdrawn = true
			break
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			readinessWithdrawn = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !readinessWithdrawn { t.Fatal("readiness remained healthy after SIGTERM") }
	if probe, probeErr := net.DialTimeout("tcp", listenAddr, 100*time.Millisecond); probeErr == nil {
		_ = probe.Close()
		t.Fatal("daemon accepted a new SSH connection after SIGTERM")
	}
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
	got := make([]byte, reader.Metadata().Size)
	n, readErr := reader.ReadAt(got, 0)
	_ = reader.Close()
	if readErr != nil && readErr != io.EOF { _ = manager.Close(); t.Fatal(readErr) }
	got = got[:n]
	if err := manager.Close(); err != nil { t.Fatal(err) }
	if !bytes.Equal(got, original) {
		t.Fatalf("daemon shutdown published incomplete replacement: got %d bytes, expected original %d bytes", len(got), len(original))
	}
	if _, err := os.Lstat(filepath.Join(dataDir, "admin.sock")); !os.IsNotExist(err) {
		t.Fatalf("daemon left a stale administrative socket after shutdown: %v", err)
	}

	// Restart against the same durable directories and exercise SIGINT. This
	// proves that process locks and socket lifecycle were released by SIGTERM.
	restarted := exec.Command(binary)
	restarted.Dir, restarted.Env = workDir, env
	restarted.Stdout, restarted.Stderr = logFile, logFile
	if err := restarted.Start(); err != nil { t.Fatalf("restart daemon after SIGTERM: %v", err) }
	restartedWait := make(chan error, 1)
	go func() { restartedWait <- restarted.Wait() }()
	restartedReady := false
	restartDeadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(restartDeadline) {
		select {
		case err := <-restartedWait:
			t.Fatalf("restarted daemon exited before readiness: %v", err)
		default:
		}
		response, requestErr := http.Get(readyURL)
		if requestErr == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK { restartedReady = true; break }
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !restartedReady {
		_ = restarted.Process.Kill()
		<-restartedWait
		t.Fatal("daemon did not restart cleanly against the same storage")
	}
	if err := restarted.Process.Signal(os.Interrupt); err != nil { t.Fatal(err) }
	select {
	case err := <-restartedWait:
		if err != nil { t.Fatalf("daemon SIGINT exit: %v", err) }
	case <-time.After(10 * time.Second):
		_ = restarted.Process.Kill()
		t.Fatal("daemon failed to exit cleanly after SIGINT")
	}
	logFile.Sync()
	logBytes, _ := os.ReadFile(logFile.Name())
	if !bytes.Contains(logBytes, []byte("All SFTP sessions stopped after forced transport close")) {
		t.Fatalf("daemon did not record forced session drain completion; log:\n%s", logBytes)
	}
}
