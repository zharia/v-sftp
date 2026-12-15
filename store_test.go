package main

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
)

func TestSplitSQLStatementsPreservesSemicolonsInCommentsAndStrings(t *testing.T) {
	input := "CREATE TABLE one (value TEXT); -- a comment; with punctuation\nINSERT INTO one VALUES('left;right'); /* block; comment */ CREATE TABLE two (value TEXT);"
	want := []string{
		"CREATE TABLE one (value TEXT)",
		" -- a comment; with punctuation\nINSERT INTO one VALUES('left;right')",
		" /* block; comment */ CREATE TABLE two (value TEXT)",
	}
	got := splitSQLStatements(input)
	if !reflect.DeepEqual(got, want) { t.Fatalf("splitSQLStatements = %#v, want %#v", got, want) }
}

func TestListUsersReturnsCredentialFreeSortedInventory(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY,
		display_name TEXT NOT NULL,
		group_name TEXT NOT NULL,
		username TEXT NOT NULL,
		password_hash TEXT,
		public_key TEXT,
		root_path TEXT NOT NULL,
		perms INTEGER NOT NULL,
		disabled BOOLEAN NOT NULL
	)`)
	if err != nil { t.Fatal(err) }
	_, err = db.Exec(`INSERT INTO sftp_users
		(id, display_name, group_name, username, password_hash, public_key, root_path, perms, disabled)
		VALUES
		(2, 'Zed', 'ops', 'zed', 'secret-hash', 'ssh-ed25519 SECRET', '/srv/private/zed', 15, 0),
		(1, 'Ada', 'finance', 'ada', 'another-hash', 'ssh-ed25519 PRIVATE', '/srv/private/ada', 3, 1)`)
	if err != nil { t.Fatal(err) }

	store := &UserStore{db: db, dbType: "sqlite"}
	users, err := store.ListUsers(context.Background())
	if err != nil { t.Fatal(err) }
	if len(users) != 2 { t.Fatalf("got %d users, want 2", len(users)) }
	if users[0].Username != "ada" || users[1].Username != "zed" {
		t.Fatalf("users are not sorted by username: %#v", users)
	}
	if users[0].Perms != 3 || !users[0].Disabled {
		t.Fatalf("unexpected first user projection: %#v", users[0])
	}
	if users[1].Perms != 15 || users[1].Disabled {
		t.Fatalf("unexpected second user projection: %#v", users[1])
	}
}

func TestSetUserDisabledUpdatesOnlyRequestedAccount(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY, username TEXT NOT NULL, disabled BOOLEAN NOT NULL
	)`)
	if err != nil { t.Fatal(err) }
	if _, err := db.Exec(`INSERT INTO sftp_users(id, username, disabled) VALUES (1, 'ada', 0), (2, 'zed', 0)`); err != nil { t.Fatal(err) }
	store := &UserStore{db: db, dbType: "sqlite"}
	if err := store.SetUserDisabled(context.Background(), 2, true); err != nil { t.Fatal(err) }
	var adaDisabled, zedDisabled bool
	if err := db.QueryRow("SELECT disabled FROM sftp_users WHERE id=1").Scan(&adaDisabled); err != nil { t.Fatal(err) }
	if err := db.QueryRow("SELECT disabled FROM sftp_users WHERE id=2").Scan(&zedDisabled); err != nil { t.Fatal(err) }
	if adaDisabled || !zedDisabled { t.Fatalf("unexpected account states: ada=%v zed=%v", adaDisabled, zedDisabled) }
	if err := store.SetUserDisabled(context.Background(), 2, false); err != nil { t.Fatal(err) }
	if err := db.QueryRow("SELECT disabled FROM sftp_users WHERE id=2").Scan(&zedDisabled); err != nil { t.Fatal(err) }
	if zedDisabled { t.Fatal("expected account to be re-enabled") }
	if err := store.SetUserDisabled(context.Background(), 99, true); err != sql.ErrNoRows { t.Fatalf("missing account error = %v, want sql.ErrNoRows", err) }
	if err := store.SetUserDisabled(context.Background(), 0, true); err == nil { t.Fatal("expected invalid user ID to be rejected") }
}

func TestSetUserPermissionsValidatesAndUpdatesOnlySelectedAccount(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY, username TEXT NOT NULL, perms INTEGER NOT NULL
	)`)
	if err != nil { t.Fatal(err) }
	if _, err := db.Exec(`INSERT INTO sftp_users(id, username, perms) VALUES (1, 'ada', 3), (2, 'zed', 1)`); err != nil { t.Fatal(err) }
	store := &UserStore{db: db, dbType: "sqlite"}
	if err := store.SetUserPermissions(context.Background(), 2, uint8(PermRead|PermWrite|PermDelete)); err != nil { t.Fatal(err) }
	var adaPerms, zedPerms int
	if err := db.QueryRow("SELECT perms FROM sftp_users WHERE id=1").Scan(&adaPerms); err != nil { t.Fatal(err) }
	if err := db.QueryRow("SELECT perms FROM sftp_users WHERE id=2").Scan(&zedPerms); err != nil { t.Fatal(err) }
	if adaPerms != 3 || zedPerms != 13 { t.Fatalf("unexpected permission masks: ada=%d zed=%d", adaPerms, zedPerms) }
	if err := store.SetUserPermissions(context.Background(), 2, 16); err == nil { t.Fatal("expected unsupported permission bits to be rejected") }
	if err := store.SetUserPermissions(context.Background(), 0, 1); err == nil { t.Fatal("expected invalid user ID to be rejected") }
	if err := store.SetUserPermissions(context.Background(), 99, 1); err != sql.ErrNoRows { t.Fatalf("missing account error = %v, want sql.ErrNoRows", err) }
}
