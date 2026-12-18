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
	"path/filepath"

	"golang.org/x/crypto/ssh"
)

// loadOrCreateHostKey loads the configured SSH host key or creates a new one.
// Existing keys are never followed through a symlink. New keys are written
// and synced under a private temporary name, then linked into place with an
// atomic no-replace operation so concurrent starts never observe partial data
// or replace one another's identity.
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

			file, err := openHostKeyNoFollow(path)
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

			created, err := publishHostKeyAtomically(path, data)
			if err != nil {
				return nil, fmt.Errorf("publish host key %q: %w", path, err)
			}
			if !created {
				// Another process won the no-replace publication race. Re-open
				// its complete key on the next iteration; never observe a file
				// while its creator is still writing it.
				continue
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

// publishHostKeyAtomically writes and syncs a private temporary file before
// linking it into the final name. os.Link is an atomic no-replace operation:
// readers see either no key or the complete key, and an existing identity is
// never overwritten. The temporary file is in the same directory/filesystem.
func publishHostKeyAtomically(path string, data []byte) (bool, error) {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return false, fmt.Errorf("create temporary key: %w", err)
	}
	tempPath := file.Name()
	cleanup := func() { _ = os.Remove(tempPath) }
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		cleanup()
		return false, fmt.Errorf("set temporary key permissions: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		cleanup()
		return false, fmt.Errorf("write temporary key: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		cleanup()
		return false, fmt.Errorf("sync temporary key: %w", err)
	}
	if err := file.Close(); err != nil {
		cleanup()
		return false, fmt.Errorf("close temporary key: %w", err)
	}
	if err := os.Link(tempPath, path); err != nil {
		cleanup()
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("publish without replacing an existing key: %w", err)
	}
	if err := os.Remove(tempPath); err != nil {
		return true, fmt.Errorf("remove temporary key link: %w", err)
	}
	if err := syncHostKeyDirectory(path); err != nil {
		return true, fmt.Errorf("sync host key directory: %w", err)
	}
	return true, nil
}
