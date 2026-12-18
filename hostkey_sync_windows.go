//go:build !unix

package main

import "os"

// Windows does not expose directory fsync through the portable os package.
// The key file itself is flushed before this platform-specific no-op.
func syncHostKeyDirectory(string) error { return nil }

// Windows does not expose portable directory fsync through os.Root.
func syncRootDirectory(*os.Root, string) error { return nil }


// openHostKeyNoFollow uses the platform's ordinary file open where O_NOFOLLOW
// is unavailable. Production support is Linux; Unix builds use the kernel
// no-follow open in hostkey_sync_unix.go.
func openHostKeyNoFollow(path string) (*os.File, error) { return os.Open(path) }
