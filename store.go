package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"

	"codelabs.co.zm/v-sftp/internal/admin"
	"codelabs.co.zm/v-sftp/internal/admincontrol"
)

//go:embed sqlite_ddl.sql postgres_ddl.sql
var schemaFiles embed.FS

type Permission uint8

const (
	PermRead   Permission = 1 << 0 //1
	PermList   Permission = 1 << 1 //2
	PermWrite  Permission = 1 << 2 //4
	PermDelete Permission = 1 << 3 //8
)

type User struct {
	ID           int
	DisplayName  string
	GroupName    string
	Username     string
	PasswordHash sql.NullString // bcrypt hash
	PublicKey    sql.NullString
	RootPath     string
	Perms        Permission
	Disabled     bool
}

type UserStore struct {
	dbType string
	storageBackend string
	db     *sql.DB
	logger *zap.SugaredLogger
}

func NewUserStore(dsn string) *UserStore {
	dbType := getEnvOrDefault("DB_TYPE", "sqlite")
	db, err := sql.Open(dbType, dsn)
	if err != nil {
		panic(err)
	}
	logger, err := initLogger()
	if err != nil {
		log.Fatalf("Failed to initialize logger: %v", err)
	}

	// Ensure DB schema exists; if sftp_users table missing, apply ddl.sql
	if err := applyDDLIfNeeded(dbType,db, logger); err != nil {
		logger.Fatalf("Failed to apply DDL: %v", err)
	}

	if err := ensureFilesystemSchema(db, dbType); err != nil { logger.Fatalf("Failed to initialise filesystem schema: %v", err) }
	return &UserStore{db: db, logger: logger, dbType: dbType, storageBackend: strings.ToLower(getEnvOrDefault("STORAGE_BACKEND", "filesystem")) }
}

func applyDDLIfNeeded(dbType string, db *sql.DB, logger *zap.SugaredLogger) error {
	var exists bool
	var err error
	if strings.EqualFold(dbType, "postgres") {
		err = db.QueryRow("SELECT to_regclass('sftp_users') IS NOT NULL").Scan(&exists)
	} else {
		err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='sftp_users')").Scan(&exists)
	}
	if err != nil { return fmt.Errorf("inspect user schema: %w", err) }
	if exists {
		logger.Infof("sftp_users table exists")
		return nil
	}
	logger.Infof("sftp_users table is absent; applying initial schema")
	ddlBytes, err := schemaFiles.ReadFile(dbType + "_ddl.sql")
	if err != nil { return fmt.Errorf("read %s_ddl.sql: %w", dbType, err) }
	tx, err := db.Begin()
	if err != nil { return fmt.Errorf("begin initial schema transaction: %w", err) }
	defer tx.Rollback()
	for _, statement := range splitSQLStatements(string(ddlBytes)) {
		statement = strings.TrimSpace(statement)
		if statement == "" { continue }
		if _, err := tx.Exec(statement); err != nil { return fmt.Errorf("apply initial schema statement: %w", err) }
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit initial schema: %w", err) }
	logger.Infof("Applied initial user schema")
	return nil
}

func splitSQLStatements(ddl string) []string {
	statements := make([]string, 0)
	start := 0
	inSingle, inDouble, inLineComment, inBlockComment := false, false, false, false
	for i := 0; i < len(ddl); i++ {
		ch := ddl[i]
		if inLineComment { if ch == '\n' { inLineComment = false }; continue }
		if inBlockComment { if ch == '*' && i+1 < len(ddl) && ddl[i+1] == '/' { inBlockComment = false; i++ }; continue }
		if inSingle {
			if ch == '\'' { if i+1 < len(ddl) && ddl[i+1] == '\'' { i++ } else { inSingle = false } }
			continue
		}
		if inDouble {
			if ch == '"' { if i+1 < len(ddl) && ddl[i+1] == '"' { i++ } else { inDouble = false } }
			continue
		}
		if ch == '-' && i+1 < len(ddl) && ddl[i+1] == '-' { inLineComment = true; i++; continue }
		if ch == '/' && i+1 < len(ddl) && ddl[i+1] == '*' { inBlockComment = true; i++; continue }
		if ch == '\'' { inSingle = true; continue }
		if ch == '"' { inDouble = true; continue }
		if ch == ';' { statements = append(statements, ddl[start:i]); start = i+1 }
	}
	statements = append(statements, ddl[start:])
	return []string(filterEmpty(statements))
}

func trimWhitespace(s string) string { return strings.TrimSpace(s) }

func filterEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func (s *UserStore) FetchUserByUsername(ctx context.Context, username string) (*User, error) {
    s.logger.Infof("Fetching user by username: %s", username)

    // Use driver-specific placeholder
    placeholder := "?"
    if strings.EqualFold(s.dbType, "postgres") {
        placeholder = "$1"
    }
    query := fmt.Sprintf(`SELECT id, display_name, group_name, username, password_hash, public_key, root_path, perms, disabled FROM sftp_users WHERE username = %s`, placeholder)

    row := s.db.QueryRowContext(ctx, query, username)
    var user User
    err := row.Scan(&user.ID, &user.DisplayName, &user.GroupName, &user.Username, &user.PasswordHash, &user.PublicKey, &user.RootPath, &user.Perms, &user.Disabled)
    if err != nil {
        s.logger.Errorf("Error fetching user: %v", err)
        return nil, err
    }
    return &user, nil
}

 
// ensureFilesystemSchema is independent of the user-table bootstrap so existing
// installations receive the virtual filesystem table on upgrade.
func ensureFilesystemSchema(db *sql.DB, dbType string) error {
	payloadType := "BLOB"
	if strings.EqualFold(dbType, "postgres") { payloadType = "BYTEA" }
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sftp_files (
		id BIGSERIAL PRIMARY KEY,
		user_id INTEGER NOT NULL REFERENCES sftp_users(id) ON DELETE CASCADE,
		path TEXT NOT NULL,
		parent_path TEXT NOT NULL DEFAULT '',
		is_directory BOOLEAN NOT NULL DEFAULT FALSE,
		content %s,
		mode BIGINT NOT NULL DEFAULT 420,
		size BIGINT NOT NULL DEFAULT 0,
		mod_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		access_time TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		revision BIGINT NOT NULL DEFAULT 1,
		UNIQUE(user_id, path)
	)`, payloadType)
	if !strings.EqualFold(dbType, "postgres") {
		ddl = strings.Replace(ddl, "BIGSERIAL PRIMARY KEY", "INTEGER PRIMARY KEY AUTOINCREMENT", 1)
		ddl = strings.ReplaceAll(ddl, "TIMESTAMP NOT NULL", "DATETIME NOT NULL")
	}
	if _, err := db.Exec(ddl); err != nil {
		return err
	}
	if err := ensureFilesystemParentPath(db, dbType); err != nil { return err }
	if err := ensureFilesystemRevision(db, dbType); err != nil { return err }
	if err := ensureFileChunkSchema(db, dbType); err != nil { return err }
	return recordFilesystemSchemaVersion(db, dbType)
}

const filesystemSchemaVersion = 4

// recordFilesystemSchemaVersion is written only after all idempotent schema
// ensure/migration steps complete successfully. A failed migration therefore
// cannot advertise the target schema version.
func recordFilesystemSchemaVersion(db *sql.DB, dbType string) error {
	ddl := `CREATE TABLE IF NOT EXISTS sftp_schema_versions (
		component TEXT PRIMARY KEY,
		version INTEGER NOT NULL,
		applied_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`
	if !strings.EqualFold(dbType, "postgres") {
		ddl = strings.ReplaceAll(ddl, "TIMESTAMP NOT NULL", "DATETIME NOT NULL")
	}
	if _, err := db.Exec(ddl); err != nil { return err }
	query := `INSERT INTO sftp_schema_versions(component,version,applied_at)
		VALUES('filesystem',?,CURRENT_TIMESTAMP)
		ON CONFLICT(component) DO UPDATE SET version=excluded.version,applied_at=excluded.applied_at
		WHERE excluded.version > sftp_schema_versions.version`
	_, err := db.Exec(rebindMigrationQuery(query, strings.EqualFold(dbType, "postgres")), filesystemSchemaVersion)
	return err
}

// ensureFilesystemRevision installs the optimistic concurrency token used to
// reject stale non-truncating writers instead of merging their chunk sets.
func ensureFilesystemRevision(db *sql.DB, dbType string) error {
	columns, err := filesystemTableColumns(db, dbType, "sftp_files")
	if err != nil { return err }
	if columns["revision"] { return nil }
	_, err = db.Exec("ALTER TABLE sftp_files ADD COLUMN revision BIGINT NOT NULL DEFAULT 1")
	if err != nil {
		// Concurrent startup may have installed the column after inspection.
		columns, checkErr := filesystemTableColumns(db, dbType, "sftp_files")
		if checkErr == nil && columns["revision"] { return nil }
		return err
	}
	return nil
}

// ensureFilesystemParentPath adds and populates the indexed parent-path key.
// It keeps directory listings proportional to the number of direct children
// rather than scanning every file belonging to a user.
func filesystemTableColumns(db *sql.DB, dbType, table string) (map[string]bool, error) {
	columns := make(map[string]bool)
	if strings.EqualFold(dbType, "postgres") {
		rows, err := db.Query(rebindMigrationQuery("SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=?", true), table)
		if err != nil { return nil, err }
		defer rows.Close()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil { return nil, err }
			columns[name] = true
		}
		return columns, rows.Err()
	}
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil { return nil, err }
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil { return nil, err }
		columns[name] = true
	}
	return columns, rows.Err()
}

func ensureFilesystemParentPath(db *sql.DB, dbType string) error {
	if strings.EqualFold(dbType, "postgres") {
		if _, err := db.Exec("ALTER TABLE sftp_files ADD COLUMN IF NOT EXISTS parent_path TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	} else {
		rows, err := db.Query("PRAGMA table_info(sftp_files)")
		if err != nil {
			return err
		}
		hasParentPath := false
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, columnType string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				rows.Close()
				return err
			}
			if name == "parent_path" {
				hasParentPath = true
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		if !hasParentPath {
			if _, err := db.Exec("ALTER TABLE sftp_files ADD COLUMN parent_path TEXT NOT NULL DEFAULT ''"); err != nil {
				// A concurrent process may have completed the same migration.
				check, checkErr := db.Query("PRAGMA table_info(sftp_files)")
				if checkErr != nil {
					return err
				}
				found := false
				for check.Next() {
					var cid, notNull, primaryKey int
					var name, columnType string
					var defaultValue any
					if scanErr := check.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); scanErr != nil {
						check.Close()
						return scanErr
					}
					if name == "parent_path" {
						found = true
					}
				}
				checkErr = check.Err()
				check.Close()
				if checkErr != nil || !found {
					return err
				}
			}
		}
	}

	rows, err := db.Query("SELECT id,path FROM sftp_files WHERE parent_path='' AND path LIKE '%/%'")
	if err != nil {
		return err
	}
	type pathRecord struct {
		id int64
		path string
	}
	var records []pathRecord
	for rows.Next() {
		var record pathRecord
		if err := rows.Scan(&record.id, &record.path); err != nil {
			rows.Close()
			return err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	updateQuery := "UPDATE sftp_files SET parent_path=? WHERE id=?"
	if strings.EqualFold(dbType, "postgres") {
		updateQuery = "UPDATE sftp_files SET parent_path=$1 WHERE id=$2"
	}
	stmt, err := tx.Prepare(updateQuery)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, record := range records {
		parent := path.Dir(record.path)
		if parent == "." {
			parent = ""
		}
		if _, err := stmt.Exec(parent, record.id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.Exec("CREATE INDEX IF NOT EXISTS idx_sftp_files_user_parent ON sftp_files(user_id,parent_path)")
	return err
}


// ensureFileChunkSchema creates the portable chunk table and migrates legacy
// inline BLOBs. Migration is idempotent: a file is considered migrated once
// its legacy content column is NULL.
func ensureFileChunkSchema(db *sql.DB, dbType string) error {
	payloadType := "BLOB"
	isPostgres := strings.EqualFold(dbType, "postgres")
	if isPostgres {
		payloadType = "BYTEA"
	}
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sftp_file_chunks (
		user_id INTEGER NOT NULL,
		file_id BIGINT NOT NULL,
		chunk_index BIGINT NOT NULL,
		content %s NOT NULL,
		PRIMARY KEY(user_id,file_id,chunk_index)
	)`, payloadType)
	if !isPostgres {
		ddl = strings.Replace(ddl, "file_id BIGINT", "file_id INTEGER", 1)
		ddl = strings.Replace(ddl, "chunk_index BIGINT", "chunk_index INTEGER", 1)
	}
	if _, err := db.Exec(ddl); err != nil {
		return err
	}
	stagingDDL := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sftp_file_write_staging (
		user_id INTEGER NOT NULL,
		stage_id TEXT NOT NULL,
		chunk_index BIGINT NOT NULL,
		content %s NOT NULL,
		updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY(user_id,stage_id,chunk_index)
	)`, payloadType)
	if !isPostgres { stagingDDL = strings.Replace(stagingDDL, "chunk_index BIGINT", "chunk_index INTEGER", 1) }
	if _, err := db.Exec(stagingDDL); err != nil { return err }

	// Upgrade staging tables created before leases were tracked. Keep the
	// column nullable during ALTER for SQLite compatibility, then backfill.
	columns, err := filesystemTableColumns(db, dbType, "sftp_file_write_staging")
	if err != nil { return err }
	if !columns["updated_at"] {
		if _, err := db.Exec("ALTER TABLE sftp_file_write_staging ADD COLUMN updated_at TIMESTAMP"); err != nil { return err }
	}
	if _, err := db.Exec("UPDATE sftp_file_write_staging SET updated_at=CURRENT_TIMESTAMP WHERE updated_at IS NULL"); err != nil { return err }
	leaseDDL := `CREATE TABLE IF NOT EXISTS sftp_file_writer_leases (
		user_id INTEGER NOT NULL, stage_id TEXT NOT NULL, lease_until TIMESTAMP NOT NULL, target_path TEXT,
		PRIMARY KEY(user_id,stage_id))`
	if _, err := db.Exec(leaseDDL); err != nil { return err }
	leaseColumns, err := filesystemTableColumns(db, dbType, "sftp_file_writer_leases")
	if err != nil { return err }
	if !leaseColumns["target_path"] {
		if _, err := db.Exec("ALTER TABLE sftp_file_writer_leases ADD COLUMN target_path TEXT"); err != nil { return err }
	}
	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS idx_sftp_file_writer_leases_expiry ON sftp_file_writer_leases(lease_until)"); err != nil { return err }
	if _, err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_sftp_file_writer_leases_exclusive_path ON sftp_file_writer_leases(user_id,target_path) WHERE target_path IS NOT NULL"); err != nil { return err }
	// Adopt legacy staging rows from their last write timestamp.
	legacyLeaseQuery := `INSERT INTO sftp_file_writer_leases(user_id,stage_id,lease_until)
		SELECT user_id,stage_id,MAX(updated_at) + INTERVAL '7 days' FROM sftp_file_write_staging
		GROUP BY user_id,stage_id ON CONFLICT(user_id,stage_id) DO NOTHING`
	if !isPostgres {
		legacyLeaseQuery = `INSERT INTO sftp_file_writer_leases(user_id,stage_id,lease_until)
			SELECT user_id,stage_id,datetime(MAX(updated_at), '+7 days') FROM sftp_file_write_staging
			GROUP BY user_id,stage_id ON CONFLICT(user_id,stage_id) DO NOTHING`
	}
	if _, err := db.Exec(legacyLeaseQuery); err != nil { return err }
	if err := reapExpiredFileWriteLeases(db, dbType, time.Time{}); err != nil { return err }

	// Migrate one legacy file at a time and extract its payload in bounded
	// chunks. Retaining every legacy BLOB in a slice made startup memory usage
	// proportional to the entire database's payload volume.
	for {
		var fileID, userID, payloadSize int64
		err := db.QueryRow(`SELECT id,user_id,length(content) FROM sftp_files
			WHERE is_directory=FALSE AND content IS NOT NULL
			ORDER BY id LIMIT 1`).Scan(&fileID, &userID, &payloadSize)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		tx, err := db.Begin()
		if err != nil {
			return err
		}
		func() {
			defer tx.Rollback()
			// Recheck after acquiring the transaction. PostgreSQL locks the
			// row so concurrent startup migrations cannot split the same file.
			lockQuery := `SELECT length(content) FROM sftp_files
				WHERE id=? AND user_id=? AND content IS NOT NULL`
			if isPostgres {
				lockQuery += " FOR UPDATE"
			}
			if err = tx.QueryRow(rebindMigrationQuery(lockQuery, isPostgres), fileID, userID).Scan(&payloadSize); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					err = nil
				}
				return
			}

			insertSQL := `INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content)
				VALUES(?,?,?,?)`
			readSQL := `SELECT substr(content,?,?) FROM sftp_files WHERE id=? AND user_id=?`
			clearSQL := `UPDATE sftp_files SET content=NULL WHERE id=? AND user_id=?`
			insert, prepareErr := tx.Prepare(rebindMigrationQuery(insertSQL, isPostgres))
			if prepareErr != nil {
				err = prepareErr
				return
			}
			defer insert.Close()
			for offset := int64(0); offset < payloadSize; offset += databaseFileChunkSize {
				length := int64(databaseFileChunkSize)
				if payloadSize-offset < length {
					length = payloadSize-offset
				}
				var chunk []byte
				if scanErr := tx.QueryRow(rebindMigrationQuery(readSQL, isPostgres), offset+1, length, fileID, userID).Scan(&chunk); scanErr != nil {
					err = scanErr
					return
				}
				if _, insertErr := insert.Exec(userID, fileID, offset/databaseFileChunkSize, chunk); insertErr != nil {
					err = insertErr
					return
				}
			}
			_, err = tx.Exec(rebindMigrationQuery(clearSQL, isPostgres), fileID, userID)
			if err != nil {
				return
			}
			err = tx.Commit()
		}()
		if err != nil {
			return err
		}
	}
}

// reapExpiredFileWriteLeases atomically removes staging data only after its
// database-coordinated writer lease has expired.
func reapExpiredFileWriteLeases(db *sql.DB, dbType string, now time.Time) error {
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		err = reapExpiredFileWriteLeasesOnce(db, dbType, now)
		if err == nil { return nil }
		if strings.EqualFold(dbType, "postgres") || (!strings.Contains(strings.ToLower(err.Error()), "database is locked") && !strings.Contains(strings.ToLower(err.Error()), "sqlite_busy")) { return err }
		time.Sleep(time.Duration(10*(1<<attempt)) * time.Millisecond)
	}
	return fmt.Errorf("reclaim expired writer leases after SQLite lock retries: %w", err)
}

func reapExpiredFileWriteLeasesOnce(db *sql.DB, dbType string, now time.Time) error {
	isPostgres := strings.EqualFold(dbType, "postgres")
	tx, err := db.Begin()
	if err != nil { return err }
	defer tx.Rollback()

	leaseExpired := "lease_until < CURRENT_TIMESTAMP"
	args := make([]any, 0, 1)
	if !isPostgres { leaseExpired = "julianday(lease_until) < julianday('now')" }
	if !now.IsZero() {
		cutoff := any(now.UTC())
		leaseExpired = "lease_until < ?"
		if !isPostgres {
			cutoff = now.UTC().Format("2006-01-02 15:04:05.999999999")
			leaseExpired = "julianday(lease_until) < julianday(?)"
		}
		args = append(args, cutoff)
	}

	// Delete and return expired lease identities first. PostgreSQL locks the
	// lease rows: renewal either wins first (so the expiry predicate no longer
	// matches), or observes the deleted row and fails closed. SQLite serializes
	// concurrent writers. Staging deletion is in the same transaction. Normal
	// startup uses database server time; tests may inject an explicit cutoff.
	query := "DELETE FROM sftp_file_writer_leases WHERE "+leaseExpired+" RETURNING user_id,stage_id"
	rows, err := tx.Query(rebindMigrationQuery(query, isPostgres), args...)
	if err != nil { return fmt.Errorf("claim expired writer leases: %w", err) }
	type expiredLease struct { userID int; stageID string }
	var expired []expiredLease
	for rows.Next() {
		var item expiredLease
		if err := rows.Scan(&item.userID, &item.stageID); err != nil { rows.Close(); return err }
		expired = append(expired, item)
	}
	if err := rows.Err(); err != nil { rows.Close(); return err }
	if err := rows.Close(); err != nil { return err }

	for _, item := range expired {
		if _, err := tx.Exec(rebindMigrationQuery(
			"DELETE FROM sftp_file_write_staging WHERE user_id=? AND stage_id=?", isPostgres),
			item.userID, item.stageID); err != nil {
			return fmt.Errorf("reclaim staging for expired writer %s: %w", item.stageID, err)
		}
	}
	return tx.Commit()
}

// rebindMigrationQuery converts positional question marks to PostgreSQL's
// numbered placeholders without interpreting question marks inside literals.
func rebindMigrationQuery(query string, postgres bool) string {
	if !postgres {
		return query
	}
	var b strings.Builder
	index := 1
	for _, r := range query {
		if r == '?' {
			fmt.Fprintf(&b, "$%d", index)
			index++
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

 
// InspectStorage returns a bounded, read-only operational snapshot. It excludes
// DSNs, credentials, host paths, and file names from the report.
func (s *UserStore) InspectStorage(ctx context.Context) (admincontrol.StorageReport, error) {
	report := admincontrol.StorageReport{Backend: strings.ToLower(s.storageBackend), DatabaseDriver: strings.ToLower(s.dbType), DatabaseStatus: "unreachable", FilesystemRootStatus: "not_applicable", IntegrityStatus: "not_checked"}
	if report.Backend == "" { report.Backend = "filesystem" }
	if report.Backend == "filesystem" {
		info, err := os.Stat(getEnvOrDefault("BASE_FS_ROOT", "./data/fs"))
		switch { case err != nil && errors.Is(err, os.ErrNotExist): report.FilesystemRootStatus = "missing"; case err != nil: report.FilesystemRootStatus = "inaccessible"; case !info.IsDir(): report.FilesystemRootStatus = "not_a_directory"; default: report.FilesystemRootStatus = "available" }
	}
	started := time.Now()
	if err := s.db.PingContext(ctx); err != nil { return report, err }
	report.DatabaseLatencyMS = time.Since(started).Milliseconds()
	report.DatabaseStatus = "connected"
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sftp_users").Scan(&report.UserCount); err != nil { return report, err }
	if report.Backend != "database" { report.IntegrityStatus = "not_applicable"; return report, nil }
	report.DatabasePayloadMetricsAvailable = true
	queries := []struct{ query string; target *int64 }{
		{"SELECT COUNT(*) FROM sftp_files WHERE is_directory = FALSE", &report.VirtualFileCount},
		{"SELECT COALESCE(SUM(size),0) FROM sftp_files WHERE is_directory = FALSE", &report.PayloadBytes},
		{"SELECT COUNT(*) FROM sftp_file_write_staging", &report.StagedChunkCount},
		{"SELECT COUNT(*) FROM sftp_file_writer_leases", &report.WriterLeaseCount},
		{"SELECT COUNT(*) FROM sftp_file_writer_leases WHERE lease_until < CURRENT_TIMESTAMP", &report.ExpiredWriterLeaseCount},
	}
	for _, item := range queries { if err := s.db.QueryRowContext(ctx, item.query).Scan(item.target); err != nil { return report, err } }
	if err := s.db.QueryRowContext(ctx, "SELECT version FROM sftp_schema_versions WHERE component='filesystem'").Scan(&report.FilesystemSchemaVersion); err != nil { return report, err }
	if strings.EqualFold(s.dbType, "sqlite") {
		var integrity string
		if err := s.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil { return report, err }
		report.IntegrityStatus = integrity
	} else { report.IntegrityStatus = "connection_ok" }
	return report, nil
}

// ListUsers returns a credential-free inventory for administrative displays.
// Password hashes, public keys, and host filesystem paths are deliberately
// excluded from the returned projection.
func (s *UserStore) ListUsers(ctx context.Context) ([]admin.UserSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, username, display_name, group_name, perms, disabled
		FROM sftp_users ORDER BY username`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := make([]admin.UserSummary, 0)
	for rows.Next() {
		var user admin.UserSummary
		var perms int64
		if err := rows.Scan(&user.ID, &user.Username, &user.DisplayName, &user.GroupName, &perms, &user.Disabled); err != nil {
			return nil, fmt.Errorf("scan user inventory: %w", err)
		}
		if perms < 0 || perms > 255 {
			return nil, fmt.Errorf("user %d has invalid permission bitmask %d", user.ID, perms)
		}
		user.Perms = uint8(perms)
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user inventory: %w", err)
	}
	return users, nil
}


