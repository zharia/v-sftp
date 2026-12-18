package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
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
	engine, err := couchbasestorage.Open(privateTestStorageDir(t), "auth-test")
	if err != nil { t.Fatal(err) }
	t.Cleanup(func() { if err := engine.Close(); err != nil { t.Errorf("close engine: %v", err) } })
	passwordHash, err := bcrypt.GenerateFromPassword([]byte("correct horse"), bcrypt.DefaultCost)
	if err != nil { t.Fatal(err) }
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	publicKey, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil { t.Fatal(err) }
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil { t.Fatal(err) }
	authorized := string(ssh.MarshalAuthorizedKey(publicKey))
	store := NewUserStore(engine, zap.NewNop().Sugar())
	for _, user := range []User{
		{ID: 1, DisplayName: "Alice", GroupName: "users", Username: "alice", PasswordHash: string(passwordHash), PublicKey: authorized, Perms: 15},
		{ID: 2, DisplayName: "Disabled", GroupName: "users", Username: "disabled", PasswordHash: string(passwordHash), PublicKey: authorized, Perms: 15, Disabled: true},
		{ID: 3, DisplayName: "Key Only", GroupName: "users", Username: "key-only", PublicKey: authorized, Perms: 15},
		{ID: 4, DisplayName: "Malformed", GroupName: "users", Username: "malformed", PublicKey: "not-an-authorized-key", Perms: 15},
	} {
		if err := store.ImportAccount(context.Background(), user); err != nil { t.Fatal(err) }
	}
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


func TestAuthenticationLogsDoNotExposeCredentialMaterial(t *testing.T) {
	store, dummy, _ := newAuthTestStore(t)
	core, observed := observer.New(zap.WarnLevel)
	logger := zap.New(core).Sugar()

	passwordCallback := passwordAuthCallback(store, logger, newAuthAttemptLimiter(10, time.Minute, 64), dummy)
	_, err := passwordCallback(authMeta("username-secret-marker", "192.0.2.90"), []byte("password-secret-marker"))
	if err == nil || err.Error() != "authentication failed" {
		t.Fatalf("unknown-user authentication result = %v, want generic failure", err)
	}
	publicKeyCallback := publicKeyAuthCallback(store, logger, newAuthAttemptLimiter(10, time.Minute, 64))
	_, err = publicKeyCallback(authMeta("malformed", "192.0.2.91"), nil)
	if err == nil || err.Error() != "authentication failed" {
		t.Fatalf("malformed-key authentication result = %v, want generic failure", err)
	}

	for _, entry := range observed.All() {
		for _, secret := range []string{"username-secret-marker", "password-secret-marker", "not-an-authorized-key"} {
			if strings.Contains(entry.Message, secret) {
				t.Fatalf("authentication log exposed credential material %q in %q", secret, entry.Message)
			}
		}
		if strings.Contains(entry.Message, "malformed") {
			t.Fatalf("authentication log exposed username: %q", entry.Message)
		}
	}
}


func TestPermissionChangesAndDisablementApplyToNewSessionSnapshots(t *testing.T) {
	store, dummy, _ := newAuthTestStore(t)
	ctx := context.Background()
	existingUser, err := store.FetchUserByUsername(ctx, "alice")
	if err != nil { t.Fatal(err) }
	existingSession := &SftpHandler{user: existingUser, logger: zap.NewNop().Sugar()}
	if !existingSession.hasPermission(PermWrite) {
		t.Fatal("existing session did not start with the account's write permission")
	}

	if err := store.SetUserPermissions(ctx, existingUser.ID, uint8(PermRead|PermList)); err != nil { t.Fatal(err) }
	if err := store.SetUserDisabled(ctx, existingUser.ID, true); err != nil { t.Fatal(err) }

	// Existing handlers deliberately retain their authentication-time policy
	// snapshot. Immediate revocation requires terminating that SSH session.
	if !existingSession.hasPermission(PermWrite) {
		t.Fatal("existing session permission snapshot changed unexpectedly")
	}

	newUser, err := store.FetchUserByUsername(ctx, "alice")
	if err != nil { t.Fatal(err) }
	if !newUser.Disabled || Permission(newUser.Perms)&PermWrite != 0 {
		t.Fatalf("new session account snapshot = disabled:%t perms:%b", newUser.Disabled, newUser.Perms)
	}
	newSession := &SftpHandler{user: newUser, logger: zap.NewNop().Sugar()}
	if newSession.hasPermission(PermWrite) {
		t.Fatal("new session retained a revoked write permission")
	}
	callback := passwordAuthCallback(store, zap.NewNop().Sugar(), newAuthAttemptLimiter(10, time.Minute, 64), dummy)
	if _, err := callback(authMeta("alice", "192.0.2.92"), []byte("correct horse")); err == nil || err.Error() != "authentication failed" {
		t.Fatalf("new authentication after disablement = %v, want generic rejection", err)
	}
}
