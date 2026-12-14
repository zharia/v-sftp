package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/ssh"
)

// loadOrCreateHostKey loads the configured SSH host key or creates a new one.
// Existing keys are never followed through a symlink, and newly created keys
// are published with O_EXCL and mode 0600 so concurrent starts cannot replace
// one another's identity.
func loadOrCreateHostKey(path string) (ssh.Signer, error) {
	if path == "" {
		return nil, errors.New("host key path is empty")
	}

	for {
		info, err := os.Lstat(path)
		switch {
		case err == nil:
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("host key path %q must not be a symlink", path)
			}
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("host key path %q is not a regular file", path)
			}

			file, err := os.Open(path)
			if err != nil {
				return nil, fmt.Errorf("open host key: %w", err)
			}
			openedInfo, statErr := file.Stat()
			if statErr != nil || !os.SameFile(info, openedInfo) {
				_ = file.Close()
				if statErr != nil {
					return nil, fmt.Errorf("stat opened host key: %w", statErr)
				}
				return nil, fmt.Errorf("host key path %q changed while opening", path)
			}
			if info.Mode().Perm()&0077 != 0 {
				_ = file.Close()
				return nil, fmt.Errorf("host key %q has insecure permissions %04o; require 0600", path, info.Mode().Perm())
			}
			data, readErr := io.ReadAll(file)
			closeErr := file.Close()
			if readErr != nil {
				return nil, fmt.Errorf("read host key: %w", readErr)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("close host key: %w", closeErr)
			}
			signer, err := ssh.ParsePrivateKey(data)
			if err != nil {
				return nil, fmt.Errorf("parse host key %q: %w", path, err)
			}
			return signer, nil

		case errors.Is(err, os.ErrNotExist):
			_, privateKey, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				return nil, fmt.Errorf("generate Ed25519 host key: %w", err)
			}
			der, err := x509.MarshalPKCS8PrivateKey(privateKey)
			if err != nil {
				return nil, fmt.Errorf("encode host key: %w", err)
			}
			data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

			file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("create host key %q: %w", path, err)
			}
			if _, err := file.Write(data); err != nil {
				_ = file.Close()
				return nil, fmt.Errorf("write host key %q: %w", path, err)
			}
			if err := file.Sync(); err != nil {
				_ = file.Close()
				return nil, fmt.Errorf("sync host key %q: %w", path, err)
			}
			if err := file.Close(); err != nil {
				return nil, fmt.Errorf("close host key %q: %w", path, err)
			}
			if err := syncHostKeyDirectory(path); err != nil {
				return nil, fmt.Errorf("sync host key directory: %w", err)
			}
			signer, err := ssh.ParsePrivateKey(data)
			if err != nil {
				return nil, fmt.Errorf("parse newly generated host key: %w", err)
			}
			return signer, nil

		default:
			return nil, fmt.Errorf("inspect host key path %q: %w", path, err)
		}
	}
}
