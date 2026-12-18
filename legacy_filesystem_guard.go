package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	couchbasestorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

// rejectUnmigratedLegacyFilesystem prevents an upgrade from silently exposing
// empty CompactFS homes while user data remains in the former Couchbase
// filesystem. Run the offline migration utility before starting the daemon.
func rejectUnmigratedLegacyFilesystem(ctx context.Context, engine *couchbasestorage.Engine) error {
	if engine == nil {
		return fmt.Errorf("legacy filesystem check requires an open Couchbase account engine")
	}
	accounts, err := engine.Accounts().List(ctx)
	if err != nil {
		return fmt.Errorf("inspect legacy Couchbase filesystem accounts: %w", err)
	}
	for _, account := range accounts {
		filesystem := engine.ForUser(account.ID)
		entries, err := filesystem.List(ctx, ".")
		if err != nil {
			if errors.Is(err, os.ErrNotExist) { continue }
			return fmt.Errorf("inspect legacy filesystem for account %d (%s): %w", account.ID, account.Username, err)
		}
		if len(entries) != 0 {
			return fmt.Errorf(
				"legacy Couchbase filesystem data detected for account %d (%s); stop v-sftp and run v-sftp-migrate-filesystem --source-db-dir %q --source-db-name %q --destination-dir %q before starting the CompactFS-backed daemon",
				account.ID,
				account.Username,
				getEnvOrDefault("STORAGE_DB_DIR", "./data/storage"),
				getEnvOrDefault("STORAGE_DB_NAME", "v-sftp"),
				getEnvOrDefault("FILESYSTEM_STORAGE_DIR", "./data/filesystems"),
			)
		}
	}
	return nil
}
