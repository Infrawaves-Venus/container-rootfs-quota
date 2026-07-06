package xfs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-logr/logr"
	"github.com/spf13/pflag"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestRegisterFlags(t *testing.T) {
	fs := pflag.NewFlagSet("xfs", pflag.ContinueOnError)
	RegisterFlags(fs)

	got, err := fs.GetString(flagBackingFsBlockDev)
	if err != nil {
		t.Fatalf("GetString(%q) failed: %v", flagBackingFsBlockDev, err)
	}
	if got != defaultBackingFsBlockDev {
		t.Fatalf("default backing fs block device = %q, want %q", got, defaultBackingFsBlockDev)
	}
}

func TestEnsureQuotaPathAssignsUniqueProjectIDAfterScanningHome(t *testing.T) {
	resetQuotaHooks(t)

	home := t.TempDir()
	targetPath := filepath.Join(home, "target")
	existingPath := filepath.Join(home, "existing")
	for _, dir := range []string{targetPath, existingPath} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%q) failed: %v", dir, err)
		}
	}

	projectIDs := map[string]uint32{
		home:         999,
		existingPath: 1000,
	}
	getProjectID = func(path string) (uint32, error) {
		return projectIDs[path], nil
	}
	setProjectID = func(path string, projectID uint32) error {
		if path != targetPath {
			t.Fatalf("setProjectID path = %q, want %q", path, targetPath)
		}
		if projectID != 1001 {
			t.Fatalf("projectID = %d, want 1001", projectID)
		}
		projectIDs[path] = projectID
		return nil
	}

	drv := &driver{logger: logr.Discard(), quotas: make(map[string]uint32)}
	if err := drv.EnsureQuotaPath(targetPath); err != nil {
		t.Fatalf("EnsureQuotaPath() error = %v", err)
	}
	if got := drv.quotas[targetPath]; got != 1001 {
		t.Fatalf("cached project id = %d, want 1001", got)
	}
}

func TestSetQuotaInitializesMissingProjectID(t *testing.T) {
	resetQuotaHooks(t)

	home := t.TempDir()
	targetPath := filepath.Join(home, "42")
	if err := os.MkdirAll(targetPath, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) failed: %v", targetPath, err)
	}

	projectIDs := map[string]uint32{home: 20}
	getProjectID = func(path string) (uint32, error) {
		return projectIDs[path], nil
	}
	setProjectID = func(path string, projectID uint32) error {
		if path != targetPath {
			t.Fatalf("setProjectID path = %q, want %q", path, targetPath)
		}
		if projectID != 21 {
			t.Fatalf("projectID = %d, want 21", projectID)
		}
		projectIDs[path] = projectID
		return nil
	}
	setQuotaByProjID = func(backingFsBlockDev string, projectID uint32, size uint64) error {
		if backingFsBlockDev != "/dev/test" {
			t.Fatalf("backingFsBlockDev = %q, want /dev/test", backingFsBlockDev)
		}
		if projectID != 21 {
			t.Fatalf("projectID = %d, want 21", projectID)
		}
		if size != 8192 {
			t.Fatalf("size = %d, want 8192", size)
		}
		return nil
	}

	drv := &driver{backingFsBlockDev: "/dev/test", logger: logr.Discard(), quotas: make(map[string]uint32)}
	if err := drv.SetQuota(targetPath, resource.NewQuantity(8192, resource.BinarySI)); err != nil {
		t.Fatalf("SetQuota() error = %v", err)
	}
}

func TestEnsureQuotaPathInitializesExistingTree(t *testing.T) {
	resetQuotaHooks(t)

	root := t.TempDir()
	dirPath := filepath.Join(root, "existing-dir")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatalf("mkdir existing dir: %v", err)
	}
	filePath := filepath.Join(root, "existing-file")
	if err := os.WriteFile(filePath, []byte("data"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}
	nestedFilePath := filepath.Join(dirPath, "nested-file")
	if err := os.WriteFile(nestedFilePath, []byte("nested"), 0o600); err != nil {
		t.Fatalf("write nested file: %v", err)
	}

	projectIDs := map[string]uint32{
		filepath.Dir(root): 299,
	}
	getProjectID = func(path string) (uint32, error) {
		return projectIDs[path], nil
	}

	var dirAssignments []string
	setProjectID = func(path string, projectID uint32) error {
		if projectID != 300 {
			t.Fatalf("projectID = %d, want 300", projectID)
		}
		projectIDs[path] = projectID
		dirAssignments = append(dirAssignments, path)
		return nil
	}

	var fileAssignments []string
	setFileProjectID = func(path string, projectID uint32) error {
		if projectID != 300 {
			t.Fatalf("projectID = %d, want 300", projectID)
		}
		fileAssignments = append(fileAssignments, path)
		return nil
	}

	drv := &driver{logger: logr.Discard(), quotas: make(map[string]uint32)}
	if err := drv.EnsureQuotaPath(root); err != nil {
		t.Fatalf("EnsureQuotaPath() error = %v", err)
	}

	wantDirs := []string{root, dirPath}
	if !slices.Equal(dirAssignments, wantDirs) {
		t.Fatalf("dir assignments = %v, want %v", dirAssignments, wantDirs)
	}
	wantFiles := []string{nestedFilePath, filePath}
	slices.Sort(fileAssignments)
	slices.Sort(wantFiles)
	if !slices.Equal(fileAssignments, wantFiles) {
		t.Fatalf("file assignments = %v, want %v", fileAssignments, wantFiles)
	}
	if got := drv.quotas[root]; got != 300 {
		t.Fatalf("cached project id = %d, want 300", got)
	}
}

