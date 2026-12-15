package adminui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
