package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"path"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"

	"codelabs.co.zm/v-sftp/internal/admin"
	"codelabs.co.zm/v-sftp/internal/admincontrol"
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

const sqliteBusyTimeoutMilliseconds = 10000

// sqliteDSNWithOptions configures every physical modernc SQLite connection,
// rather than setting connection-local PRAGMAs on only one pooled connection.
func sqliteDSNWithOptions(dsn, journalMode string) (string, error) {
	mode := strings.ToUpper(strings.TrimSpace(journalMode))
	if mode != "" && mode != "DELETE" && mode != "WAL" {
		return "", fmt.Errorf("unsupported SQLITE_JOURNAL_MODE %q: expected DELETE or WAL", journalMode)
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	dsn += separator + "_pragma=busy_timeout(" + fmt.Sprint(sqliteBusyTimeoutMilliseconds) + ")"
	// DELETE is SQLite's default and is left untouched so ordinary
	// connections do not repeatedly attempt to change persistent journal state.
	if mode == "WAL" {
		dsn += "&_pragma=journal_mode(WAL)"
	}
	return dsn, nil
}

func NewUserStore(dsn string) *UserStore {
	dbType := getEnvOrDefault("DB_TYPE", "sqlite")
	if strings.EqualFold(dbType, "sqlite") {
		var err error
		dsn, err = sqliteDSNWithOptions(dsn, os.Getenv("SQLITE_JOURNAL_MODE"))
		if err != nil {
			log.Fatalf("Invalid SQLite configuration: %v", err)
		}
	}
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

	return &UserStore{db: db, logger: logger, dbType: dbType}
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
	ddlBytes, err := os.ReadFile(dbType + "_ddl.sql")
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

 
// InspectStorage returns a bounded snapshot of the account database and Couchbase Lite filesystem engine.
func (s *UserStore) InspectStorage(ctx context.Context) (admincontrol.StorageReport, error) {
 report := admincontrol.StorageReport{Backend:"couchbase", DatabaseDriver:strings.ToLower(s.dbType), DatabaseStatus:"unreachable", FilesystemRootStatus:"not_applicable", IntegrityStatus:"not_checked"}
 started:=time.Now()
 if err:=s.db.PingContext(ctx);err!=nil{return report,err}
 report.DatabaseLatencyMS=time.Since(started).Milliseconds()
 report.DatabaseStatus="connected"
 if err:=s.db.QueryRowContext(ctx,"SELECT COUNT(*) FROM sftp_users").Scan(&report.UserCount);err!=nil{return report,err}
 report.IntegrityStatus="not_applicable"
 return report,nil
}

// ListUsers returns a credential-free inventory for administrative displays.
// Password hashes, public keys, and host filesystem paths are deliberately
// excluded from the returned projection.
func (s *UserStore) ListUsers(ctx context.Context) ([]admin.UserSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, username, display_name, group_name, perms, disabled,
		CASE
			WHEN COALESCE(password_hash, '') <> '' AND COALESCE(public_key, '') <> '' THEN 'password + public key'
			WHEN COALESCE(password_hash, '') <> '' THEN 'password'
			WHEN COALESCE(public_key, '') <> '' THEN 'public key'
			ELSE 'unknown'
		END,
		CAST(created_at AS TEXT)
		FROM sftp_users ORDER BY username`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := make([]admin.UserSummary, 0)
	for rows.Next() {
		var user admin.UserSummary
		var perms int64
		if err := rows.Scan(&user.ID, &user.Username, &user.DisplayName, &user.GroupName, &perms, &user.Disabled, &user.AuthMethod, &user.CreatedAt); err != nil {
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

	rootPath := "couchbase://" + username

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

	rootPath := "couchbase://" + username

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

