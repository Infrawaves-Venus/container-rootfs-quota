package projectquota

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrProjectIDNotSet is returned by drivers when a path is expected to already
// carry a project ID but does not.
var ErrProjectIDNotSet = errors.New("project id not set")

// DirOps is the filesystem-specific seam used by ApplyProjectIDToTree. Drivers
// supply the concrete project-ID setters (typically forwarding to the shared
// quota package).
type DirOps interface {
	// SetProjectID assigns projectID to a directory.
	SetProjectID(path string, projectID uint32) error
	// SetFileProjectID assigns projectID to a regular file.
	SetFileProjectID(path string, projectID uint32) error
}

// WalkFunc matches filepath.WalkDir and is the seam drivers inject so the walk
// can be intercepted in tests.
type WalkFunc func(root string, fn fs.WalkDirFunc) error

// ApplyProjectIDToTree walks rootPath and assigns projectID to every directory
// and regular file beneath it. The root itself is skipped (the caller assigns
// it), symlinks are skipped, and non-regular files are ignored. The walk is
// performed via the supplied walk function (typically filepath.WalkDir).
func ApplyProjectIDToTree(walk WalkFunc, ops DirOps, rootPath string, projectID uint32) error {
	return walk(rootPath, func(currentPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if currentPath == rootPath {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			return ops.SetProjectID(currentPath, projectID)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		return ops.SetFileProjectID(currentPath, projectID)
	})
}

// HomePath returns the directory that owns targetPath, i.e. the home under
// which project IDs are allocated.
func HomePath(targetPath string) string {
	return filepath.Dir(targetPath)
}
