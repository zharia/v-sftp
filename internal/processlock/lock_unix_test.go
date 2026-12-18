//go:build unix

package processlock

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func privateLockTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAcquireEnforcesPrivateSingleLinkLockAndExclusion(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(dir); err == nil {
		t.Fatal("broadly accessible storage directory was accepted")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, ".v-sftp-process.lock")
	if err := os.WriteFile(lockPath, nil, 0666); err != nil {
		t.Fatal(err)
	}

	release, err := Acquire(dir)
	if err != nil {
		t.Fatalf("first acquisition: %v", err)
	}
	info, err := os.Stat(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("lock permissions = %04o, want 0600", info.Mode().Perm())
	}
	directoryInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if directoryInfo.Mode().Perm() != 0700 {
		t.Fatalf("storage directory permissions = %04o, want 0700", directoryInfo.Mode().Perm())
	}
	if _, err := Acquire(dir); err == nil {
		t.Fatal("second owner acquired an already-held lock")
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("idempotent release: %v", err)
	}

	releaseAgain, err := Acquire(dir)
	if err != nil {
		t.Fatalf("acquisition after release: %v", err)
	}
	if err := releaseAgain(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireRejectsSymlinkAndHardLinkedLockFiles(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		dir := privateLockTestDir(t)
		target := filepath.Join(dir, "target")
		if err := os.WriteFile(target, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, ".v-sftp-process.lock")); err != nil {
			t.Fatal(err)
		}
		if _, err := Acquire(dir); err == nil {
			t.Fatal("symlink lock file was accepted")
		}
	})

	t.Run("hard link", func(t *testing.T) {
		dir := privateLockTestDir(t)
		lockPath := filepath.Join(dir, ".v-sftp-process.lock")
		if err := os.WriteFile(lockPath, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(lockPath, filepath.Join(dir, "alias")); err != nil {
			t.Fatal(err)
		}
		if _, err := Acquire(dir); err == nil {
			t.Fatal("hard-linked lock file was accepted")
		}
	})
}

func TestReleaseIsSafeForConcurrentCallers(t *testing.T) {
	release, err := Acquire(privateLockTestDir(t))
	if err != nil {
		t.Fatal(err)
	}
	const callers = 32
	var group sync.WaitGroup
	errors := make(chan error, callers)
	for range callers {
		group.Add(1)
		go func() {
			defer group.Done()
			errors <- release()
		}()
	}
	group.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatalf("concurrent release failed: %v", err)
		}
	}
}

func TestSecondProcessCannotAcquireHeldLock(t *testing.T) {
	const childFlag = "V_SFTP_PROCESS_LOCK_CONTENTION_CHILD"
	const directoryFlag = "V_SFTP_PROCESS_LOCK_DIRECTORY"
	if os.Getenv(childFlag) == "1" {
		_, err := Acquire(os.Getenv(directoryFlag))
		if err == nil {
			t.Fatal("independent process acquired a lock held by the parent")
		}
		if !strings.Contains(err.Error(), "already owned by another v-sftp process") {
			t.Fatalf("unexpected child lock error: %v", err)
		}
		return
	}

	directory := privateLockTestDir(t)
	release, err := Acquire(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	command := exec.Command(os.Args[0], "-test.run=^TestSecondProcessCannotAcquireHeldLock$")
	command.Env = append(os.Environ(), childFlag+"=1", directoryFlag+"="+directory)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("independent lock contender did not fail closed: %v\n%s", err, output)
	}
}

func TestAcquireReleasesAfterProcessExit(t *testing.T) {
	const childFlag = "V_SFTP_PROCESS_LOCK_CHILD"
	const directoryFlag = "V_SFTP_PROCESS_LOCK_DIRECTORY"
	if os.Getenv(childFlag) == "1" {
		release, err := Acquire(os.Getenv(directoryFlag))
		if err != nil {
			t.Fatalf("child acquire: %v", err)
		}
		_ = release // os.Exit deliberately bypasses release to model SIGKILL/process death.
		os.Exit(0)
	}

	directory := privateLockTestDir(t)
	command := exec.Command(os.Args[0], "-test.run=^TestAcquireReleasesAfterProcessExit$")
	command.Env = append(os.Environ(), childFlag+"=1", directoryFlag+"="+directory)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("lock-holder child failed: %v\n%s", err, output)
	}
	release, err := Acquire(directory)
	if err != nil {
		t.Fatalf("kernel lock remained held after process exit: %v", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
}
