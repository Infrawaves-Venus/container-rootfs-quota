package projectquota

import (
	"errors"
	"io/fs"
	"testing"
)

// fakeDirEntry is a minimal fs.DirEntry used to drive ApplyProjectIDToTree
// without touching a real filesystem.
type fakeDirEntry struct {
	name string
	mode fs.FileMode
}

func (e fakeDirEntry) Name() string               { return e.name }
func (e fakeDirEntry) IsDir() bool                { return e.mode.IsDir() }
func (e fakeDirEntry) Type() fs.FileMode          { return e.mode.Type() }
func (e fakeDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

// walkEntry pairs a path with the entry and per-entry error that the fake
// WalkFunc should hand to the callback.
type walkEntry struct {
	path  string
	entry fs.DirEntry
	err   error
}

// fakeWalk returns a WalkFunc that replays the supplied entries in order.
func fakeWalk(entries []walkEntry) WalkFunc {
	return func(_ string, fn fs.WalkDirFunc) error {
		for _, e := range entries {
			if err := fn(e.path, e.entry, e.err); err != nil {
				return err
			}
		}
		return nil
	}
}

// recordingDirOps records the SetProjectID / SetFileProjectID calls it receives.
type recordingDirOps struct {
	dirs  []string
	files []string
	err   error
}

func (o *recordingDirOps) SetProjectID(path string, _ uint32) error {
	o.dirs = append(o.dirs, path)
	return o.err
}

func (o *recordingDirOps) SetFileProjectID(path string, _ uint32) error {
	o.files = append(o.files, path)
	return o.err
}

func TestApplyProjectIDToTree(t *testing.T) {
	const root = "/data/home/proj"

	entries := []walkEntry{
		// root itself is skipped
		{path: root, entry: fakeDirEntry{name: "proj", mode: fs.ModeDir}},
		// a subdirectory gets SetProjectID
		{path: root + "/sub", entry: fakeDirEntry{name: "sub", mode: fs.ModeDir}},
		// a regular file gets SetFileProjectID
		{path: root + "/sub/file.txt", entry: fakeDirEntry{name: "file.txt", mode: 0}},
		// a symlink is skipped
		{path: root + "/link", entry: fakeDirEntry{name: "link", mode: fs.ModeSymlink}},
		// a non-regular special file (e.g. socket) is skipped
		{path: root + "/sock", entry: fakeDirEntry{name: "sock", mode: fs.ModeSocket}},
	}

	ops := &recordingDirOps{}
	if err := ApplyProjectIDToTree(fakeWalk(entries), ops, root, 42); err != nil {
		t.Fatalf("ApplyProjectIDToTree() error = %v", err)
	}

	wantDirs := []string{root + "/sub"}
	if len(ops.dirs) != len(wantDirs) || ops.dirs[0] != wantDirs[0] {
		t.Errorf("dirs = %v, want %v", ops.dirs, wantDirs)
	}
	wantFiles := []string{root + "/sub/file.txt"}
	if len(ops.files) != len(wantFiles) || ops.files[0] != wantFiles[0] {
		t.Errorf("files = %v, want %v", ops.files, wantFiles)
	}
}

func TestApplyProjectIDToTreePropagatesWalkError(t *testing.T) {
	const root = "/data/home/proj"
	walkErr := errors.New("walk boom")

	entries := []walkEntry{
		{path: root + "/sub", entry: fakeDirEntry{name: "sub", mode: fs.ModeDir}, err: walkErr},
	}

	ops := &recordingDirOps{}
	err := ApplyProjectIDToTree(fakeWalk(entries), ops, root, 1)
	if !errors.Is(err, walkErr) {
		t.Fatalf("error = %v, want %v", err, walkErr)
	}
	if len(ops.dirs) != 0 || len(ops.files) != 0 {
		t.Errorf("ops should not be called on walk error, got dirs=%v files=%v", ops.dirs, ops.files)
	}
}

func TestApplyProjectIDToTreePropagatesOpsError(t *testing.T) {
	const root = "/data/home/proj"
	opsErr := errors.New("set boom")

	entries := []walkEntry{
		{path: root + "/sub", entry: fakeDirEntry{name: "sub", mode: fs.ModeDir}},
	}

	ops := &recordingDirOps{err: opsErr}
	err := ApplyProjectIDToTree(fakeWalk(entries), ops, root, 1)
	if !errors.Is(err, opsErr) {
		t.Fatalf("error = %v, want %v", err, opsErr)
	}
}

func TestHomePath(t *testing.T) {
	tests := []struct {
		target string
		want   string
	}{
		{target: "/data/docker/overlay2/abc/diff", want: "/data/docker/overlay2/abc"},
		{target: "/var/lib/foo", want: "/var/lib"},
	}
	for _, tt := range tests {
		if got := HomePath(tt.target); got != tt.want {
			t.Errorf("HomePath(%q) = %q, want %q", tt.target, got, tt.want)
		}
	}
}
