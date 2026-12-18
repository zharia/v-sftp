//go:build !unix

package processlock

import "fmt"

// Acquire is unavailable on platforms without advisory flock semantics.
func Acquire(storageDir string) (func() error, error) {
	return nil, fmt.Errorf("exclusive storage process locking is unsupported on this platform")
}
