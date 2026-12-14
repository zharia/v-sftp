package main

import (
	"io"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/pkg/sftp"
	"go.uber.org/zap"
)

func TestVirtualPathRejectsTraversalAndVolumePaths(t *testing.T) {
	inputs := []string{"../secret", "/../secret", "nested/../../secret", "\x00bad"}
	if runtime.GOOS == "windows" { inputs = append(inputs, "C:\\secret") }
	for _, input := range inputs {
		if _, err := virtualPath(input); err == nil {
			t.Errorf("virtualPath(%q) unexpectedly accepted an escaping or invalid path", input)
		}
	}
	for _, input := range []string{"/", "", ".", "/docs/report.txt"} {
		if _, err := virtualPath(input); err != nil {
			t.Errorf("virtualPath(%q) rejected a valid virtual path: %v", input, err)
		}
	}
}

func TestRootedFilesystemRejectsSymlinkEscapes(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)

	userRoot := filepath.Join(base, "alice")
	outside := t.TempDir()
	if err := os.MkdirAll(userRoot, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(userRoot, "escape")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	user := &User{Username: "alice", RootPath: userRoot, Perms: PermRead | PermList | PermWrite | PermDelete}
	root, err := openUserFilesystemRoot(user)
	if err != nil {
		t.Fatalf("openUserFilesystemRoot: %v", err)
	}
	defer root.Close()

	h := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), storageBackend: "filesystem", root: root}

	if _, err := h.Fileread(&sftp.Request{Filepath: "/escape/secret.txt"}); err == nil {
		t.Fatal("read through symlink escaping the user's root unexpectedly succeeded")
	}
	if _, err := h.Filewrite(&sftp.Request{Filepath: "/escape/overwritten.txt", Flags: 2 | 8 | 16}); err == nil {
		t.Fatal("write through symlink escaping the user's root unexpectedly succeeded")
	}
	if _, err := h.Filelist(&sftp.Request{Filepath: "/escape"}); err == nil {
		t.Fatal("directory listing through symlink escaping the user's root unexpectedly succeeded")
	}
	if _, err := h.Stat(&sftp.Request{Filepath: "/escape/secret.txt"}); err == nil {
		t.Fatal("stat through symlink escaping the user's root unexpectedly succeeded")
	}
	if err := h.Filecmd(&sftp.Request{Method: SSH_FXP_REMOVE, Filepath: "/escape/secret.txt"}); err == nil {
		t.Fatal("remove through symlink escaping the user's root unexpectedly succeeded")
	}
	if got, err := os.ReadFile(filepath.Join(outside, "secret.txt")); err != nil || string(got) != "outside secret" {
		t.Fatalf("outside file changed: content=%q err=%v", got, err)
	}
}

func TestRootedFilesystemAllowsContainedRelativeSymlinks(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "alice")
	if err := os.MkdirAll(filepath.Join(userRoot, "inside"), 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userRoot, "inside", "data.txt"), []byte("contained"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inside", filepath.Join(userRoot, "alias")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	user := &User{Username: "alice", RootPath: userRoot, Perms: PermRead}
	root, err := openUserFilesystemRoot(user)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := root.Open("alias/data.txt")
	if err != nil {
		t.Fatalf("contained relative symlink should remain usable: %v", err)
	}
	defer file.Close()
	buf := make([]byte, len("contained"))
	if _, err := file.Read(buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "contained" {
		t.Fatalf("read %q, want contained", buf)
	}
}

func TestOpenUserFilesystemRootRejectsEscapingRootSymlink(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "alice")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	user := &User{Username: "alice", RootPath: filepath.Join(base, "alice")}
	if root, err := openUserFilesystemRoot(user); err == nil {
		root.Close()
		t.Fatal("user root symlink escaping BASE_FS_ROOT unexpectedly opened")
	}
}

func TestOpenUserFilesystemRootRejectsCrossAccountSymlink(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	bobRoot := filepath.Join(base, "bob")
	if err := os.MkdirAll(bobRoot, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bobRoot, filepath.Join(base, "alice")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	user := &User{Username: "alice", RootPath: filepath.Join(base, "alice")}
	if root, err := openUserFilesystemRoot(user); err == nil {
		root.Close()
		t.Fatal("alice root symlink to bob's directory unexpectedly opened")
	}
}

func TestRootedFilesystemRmdirNeverRecursivelyDeletes(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "alice")
	if err := os.MkdirAll(filepath.Join(userRoot, "nonempty"), 0750); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(userRoot, "nonempty", "keep.txt"), []byte("keep"), 0600); err != nil { t.Fatal(err) }
	if err := os.Mkdir(filepath.Join(userRoot, "empty"), 0750); err != nil { t.Fatal(err) }
	user := &User{Username: "alice", RootPath: userRoot, Perms: PermRead | PermList | PermWrite | PermDelete}
	root, err := openUserFilesystemRoot(user)
	if err != nil { t.Fatal(err) }
	defer root.Close()
	h := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), storageBackend: "filesystem", root: root}
	if err := h.Filecmd(&sftp.Request{Method: SSH_FXP_RMDIR, Filepath: "/nonempty"}); err == nil { t.Fatal("RMDIR recursively removed a non-empty directory") }
	if got, err := os.ReadFile(filepath.Join(userRoot, "nonempty", "keep.txt")); err != nil || string(got) != "keep" { t.Fatalf("non-empty directory contents changed: %q %v", got, err) }
	if err := h.Filecmd(&sftp.Request{Method: SSH_FXP_RMDIR, Filepath: "/empty"}); err != nil { t.Fatalf("RMDIR empty directory: %v", err) }
}

