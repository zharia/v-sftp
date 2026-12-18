package main

import "testing"

func TestRequiredProcessFileLimit(t *testing.T) {
	got, err := requiredProcessFileLimit(32)
	if err != nil { t.Fatal(err) }
	const want = uint64(32*(256+2) + 256 + 512)
	if got != want { t.Fatalf("required file limit=%d want=%d", got, want) }
}

func TestValidateProcessFileLimit(t *testing.T) {
	if err := validateProcessFileLimit(32, 65536); err != nil {
		t.Fatalf("65536 descriptor soft limit should support 32 volumes: %v", err)
	}
	if err := validateProcessFileLimit(32, 1024); err == nil {
		t.Fatal("1024 descriptor soft limit must reject 32 volumes")
	}
	if err := validateProcessFileLimit(2, 1024); err == nil {
		t.Fatal("1024 descriptor soft limit must reject two volumes")
	}
	if err := validateProcessFileLimit(2, 2048); err != nil {
		t.Fatalf("2048 descriptor soft limit should support two volumes: %v", err)
	}
	if _, err := requiredProcessFileLimit(0); err == nil {
		t.Fatal("zero open-volume limit was accepted")
	}
	if _, err := requiredProcessFileLimit(int(^uint(0) >> 1)); err == nil {
		t.Fatal("overflowing open-volume limit was accepted")
	}
}
