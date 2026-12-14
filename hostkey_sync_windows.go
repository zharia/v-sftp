//go:build windows

package main

// Windows does not expose directory fsync through the portable os package.
// The key file itself is flushed before this platform-specific no-op.
func syncHostKeyDirectory(string) error { return nil }