// SetUserDisabled changes only the account's login eligibility. Existing SSH
// transports are not forcibly disconnected by this operation.
func (s *UserStore) SetUserDisabled(ctx context.Context, userID int, disabled bool) error {
	if userID <= 0 {
		return fmt.Errorf("user ID must be positive")
	}
	query := "UPDATE sftp_users SET disabled = ? WHERE id = ?"
	if strings.EqualFold(s.dbType, "postgres") {
		query = "UPDATE sftp_users SET disabled = $1 WHERE id = $2"
	}
	result, err := s.db.ExecContext(ctx, query, disabled, userID)
	if err != nil {
		return fmt.Errorf("update user status: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check user status update: %w", err)
	}
	if affected != 1 {
		return sql.ErrNoRows
	}
	if s.logger != nil { s.logger.Infof("Administrative account status changed: user_id=%d disabled=%t", userID, disabled) }
	return nil
}


// SetUserPermissions replaces the account permission bitmask. Only the four
// permissions understood by the SFTP handlers may be persisted.
func (s *UserStore) SetUserPermissions(ctx context.Context, userID int, perms uint8) error {
	if userID <= 0 {
		return fmt.Errorf("user ID must be positive")
	}
	if perms &^ uint8(PermRead|PermList|PermWrite|PermDelete) != 0 {
		return fmt.Errorf("permission bitmask contains unsupported flags")
	}
	query := "UPDATE sftp_users SET perms = ? WHERE id = ?"
	if strings.EqualFold(s.dbType, "postgres") {
		query = "UPDATE sftp_users SET perms = $1 WHERE id = $2"
	}
	result, err := s.db.ExecContext(ctx, query, perms, userID)
	if err != nil {
		return fmt.Errorf("update user permissions: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check permission update: %w", err)
	}
	if affected != 1 {
		return sql.ErrNoRows
	}
	if s.logger != nil {
		s.logger.Infof("Administrative account permissions changed: user_id=%d perms=%d", userID, perms)
	}
	return nil
}


var adminUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// CreatePublicKeyUser creates an account with a validated OpenSSH public key.
// Password credentials are deliberately not accepted by this operation.
func (s *UserStore) CreatePublicKeyUser(ctx context.Context, username, displayName, groupName, publicKey string, perms uint8) (int, error) {
	username = strings.TrimSpace(username)
	displayName = strings.TrimSpace(displayName)
	groupName = strings.TrimSpace(groupName)
	publicKey = strings.TrimSpace(publicKey)
	if !adminUsernamePattern.MatchString(username) || username == "." || username == ".." {
		return 0, fmt.Errorf("username must be 1-64 safe filename characters")
	}
	if displayName == "" || groupName == "" {
		return 0, fmt.Errorf("display name and group are required")
	}
	if perms == 0 || perms &^ uint8(PermRead|PermList|PermWrite|PermDelete) != 0 {
		return 0, fmt.Errorf("permission bitmask must contain one or more supported permissions")
	}
	key, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(publicKey))
	if err != nil || key == nil || len(options) != 0 || strings.TrimSpace(string(rest)) != "" {
		return 0, fmt.Errorf("provide exactly one valid OpenSSH public key without authorized_keys options")
	}
	_ = comment
	storedKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))

	rootPath := "database://" + username
	createdFilesystemRoot := false
	if strings.EqualFold(s.storageBackend, "filesystem") || s.storageBackend == "" {
		rootPath, err = createUserFilesystemRoot(username)
		if err != nil { return 0, err }
		createdFilesystemRoot = true
	}
	cleanupRoot := func() {
		if !createdFilesystemRoot { return }
		baseAbs, absErr := filepath.Abs(getEnvOrDefault("BASE_FS_ROOT", "./data/fs"))
		if absErr != nil { return }
		base, openErr := os.OpenRoot(baseAbs)
		if openErr != nil { return }
		defer base.Close()
		_ = base.Remove(username) // removes only an empty directory
	}

	var id int
	query := `INSERT INTO sftp_users
		(display_name, group_name, username, password_hash, public_key, root_path, perms, disabled)
		VALUES (?, ?, ?, NULL, ?, ?, ?, FALSE)`
	if strings.EqualFold(s.dbType, "postgres") {
		query = `INSERT INTO sftp_users
			(display_name, group_name, username, password_hash, public_key, root_path, perms, disabled)
			VALUES ($1, $2, $3, NULL, $4, $5, $6, FALSE) RETURNING id`
		err = s.db.QueryRowContext(ctx, query, displayName, groupName, username, storedKey, rootPath, perms).Scan(&id)
	} else {
		var result sql.Result
		result, err = s.db.ExecContext(ctx, query, displayName, groupName, username, storedKey, rootPath, perms)
		if err == nil {
			var lastID int64
			lastID, err = result.LastInsertId()
			id = int(lastID)
		}
	}
	if err != nil {
		cleanupRoot()
		return 0, fmt.Errorf("create public-key account: %w", err)
	}
	if s.logger != nil {
		s.logger.Infof("Administrative public-key account created: user_id=%d username=%s perms=%d", id, username, perms)
	}
	return id, nil
}


