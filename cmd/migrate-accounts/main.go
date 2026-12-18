package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
	"codelabs.co.zm/v-sftp/internal/processlock"
)

func main() {
	var (
		sourceType = flag.String("source-type", "sqlite", "legacy source driver: sqlite or postgres")
		sourceDSN = flag.String("source-dsn", "", "legacy account database DSN (or LEGACY_DB_DSN environment variable)")
		storageDir = flag.String("storage-dir", "./data/storage", "Couchbase Lite database directory")
		storageName = flag.String("storage-name", "v-sftp", "Couchbase Lite database name")
	)
	flag.Parse()
	dsn := strings.TrimSpace(*sourceDSN)
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("LEGACY_DB_DSN"))
	}
	if dsn == "" {
		fail("provide --source-dsn or set LEGACY_DB_DSN")
	}
	driver := strings.ToLower(strings.TrimSpace(*sourceType))
	if driver != "sqlite" && driver != "postgres" {
		fail("--source-type must be sqlite or postgres")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	source, err := sql.Open(driver, dsn)
	if err != nil {
		fail("open legacy account database: %v", err)
	}
	defer source.Close()
	if err := source.PingContext(ctx); err != nil {
		fail("connect to legacy account database: %v", err)
	}

	releaseProcessLock, err := processlock.Acquire(*storageDir)
	if err != nil { fail("refuse account migration while storage is owned: %v", err) }
	defer func() {
		if err := releaseProcessLock(); err != nil { fmt.Fprintf(os.Stderr, "release storage process lock: %v\\n", err) }
	}()
	engine, err := couchbasestorage.Open(*storageDir, *storageName)
	if err != nil {
		fail("open Couchbase Lite database: %v", err)
	}
	defer func() {
		if err := engine.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "close Couchbase Lite database: %v\n", err)
		}
	}()
	accounts := engine.Accounts()

	imported, err := importLegacyAccounts(ctx, source, accounts)
	if err != nil {
		fail("%v", err)
	}
	count, err := accounts.Count(ctx)
	if err != nil {
		fail("verify Couchbase Lite account count: %v", err)
	}
	if count < imported {
		fail("account verification failed: imported %d rows but Couchbase Lite contains %d accounts", imported, count)
	}
	fmt.Printf("Imported %d legacy account records; Couchbase Lite now contains %d accounts.\n", imported, count)
}

func importLegacyAccounts(ctx context.Context, source *sql.DB, accounts *couchbasestorage.AccountStore) (int, error) {
	rows, err := source.QueryContext(ctx, `SELECT id, display_name, group_name, username,
		COALESCE(password_hash, ''), COALESCE(public_key, ''), perms, disabled,
		CAST(created_at AS TEXT)
		FROM sftp_users ORDER BY id`)
	if err != nil {
		return 0, fmt.Errorf("read legacy account inventory: %w", err)
	}
	defer rows.Close()

	var imported int
	for rows.Next() {
		var (
			id int64
			displayName, groupName, username, passwordHash, publicKey, createdAtText string
			perms int64
			disabled bool
		)
		if err := rows.Scan(&id, &displayName, &groupName, &username, &passwordHash, &publicKey, &perms, &disabled, &createdAtText); err != nil {
			return imported, fmt.Errorf("read legacy account row %d: %w", imported+1, err)
		}
		if id <= 0 || int64(int(id)) != id {
			return imported, fmt.Errorf("legacy account has an unsupported ID %d", id)
		}
		if perms < 0 || perms > 255 {
			return imported, fmt.Errorf("legacy account %d has an invalid permission mask %d", id, perms)
		}
		createdAt, err := parseLegacyTimestamp(createdAtText)
		if err != nil {
			return imported, fmt.Errorf("legacy account %d has an invalid creation timestamp %q: %w", id, createdAtText, err)
		}
		account := couchbasestorage.Account{
			ID: int(id),
			DisplayName: displayName,
			GroupName: groupName,
			Username: username,
			PasswordHash: passwordHash,
			PublicKey: publicKey,
			Perms: uint8(perms),
			Disabled: disabled,
			CreatedAt: createdAt,
		}
		if err := accounts.Import(ctx, account); err != nil {
			return imported, fmt.Errorf("import legacy account %d (%s): %w", id, username, err)
		}
		imported++
	}
	if err := rows.Err(); err != nil {
		return imported, fmt.Errorf("iterate legacy account inventory: %w", err)
	}
	return imported, nil
}

func parseLegacyTimestamp(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, errors.New("timestamp is empty")
	}
	layouts := []string{
		time.RFC3339Nano,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999Z07",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05Z07",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported timestamp format")
}

func fail(format string, args ...any) {
	fmt.Fprintln(os.Stderr, "migrate-accounts: "+fmt.Sprintf(format, args...))
	os.Exit(1)
}
