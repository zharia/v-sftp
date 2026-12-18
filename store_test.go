package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

func openTestUserStore(t *testing.T) (*couchbasestorage.Engine, *UserStore) {
	t.Helper()
	engine, err := couchbasestorage.Open(privateTestStorageDir(t), "user-store-test")
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { if err := engine.Close(); err != nil { t.Errorf("close engine: %v", err) } })
	return engine, NewUserStore(engine, nil)
}

func testAuthorizedPublicKey(t *testing.T) string {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	publicKey, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil { t.Fatal(err) }
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(publicKey)))
}

func TestListUsersReturnsCredentialFreeSortedInventory(t *testing.T) {
	_, store := openTestUserStore(t)
	ctx := context.Background()
	if _, err := store.CreatePasswordUser(ctx, "zed", "Zed", "ops", "correct horse battery staple", 15); err != nil { t.Fatal(err) }
	if _, err := store.CreatePublicKeyUser(ctx, "ada", "Ada", "finance", testAuthorizedPublicKey(t), 3); err != nil { t.Fatal(err) }

	users, err := store.ListUsers(ctx)
	if err != nil { t.Fatal(err) }
	if len(users) != 2 { t.Fatalf("got %d users, want 2", len(users)) }
	if users[0].Username != "ada" || users[1].Username != "zed" {
		t.Fatalf("users are not sorted by username: %#v", users)
	}
	if users[0].Perms != 3 || users[0].Disabled || users[1].Perms != 15 || users[1].Disabled {
		t.Fatalf("unexpected account projections: %#v", users)
	}
	if users[0].AuthMethod != "public key" || users[1].AuthMethod != "password" {
		t.Fatalf("unexpected authentication methods: ada=%q zed=%q", users[0].AuthMethod, users[1].AuthMethod)
	}
	for _, user := range users {
		if user.CreatedAt == "" { t.Fatalf("creation timestamp missing: %#v", user) }
		encoded, err := json.Marshal(user)
		if err != nil { t.Fatal(err) }
		if strings.Contains(string(encoded), "ssh-ed25519") || strings.Contains(string(encoded), "$2a$") || strings.Contains(string(encoded), "correct horse battery staple") {
			t.Fatalf("credential material leaked in user projection: %s", encoded)
		}
	}
}

func TestSetUserDisabledAndPermissionsUpdateOnlySelectedAccount(t *testing.T) {
	_, store := openTestUserStore(t)
	ctx := context.Background()
	adaID, err := store.CreatePublicKeyUser(ctx, "ada", "Ada", "finance", testAuthorizedPublicKey(t), 3)
	if err != nil { t.Fatal(err) }
	zedID, err := store.CreatePasswordUser(ctx, "zed", "Zed", "ops", "correct horse battery staple", 1)
	if err != nil { t.Fatal(err) }

	if err := store.SetUserDisabled(ctx, zedID, true); err != nil { t.Fatal(err) }
	if err := store.SetUserPermissions(ctx, zedID, uint8(PermRead|PermWrite|PermDelete)); err != nil { t.Fatal(err) }
	ada, err := store.FetchUserByUsername(ctx, "ada")
	if err != nil { t.Fatal(err) }
	zed, err := store.FetchUserByUsername(ctx, "zed")
	if err != nil { t.Fatal(err) }
	if ada.ID != adaID || ada.Disabled || ada.Perms != 3 { t.Fatalf("unselected account changed: %#v", ada) }
	if zed.ID != zedID || !zed.Disabled || zed.Perms != 13 { t.Fatalf("selected account update missing: %#v", zed) }

	if err := store.SetUserDisabled(ctx, zedID, false); err != nil { t.Fatal(err) }
	zed, err = store.FetchUserByUsername(ctx, "zed")
	if err != nil { t.Fatal(err) }
	if zed.Disabled { t.Fatal("expected account to be re-enabled") }
	if err := store.SetUserPermissions(ctx, zedID, 16); err == nil { t.Fatal("unsupported permission bits were accepted") }
	if err := store.SetUserDisabled(ctx, 99, true); !errors.Is(err, couchbasestorage.ErrAccountNotFound) {
		t.Fatalf("missing account error=%v, want ErrAccountNotFound", err)
	}
	if err := store.SetUserPermissions(ctx, 0, 1); err == nil { t.Fatal("invalid account ID was accepted") }
}

func TestAccountCreationValidatesCredentialsAndUsername(t *testing.T) {
	_, store := openTestUserStore(t)
	ctx := context.Background()
	key := testAuthorizedPublicKey(t)
	if _, err := store.CreatePublicKeyUser(ctx, "alice", "Alice", "staff", key, 3); err != nil { t.Fatal(err) }
	if _, err := store.CreatePasswordUser(ctx, "bob", "Bob", "staff", "correct horse battery staple", 3); err != nil { t.Fatal(err) }
	if _, err := store.CreatePublicKeyUser(ctx, "alice", "Duplicate", "staff", key, 3); !errors.Is(err, couchbasestorage.ErrAccountAlreadyExists) {
		t.Fatalf("duplicate username error=%v, want ErrAccountAlreadyExists", err)
	}
	for _, test := range []struct { username, key string; perms uint8 }{
		{"../escape", key, 3}, {"bad-key", "not-an-ssh-key", 3}, {"bad-perms", key, 16}, {"zero-perms", key, 0},
	} {
		if _, err := store.CreatePublicKeyUser(ctx, test.username, "Name", "group", test.key, test.perms); err == nil {
			t.Errorf("invalid public-key account accepted: %#v", test)
		}
	}
	for _, test := range []struct { username, password string; perms uint8 }{
		{"../escape", "correct horse battery staple", 3},
		{"bad-short", "short", 3},
		{"bad-long", strings.Repeat("x", 73), 3},
		{"bad-perms", "correct horse battery staple", 16},
		{"zero-perms", "correct horse battery staple", 0},
	} {
		if _, err := store.CreatePasswordUser(ctx, test.username, "Name", "group", test.password, test.perms); err == nil {
			t.Errorf("invalid password account accepted: %#v", test)
		}
	}
}