// CreatePasswordUser provisions a password-only account. Passwords are
// bcrypt-hashed before they reach the database; plaintext credentials are
// never logged or retained by the store.
func (s *UserStore) CreatePasswordUser(ctx context.Context, username, displayName, groupName, password string, perms uint8) (int, error) {
	username = strings.TrimSpace(username)
	displayName = strings.TrimSpace(displayName)
	groupName = strings.TrimSpace(groupName)
	if !adminUsernamePattern.MatchString(username) || username == "." || username == ".." {
		return 0, fmt.Errorf("username must be 1-64 safe filename characters")
	}
	if displayName == "" || groupName == "" {
		return 0, fmt.Errorf("display name and group are required")
	}
	if len(password) < 12 || len(password) > 72 {
		return 0, fmt.Errorf("password must contain 12-72 bytes")
	}
	if perms == 0 || perms &^ uint8(PermRead|PermList|PermWrite|PermDelete) != 0 {
		return 0, fmt.Errorf("permission bitmask must contain one or more supported permissions")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 0, fmt.Errorf("hash account password: %w", err)
	}

	rootPath := "database://" + username
	createdFilesystemRoot := false
	if strings.EqualFold(s.storageBackend, "filesystem") || s.storageBackend == "" {
		rootPath, err = createUserFilesystemRoot(username)
		if err != nil {
			return 0, err
		}
		createdFilesystemRoot = true
	}
	cleanupRoot := func() {
		if !createdFilesystemRoot { return }
		baseAbs, absErr := filepath.Abs(getEnvOrDefault("BASE_FS_ROOT", "./data/fs"))
		if absErr != nil { return }
		base, openErr := os.OpenRoot(baseAbs)
		if openErr != nil { return }
		defer base.Close()
		_ = base.Remove(username)
	}

	var id int
	query := `INSERT INTO sftp_users
		(display_name, group_name, username, password_hash, public_key, root_path, perms, disabled)
		VALUES (?, ?, ?, ?, NULL, ?, ?, FALSE)`
	if strings.EqualFold(s.dbType, "postgres") {
		query = `INSERT INTO sftp_users
			(display_name, group_name, username, password_hash, public_key, root_path, perms, disabled)
			VALUES ($1, $2, $3, $4, NULL, $5, $6, FALSE) RETURNING id`
		err = s.db.QueryRowContext(ctx, query, displayName, groupName, username, string(hash), rootPath, perms).Scan(&id)
	} else {
		var result sql.Result
		result, err = s.db.ExecContext(ctx, query, displayName, groupName, username, string(hash), rootPath, perms)
		if err == nil {
			var lastID int64
			lastID, err = result.LastInsertId()
			id = int(lastID)
		}
	}
	if err != nil {
		cleanupRoot()
		return 0, fmt.Errorf("create password account: %w", err)
	}
	if s.logger != nil {
		s.logger.Infof("Administrative password account created: user_id=%d username=%s perms=%d", id, username, perms)
	}
	return id, nil
}



