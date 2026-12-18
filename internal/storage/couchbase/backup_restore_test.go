package couchbase

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"syscall"

	"codelabs.co.zm/v-sftp/internal/storage"
)

func TestColdBackupRestoreRoundTrip(t *testing.T) {
	dataDir := t.TempDir()
	storageDir := filepath.Join(dataDir, "storage")
	filesystemDir := filepath.Join(dataDir, "filesystems")
	if err := os.MkdirAll(storageDir, 0700); err != nil {
		t.Fatal(err)
	}
	// The production cold-backup contract includes the CompactFS volume root,
	// even in this Couchbase account-store regression test.
	if err := os.MkdirAll(filesystemDir, 0700); err != nil {
		t.Fatal(err)
	}
	hostKey := []byte("test-ssh-host-private-key")
	if err := os.WriteFile(filepath.Join(dataDir, "host_key"), hostKey, 0600); err != nil {
		t.Fatal(err)
	}

	engine, err := Open(storageDir, "backup-restore-test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	accounts := engine.Accounts()
	accountID, err := accounts.CreatePassword(ctx, "backup-user", "Backup User", "ops", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	fs := engine.ForUser(73)
	if err := fs.EnsureRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := fs.Mkdir(ctx, "recovery", 0700); err != nil {
		t.Fatal(err)
	}
	writer, err := fs.BeginWrite(ctx, "recovery/record.bin", storage.WriteOptions{Mode: 0600})
	if err != nil {
		t.Fatal(err)
	}
	original := []byte("the database-resident payload at the backup point")
	if n, err := writer.WriteAt(original, 0); err != nil || n != len(original) {
		t.Fatalf("write original payload: n=%d err=%v", n, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	originalMetadata, err := fs.Stat(ctx, "recovery/record.bin")
	if err != nil { t.Fatalf("stat original payload before backup: %v", err) }

	backupScript, err := filepath.Abs("../../../scripts/v-sftp-backup.sh")
	if err != nil {
		t.Fatal(err)
	}
	restoreScript, err := filepath.Abs("../../../scripts/v-sftp-restore.sh")
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(filepath.Dir(dataDir), "v-sftp-backup-restore-test.tar.gz")
	env := []string{
		"V_SFTP_DATA_DIR=" + dataDir,
		"STORAGE_DB_DIR=" + storageDir,
		"STORAGE_DB_NAME=backup-restore-test",
		"FILESYSTEM_STORAGE_DIR=" + filesystemDir,
	}
	runWithEnv := func(script string, extraEnv []string, args ...string) error {
		t.Helper()
		cmdArgs := append([]string{"env"}, env...)
		cmdArgs = append(cmdArgs, extraEnv...)
		cmdArgs = append(cmdArgs, "bash", script)
		cmdArgs = append(cmdArgs, args...)
		cmd := exec.Command("sudo", cmdArgs...)
		cmd.Env = append(os.Environ(), env...)
		cmd.Env = append(cmd.Env, extraEnv...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("bash %s: %w\n%s", script, err, output)
		}
		return nil
	}
	run := func(script string, args ...string) error {
		return runWithEnv(script, nil, args...)
	}

	// A live Couchbase Lite owner must prevent a cold backup.
	if err := run(backupScript, archive); err == nil {
		t.Fatal("backup unexpectedly succeeded while the database process lock was held")
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	// A cold backup must fail closed if the CompactFS account-volume root is
	// absent; it must not publish an incomplete snapshot.
	missingFilesystemRoot := filesystemDir + ".missing"
	if err := os.Rename(filesystemDir, missingFilesystemRoot); err != nil { t.Fatal(err) }
	missingStoreArchive := filepath.Join(filepath.Dir(dataDir), "v-sftp-missing-store.tar.gz")
	missingStoreErr := run(backupScript, missingStoreArchive)
	if err := os.Rename(missingFilesystemRoot, filesystemDir); err != nil { t.Fatal(err) }
	if missingStoreErr == nil { t.Fatal("backup unexpectedly succeeded with the CompactFS store missing") }
	if _, err := os.Stat(missingStoreArchive); !os.IsNotExist(err) { t.Fatalf("incomplete backup was published, stat err=%v", err) }
	lockPath := filepath.Join(storageDir, ".v-sftp-process.lock")
	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove released process lock to exercise backup creation: %v", err)
	}

	// Deterministically inject an archive-read failure. The backup command
	// must remove its temporary archive and never publish either final file.
	faultBin := filepath.Join(dataDir, "fault-bin")
	if err := os.Mkdir(faultBin, 0700); err != nil { t.Fatal(err) }
	faultTar := filepath.Join(faultBin, "tar")
	if err := os.WriteFile(faultTar, []byte("#!/bin/sh\\nprintf '%s\\n' 'injected unreadable-store failure' >&2\\nexit 2\\n"), 0700); err != nil { t.Fatal(err) }
	faultArchive := filepath.Join(filepath.Dir(dataDir), "v-sftp-fault-injected.tar.gz")
	faultErr := runWithEnv(backupScript, []string{"PATH="+faultBin+":/usr/bin:/bin"}, faultArchive)
	if faultErr == nil { t.Fatal("backup unexpectedly succeeded after injected archive-read failure") }
	for _, path := range []string{faultArchive, faultArchive+".sha256"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("failed backup published %q, stat err=%v", path, err)
		}
	}
	if err := os.RemoveAll(faultBin); err != nil { t.Fatal(err) }

	if err := run(backupScript, archive); err != nil {
		t.Fatal(err)
	}
	storageInfo, err := os.Stat(storageDir)
	if err != nil {
		t.Fatal(err)
	}
	lockInfo, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("backup did not create its process lock: %v", err)
	}
	storageStat := storageInfo.Sys().(*syscall.Stat_t)
	lockStat := lockInfo.Sys().(*syscall.Stat_t)
	if lockStat.Uid != storageStat.Uid || lockStat.Gid != storageStat.Gid || lockInfo.Mode().Perm() != 0600 {
		t.Fatalf("backup-created process lock ownership/mode mismatch: lock uid=%d gid=%d mode=%o storage uid=%d gid=%d", lockStat.Uid, lockStat.Gid, lockInfo.Mode().Perm(), storageStat.Uid, storageStat.Gid)
	}
	if lockInfo.Size() != 0 {
		t.Fatalf("new process lock should be an empty regular file, got %d bytes", lockInfo.Size())
	}
	if _, err := os.Stat(archive + ".sha256"); err != nil {
		t.Fatalf("backup checksum missing: %v", err)
	}

	// Backup and restore must agree that the configured data root is a real
	// directory rather than a symlink alias.
	dataAlias := filepath.Join(filepath.Dir(dataDir), "v-sftp-data-alias")
	if err := os.Symlink(dataDir, dataAlias); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	aliasArchive := filepath.Join(filepath.Dir(dataDir), "v-sftp-alias-backup.tar.gz")
	aliasCmd := exec.Command("sudo", "env",
		"V_SFTP_DATA_DIR="+dataAlias,
		"STORAGE_DB_DIR="+storageDir,
		"STORAGE_DB_NAME=backup-restore-test",
		"FILESYSTEM_STORAGE_DIR="+filesystemDir,
		"HOST_KEY_PATH="+filepath.Join(dataAlias, "host_key"),
		"bash", backupScript, aliasArchive)
	if output, err := aliasCmd.CombinedOutput(); err == nil {
		t.Fatalf("backup unexpectedly accepted a symlink data root: %s", output)
	}
	if _, err := os.Stat(aliasArchive); !os.IsNotExist(err) {
		t.Fatalf("symlink-root backup archive must not be published, stat err=%v", err)
	}

	sharedBackupDir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(sharedBackupDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sharedBackupDir, 0777); err != nil {
		t.Fatal(err)
	}
	unsafeLocationArchive := filepath.Join(sharedBackupDir, "backup.tar.gz")
	if err := run(backupScript, unsafeLocationArchive); err == nil {
		t.Fatal("backup unexpectedly wrote into a group/world-writable archive directory")
	}
	if _, err := os.Stat(unsafeLocationArchive); !os.IsNotExist(err) {
		t.Fatalf("backup in an unsafe archive directory must not be published, stat err=%v", err)
	}

	// A backup must not succeed with entries that the restore contract rejects.
	unsafeBackup := filepath.Join(filepath.Dir(dataDir), "v-sftp-unsafe-backup.tar.gz")
	unsafeLink := filepath.Join(dataDir, "unsafe-link")
	if err := os.Symlink("/etc/passwd", unsafeLink); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if err := run(backupScript, unsafeBackup); err == nil {
		t.Fatal("backup unexpectedly accepted a data tree containing a symlink")
	}
	if _, err := os.Stat(unsafeBackup); !os.IsNotExist(err) {
		t.Fatalf("unsafe backup archive must not be published, stat err=%v", err)
	}
	if err := os.Remove(unsafeLink); err != nil {
		t.Fatal(err)
	}

	// Root-run backup must not follow a symlink planted at the process-lock
	// pathname or chmod/chown its target.
	savedLockPath := lockPath + ".saved"
	if err := os.Rename(lockPath, savedLockPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", lockPath); err != nil {
		_ = os.Rename(savedLockPath, lockPath)
		t.Skipf("symlink creation unavailable: %v", err)
	}
	lockAttackArchive := filepath.Join(filepath.Dir(dataDir), "v-sftp-lock-attack.tar.gz")
	lockAttackErr := run(backupScript, lockAttackArchive)
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(savedLockPath, lockPath); err != nil {
		t.Fatal(err)
	}
	if lockAttackErr == nil {
		t.Fatal("backup unexpectedly followed a symlinked process-lock path")
	}
	if _, err := os.Stat(lockAttackArchive); !os.IsNotExist(err) {
		t.Fatalf("backup with a symlinked process lock must not be published, stat err=%v", err)
	}

	// Mutate the live database after the backup so restore has to rewind it.
	engine, err = Open(storageDir, "backup-restore-test")
	if err != nil {
		t.Fatal(err)
	}
	fs = engine.ForUser(73)
	writer, err = fs.BeginWrite(ctx, "recovery/record.bin", storage.WriteOptions{PreserveExisting: true})
	if err != nil {
		t.Fatal(err)
	}
	changed := []byte("post-backup mutation")
	if n, err := writer.WriteAt(changed, 0); err != nil || n != len(changed) {
		t.Fatalf("write post-backup mutation: n=%d err=%v", n, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := engine.Accounts().SetDisabled(ctx, accountID, true); err != nil { t.Fatal(err) }
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	// A damaged archive must be rejected before any live data is replaced.
	corruptDir := t.TempDir()
	corruptArchive := filepath.Join(corruptDir, filepath.Base(archive))
	archiveBytes, err := exec.Command("sudo", "cat", archive).Output()
	if err != nil {
		t.Fatalf("read protected backup archive: %v", err)
	}
	if err := os.WriteFile(corruptArchive, append(archiveBytes, []byte("tamper")...), 0600); err != nil {
		t.Fatal(err)
	}
	checksumBytes, err := exec.Command("sudo", "cat", archive+".sha256").Output()
	if err != nil {
		t.Fatalf("read protected checksum sidecar: %v", err)
	}
	if err := os.WriteFile(corruptArchive+".sha256", checksumBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(restoreScript, corruptArchive); err == nil {
		t.Fatal("restore unexpectedly accepted an archive with an invalid checksum")
	}

	// Privileged restore must not follow a caller-supplied archive or checksum
	// symlink, even when both resolve to an otherwise valid backup.
	archiveAliasDir := t.TempDir()
	archiveAlias := filepath.Join(archiveAliasDir, "backup.tar.gz")
	if err := os.Symlink(archive, archiveAlias); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if err := os.Symlink(archive+".sha256", archiveAlias+".sha256"); err != nil {
		t.Fatal(err)
	}
	if err := run(restoreScript, archiveAlias); err == nil {
		t.Fatal("restore unexpectedly accepted symlinked archive inputs")
	}

	// An archive containing a symlink must be rejected before the live tree
	// can be replaced, even when its checksum is internally consistent.
	unsafeDir := t.TempDir()
	if err := os.Symlink("/etc/passwd", filepath.Join(unsafeDir, "redirect")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	unsafeArchive := filepath.Join(corruptDir, "unsafe-links.tar.gz")
	createUnsafe := exec.Command("tar", "--create", "--gzip", "--file="+unsafeArchive, "--directory="+unsafeDir, ".")
	if output, err := createUnsafe.CombinedOutput(); err != nil {
		t.Fatalf("create unsafe archive: %v\\n%s", err, output)
	}
	if output, err := exec.Command("sha256sum", unsafeArchive).Output(); err != nil {
		t.Fatalf("checksum unsafe archive: %v\\n%s", err, output)
	} else if err := os.WriteFile(unsafeArchive+".sha256", output, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(restoreScript, unsafeArchive); err == nil {
		t.Fatal("restore unexpectedly accepted an archive containing a symlink")
	}

	// If the restore process is terminated immediately after moving the
	// live tree aside, its exit trap must put the original tree back.
	interruptBin := t.TempDir()
	mvWrapper := filepath.Join(interruptBin, "mv")
	mvScript := "#!/bin/sh\n/bin/mv \"$@\"\nstatus=$?\nif [ \"$1\" = \"$V_SFTP_DATA_DIR\" ]; then\n  case \"$2\" in \"$V_SFTP_DATA_DIR\".pre-restore.*) kill -TERM \"$PPID\" ;; esac\nfi\nexit \"$status\"\n"
	if err := os.WriteFile(mvWrapper, []byte(mvScript), 0700); err != nil {
		t.Fatal(err)
	}
	interruptEnv := append([]string(nil), env...)
	interruptEnv = append(interruptEnv, "PATH="+interruptBin+":/usr/sbin:/usr/bin:/sbin:/bin")
	interruptArgs := append([]string{"env"}, interruptEnv...)
	interruptArgs = append(interruptArgs, "bash", restoreScript, archive)
	interruptCmd := exec.Command("sudo", interruptArgs...)
	interruptCmd.Env = append(os.Environ(), interruptEnv...)
	if output, err := interruptCmd.CombinedOutput(); err == nil {
		t.Fatalf("interrupted restore unexpectedly succeeded: %s", output)
	}
	if info, err := os.Stat(dataDir); err != nil || !info.IsDir() {
		t.Fatalf("interrupted restore did not reinstate the original data directory: info=%v err=%v", info, err)
	}
	rollbackDirs, err := filepath.Glob(dataDir + ".pre-restore.*")
	if err != nil {
		t.Fatal(err)
	}
	if len(rollbackDirs) != 0 {
		t.Fatalf("interrupted restore left the original tree stranded at %v", rollbackDirs)
	}
	engine, err = Open(storageDir, "backup-restore-test")
	if err != nil {
		t.Fatalf("original database was not usable after interrupted restore: %v", err)
	}
	accountAfterInterrupt, err := engine.Accounts().GetByUsername(ctx, "backup-user")
	if err != nil || !accountAfterInterrupt.Disabled {
		t.Fatalf("interrupted restore changed the live account state: account=%#v err=%v", accountAfterInterrupt, err)
	}
	interruptReader, err := engine.ForUser(73).Read(ctx, "recovery/record.bin")
	if err != nil {
		t.Fatalf("interrupted restore changed the live filesystem: %v", err)
	}
	interruptPayload := make([]byte, len(changed))
	if n, err := interruptReader.ReadAt(interruptPayload, 0); err != nil || n != len(interruptPayload) || !bytes.Equal(interruptPayload, changed) {
		_ = interruptReader.Close()
		_ = engine.Close()
		t.Fatalf("interrupted restore did not preserve live payload: got=%q n=%d err=%v", interruptPayload, n, err)
	}
	if err := interruptReader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	if err := run(restoreScript, archive); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dataDir, "host_key")); err != nil || !bytes.Equal(got, hostKey) {
		t.Fatalf("restored host key=%q err=%v", got, err)
	}
	engine, err = Open(storageDir, "backup-restore-test")
	if err != nil {
		t.Fatal(err)
	}
	account, err := engine.Accounts().GetByUsername(ctx, "backup-user")
	if err != nil { t.Fatalf("restored account document: %v", err) }
	if account.ID != accountID || account.Disabled { t.Fatalf("account state was not rewound with database backup: %#v", account) }
	reader, err := engine.ForUser(73).Read(ctx, "recovery/record.bin")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(original))
	if n, err := reader.ReadAt(got, 0); err != nil || n != len(got) || !bytes.Equal(got, original) {
		t.Fatalf("restored Couchbase payload=%q n=%d err=%v want=%q", got, n, err, original)
	}
	if err := reader.Close(); err != nil { t.Fatal(err) }
	if err := engine.Close(); err != nil { t.Fatal(err) }

	// Restore the same cold archive into a separate, empty data root. This
	// verifies recovery does not depend on the original host's directory tree.
	freshParent := t.TempDir()
	freshDataDir := filepath.Join(freshParent, "fresh-data")
	freshStorageDir := filepath.Join(freshDataDir, "storage")
	freshFilesystemDir := filepath.Join(freshDataDir, "filesystems")
	for _, dir := range []string{freshDataDir, freshStorageDir, freshFilesystemDir} {
		if err := os.Mkdir(dir, 0700); err != nil { t.Fatal(err) }
	}
	freshEnv := []string{
		"V_SFTP_DATA_DIR=" + freshDataDir,
		"STORAGE_DB_DIR=" + freshStorageDir,
		"STORAGE_DB_NAME=backup-restore-test",
		"FILESYSTEM_STORAGE_DIR=" + freshFilesystemDir,
		"HOST_KEY_PATH=" + filepath.Join(freshDataDir, "host_key"),
	}
	freshArgs := append([]string{"env"}, freshEnv...)
	freshArgs = append(freshArgs, "bash", restoreScript, archive)
	freshRestore := exec.Command("sudo", freshArgs...)
	freshRestore.Env = append(os.Environ(), freshEnv...)
	if output, err := freshRestore.CombinedOutput(); err != nil {
		t.Fatalf("restore into fresh data root: %v\\n%s", err, output)
	}
	if got, err := os.ReadFile(filepath.Join(freshDataDir, "host_key")); err != nil || !bytes.Equal(got, hostKey) {
		t.Fatalf("fresh-root restored host key=%q err=%v", got, err)
	}
	freshEngine, err := Open(freshStorageDir, "backup-restore-test")
	if err != nil { t.Fatalf("open fresh-root restored account store: %v", err) }
	freshFS := freshEngine.ForUser(73)
	freshMetadata, err := freshFS.Stat(ctx, "recovery/record.bin")
	if err != nil { _ = freshEngine.Close(); t.Fatalf("stat fresh-root restored payload: %v", err) }
	if freshMetadata.Size != originalMetadata.Size || freshMetadata.Mode.Perm() != originalMetadata.Mode.Perm() ||
		!freshMetadata.ModTime.Equal(originalMetadata.ModTime) || !freshMetadata.AccessTime.Equal(originalMetadata.AccessTime) {
		_ = freshEngine.Close()
		t.Fatalf("fresh-root restored metadata=%#v, original=%#v", freshMetadata, originalMetadata)
	}
	freshAccount, err := freshEngine.Accounts().GetByUsername(ctx, "backup-user")
	if err != nil || freshAccount.ID != accountID || freshAccount.Disabled {
		_ = freshEngine.Close()
		t.Fatalf("fresh-root restored account=%#v err=%v", freshAccount, err)
	}
	freshReader, err := freshEngine.ForUser(73).Read(ctx, "recovery/record.bin")
	if err != nil { _ = freshEngine.Close(); t.Fatalf("open fresh-root restored filesystem payload: %v", err) }
	freshPayload := make([]byte, len(original))
	n, readErr := freshReader.ReadAt(freshPayload, 0)
	if closeErr := freshReader.Close(); closeErr != nil { t.Fatal(closeErr) }
	if n != len(original) || (readErr != nil && readErr != io.EOF) || !bytes.Equal(freshPayload, original) {
		_ = freshEngine.Close()
		t.Fatalf("fresh-root restored payload=%q n=%d err=%v want=%q", freshPayload, n, readErr, original)
	}
	if err := freshEngine.Close(); err != nil { t.Fatal(err) }
}