func TestRootedFilesystemConfinementUnderSymlinkReplacement(t *testing.T) {
	if runtime.GOOS == "windows" { t.Skip("atomic symlink replacement semantics differ on Windows") }
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "alice")
	safe := filepath.Join(userRoot, "safe")
	outside := t.TempDir()
	if err := os.MkdirAll(safe, 0750); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(safe, "secret.txt"), []byte("inside!"), 0600); err != nil { t.Fatal(err) }
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0600); err != nil { t.Fatal(err) }
	alias := filepath.Join(userRoot, "alias")
	if err := os.Symlink("safe", alias); err != nil { t.Skipf("symlink creation unavailable: %v", err) }
	user := &User{Username: "alice", RootPath: userRoot, Perms: PermRead | PermList}
	root, err := openUserFilesystemRoot(user)
	if err != nil { t.Fatal(err) }
	defer root.Close()
	h := &SftpHandler{user: user, logger: zap.NewNop().Sugar(), storageBackend: "filesystem", root: root}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	var swapErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		next := filepath.Join(userRoot, "alias.next")
		for i := 0; i < 500; i++ {
			_ = os.Remove(next)
			target := "safe"
			if i%2 == 1 { target = outside }
			if err := os.Symlink(target, next); err != nil { swapErr = err; close(stop); return }
			if err := os.Rename(next, alias); err != nil { swapErr = err; close(stop); return }
		}
		close(stop)
	}()
	for {
		select { case <-stop: goto finished; default: }
		reader, err := h.Fileread(&sftp.Request{Filepath: "/alias/secret.txt"})
		if err != nil { continue }
		buf := make([]byte, len("outside"))
		n, _ := reader.ReadAt(buf, 0)
		if closer, ok := reader.(io.Closer); ok { _ = closer.Close() }
		if n > 0 && string(buf[:n]) == "outside" { t.Fatal("symlink replacement race exposed data outside the user's root") }
	}
	finished:
	wg.Wait()
	if swapErr != nil { t.Fatalf("replace symlink during confinement test: %v", swapErr) }
}

func TestAtomicFilesystemWriterPublishesOnlyOnSuccessfulClose(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	userRoot := filepath.Join(base, "alice")
	if err := os.MkdirAll(userRoot, 0750); err != nil { t.Fatal(err) }
	root, err := os.OpenRoot(userRoot)
	if err != nil { t.Fatal(err) }
	defer root.Close()
	flags := sftp.FileOpenFlags{Write: true, Creat: true, Trunc: true}
	writer, err := newAtomicFSWriter(root, "upload.bin", flags)
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("incomplete"), 0); err != nil { t.Fatal(err) }
	writer.TransferError(errors.New("simulated client disconnect"))
	if err := writer.Close(); err == nil { t.Fatal("interrupted upload was published") }
	if _, err := root.Stat("upload.bin"); !errors.Is(err, os.ErrNotExist) { t.Fatalf("incomplete target became visible: %v", err) }

	writer, err = newAtomicFSWriter(root, "upload.bin", flags)
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("complete"), 0); err != nil { t.Fatal(err) }
	if err := writer.Close(); err != nil { t.Fatalf("publish completed upload: %v", err) }
	file, err := root.Open("upload.bin")
	if err != nil { t.Fatal(err) }
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil { t.Fatal(err) }
	if string(got) != "complete" { t.Fatalf("published content = %q", got) }
}

func TestAtomicFilesystemWriterPreservesPreviousFileOnInterruptedReplacement(t *testing.T) {
	userRoot := t.TempDir()
	root, err := os.OpenRoot(userRoot)
	if err != nil { t.Fatal(err) }
	defer root.Close()
	if err := os.WriteFile(filepath.Join(userRoot, "existing.bin"), []byte("previous-complete"), 0600); err != nil { t.Fatal(err) }
	writer, err := newAtomicFSWriter(root, "existing.bin", sftp.FileOpenFlags{Write: true})
	if err != nil { t.Fatal(err) }
	if _, err := writer.WriteAt([]byte("replacement"), 0); err != nil { t.Fatal(err) }
	writer.TransferError(io.ErrUnexpectedEOF)
	if err := writer.Close(); err == nil { t.Fatal("interrupted replacement was published") }
	file, err := root.Open("existing.bin")
	if err != nil { t.Fatal(err) }
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil { t.Fatal(err) }
	if string(got) != "previous-complete" { t.Fatalf("previous file was changed: %q", got) }
}
