package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// openUserFilesystemRoot opens the user's virtual root beneath BASE_FS_ROOT.
// All subsequent filesystem operations must be performed relative to the
// returned os.Root; absolute-path checks followed by ordinary os calls are
// vulnerable to symlink and rename races.
func openUserFilesystemRoot(user *User) (*os.Root, error) {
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
		base.Close()
		return nil, err
	}
	rel, err := filepath.Rel(baseAbs, userAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		rel = user.Username
		userAbs = filepath.Join(baseAbs, rel)
	}
	if rel == "." {
		// A user's root may not be the shared base directory itself.
		base.Close()
		return nil, errors.New("user root cannot be the shared filesystem base")
	}
	if err := base.MkdirAll(rel, 0750); err != nil {
		base.Close()
		return nil, err
	}
	root, err := base.OpenRoot(rel)
	base.Close()
	if err != nil {
		return nil, err
	}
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
	return req, nil
}
