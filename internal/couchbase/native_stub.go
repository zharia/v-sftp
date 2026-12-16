//go:build !linux || !cgo

package couchbase

import "errors"

var ErrUnavailable = errors.New("Couchbase Lite C requires Linux, CGO, and the Couchbase Lite C development/runtime libraries")

type Database struct{}
type Reader struct{}

func Open(string, string) (*Database, error) { return nil, ErrUnavailable }
func (*Database) Close() error { return nil }
func (*Database) Begin() error { return ErrUnavailable }
func (*Database) End(bool) error { return ErrUnavailable }
func (*Database) GetJSON(string) ([]byte, bool, error) { return nil, false, ErrUnavailable }
func (*Database) PutJSON(string, []byte) error { return ErrUnavailable }
func (*Database) Delete(string) (bool, error) { return false, ErrUnavailable }
func (*Database) CreateBlob([]byte) ([]byte, error) { return nil, ErrUnavailable }
func (*Database) OpenReader(string) (*Reader, []byte, bool, error) { return nil, nil, false, ErrUnavailable }
func (*Reader) ReadChunk(uint64, uint64, []byte) (int, error) { return 0, ErrUnavailable }
func (*Reader) Close() {}
