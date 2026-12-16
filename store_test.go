package main

import (
	"context"
	"encoding/json"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"database/sql"
	"reflect"
	"testing"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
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

func TestSQLiteDSNWithOptions(t *testing.T) {
	tests := []struct {
		name        string
		dsn         string
		journalMode string
		want        string
		wantErr     bool
	}{
		{name: "plain path default journal", dsn: "/tmp/sftp.db", want: "/tmp/sftp.db?_pragma=busy_timeout(10000)"},
		{name: "existing query default journal", dsn: "file:/tmp/sftp.db?mode=rwc", want: "file:/tmp/sftp.db?mode=rwc&_pragma=busy_timeout(10000)"},
		{name: "WAL journal", dsn: "/tmp/sftp.db", journalMode: "WAL", want: "/tmp/sftp.db?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)"},
		{name: "case insensitive WAL", dsn: "/tmp/sftp.db", journalMode: "wal", want: "/tmp/sftp.db?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)"},
		{name: "DELETE journal default", dsn: "/tmp/sftp.db", journalMode: "DELETE", want: "/tmp/sftp.db?_pragma=busy_timeout(10000)"},
		{name: "reject unsupported journal", dsn: "/tmp/sftp.db", journalMode: "OFF", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := sqliteDSNWithOptions(test.dsn, test.journalMode)
			if (err != nil) != test.wantErr {
				t.Fatalf("sqliteDSNWithOptions error = %v, wantErr %v", err, test.wantErr)
			}
			if err == nil && got != test.want {
				t.Fatalf("sqliteDSNWithOptions(%q, %q) = %q, want %q", test.dsn, test.journalMode, got, test.want)
			}
		})
	}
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
		disabled BOOLEAN NOT NULL,
		created_at DATETIME NOT NULL
	)`)
	if err != nil { t.Fatal(err) }
	_, err = db.Exec(`INSERT INTO sftp_users
		(id, display_name, group_name, username, password_hash, public_key, root_path, perms, disabled, created_at)
		VALUES
		(2, 'Zed', 'ops', 'zed', 'secret-hash', 'ssh-ed25519 SECRET', '/srv/private/zed', 15, 0, '2026-12-15 12:00:00'),
		(1, 'Ada', 'finance', 'ada', 'another-hash', NULL, '/srv/private/ada', 3, 1, '2026-12-14 09:30:00')`)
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
	if users[0].AuthMethod != "password" || users[1].AuthMethod != "password + public key" {
		t.Fatalf("unexpected authentication methods: ada=%q zed=%q", users[0].AuthMethod, users[1].AuthMethod)
	}
	if users[0].CreatedAt == "" || users[1].CreatedAt == "" {
		t.Fatalf("creation timestamps were not projected: %#v", users)
	}
	for _, user := range users {
		encoded, err := json.Marshal(user)
		if err != nil { t.Fatal(err) }
		if strings.Contains(string(encoded), "secret-hash") || strings.Contains(string(encoded), "ssh-ed25519 SECRET") || strings.Contains(string(encoded), "/srv/private/") {
			t.Fatalf("credential or host path leaked in user projection: %s", encoded)
		}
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

func testAuthorizedPublicKey(t *testing.T) string {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil { t.Fatal(err) }
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
}

func TestCreatePublicKeyUserDatabaseBackend(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		display_name TEXT NOT NULL, group_name TEXT NOT NULL, username TEXT UNIQUE NOT NULL,
		password_hash TEXT, public_key TEXT, root_path TEXT NOT NULL, perms INTEGER NOT NULL,
		disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil { t.Fatal(err) }
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "database"}
	id, err := store.CreatePublicKeyUser(context.Background(), "alice", "Alice Example", "operators", testAuthorizedPublicKey(t), 3)
	if err != nil { t.Fatal(err) }
	var username, rootPath, publicKey string
	var passwordHash sql.NullString
	var perms int
	var disabled bool
	if err := db.QueryRow("SELECT username,root_path,public_key,password_hash,perms,disabled FROM sftp_users WHERE id=?", id).Scan(&username,&rootPath,&publicKey,&passwordHash,&perms,&disabled); err != nil { t.Fatal(err) }
	if username != "alice" || rootPath != "database://alice" || publicKey == "" || passwordHash.Valid || perms != 3 || disabled {
		t.Fatalf("unexpected provisioned account: username=%q root=%q key=%t password=%t perms=%d disabled=%t", username,rootPath,publicKey!="",passwordHash.Valid,perms,disabled)
	}
	for _, tc := range []struct { username string; key string; perms uint8 }{
		{"../escape", testAuthorizedPublicKey(t), 3},
		{"bad-key", "not-an-ssh-key", 3},
		{"bad-perms", testAuthorizedPublicKey(t), 16},
		{"zero-perms", testAuthorizedPublicKey(t), 0},
	} {
		if _, err := store.CreatePublicKeyUser(context.Background(), tc.username, "Name", "group", tc.key, tc.perms); err == nil {
			t.Errorf("expected invalid account input to fail: %#v", tc)
		}
	}
}

func TestCreatePublicKeyUserProvisionsConfinedFilesystemRoot(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		display_name TEXT NOT NULL, group_name TEXT NOT NULL, username TEXT UNIQUE NOT NULL,
		password_hash TEXT, public_key TEXT, root_path TEXT NOT NULL, perms INTEGER NOT NULL,
		disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil { t.Fatal(err) }
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "filesystem"}
	_, err = store.CreatePublicKeyUser(context.Background(), "alice", "Alice", "ops", testAuthorizedPublicKey(t), 3)
	if err != nil { t.Fatal(err) }
	info, err := os.Stat(filepath.Join(base, "alice"))
	if err != nil { t.Fatal(err) }
	if !info.IsDir() { t.Fatal("provisioned root is not a directory") }
	if info.Mode().Perm() != 0750 { t.Fatalf("root mode = %o, want 750", info.Mode().Perm()) }
	_, err = store.CreatePublicKeyUser(context.Background(), "alice", "Alice", "ops", testAuthorizedPublicKey(t), 3)
	if err == nil { t.Fatal("expected duplicate account/root provisioning to fail") }
}

func TestCreatePasswordUserStoresOnlyBcryptHash(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		display_name TEXT NOT NULL, group_name TEXT NOT NULL, username TEXT UNIQUE NOT NULL,
		password_hash TEXT, public_key TEXT, root_path TEXT NOT NULL, perms INTEGER NOT NULL,
		disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil { t.Fatal(err) }
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "database"}
	const password = "correct horse battery staple"
	id, err := store.CreatePasswordUser(context.Background(), "alice", "Alice Example", "operators", password, 3)
	if err != nil { t.Fatal(err) }
	var hash, rootPath string
	var publicKey sql.NullString
	var perms int
	var disabled bool
	if err := db.QueryRow("SELECT password_hash,public_key,root_path,perms,disabled FROM sftp_users WHERE id=?", id).Scan(&hash,&publicKey,&rootPath,&perms,&disabled); err != nil { t.Fatal(err) }
	if hash == password || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		t.Fatal("stored credential is not a valid bcrypt hash of the supplied password")
	}
	if publicKey.Valid || rootPath != "database://alice" || perms != 3 || disabled {
		t.Fatalf("unexpected account fields: public_key=%t root=%q perms=%d disabled=%t",publicKey.Valid,rootPath,perms,disabled)
	}
	for _, tc := range []struct { username, password string; perms uint8 }{
		{"../escape", password, 3}, {"bad-short", "short", 3}, {"bad-long", strings.Repeat("x",73), 3},
		{"bad-perms", password, 16}, {"zero-perms", password, 0},
	} {
		if _, err := store.CreatePasswordUser(context.Background(), tc.username, "Name", "group", tc.password, tc.perms); err == nil {
			t.Errorf("expected invalid password account input to fail: username=%q",tc.username)
		}
	}
}


func TestCreatePasswordUserDatabaseBackend(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		display_name TEXT NOT NULL, group_name TEXT NOT NULL, username TEXT UNIQUE NOT NULL,
		password_hash TEXT, public_key TEXT, root_path TEXT NOT NULL, perms INTEGER NOT NULL,
		disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil { t.Fatal(err) }
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "database"}
	password := "correct horse battery staple"
	id, err := store.CreatePasswordUser(context.Background(), "alice", "Alice Example", "operators", password, 3)
	if err != nil { t.Fatal(err) }
	var username, rootPath string
	var passwordHash sql.NullString
	var publicKey sql.NullString
	var perms int
	var disabled bool
	if err := db.QueryRow("SELECT username,root_path,password_hash,public_key,perms,disabled FROM sftp_users WHERE id=?", id).Scan(&username,&rootPath,&passwordHash,&publicKey,&perms,&disabled); err != nil { t.Fatal(err) }
	if username != "alice" || rootPath != "database://alice" || !passwordHash.Valid || publicKey.Valid || perms != 3 || disabled {
		t.Fatalf("unexpected password account fields: username=%q root=%q hash=%t key=%t perms=%d disabled=%t", username,rootPath,passwordHash.Valid,publicKey.Valid,perms,disabled)
	}
	if string(passwordHash.String) == password { t.Fatal("plaintext password was persisted") }
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash.String), []byte(password)); err != nil { t.Fatalf("stored bcrypt hash does not verify: %v", err) }
	for _, tc := range []struct { username, password string; perms uint8 }{
		{"../escape", "correct horse battery staple", 3},
		{"bad-short", "short", 3},
		{"bad-long", strings.Repeat("x", 73), 3},
		{"bad-perms", "correct horse battery staple", 16},
		{"zero-perms", "correct horse battery staple", 0},
	} {
		if _, err := store.CreatePasswordUser(context.Background(), tc.username, "Name", "group", tc.password, tc.perms); err == nil {
			t.Errorf("expected invalid account input to fail: %#v", tc)
		}
	}
}

func TestCreatePasswordUserProvisionsConfinedFilesystemRoot(t *testing.T) {
	base := t.TempDir()
	t.Setenv("BASE_FS_ROOT", base)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE sftp_users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		display_name TEXT NOT NULL, group_name TEXT NOT NULL, username TEXT UNIQUE NOT NULL,
		password_hash TEXT, public_key TEXT, root_path TEXT NOT NULL, perms INTEGER NOT NULL,
		disabled BOOLEAN NOT NULL DEFAULT FALSE
	)`)
	if err != nil { t.Fatal(err) }
	store := &UserStore{db: db, dbType: "sqlite", storageBackend: "filesystem"}
	_, err = store.CreatePasswordUser(context.Background(), "alice", "Alice", "ops", "correct horse battery staple", 3)
	if err != nil { t.Fatal(err) }
	info, err := os.Stat(filepath.Join(base, "alice"))
	if err != nil { t.Fatal(err) }
	if !info.IsDir() || info.Mode().Perm() != 0750 { t.Fatalf("unexpected account root: dir=%t mode=%o", info.IsDir(), info.Mode().Perm()) }
}


func TestEnsureRevisionedChunkSchemaIsIdempotent(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	defer db.Close()

	if err := ensureRevisionedChunkSchema(db, "sqlite"); err != nil {
		t.Fatalf("first schema installation: %v", err)
	}
	if err := ensureRevisionedChunkSchema(db, "sqlite"); err != nil {
		t.Fatalf("second schema installation: %v", err)
	}

	for _, table := range []string{
		"sftp_file_chunk_blobs",
		"sftp_file_revisions",
		"sftp_file_revision_chunks",
		"sftp_file_reader_leases",
	} {
		var name string
		if err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name); err != nil {
			t.Errorf("table %q missing after schema installation: %v", table, err)
		}
	}
	for _, index := range []string{
		"idx_sftp_revision_chunks_blob",
		"idx_sftp_reader_leases_revision",
		"idx_sftp_reader_leases_expiry",
	} {
		var name string
		if err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name=?", index).Scan(&name); err != nil {
			t.Errorf("index %q missing after schema installation: %v", index, err)
		}
	}
}
