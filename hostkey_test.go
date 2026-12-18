package main

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestLoadOrCreateHostKeyPersistsParseablePEM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host_key")

	first, err := loadOrCreateHostKey(path)
	if err != nil {
		t.Fatalf("create host key: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("host key is not a regular file: %v", info.Mode())
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("host key permissions = %04o, want 0600", info.Mode().Perm())
	}

	second, err := loadOrCreateHostKey(path)
	if err != nil {
		t.Fatalf("reload host key: %v", err)
	}
	if string(first.PublicKey().Marshal()) != string(second.PublicKey().Marshal()) {
		t.Fatal("reloading host key produced a different server identity")
	}
	if _, err := ssh.ParsePrivateKey(mustReadFile(t, path)); err != nil {
		t.Fatalf("persisted key is not parseable PEM: %v", err)
	}
}


func TestLoadOrCreateHostKeyConcurrentCreationPublishesOneCompleteIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host_key")
	const workers = 16
	var wait sync.WaitGroup
	identities := make([]string, workers)
	errorsByWorker := make([]error, workers)
	wait.Add(workers)
	for i := 0; i < workers; i++ {
		go func(index int) {
			defer wait.Done()
			signer, err := loadOrCreateHostKey(path)
			if err != nil {
				errorsByWorker[index] = err
				return
			}
			identities[index] = string(signer.PublicKey().Marshal())
		}(i)
	}
	wait.Wait()
	for i, err := range errorsByWorker {
		if err != nil {
			t.Fatalf("concurrent host-key load %d failed: %v", i, err)
		}
	}
	for i := 1; i < workers; i++ {
		if identities[i] != identities[0] {
			t.Fatalf("concurrent load %d observed a different host identity", i)
		}
	}
	if _, err := ssh.ParsePrivateKey(mustReadFile(t, path)); err != nil {
		t.Fatalf("published host key is incomplete: %v", err)
	}
	temporary, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".host_key.tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(temporary) != 0 {
		t.Fatalf("temporary host-key files were left behind: %v", temporary)
	}
}

func TestLoadOrCreateHostKeyRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	path := filepath.Join(dir, "host_key")
	if err := os.WriteFile(target, []byte("not a private key"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := loadOrCreateHostKey(path); err == nil {
		t.Fatal("host key symlink was accepted")
	}
}

func TestLoadOrCreateHostKeyRejectsMalformedExistingKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host_key")
	original := []byte("not PEM")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateHostKey(path); err == nil {
		t.Fatal("malformed existing key was silently replaced")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Fatal("malformed existing key was modified")
	}
}

func TestLoadOrCreateHostKeyRejectsBroadPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningful on Windows")
	}
	path := filepath.Join(t.TempDir(), "host_key")
	signer, err := loadOrCreateHostKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if signer == nil {
		t.Fatal("expected generated signer")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateHostKey(path); err == nil {
		t.Fatal("world-readable host key was accepted")
	}
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateHostKey(path); err == nil {
		t.Fatal("host key without the required exact 0600 mode was accepted")
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLoadOrCreateHostKeyRotationUsesNewPersistentIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "host_key")
	oldSigner, err := loadOrCreateHostKey(path)
	if err != nil { t.Fatal(err) }
	backup := filepath.Join(dir, "host_key.previous")
	if err := os.Rename(path, backup); err != nil { t.Fatal(err) }
	newSigner, err := loadOrCreateHostKey(path)
	if err != nil { t.Fatalf("create rotated host key: %v", err) }
	if string(oldSigner.PublicKey().Marshal()) == string(newSigner.PublicKey().Marshal()) { t.Fatal("rotation retained the previous host identity") }
	reloaded, err := loadOrCreateHostKey(path)
	if err != nil { t.Fatal(err) }
	if string(newSigner.PublicKey().Marshal()) != string(reloaded.PublicKey().Marshal()) { t.Fatal("rotated host identity did not persist across reload") }
}
