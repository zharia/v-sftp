package main

import (
	"fmt"
	"net/http"
	"sync/atomic"
)

// runtimeMetrics contains low-cardinality process counters. It deliberately
// exposes no usernames, addresses, filenames, account IDs or storage paths.
type runtimeMetrics struct {
	accountStorePath string
	filesystemStorePath string
	storageCapacityErrors atomic.Uint64
	connectionsAccepted atomic.Uint64
	connectionsRejected atomic.Uint64
	connectionsActive atomic.Int64
	authenticationSuccesses atomic.Uint64
	authenticationFailures atomic.Uint64
	sftpReadBytes atomic.Uint64
	sftpWriteBytes atomic.Uint64
	activeWriters atomic.Int64
	writerPublishFailures atomic.Uint64
	writerPublishDurationNS atomic.Uint64
	writerPublishCount atomic.Uint64
	storageErrors atomic.Uint64
	databaseErrors atomic.Uint64
}

func newRuntimeMetrics() *runtimeMetrics { return &runtimeMetrics{} }

func (m *runtimeMetrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead { return }
	fmt.Fprintf(w, "# HELP v_sftp_ssh_connections_accepted_total Accepted SSH TCP connections.\n# TYPE v_sftp_ssh_connections_accepted_total counter\nv_sftp_ssh_connections_accepted_total %d\n", m.connectionsAccepted.Load())
	fmt.Fprintf(w, "# HELP v_sftp_ssh_connections_rejected_total Connections rejected by the concurrent connection limit.\n# TYPE v_sftp_ssh_connections_rejected_total counter\nv_sftp_ssh_connections_rejected_total %d\n", m.connectionsRejected.Load())
	fmt.Fprintf(w, "# HELP v_sftp_ssh_connections_active Current accepted SSH TCP connections.\n# TYPE v_sftp_ssh_connections_active gauge\nv_sftp_ssh_connections_active %d\n", m.connectionsActive.Load())
	fmt.Fprintf(w, "# HELP v_sftp_authentication_successes_total Successful SSH authentications.\n# TYPE v_sftp_authentication_successes_total counter\nv_sftp_authentication_successes_total %d\n", m.authenticationSuccesses.Load())
	fmt.Fprintf(w, "# HELP v_sftp_authentication_failures_total Rejected SSH authentication attempts.\n# TYPE v_sftp_authentication_failures_total counter\nv_sftp_authentication_failures_total %d\n", m.authenticationFailures.Load())
	fmt.Fprintf(w, "# HELP v_sftp_sftp_read_bytes_total Bytes returned by SFTP reads.\n# TYPE v_sftp_sftp_read_bytes_total counter\nv_sftp_sftp_read_bytes_total %d\n", m.sftpReadBytes.Load())
	fmt.Fprintf(w, "# HELP v_sftp_sftp_write_bytes_total Bytes accepted by SFTP staged writers.\n# TYPE v_sftp_sftp_write_bytes_total counter\nv_sftp_sftp_write_bytes_total %d\n", m.sftpWriteBytes.Load())
	fmt.Fprintf(w, "# HELP v_sftp_active_writers Current staged SFTP writers.\n# TYPE v_sftp_active_writers gauge\nv_sftp_active_writers %d\n", m.activeWriters.Load())
	fmt.Fprintf(w, "# HELP v_sftp_writer_publish_failures_total Failed staged writer publications.\n# TYPE v_sftp_writer_publish_failures_total counter\nv_sftp_writer_publish_failures_total %d\n", m.writerPublishFailures.Load())
	fmt.Fprintf(w, "# HELP v_sftp_writer_publish_duration_seconds_total Cumulative duration of staged writer close operations.\n# TYPE v_sftp_writer_publish_duration_seconds_total counter\nv_sftp_writer_publish_duration_seconds_total %.9f\n", float64(m.writerPublishDurationNS.Load())/1e9)
	fmt.Fprintf(w, "# HELP v_sftp_writer_publish_duration_seconds_count Staged writer close operations observed.\n# TYPE v_sftp_writer_publish_duration_seconds_count counter\nv_sftp_writer_publish_duration_seconds_count %d\n", m.writerPublishCount.Load())
	fmt.Fprintf(w, "# HELP v_sftp_storage_errors_total Storage operation errors observed by SFTP handlers.\n# TYPE v_sftp_storage_errors_total counter\nv_sftp_storage_errors_total %d\n", m.storageErrors.Load())
	fmt.Fprintf(w, "# HELP v_sftp_database_errors_total Account database errors observed during authentication.\n# TYPE v_sftp_database_errors_total counter\nv_sftp_database_errors_total %d\n", m.databaseErrors.Load())
	fmt.Fprintln(w, "# HELP v_sftp_storage_capacity_bytes Total bytes on each storage filesystem.")
	fmt.Fprintln(w, "# TYPE v_sftp_storage_capacity_bytes gauge")
	fmt.Fprintln(w, "# HELP v_sftp_storage_available_bytes Available bytes on each storage filesystem.")
	fmt.Fprintln(w, "# TYPE v_sftp_storage_available_bytes gauge")
	fmt.Fprintln(w, "# HELP v_sftp_storage_inodes Total inodes on each storage filesystem.")
	fmt.Fprintln(w, "# TYPE v_sftp_storage_inodes gauge")
	fmt.Fprintln(w, "# HELP v_sftp_storage_available_inodes Available inodes on each storage filesystem.")
	fmt.Fprintln(w, "# TYPE v_sftp_storage_available_inodes gauge")
	if m.accountStorePath != "" {
		if total, available, totalInodes, availableInodes, err := diskCapacity(m.accountStorePath); err != nil {
			m.storageCapacityErrors.Add(1)
		} else {
			fmt.Fprintf(w, "v_sftp_storage_capacity_bytes{store=\"account\"} %d\n", total)
			fmt.Fprintf(w, "v_sftp_storage_available_bytes{store=\"account\"} %d\n", available)
			fmt.Fprintf(w, "v_sftp_storage_inodes{store=\"account\"} %d\n", totalInodes)
			fmt.Fprintf(w, "v_sftp_storage_available_inodes{store=\"account\"} %d\n", availableInodes)
		}
	}
	if m.filesystemStorePath != "" {
		if total, available, totalInodes, availableInodes, err := diskCapacity(m.filesystemStorePath); err != nil {
			m.storageCapacityErrors.Add(1)
		} else {
			fmt.Fprintf(w, "v_sftp_storage_capacity_bytes{store=\"filesystem\"} %d\n", total)
			fmt.Fprintf(w, "v_sftp_storage_available_bytes{store=\"filesystem\"} %d\n", available)
			fmt.Fprintf(w, "v_sftp_storage_inodes{store=\"filesystem\"} %d\n", totalInodes)
			fmt.Fprintf(w, "v_sftp_storage_available_inodes{store=\"filesystem\"} %d\n", availableInodes)
		}
	}
	fmt.Fprintf(w, "# HELP v_sftp_storage_capacity_errors_total Failed storage capacity probes.\n# TYPE v_sftp_storage_capacity_errors_total counter\nv_sftp_storage_capacity_errors_total %d\n", m.storageCapacityErrors.Load())

}
