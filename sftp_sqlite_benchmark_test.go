//go:build integration

package main

import (
	"database/sql"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"go.uber.org/zap"

	_ "modernc.org/sqlite"
)

// newSFTPSQLiteBenchmark creates the production database filesystem schema
// and exposes it through the same pkg/sftp request server used by integration
// tests. Database/schema setup and protocol-pair startup are outside timed
// regions; each measured operation is a real SFTP client request.
func newSFTPSQLiteBenchmark(b *testing.B, backend string) (*sftp.Client, *sql.DB) {
	b.Helper()
	var dsn string
	switch backend {
	case "disk":
		dsn = filepath.Join(b.TempDir(), "sftp-benchmark.sqlite")
	case "memory":
		dsn = ":memory:"
	default:
		b.Fatalf("unknown SQLite benchmark backend %q", backend)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		b.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	// Use the application's schema migration path. The minimal user table is
	// required because the production filesystem schema references sftp_users.
	if _, err := db.Exec(`CREATE TABLE sftp_users (id INTEGER PRIMARY KEY)`); err != nil {
		_ = db.Close()
		b.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sftp_users(id) VALUES(7)`); err != nil {
		_ = db.Close()
		b.Fatal(err)
	}
	if err := ensureFilesystemSchema(db, "sqlite"); err != nil {
		_ = db.Close()
		b.Fatal(err)
	}

	fs := &databaseFileSystem{db: db, dbType: "sqlite", userID: 7}
	if err := fs.ensureRoot(); err != nil {
		_ = db.Close()
		b.Fatal(err)
	}

	clientConn, serverConn := net.Pipe()
	handler := &SftpHandler{
		user: &User{ID: 7, Username: "benchmark", Perms: PermRead | PermList | PermWrite | PermDelete},
		logger: zap.NewNop().Sugar(), storageBackend: "database", dbFS: fs,
	}
	server := sftp.NewRequestServer(serverConn, sftp.Handlers{
		FileGet: handler, FilePut: handler, FileCmd: handler, FileList: handler,
	})
	serverDone := make(chan struct{})
	go func() {
		_ = server.Serve()
		_ = server.Close()
		close(serverDone)
	}()
	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		_ = clientConn.Close()
		_ = serverConn.Close()
		_ = db.Close()
		b.Fatal(err)
	}
	b.Cleanup(func() {
		_ = client.Close()
		_ = clientConn.Close()
		select {
		case <-serverDone:
		case <-time.After(5 * time.Second):
			b.Error("SFTP benchmark server did not stop")
		}
		_ = db.Close()
	})
	return client, db
}

func benchmarkSFTPUpload(b *testing.B, backend string, size int) {
	client, _ := newSFTPSQLiteBenchmark(b, backend)
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}
	b.SetBytes(int64(size))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		file, err := client.Create("upload.bin")
		if err != nil {
			b.Fatal(err)
		}
		if n, err := file.Write(payload); err != nil || n != len(payload) {
			b.Fatalf("SFTP upload wrote %d/%d bytes: %v", n, len(payload), err)
		}
		if err := file.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func benchmarkSFTPDownload(b *testing.B, backend string, size int) {
	client, _ := newSFTPSQLiteBenchmark(b, backend)
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte(i*31 + 7)
	}
	file, err := client.Create("download.bin")
	if err != nil {
		b.Fatal(err)
	}
	if n, err := file.Write(payload); err != nil || n != len(payload) {
		b.Fatalf("fixture upload wrote %d/%d bytes: %v", n, len(payload), err)
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(size))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		remote, err := client.Open("download.bin")
		if err != nil {
			b.Fatal(err)
		}
		n, err := io.Copy(io.Discard, remote)
		if err != nil {
			b.Fatal(err)
		}
		if n != int64(size) {
			b.Fatalf("SFTP download returned %d bytes, want %d", n, size)
		}
		if err := remote.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSFTPDatabaseUpload(b *testing.B) {
	for _, backend := range []string{"disk", "memory"} {
		for _, size := range []int{4 * 1024, 32 * 1024, 256 * 1024, 1024 * 1024, 2 * 1024 * 1024, 4 * 1024 * 1024} {
			b.Run(fmt.Sprintf("%s/%dKiB", backend, size/1024), func(b *testing.B) {
				benchmarkSFTPUpload(b, backend, size)
			})
		}
	}
}

func BenchmarkSFTPDatabaseDownload(b *testing.B) {
	for _, backend := range []string{"disk", "memory"} {
		for _, size := range []int{4 * 1024, 32 * 1024, 256 * 1024, 1024 * 1024, 2 * 1024 * 1024, 4 * 1024 * 1024} {
			b.Run(fmt.Sprintf("%s/%dKiB", backend, size/1024), func(b *testing.B) {
				benchmarkSFTPDownload(b, backend, size)
			})
		}
	}
}

func BenchmarkSFTPDatabaseMetadata(b *testing.B) {
	for _, backend := range []string{"disk", "memory"} {
		b.Run(backend, func(b *testing.B) { benchmarkSFTPDatabaseMetadata(b, backend) })
	}
}

func benchmarkSFTPDatabaseMetadata(b *testing.B, backend string) {
	client, _ := newSFTPSQLiteBenchmark(b, backend)
	if err := client.Mkdir("metadata"); err != nil {
		b.Fatal(err)
	}
	file, err := client.Create("metadata/item.bin")
	if err != nil {
		b.Fatal(err)
	}
	if _, err := file.Write([]byte("benchmark")); err != nil {
		b.Fatal(err)
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}

	b.Run("stat", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := client.Stat("metadata/item.bin"); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("list", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			entries, err := client.ReadDir("metadata")
			if err != nil {
				b.Fatal(err)
			}
			if len(entries) != 1 {
				b.Fatalf("directory listing returned %d entries, want 1", len(entries))
			}
		}
	})
}
