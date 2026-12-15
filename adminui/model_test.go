package adminui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"context"

	"codelabs.co.zm/v-sftp/internal/admin"
)

func TestGetHealth(t *testing.T) {
	tests := []struct {
		name string
		code int
		want string
	}{
		{name: "healthy", code: http.StatusOK, want: "healthy"},
		{name: "not ready", code: http.StatusServiceUnavailable, want: "not ready"},
		{name: "unexpected", code: http.StatusForbidden, want: "HTTP 403"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.code)
			}))
			defer server.Close()
			got := getHealth(server.Client(), server.URL)
			if got != tt.want {
				t.Fatalf("getHealth() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGetHealthUnreachable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := server.URL
	server.Close()
	if got := getHealth(http.DefaultClient, addr); got != "unreachable" {
		t.Fatalf("getHealth() = %q, want unreachable", got)
	}
}

func TestSafeCellRemovesTerminalControlsAndBoundsText(t *testing.T) {
	got := safeCell("alice\x1b[31m\noperator", 12)
	if strings.ContainsRune(got, '\x1b') || strings.ContainsRune(got, '\n') {
		t.Fatalf("safeCell retained terminal control characters: %q", got)
	}
	if len([]rune(got)) > 12 {
		t.Fatalf("safeCell returned %d runes, want at most 12", len([]rune(got)))
	}
}

func TestFilterLogLinesBySeverity(t *testing.T) {
	lines := []string{
		"2026-01-01 INFO server started",
		"2026-01-01 WARN retrying connection",
		"2026-01-01 ERROR failed request",
		"2026-01-01 FATAL server stopped",
	}
	tests := []struct { filter int; want int }{
		{filter: 0, want: 4},
		{filter: 1, want: 2},
		{filter: 2, want: 1},
		{filter: 3, want: 1},
	}
	for _, tt := range tests {
		got := filterLogLines(lines, tt.filter)
		if len(got) != tt.want {
			t.Errorf("filterLogLines(%d) returned %d lines, want %d", tt.filter, len(got), tt.want)
		}
	}
}


func TestMaskedSecretNeverExposesCredential(t *testing.T) {
	secret := "correct horse battery staple"
	got := maskedSecret(secret)
	if got == "" || strings.Contains(got, "correct") || strings.Contains(got, secret) {
		t.Fatalf("masked secret exposes credential: %q", got)
	}
	if got != strings.Repeat("•", 24) {
		t.Fatalf("masked secret = %q, want 24 bullets", got)
	}
}


type passwordCreationService struct {
	calls int
	username, displayName, groupName, password string
	perms uint8
	err error
}

func (s *passwordCreationService) ListUsers(context.Context) ([]admin.UserSummary, error) { return nil, nil }
func (s *passwordCreationService) SetUserDisabled(context.Context, int, bool) error { return nil }
func (s *passwordCreationService) SetUserPermissions(context.Context, int, uint8) error { return nil }
func (s *passwordCreationService) CreatePublicKeyUser(context.Context, string, string, string, string, uint8) (int, error) { return 0, nil }
func (s *passwordCreationService) CreatePasswordUser(_ context.Context, username, displayName, groupName, password string, perms uint8) (int, error) {
	s.calls++
	s.username, s.displayName, s.groupName, s.password, s.perms = username, displayName, groupName, password, perms
	return 42, s.err
}

func TestCreatePasswordUserRequiresMatchingConfirmation(t *testing.T) {
	service := &passwordCreationService{}
	msg := createPasswordUser(service, [5]string{"alice", "Alice", "ops", "correct horse battery staple", "incorrect"} )()
	result, ok := msg.(createUserMsg)
	if !ok || result.err == nil { t.Fatalf("expected password confirmation failure, got %#v", msg) }
	if service.calls != 0 { t.Fatalf("service called %d times for mismatched credentials", service.calls) }
}

func TestCreatePasswordUserPassesConfirmedCredentialToService(t *testing.T) {
	service := &passwordCreationService{}
	password := "correct horse battery staple"
	msg := createPasswordUser(service, [5]string{"alice", "Alice", "ops", password, password})()
	result, ok := msg.(createUserMsg)
	if !ok || result.err != nil { t.Fatalf("createPasswordUser() = %#v", msg) }
	if result.id != 42 || result.method != "password" { t.Fatalf("unexpected creation result: %#v", result) }
	if service.calls != 1 || service.username != "alice" || service.displayName != "Alice" || service.groupName != "ops" || service.password != password || service.perms != 3 {
		t.Fatalf("unexpected service invocation: %#v", service)
	}
}

func TestCreatePasswordUserRejectsInvalidLengthWithoutCallingService(t *testing.T) {
	for _, password := range []string{"short", strings.Repeat("x", 73)} {
		service := &passwordCreationService{}
		msg := createPasswordUser(service, [5]string{"alice", "Alice", "ops", password, password})()
		result := msg.(createUserMsg)
		if result.err == nil { t.Errorf("expected invalid length rejection for %d bytes", len(password)) }
		if service.calls != 0 { t.Errorf("service called for invalid password length") }
	}
}

func TestPasswordCreationFailureDoesNotExposeCredential(t *testing.T) {
	service := &passwordCreationService{err: context.DeadlineExceeded}
	password := "correct horse battery staple"
	msg := createPasswordUser(service, [5]string{"alice", "Alice", "ops", password, password})()
	result := msg.(createUserMsg)
	if result.err == nil { t.Fatal("expected service error") }
	if strings.Contains(result.err.Error(), password) { t.Fatal("error exposes password") }
}

func TestUsersErrorRetainsActionableClientFailure(t *testing.T) {
	// The error is rendered on the Users page, not the default Overview page.
	m := model{page: 1}
	updated, _ := m.Update(usersMsg{err: context.DeadlineExceeded})
	got := updated.(model)
	if got.usersErr != context.DeadlineExceeded.Error() {
		t.Fatalf("usersErr = %q, want underlying client error %q", got.usersErr, context.DeadlineExceeded.Error())
	}
	view := got.View().Content
	if !strings.Contains(view, "Unable to load users: "+context.DeadlineExceeded.Error()) {
		t.Fatalf("TUI view does not expose actionable error: %q", view)
	}
}
