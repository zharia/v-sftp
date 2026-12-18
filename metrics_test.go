package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRuntimeMetricsExposeLowCardinalityPrometheusCounters(t *testing.T) {
	metrics := newRuntimeMetrics()
	metrics.accountStorePath = t.TempDir()
	metrics.filesystemStorePath = t.TempDir()
	metrics.connectionsAccepted.Store(7)
	metrics.connectionsRejected.Store(2)
	metrics.connectionsActive.Store(3)
	metrics.authenticationSuccesses.Store(4)
	metrics.authenticationFailures.Store(5)
	metrics.sftpReadBytes.Store(1024)
	metrics.sftpWriteBytes.Store(2048)
	metrics.activeWriters.Store(1)
	metrics.writerPublishFailures.Store(1)
	metrics.writerPublishDurationNS.Store(250_000_000)
	metrics.writerPublishCount.Store(2)
	metrics.storageErrors.Store(6)
	metrics.databaseErrors.Store(3)

	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	response := httptest.NewRecorder()
	metrics.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("metrics status = %d, want 200", response.Code)
	}
	if got := response.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain; version=0.0.4") {
		t.Fatalf("metrics content type = %q", got)
	}
	body := response.Body.String()
	for _, expected := range []string{
		"v_sftp_ssh_connections_accepted_total 7",
		"v_sftp_ssh_connections_rejected_total 2",
		"v_sftp_ssh_connections_active 3",
		"v_sftp_authentication_successes_total 4",
		"v_sftp_authentication_failures_total 5",
		"v_sftp_sftp_read_bytes_total 1024",
		"v_sftp_sftp_write_bytes_total 2048",
		"v_sftp_active_writers 1",
		"v_sftp_writer_publish_failures_total 1",
		"v_sftp_writer_publish_duration_seconds_total 0.250000000",
		"v_sftp_writer_publish_duration_seconds_count 2",
		"v_sftp_storage_errors_total 6",
		"v_sftp_database_errors_total 3",
		"v_sftp_storage_capacity_bytes{store=\"account\"}",
		"v_sftp_storage_available_bytes{store=\"account\"}",
		"v_sftp_storage_inodes{store=\"filesystem\"}",
		"v_sftp_storage_available_inodes{store=\"filesystem\"}",
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("metrics exposition missing %q", expected)
		}
	}
	for _, forbidden := range []string{"username", "remote_addr", "filename", "account_id", "/var/lib"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("metrics exposition leaked high-cardinality or sensitive field %q", forbidden)
		}
	}
}

func TestRuntimeMetricsRejectUnsupportedMethods(t *testing.T) {
	response := httptest.NewRecorder()
	newRuntimeMetrics().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics status = %d, want 405", response.Code)
	}
	if response.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("Allow header = %q", response.Header().Get("Allow"))
	}
}

func TestHealthHandlerExposesMetricsOnlyWhenConfigured(t *testing.T) {
	_, handler := newHealthHandler(nil, newRuntimeMetrics())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200", response.Code)
	}

	_, handler = newHealthHandler(nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("unconfigured /metrics status = %d, want 404", response.Code)
	}
}
