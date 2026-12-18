package main

import (
	"os"
	"path/filepath"
	"testing"
)

// privateTestStorageDir mirrors the production 0700 storage-root contract.
func privateTestStorageDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "storage")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}
