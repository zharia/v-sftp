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