func TestEnsureQuotaPathReturnsExistingTreeError(t *testing.T) {
	resetQuotaHooks(t)

	root := t.TempDir()
	filePath := filepath.Join(root, "existing-file")
	if err := os.WriteFile(filePath, []byte("data"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}

	projectIDs := map[string]uint32{
		filepath.Dir(root): 300,
	}
	getProjectID = func(path string) (uint32, error) {
		return projectIDs[path], nil
	}
	setProjectID = func(path string, projectID uint32) error {
		if path != root {
			t.Fatalf("setProjectID path = %q, want %q", path, root)
		}
		if projectID != 301 {
			t.Fatalf("projectID = %d, want 301", projectID)
		}
		projectIDs[path] = projectID
		return nil
	}
	wantErr := errors.New("boom")
	setFileProjectID = func(path string, projectID uint32) error {
		if path != filePath {
			t.Fatalf("setFileProjectID path = %q, want %q", path, filePath)
		}
		if projectID != 301 {
			t.Fatalf("projectID = %d, want 301", projectID)
		}
		return wantErr
	}

	drv := &driver{logger: logr.Discard(), quotas: make(map[string]uint32)}
	err := drv.EnsureQuotaPath(root)
	if err == nil {
		t.Fatal("expected error when propagating project ID to existing tree")
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("EnsureQuotaPath() error = %v, want %v", err, wantErr)
	}
}

func TestApplyProjectIDToExistingTreeSkipsSymlinks(t *testing.T) {
	resetQuotaHooks(t)

	root := t.TempDir()
	dirPath := filepath.Join(root, "existing-dir")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatalf("mkdir existing dir: %v", err)
	}
	filePath := filepath.Join(root, "existing-file")
	if err := os.WriteFile(filePath, []byte("data"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}
	linkPath := filepath.Join(root, "existing-link")
	if err := os.Symlink(filePath, linkPath); err != nil {
		t.Fatalf("symlink existing file: %v", err)
	}

	var gotDirs []string
	setProjectID = func(path string, _ uint32) error {
		gotDirs = append(gotDirs, path)
		return nil
	}
	var gotFiles []string
	setFileProjectID = func(path string, _ uint32) error {
		gotFiles = append(gotFiles, path)
		return nil
	}

	if err := applyProjectIDToExistingTree(root, 400); err != nil {
		t.Fatalf("applyProjectIDToExistingTree() error = %v", err)
	}

	if !slices.Equal(gotDirs, []string{dirPath}) {
		t.Fatalf("dir assignments = %v, want [%s]", gotDirs, dirPath)
	}
	if !slices.Equal(gotFiles, []string{filePath}) {
		t.Fatalf("file assignments = %v, want [%s]", gotFiles, filePath)
	}
}

func resetQuotaHooks(t *testing.T) {
	t.Helper()

	prevGetProjectID := getProjectID
	prevSetProjectID := setProjectID
	prevGetQuotaByProjID := getQuotaByProjID
	prevSetQuotaByProjID := setQuotaByProjID
	prevHasQuotaSupport := hasQuotaSupport
	prevReadDir := readDir
	prevWalkDirPath := walkDirPath
	prevSetFileProjectID := setFileProjectID
	prevPopulateProjectID := populateProjectID
	prevProjectQuotaState := projectQuotaState

	projectQuotaState = newProjectQuotaState()
	t.Cleanup(func() {
		getProjectID = prevGetProjectID
		setProjectID = prevSetProjectID
		getQuotaByProjID = prevGetQuotaByProjID
		setQuotaByProjID = prevSetQuotaByProjID
		hasQuotaSupport = prevHasQuotaSupport
		readDir = prevReadDir
		walkDirPath = prevWalkDirPath
		setFileProjectID = prevSetFileProjectID
		populateProjectID = prevPopulateProjectID
		projectQuotaState = prevProjectQuotaState
	})
}
