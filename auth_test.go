package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"context"
	"database/sql"
	"fmt"
	"net"
	"testing"
	"time"

	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"

	_ "modernc.org/sqlite"
)

type testConnMetadata struct { username string; remote net.Addr }
func (c testConnMetadata) User() string { return c.username }
func (testConnMetadata) SessionID() []byte { return []byte("test-session") }
func (testConnMetadata) ClientVersion() []byte { return []byte("SSH-2.0-test-client") }
func (testConnMetadata) ServerVersion() []byte { return []byte("SSH-2.0-v-sftp-test") }
func (c testConnMetadata) RemoteAddr() net.Addr { return c.remote }
func (testConnMetadata) LocalAddr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127,0,0,1), Port: 22} }

func newAuthTestStore(t *testing.T) (*UserStore, []byte, ssh.Signer) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil { t.Fatal(err) }
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE sftp_users (id INTEGER PRIMARY KEY, display_name TEXT, group_name TEXT, username TEXT UNIQUE, password_hash TEXT, public_key TEXT, root_path TEXT, perms INTEGER, disabled BOOLEAN)`)
	if err != nil { t.Fatal(err) }
	passwordHash, err := bcrypt.GenerateFromPassword([]byte("correct horse"), bcrypt.DefaultCost)
	if err != nil { t.Fatal(err) }
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	publicKey, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil { t.Fatal(err) }
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil { t.Fatal(err) }
	authorized := string(ssh.MarshalAuthorizedKey(publicKey))
	_, err = db.Exec(`INSERT INTO sftp_users(id,display_name,group_name,username,password_hash,public_key,root_path,perms,disabled) VALUES
		(1,'Alice','users','alice',?,?, '/srv/alice',15,FALSE),
		(2,'Disabled','users','disabled',?,?, '/srv/disabled',15,TRUE),
		(3,'Key Only','users','key-only',NULL,?, '/srv/key-only',15,FALSE),
		(4,'Malformed','users','malformed',NULL,'not-an-authorized-key','/srv/malformed',15,FALSE)`,
		string(passwordHash), authorized, string(passwordHash), authorized, authorized)
	if err != nil { t.Fatal(err) }
	store := &UserStore{dbType: "sqlite", db: db, logger: zap.NewNop().Sugar()}
	dummy, err := bcrypt.GenerateFromPassword([]byte("invalid-auth-placeholder"), bcrypt.DefaultCost)
	if err != nil { t.Fatal(err) }
	return store, dummy, signer
}

func authMeta(username, ip string) testConnMetadata {
	return testConnMetadata{username: username, remote: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}}
}

func TestPasswordAuthCallbackAcceptsOnlyEnabledMatchingCredentials(t *testing.T) {
	store, dummy, _ := newAuthTestStore(t)
	valid := passwordAuthCallback(store, zap.NewNop().Sugar(), newAuthAttemptLimiter(10, time.Minute, 64), dummy)
	permissions, err := valid(authMeta("alice", "192.0.2.1"), []byte("correct horse"))
	if err != nil { t.Fatalf("valid password rejected: %v", err) }
	if permissions.Extensions["username"] != "alice" { t.Fatalf("authenticated username = %q", permissions.Extensions["username"]) }

	for i, username := range []string{"alice", "missing", "disabled", "key-only"} {
		callback := passwordAuthCallback(store, zap.NewNop().Sugar(), newAuthAttemptLimiter(10, time.Minute, 64), dummy)
		_, err := callback(authMeta(username, fmt.Sprintf("198.51.100.%d", i+1)), []byte("wrong password"))
		if err == nil || err.Error() != "authentication failed" { t.Errorf("%s failure = %v, want generic authentication failure", username, err) }
	}
}

func TestPublicKeyAuthCallbackAcceptsOnlyConfiguredEnabledKey(t *testing.T) {
	store, _, signer := newAuthTestStore(t)
	callback := publicKeyAuthCallback(store, zap.NewNop().Sugar(), newAuthAttemptLimiter(10, time.Minute, 64))
	permissions, err := callback(authMeta("alice", "192.0.2.20"), signer.PublicKey())
	if err != nil { t.Fatalf("valid public key rejected: %v", err) }
	if permissions.Extensions["username"] != "alice" { t.Fatalf("authenticated username = %q", permissions.Extensions["username"]) }

	_, otherPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	otherKey, err := ssh.NewPublicKey(otherPrivate.Public())
	if err != nil { t.Fatal(err) }
	for i, username := range []string{"alice", "missing", "disabled", "malformed"} {
		key := otherKey
		cb := publicKeyAuthCallback(store, zap.NewNop().Sugar(), newAuthAttemptLimiter(10, time.Minute, 64))
		_, err := cb(authMeta(username, fmt.Sprintf("203.0.113.%d", i+1)), key)
		if err == nil || err.Error() != "authentication failed" { t.Errorf("%s failure = %v, want generic authentication failure", username, err) }
	}
}

var _ ssh.ConnMetadata = testConnMetadata{}


func TestPasswordProvisioningAuthenticatesThroughSSHCallback(t *testing.T) {
	store, dummy, _ := newAuthTestStore(t)
	store.storageBackend = "database"
	const password = "correct horse battery staple"
	id, err := store.CreatePasswordUser(context.Background(), "provisioned", "Provisioned User", "users", password, 3)
	if err != nil { t.Fatalf("provision password account: %v", err) }
	if id <= 0 { t.Fatalf("provisioned account ID = %d", id) }

	callback := passwordAuthCallback(store, zap.NewNop().Sugar(), newAuthAttemptLimiter(10, time.Minute, 64), dummy)
	permissions, err := callback(authMeta("provisioned", "192.0.2.77"), []byte(password))
	if err != nil { t.Fatalf("newly provisioned password account failed SSH authentication: %v", err) }
	if permissions.Extensions["username"] != "provisioned" {
		t.Fatalf("authenticated username = %q, want provisioned", permissions.Extensions["username"])
	}

	_, err = callback(authMeta("provisioned", "192.0.2.78"), []byte("incorrect password"))
	if err == nil || err.Error() != "authentication failed" {
		t.Fatalf("incorrect password result = %v, want generic authentication failure", err)
	}
}
