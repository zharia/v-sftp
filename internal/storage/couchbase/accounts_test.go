package couchbase

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func testAuthorizedKey(t *testing.T) string {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	publicKey, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil { t.Fatal(err) }
	return string(ssh.MarshalAuthorizedKey(publicKey))
}

func TestAccountStoreCreateLookupListAndMutation(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "account-store-create")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	store := engine.Accounts()
	ctx := context.Background()

	passwordID, err := store.CreatePassword(ctx, "alice", "Alice Example", "staff", "correct horse battery staple", 7)
	if err != nil { t.Fatal(err) }
	keyID, err := store.CreatePublicKey(ctx, "bob", "Bob Example", "ops", testAuthorizedKey(t), 3)
	if err != nil { t.Fatal(err) }
	if passwordID == keyID || passwordID <= 0 || keyID <= 0 { t.Fatalf("account IDs are not unique and positive: %d, %d", passwordID, keyID) }

	alice, err := store.GetByUsername(ctx, "alice")
	if err != nil { t.Fatal(err) }
	if alice.ID != passwordID || alice.Disabled || alice.Perms != 7 || alice.PasswordHash == "" || alice.PublicKey != "" {
		t.Fatalf("unexpected password account: %#v", alice)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(alice.PasswordHash), []byte("correct horse battery staple")); err != nil {
		t.Fatalf("stored password hash does not verify: %v", err)
	}
	bob, err := store.GetByUsername(ctx, "bob")
	if err != nil { t.Fatal(err) }
	if bob.ID != keyID || bob.PublicKey == "" || bob.PasswordHash != "" { t.Fatalf("unexpected public-key account: %#v", bob) }

	if err := store.SetDisabled(ctx, passwordID, true); err != nil { t.Fatal(err) }
	if err := store.SetPermissions(ctx, keyID, 15); err != nil { t.Fatal(err) }
	alice, err = store.GetByUsername(ctx, "alice")
	if err != nil { t.Fatal(err) }
	bob, err = store.GetByUsername(ctx, "bob")
	if err != nil { t.Fatal(err) }
	if !alice.Disabled || bob.Perms != 15 { t.Fatalf("account mutations not persisted: alice=%#v bob=%#v", alice, bob) }

	accounts, err := store.List(ctx)
	if err != nil { t.Fatal(err) }
	if len(accounts) != 2 || accounts[0].Username != "alice" || accounts[1].Username != "bob" {
		t.Fatalf("unexpected account inventory: %#v", accounts)
	}
	count, err := store.Count(ctx)
	if err != nil || count != 2 { t.Fatalf("account count=%d err=%v, want 2", count, err) }
	if _, err := store.GetByUsername(ctx, "missing"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("missing account error=%v, want ErrAccountNotFound", err)
	}
	if err := store.SetDisabled(ctx, 999, true); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("unknown account mutation error=%v, want ErrAccountNotFound", err)
	}
}

func TestAccountStoreImportPreservesIdentityAndIsIdempotent(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "account-store-import")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	store := engine.Accounts()
	created := time.Date(2024, 3, 4, 5, 6, 7, 0, time.FixedZone("legacy", 2*60*60))
	account := Account{
		ID: 42,
		DisplayName: "Legacy User",
		GroupName: "legacy-group",
		Username: "legacy.user",
		PasswordHash: "$2a$10$012345678901234567890u12345678901234567890123456789012",
		PublicKey: testAuthorizedKey(t),
		Perms: 11,
		Disabled: true,
		CreatedAt: created,
	}
	ctx := context.Background()
	if err := store.Import(ctx, account); err != nil { t.Fatal(err) }
	if err := store.Import(ctx, account); err != nil { t.Fatalf("idempotent re-import failed: %v", err) }

	got, err := store.GetByUsername(ctx, account.Username)
	if err != nil { t.Fatal(err) }
	if got.ID != account.ID || got.DisplayName != account.DisplayName || got.GroupName != account.GroupName ||
		got.PasswordHash != account.PasswordHash || got.PublicKey != account.PublicKey || got.Perms != account.Perms ||
		got.Disabled != account.Disabled || !got.CreatedAt.Equal(created) {
		t.Fatalf("imported account differs from source: got=%#v want=%#v", got, account)
	}
	count, err := store.Count(ctx)
	if err != nil || count != 1 { t.Fatalf("account count=%d err=%v, want 1", count, err) }

	conflict := account
	conflict.ID = 43
	if err := store.Import(ctx, conflict); err == nil { t.Fatal("import accepted a username already assigned to another ID") }
	conflict = account
	conflict.DisplayName = "Different"
	if err := store.Import(ctx, conflict); err == nil { t.Fatal("import overwrote an existing account ID with different data") }
}

