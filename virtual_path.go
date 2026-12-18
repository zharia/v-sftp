package main

import (
	"os"
	"path/filepath"
	"strings"
)

// virtualPath converts an SFTP path into an account-relative path. Absolute
// SFTP paths are virtual-root-relative; traversal and volume paths are denied.
func virtualPath(requested string) (string, error) {
	if strings.IndexByte(requested, 0) >= 0 { return "", os.ErrInvalid }
	req := filepath.FromSlash(requested)
	if filepath.VolumeName(req) != "" { return "", os.ErrPermission }
	// Reject every parent component, not merely paths that happen to escape
	// the root after cleaning. This keeps aliases such as a/../b out of the
	// protocol namespace and makes confinement unambiguous.
	for _, component := range strings.Split(req, string(filepath.Separator)) {
		if component == ".." { return "", os.ErrPermission }
	}
	req = strings.TrimLeft(req, string(filepath.Separator))
	req = filepath.Clean(req)
	if req == "." || req == string(filepath.Separator) || req == "" { return ".", nil }
	if req == ".." || strings.HasPrefix(req, ".."+string(filepath.Separator)) || filepath.IsAbs(req) { return "", os.ErrPermission }
	return req, nil
}
