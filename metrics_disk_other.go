//go:build !linux

package main

import "errors"

func diskCapacity(string) (uint64, uint64, uint64, uint64, error) {
	return 0, 0, 0, 0, errors.New("storage capacity metrics require Linux")
}