func (s *UserStore) placeholder(n int) string { if strings.EqualFold(s.dbType, "postgres") { return fmt.Sprintf("$%d", n) }; return "?" }

type storedPublicKey struct { Key ssh.PublicKey; Fingerprint string; AuthorizedKey string }

func parseStoredPublicKeys(raw string) ([]storedPublicKey, error) {
	var keys []storedPublicKey
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line); if line == "" { continue }
		key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil || key == nil || len(options) != 0 || strings.TrimSpace(string(rest)) != "" { return nil, fmt.Errorf("stored public-key configuration is invalid") }
		keys = append(keys, storedPublicKey{Key:key, Fingerprint:ssh.FingerprintSHA256(key), AuthorizedKey:strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))})
	}
	return keys, nil
}

func validateUserPublicKey(raw string) (storedPublicKey, error) {
	if len(raw) == 0 || len(raw) > 16*1024 || strings.ContainsAny(raw, "\r\n") { return storedPublicKey{}, fmt.Errorf("provide one valid OpenSSH public key") }
	keys, err := parseStoredPublicKeys(strings.TrimSpace(raw))
	if err != nil || len(keys) != 1 { return storedPublicKey{}, fmt.Errorf("provide one valid OpenSSH public key without authorized_keys options") }
	return keys[0], nil
}

