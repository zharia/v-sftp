package main

import (
	"database/sql"
	"fmt"
	"strings"
)

// ensureRevisionedChunkSchema installs the additive structures required for
// immutable payloads and revision-scoped chunk maps. It deliberately does not
// switch reads or writes to these tables: legacy chunks remain authoritative
// until the restartable data migration and every mutation path are complete.
func ensureRevisionedChunkSchema(db *sql.DB, dbType string) error {
	isPostgres := strings.EqualFold(dbType, "postgres")
	payloadType := "BLOB"
	if isPostgres {
		payloadType = "BYTEA"
	}

	statements := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sftp_file_chunk_blobs (
			user_id INTEGER NOT NULL,
			blob_id TEXT NOT NULL,
			content %s NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY(user_id,blob_id)
		)`, payloadType),
		`CREATE TABLE IF NOT EXISTS sftp_file_revisions (
			user_id INTEGER NOT NULL,
			file_id BIGINT NOT NULL,
			revision BIGINT NOT NULL,
			size BIGINT NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY(user_id,file_id,revision)
		)`,
		`CREATE TABLE IF NOT EXISTS sftp_file_revision_chunks (
			user_id INTEGER NOT NULL,
			file_id BIGINT NOT NULL,
			revision BIGINT NOT NULL,
			chunk_index BIGINT NOT NULL,
			blob_id TEXT NOT NULL,
			PRIMARY KEY(user_id,file_id,revision,chunk_index)
		)`,
		`CREATE TABLE IF NOT EXISTS sftp_file_reader_leases (
			user_id INTEGER NOT NULL,
			reader_id TEXT NOT NULL,
			file_id BIGINT NOT NULL,
			revision BIGINT NOT NULL,
			lease_until TIMESTAMP NOT NULL,
			PRIMARY KEY(user_id,reader_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sftp_revision_chunks_blob
			ON sftp_file_revision_chunks(user_id,blob_id)`,
		`CREATE INDEX IF NOT EXISTS idx_sftp_reader_leases_revision
			ON sftp_file_reader_leases(user_id,file_id,revision,lease_until)`,
		`CREATE INDEX IF NOT EXISTS idx_sftp_reader_leases_expiry
			ON sftp_file_reader_leases(lease_until)`,
	}

	if !isPostgres {
		for i := range statements {
			statements[i] = strings.ReplaceAll(statements[i], "file_id BIGINT", "file_id INTEGER")
			statements[i] = strings.ReplaceAll(statements[i], "revision BIGINT", "revision INTEGER")
			statements[i] = strings.ReplaceAll(statements[i], "chunk_index BIGINT", "chunk_index INTEGER")
			statements[i] = strings.ReplaceAll(statements[i], "size BIGINT", "size INTEGER")
			statements[i] = strings.ReplaceAll(statements[i], "TIMESTAMP NOT NULL", "DATETIME NOT NULL")
		}
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return fmt.Errorf("ensure revisioned chunk schema: %w", err)
		}
	}
	return nil
}
