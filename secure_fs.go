package main

import (
	"errors"
	"os"
	"path/filepath"
	"fmt"
	"strings"
)

// openUserFilesystemRoot opens the user's virtual root beneath BASE_FS_ROOT.
// All subsequent filesystem operations must be performed relative to the
// returned os.Root; absolute-path checks followed by ordinary os calls are
// vulnerable to symlink and rename races.
// openUserFilesystemRoot opens the user's virtual root beneath BASE_FS_ROOT.
// All filesystem operations are performed relative to the returned os.Root.
func openUserFilesystemRoot(user *User) (*os.Root, error) {
	return openUserFilesystemRootWithPolicy(user, true)
}

// openExistingUserFilesystemRoot is the read-only portal variant. It uses
// exactly the same path resolution and confinement as SFTP, but never creates
// a missing user directory.
func openExistingUserFilesystemRoot(user *User) (*os.Root, error) {
	return openUserFilesystemRootWithPolicy(user, false)
}

func openUserFilesystemRootWithPolicy(user *User, provision bool) (*os.Root, error) {
	if user == nil || strings.TrimSpace(user.Username) == "" || user.Username == "." || user.Username == ".." || filepath.Base(user.Username) != user.Username || strings.ContainsAny(user.Username, `/\\`) {
		return nil, errors.New("invalid user filesystem identity")
	}

	basePath := getEnvOrDefault("BASE_FS_ROOT", "./data/fs")
	baseAbs, err := filepath.Abs(basePath)
	if err != nil {
		return nil, err
	}
	base, err := os.OpenRoot(baseAbs)
	if err != nil {
		return nil, err
	}

	userPath := filepath.FromSlash(strings.TrimSpace(user.RootPath))
	if userPath == "" {
		userPath = filepath.Join(baseAbs, user.Username)
	}
	userAbs, err := filepath.Abs(userPath)
	if err != nil {
		_ = base.Close()
		return nil, err
	}
	rel, err := filepath.Rel(baseAbs, userAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		rel = user.Username
		userAbs = filepath.Join(baseAbs, rel)
	}
	if rel == "." {
		_ = base.Close()
		return nil, errors.New("user root cannot be the shared filesystem base")
	}

	current := base
	var owned []*os.Root
	for _, component := range strings.Split(rel, string(filepath.Separator)) {
		if component == "" || component == "." {
			continue
		}
		info, statErr := current.Lstat(component)
		if os.IsNotExist(statErr) && provision {
			if mkdirErr := current.Mkdir(component, 0750); mkdirErr != nil && !os.IsExist(mkdirErr) {
				for _, opened := range owned { _ = opened.Close() }
				_ = base.Close()
				return nil, mkdirErr
			}
			info, statErr = current.Lstat(component)
		}
		if statErr != nil {
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			return nil, statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			return nil, errors.New("user root path contains a symlink or non-directory component")
		}
		next, openErr := current.OpenRoot(component)
		if openErr != nil {
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			return nil, openErr
		}
		openedInfo, statErr := next.Stat(".")
		if statErr != nil || !os.SameFile(info, openedInfo) {
			_ = next.Close()
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			if statErr != nil { return nil, statErr }
			return nil, errors.New("user root changed while it was being opened")
		}
		owned = append(owned, next)
		current = next
	}
	if len(owned) == 0 {
		_ = base.Close()
		return nil, errors.New("user root cannot be the shared filesystem base")
	}
	root := owned[len(owned)-1]
	for _, opened := range owned[:len(owned)-1] { _ = opened.Close() }
	_ = base.Close()
	user.RootPath = userAbs
	return root, nil
}

// virtualPath converts an SFTP path to a relative path for os.Root methods.
// SFTP absolute paths are virtual-root-relative. Traversal and volume paths
// are rejected rather than silently normalised.
func virtualPath(requested string) (string, error) {
	if strings.IndexByte(requested, 0) >= 0 {
		return "", os.ErrInvalid
	}
	req := filepath.FromSlash(requested)
	if filepath.VolumeName(req) != "" {
		return "", os.ErrPermission
	}
	req = strings.TrimLeft(req, string(filepath.Separator))
	req = filepath.Clean(req)
	if req == "." || req == string(filepath.Separator) || req == "" {
		return ".", nil
	}
	if req == ".." || strings.HasPrefix(req, ".."+string(filepath.Separator)) || filepath.IsAbs(req) {
		return "", os.ErrPermission
	}
	for _, component := range strings.Split(filepath.ToSlash(req), "/") {
		if strings.HasPrefix(component, atomicUploadTempPrefix) { return "", os.ErrPermission }
	}
	return req, nil
}