func (s *UserStore) AddUserPublicKey(ctx context.Context, userID int, raw string) error {
	if userID <= 0 { return fmt.Errorf("user ID must be positive") }
	key, err := validateUserPublicKey(raw); if err != nil { return err }
	tx, err := s.db.BeginTx(ctx, nil); if err != nil { return fmt.Errorf("begin public-key update: %w", err) }; defer tx.Rollback()
	var current sql.NullString
	selectQuery := "SELECT public_key FROM sftp_users WHERE id = "+s.placeholder(1)
	if strings.EqualFold(s.dbType, "postgres") { selectQuery += " FOR UPDATE" }
	if err = tx.QueryRowContext(ctx, selectQuery, userID).Scan(&current); err != nil { if errors.Is(err, sql.ErrNoRows) { return sql.ErrNoRows }; return fmt.Errorf("load account public keys: %w", err) }
	existing, err := parseStoredPublicKeys(current.String); if err != nil { return err }
	if len(existing) >= 20 { return fmt.Errorf("an account may have at most 20 SSH keys") }
	lines := make([]string, 0, len(existing)+1)
	for _, item := range existing { if item.Fingerprint == key.Fingerprint { return fmt.Errorf("this SSH key is already registered") }; lines = append(lines, item.AuthorizedKey) }
	lines = append(lines, key.AuthorizedKey)
	if _, err = tx.ExecContext(ctx, "UPDATE sftp_users SET public_key = "+s.placeholder(1)+" WHERE id = "+s.placeholder(2), strings.Join(lines, "\n"), userID); err != nil { return fmt.Errorf("save account public key: %w", err) }
	if err = tx.Commit(); err != nil { return fmt.Errorf("commit public-key update: %w", err) }; return nil
}

