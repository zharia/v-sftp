//go:build !linux

package main

import (
	"errors"

	compactstorage "codelabs.co.zm/v-sftp/internal/storage/compactfs"
)

func runCompactFSFuse(store *UserStore, manager *compactstorage.Manager, username, mountpoint string) error {
	return errors.New("the CompactFS FUSE adapter is available on Linux only")
}