// createUserFilesystemRoot provisions a previously unused, username-scoped
// directory beneath BASE_FS_ROOT without following symlinks or adopting an
// existing directory left by another account.
func createUserFilesystemRoot(username string) (string, error) {
	if username == "" || username == "." || username == ".." || filepath.Base(username) != username || strings.ContainsAny(username, `/\\`) {
		return "", errors.New("invalid user filesystem identity")
	}
	baseAbs, err := filepath.Abs(getEnvOrDefault("BASE_FS_ROOT", "./data/fs"))
	if err != nil { return "", err }
	base, err := os.OpenRoot(baseAbs)
	if err != nil { return "", fmt.Errorf("open configured filesystem base: %w", err) }
	defer base.Close()
	if err := base.Mkdir(username, 0750); err != nil {
		if errors.Is(err, os.ErrExist) { return "", errors.New("user filesystem directory already exists; refusing to adopt it") }
		return "", fmt.Errorf("create user filesystem directory: %w", err)
	}
	root, err := base.OpenRoot(username)
	if err != nil {
		_ = base.Remove(username)
		return "", err
	}
	info, err := root.Stat(".")
	if err != nil || !info.IsDir() {
		root.Close()
		_ = base.Remove(username)
		if err != nil { return "", err }
		return "", errors.New("new user filesystem root is not a directory")
	}
	if err := root.Close(); err != nil { return "", err }
	return filepath.Join(baseAbs, username), nil
}


// openExistingUserFilesystemRoot opens an already-provisioned user root without
// creating directories. Browser portal reads must never provision storage as a
// side effect of browsing.
func openExistingUserFilesystemRoot(user *User) (*os.Root, error) {
	if user == nil || strings.TrimSpace(user.Username) == "" || user.Username == "." || user.Username == ".." || filepath.Base(user.Username) != user.Username || strings.ContainsRune(user.Username, 92) || strings.ContainsRune(user.Username, 47) {
		return nil, errors.New("invalid user filesystem identity")
	}
	baseAbs, err := filepath.Abs(getEnvOrDefault("BASE_FS_ROOT", "./data/fs"))
	if err != nil { return nil, err }
	base, err := os.OpenRoot(baseAbs)
	if err != nil { return nil, err }
	userPath := filepath.FromSlash(strings.TrimSpace(user.RootPath))
	if userPath == "" { userPath = filepath.Join(baseAbs, user.Username) }
	userAbs, err := filepath.Abs(userPath)
	if err != nil { _ = base.Close(); return nil, err }
	rel, err := filepath.Rel(baseAbs, userAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		rel = user.Username
	}
	if rel == "." { _ = base.Close(); return nil, errors.New("user root cannot be the shared filesystem base") }
	current := base
	owned := make([]*os.Root, 0)
	for _, component := range strings.Split(rel, string(filepath.Separator)) {
		if component == "" || component == "." { continue }
		info, statErr := current.Lstat(component)
		if statErr != nil {
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			return nil, statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			return nil, errors.New("user root path contains a symlink or non-directory component")
		}
		next, openErr := current.OpenRoot(component)
		if openErr != nil {
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			return nil, openErr
		}
		openedInfo, statErr := next.Stat(".")
		if statErr != nil || !os.SameFile(info, openedInfo) {
			_ = next.Close()
			for _, opened := range owned { _ = opened.Close() }
			_ = base.Close()
			if statErr != nil { return nil, statErr }
			return nil, errors.New("user root changed while it was being opened")
		}
		owned = append(owned, next)
		current = next
	}
	if len(owned) == 0 { _ = base.Close(); return nil, errors.New("user root cannot be the shared filesystem base") }
	root := owned[len(owned)-1]
	for _, opened := range owned[:len(owned)-1] { _ = opened.Close() }
	_ = base.Close()
	return root, nil
}
