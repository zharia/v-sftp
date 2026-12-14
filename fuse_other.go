//go:build !linux

package main

import "errors"

func runDatabaseFuse(store *UserStore, username, mountpoint string) error {
	return errors.New("the database FUSE adapter is available on Linux only")
}