func (s *UserStore) RemoveUserPublicKey(ctx context.Context, userID int, fingerprint string) error {
	if userID <= 0 || strings.TrimSpace(fingerprint) == "" { return fmt.Errorf("user ID and key fingerprint are required") }
	tx, err := s.db.BeginTx(ctx, nil); if err != nil { return fmt.Errorf("begin public-key update: %w", err) }; defer tx.Rollback()
	var current sql.NullString
	selectQuery := "SELECT public_key FROM sftp_users WHERE id = "+s.placeholder(1)
	if strings.EqualFold(s.dbType, "postgres") { selectQuery += " FOR UPDATE" }
	if err = tx.QueryRowContext(ctx, selectQuery, userID).Scan(&current); err != nil { if errors.Is(err, sql.ErrNoRows) { return sql.ErrNoRows }; return fmt.Errorf("load account public keys: %w", err) }
	existing, err := parseStoredPublicKeys(current.String); if err != nil { return err }
	lines := make([]string, 0, len(existing)); removed := false
	for _, item := range existing { if item.Fingerprint == fingerprint { removed = true } else { lines = append(lines, item.AuthorizedKey) } }
	if !removed { return sql.ErrNoRows }
	var value any; if len(lines) > 0 { value = strings.Join(lines, "\n") }
	if _, err = tx.ExecContext(ctx, "UPDATE sftp_users SET public_key = "+s.placeholder(1)+" WHERE id = "+s.placeholder(2), value, userID); err != nil { return fmt.Errorf("save account public keys: %w", err) }
	if err = tx.Commit(); err != nil { return fmt.Errorf("commit public-key update: %w", err) }; return nil
}
