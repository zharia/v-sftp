//go:build linux

package main

import "golang.org/x/sys/unix"

func diskCapacity(path string) (totalBytes, availableBytes, totalInodes, availableInodes uint64, err error) {
	var stat unix.Statfs_t
	if err = unix.Statfs(path, &stat); err != nil {
		return 0, 0, 0, 0, err
	}
	blockSize := uint64(stat.Bsize)
	return uint64(stat.Blocks) * blockSize,
		uint64(stat.Bavail) * blockSize,
		uint64(stat.Files),
		uint64(stat.Ffree),
		nil
}
