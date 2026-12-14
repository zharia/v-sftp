package adminui

import (
	"net/http"
	"net/http/httptest"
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