func TestAccountStoreConcurrentCreatesAllocateUniqueIDs(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "account-store-concurrent")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	store := engine.Accounts()
	ctx := context.Background()
	key := testAuthorizedKey(t)

	const count = 16
	ids := make(chan int, count)
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		go func(i int) {
			id, err := store.CreatePublicKey(ctx, fmt.Sprintf("user-%02d", i), "Concurrent User", "test", key, 3)
			if err != nil { errs <- err; return }
			ids <- id
		}(i)
	}
	seen := make(map[int]struct{}, count)
	for i := 0; i < count; i++ {
		select {
		case err := <-errs:
			t.Fatal(err)
		case id := <-ids:
			if _, exists := seen[id]; exists { t.Fatalf("duplicate account ID %d", id) }
			seen[id] = struct{}{}
		}
	}
	if len(seen) != count { t.Fatalf("allocated %d unique IDs, want %d", len(seen), count) }
	got, err := store.Count(ctx)
	if err != nil || got != count { t.Fatalf("account count=%d err=%v, want %d", got, err, count) }
}

func TestAccountStoreSharesFilesystemDatabaseAndSurvivesRestart(t *testing.T) {
	dir := privateStorageTempDir(t)
	engine, err := Open(dir, "shared-account-database")
	if err != nil { t.Fatal(err) }
	store := engine.Accounts()
	if !engine.fullSync {
		t.Fatal("production account engine must enable Couchbase Lite Full Sync")
	}
	id, err := store.CreatePassword(context.Background(), "persistent", "Persistent User", "staff", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	if err := store.SetDisabled(context.Background(), id, true); err != nil { t.Fatal(err) }
	if err := store.SetPermissions(context.Background(), id, 11); err != nil { t.Fatal(err) }
	if _, exists, err := engine.db.GetJSON(accountDocumentID(id)); err != nil || !exists {
		t.Fatalf("account record is not stored in the filesystem database: exists=%t err=%v", exists, err)
	}
	if err := engine.Close(); err != nil { t.Fatal(err) }

	reopened, err := Open(dir, "shared-account-database")
	if err != nil { t.Fatal(err) }
	defer reopened.Close()
	account, err := reopened.Accounts().GetByUsername(context.Background(), "persistent")
	if err != nil { t.Fatal(err) }
	if account.ID != id || account.Username != "persistent" || !account.Disabled || account.Perms != 11 {
		t.Fatalf("account create/update state did not survive restart: %#v", account)
	}
}

func TestAccountStoreSparseImportedIDsUseIndexedInventory(t *testing.T) {
	engine, err := Open(privateStorageTempDir(t), "account-store-sparse-ids")
	if err != nil { t.Fatal(err) }
	defer engine.Close()
	store := engine.Accounts()
	ctx := context.Background()
	account := Account{
		ID: 1_000_000_000,
		DisplayName: "Sparse ID",
		GroupName: "legacy",
		Username: "sparse-id",
		Perms: 3,
		CreatedAt: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	if err := store.Import(ctx, account); err != nil { t.Fatal(err) }
	count, err := store.Count(ctx)
	if err != nil || count != 1 { t.Fatalf("sparse account count=%d err=%v, want 1", count, err) }
	accounts, err := store.List(ctx)
	if err != nil { t.Fatal(err) }
	if len(accounts) != 1 || accounts[0].ID != account.ID { t.Fatalf("sparse account inventory=%#v", accounts) }

	nextID, err := store.CreatePassword(ctx, "next-account", "Next Account", "staff", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	if nextID != account.ID+1 { t.Fatalf("next account ID=%d, want %d", nextID, account.ID+1) }
	count, err = store.Count(ctx)
	if err != nil || count != 2 { t.Fatalf("account count after create=%d err=%v, want 2", count, err) }
}

func TestAccountStoreRecoversCommittedStateAfterAbruptProcessExit(t *testing.T) {
	const childFlag = "V_SFTP_ACCOUNT_CRASH_CHILD"
	const directoryFlag = "V_SFTP_ACCOUNT_CRASH_DIRECTORY"
	if os.Getenv(childFlag) == "1" {
		directory := os.Getenv(directoryFlag)
		engine, err := Open(directory, "account-crash-recovery")
		if err != nil {
			t.Fatalf("child open: %v", err)
		}
		store := engine.Accounts()
		id, err := store.CreatePassword(context.Background(), "crash-user", "Crash User", "ops", "correct horse battery staple", 7)
		if err != nil {
			t.Fatalf("child create: %v", err)
		}
		if err := store.SetDisabled(context.Background(), id, true); err != nil {
			t.Fatalf("child disable: %v", err)
		}
		// Deliberately bypass Close and all deferred cleanup to model abrupt
		// process termination after a successful Full Sync transaction.
		os.Exit(0)
	}

	directory := privateStorageTempDir(t)
	command := exec.Command(os.Args[0], "-test.run=^TestAccountStoreRecoversCommittedStateAfterAbruptProcessExit$")
	command.Env = append(os.Environ(), childFlag+"=1", directoryFlag+"="+directory)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("crash-recovery child failed: %v\n%s", err, output)
	}

	engine, err := Open(directory, "account-crash-recovery")
	if err != nil {
		t.Fatalf("reopen after abrupt process exit: %v", err)
	}
	defer engine.Close()
	account, err := engine.Accounts().GetByUsername(context.Background(), "crash-user")
	if err != nil {
		t.Fatal(err)
	}
	if account.ID != 1 || !account.Disabled || account.Perms != 7 {
		t.Fatalf("committed account state did not recover after abrupt process exit: %#v", account)
	}
}
