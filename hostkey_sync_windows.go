//go:build windows

package main

import "os"

// Windows does not expose directory fsync through the portable os package.
// The key file itself is flushed before this platform-specific no-op.
func syncHostKeyDirectory(string) error { return nil }

// Windows does not expose portable directory fsync through os.Root.
func syncRootDirectory(*os.Root, string) error { return nil }
