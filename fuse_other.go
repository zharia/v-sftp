//go:build !linux

package main

import (
	"errors"
	cblstorage "codelabs.co.zm/v-sftp/internal/storage/couchbase"
)

func runDatabaseFuse(store *UserStore, username, mountpoint string) error {
	return errors.New("the database FUSE adapter is available on Linux only")
}

func runCouchbaseFuse(store *UserStore, engine *cblstorage.Engine, username, mountpoint string) error {
	return errors.New("the Couchbase Lite FUSE adapter is available on Linux only")
}
