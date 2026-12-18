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

func TestVirtualPathRejectsNULAndDoesNotDecodePercentEscapes(t *testing.T) {
	if _, err := virtualPath("nested/\x00payload"); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("NUL path error = %v, want invalid argument", err)
	}
	got, err := virtualPath("%2e%2e/secret")
	if err != nil || got != "%2e%2e/secret" {
		t.Fatalf("percent-encoded-looking name = %q err=%v; SFTP paths are not URL-decoded", got, err)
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
