package main

import (
	"errors"
	"os"
	"testing"
)

func TestVirtualPathRejectsEveryParentComponent(t *testing.T) {
	for _, input := range []string{"../escape", "nested/../escape", "/../../etc", "nested/.."} {
		if _, err := virtualPath(input); !errors.Is(err, os.ErrPermission) {
			t.Errorf("virtualPath(%q) error = %v, want permission denied", input, err)
		}
	}
}

func TestVirtualPathKeepsAbsolutePathsInsideVirtualRoot(t *testing.T) {
	for input, want := range map[string]string{
		"/": ".",
		"/nested/file.bin": "nested/file.bin",
		"nested//file.bin": "nested/file.bin",
		"./nested/file.bin": "nested/file.bin",
		"nested\\file.bin": "nested\\file.bin",
	} {
		got, err := virtualPath(input)
		if err != nil {
			t.Errorf("virtualPath(%q): %v", input, err)
			continue
		}
		if got != want {
			t.Errorf("virtualPath(%q) = %q, want %q", input, got, want)
		}
	}
}
