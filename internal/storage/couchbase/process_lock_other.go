//go:build !linux

package couchbase

import "errors"

func acquireProcessLock(string) (func() error, error) {
	return nil, errors.New("Couchbase Lite filesystem storage is supported only on Linux")
}
