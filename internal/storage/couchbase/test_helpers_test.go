package couchbase

import (
	"os"
	"path/filepath"
	"testing"
)

// privateStorageTempDir mirrors the production 0700 account-store root.
// testing.T.TempDir itself is intentionally not assumed to have that mode.
func privateStorageTempDir(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "storage")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	return root
}
