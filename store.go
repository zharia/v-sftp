package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path"
	"strings"

	"go.uber.org/zap"
)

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
	return &UserStore{db: db, logger: logger, dbType: dbType }
}

func applyDDLIfNeeded(dbType string, db *sql.DB, logger *zap.SugaredLogger) error {
	logger.Infof("Checking for sftp_users table")
	// Try a simple query against the table
	var tmp int
	err := db.QueryRow("SELECT 1 FROM sftp_users LIMIT 1").Scan(&tmp)
	if err == nil {
		logger.Infof("sftp_users table exists")
		return nil
	}
	logger.Warnf("sftp_users table not found or inaccessible (%v). Attempting to apply ddl.sql", err)

	ddlBytes, rerr := os.ReadFile(dbType + "_ddl.sql")
	if rerr != nil {
		logger.Errorf("Failed to read ddl.sql: %v", rerr)
		return rerr
	}
	ddl := string(ddlBytes)

	// Execute the DDL. Some drivers/drivers' Exec may not accept multiple statements;
	// try Exec as-is first, then fallback to splitting on semicolon.
	if _, execErr := db.Exec(ddl); execErr == nil {
		logger.Infof("Applied ddl.sql successfully")
		return nil
	} else {
		logger.Warnf("Exec of ddl.sql failed: %v — attempting split-exec", execErr)
		// naive split; acceptable for simple SQL files
		statements := splitSQLStatements(ddl)
		tx, terr := db.Begin()
		if terr != nil {
			logger.Errorf("Failed to begin transaction for applying DDL: %v", terr)
			return terr
		}
		for _, stmt := range statements {
			if stmt = trimWhitespace(stmt); stmt == "" {
				continue
			}
			if _, serr := tx.Exec(stmt); serr != nil {
				_ = tx.Rollback()
				logger.Errorf("Failed to execute statement: %v", serr)
				return serr
			}
		}
		if cerr := tx.Commit(); cerr != nil {
			logger.Errorf("Failed to commit DDL transaction: %v", cerr)
			return cerr
		}
		logger.Infof("Applied ddl.sql successfully (split-exec)")
		return nil
	}
}

func splitSQLStatements(ddl string) []string {
	return []string(filterEmpty(strings.Split(ddl, ";")))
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
	return ensureFileChunkSchema(db, dbType)
}

// ensureFilesystemParentPath adds and populates the indexed parent-path key.
// It keeps directory listings proportional to the number of direct children
// rather than scanning every file belonging to a user.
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
	if strings.EqualFold(dbType, "postgres") { payloadType = "BYTEA" }
	ddl := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS sftp_file_chunks (
		user_id INTEGER NOT NULL,
		file_id BIGINT NOT NULL,
		chunk_index BIGINT NOT NULL,
		content %s NOT NULL,
		PRIMARY KEY(user_id,file_id,chunk_index)
	)`, payloadType)
	if !strings.EqualFold(dbType, "postgres") {
		ddl = strings.Replace(ddl, "file_id BIGINT", "file_id INTEGER", 1)
		ddl = strings.Replace(ddl, "chunk_index BIGINT", "chunk_index INTEGER", 1)
	}
	if _, err := db.Exec(ddl); err != nil { return err }

	rows, err := db.Query("SELECT id,user_id,content FROM sftp_files WHERE is_directory=FALSE AND content IS NOT NULL")
	if err != nil { return err }
	type legacyFile struct { id int64; userID int64; data []byte }
	var legacy []legacyFile
	for rows.Next() {
		var item legacyFile
		if err := rows.Scan(&item.id,&item.userID,&item.data); err != nil { rows.Close(); return err }
		legacy = append(legacy,item)
	}
	if err := rows.Err(); err != nil { rows.Close(); return err }
	if err := rows.Close(); err != nil { return err }
	if len(legacy)==0 { return nil }

	tx, err := db.Begin()
	if err != nil { return err }
	defer tx.Rollback()
	insertSQL := "INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content) VALUES(?,?,?,?)"
	clearSQL := "UPDATE sftp_files SET content=NULL WHERE id=? AND user_id=?"
	if strings.EqualFold(dbType,"postgres") {
		insertSQL = "INSERT INTO sftp_file_chunks(user_id,file_id,chunk_index,content) VALUES($1,$2,$3,$4)"
		clearSQL = "UPDATE sftp_files SET content=NULL WHERE id=$1 AND user_id=$2"
	}
	insert, err := tx.Prepare(insertSQL)
	if err != nil { return err }
	defer insert.Close()
	for _, item := range legacy {
		for offset:=0; offset<len(item.data); offset+=databaseFileChunkSize {
			end:=offset+databaseFileChunkSize
			if end>len(item.data) { end=len(item.data) }
			if _,err:=insert.Exec(item.userID,item.id,offset/databaseFileChunkSize,item.data[offset:end]); err!=nil { return err }
		}
		if _,err:=tx.Exec(clearSQL,item.id,item.userID); err!=nil { return err }
	}
	return tx.Commit()
}
