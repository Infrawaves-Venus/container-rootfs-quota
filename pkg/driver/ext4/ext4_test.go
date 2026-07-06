package ext4

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/viper"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

func TestNewDriverRequiresBackingBlockDevice(t *testing.T) {
	t.Cleanup(viper.Reset)

	drv, err := NewDriver(logr.Discard())
	if err == nil {
		t.Fatal("expected error when backing filesystem block device is missing")
	}
	if drv != nil {
		t.Fatal("expected nil driver on missing backing filesystem block device")
	}
}

func TestNewDriverRejectsNonBlockDevice(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()
	t.Cleanup(viper.Reset)

	viper.Set(flagBackingFsBlockDev, "/tmp/not-a-device")
	statPath = func(string) (os.FileInfo, error) {
		return fakeFileInfo{mode: 0o644}, nil
	}

	drv, err := NewDriver(logr.Discard())
	if err == nil {
		t.Fatal("expected error for non-block-device backing path")
	}
	if drv != nil {
		t.Fatal("expected nil driver for non-block-device backing path")
	}
}

func TestNewDriverReturnsExt4Driver(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()
	t.Cleanup(viper.Reset)

	viper.Set(flagBackingFsBlockDev, "/dev/dm-0")
	statPath = func(string) (os.FileInfo, error) {
		return fakeFileInfo{mode: os.ModeDevice}, nil
	}
	checkQuotaSupport = func(string) (bool, error) {
		return true, nil
	}

	drv, err := NewDriver(logr.Discard())
	if err != nil {
		t.Fatalf("NewDriver() error = %v", err)
	}
	if drv == nil {
		t.Fatal("expected non-nil driver")
	}
}

func TestNewDriverRejectsDisabledProjectQuota(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()
	t.Cleanup(viper.Reset)

	viper.Set(flagBackingFsBlockDev, "/dev/dm-0")
	statPath = func(string) (os.FileInfo, error) {
		return fakeFileInfo{mode: os.ModeDevice}, nil
	}
	checkQuotaSupport = func(path string) (bool, error) {
		if path != "/dev/dm-0" {
			t.Fatalf("checkQuotaSupport path = %q, want /dev/dm-0", path)
		}
		return false, nil
	}

	drv, err := NewDriver(logr.Discard())
	if !errors.Is(err, types.ErrQuotaNotSupported) {
		t.Fatalf("NewDriver() error = %v, want ErrQuotaNotSupported", err)
	}
	if drv != nil {
		t.Fatal("expected nil driver when project quota is disabled")
	}
}

func TestNewDriverReturnsSupportCheckError(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()
	t.Cleanup(viper.Reset)

	viper.Set(flagBackingFsBlockDev, "/dev/dm-0")
	statPath = func(string) (os.FileInfo, error) {
		return fakeFileInfo{mode: os.ModeDevice}, nil
	}
	wantErr := fmt.Errorf("quotactl failed")
	checkQuotaSupport = func(path string) (bool, error) {
		if path != "/dev/dm-0" {
			t.Fatalf("checkQuotaSupport path = %q, want /dev/dm-0", path)
		}
		return false, wantErr
	}

	drv, err := NewDriver(logr.Discard())
	if !errors.Is(err, types.ErrQuotaNotSupported) {
		t.Fatalf("NewDriver() error = %v, want ErrQuotaNotSupported", err)
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("NewDriver() error = %v, want wrapped %v", err, wantErr)
	}
	if drv != nil {
		t.Fatal("expected nil driver when support check fails")
	}
}

func TestDriverGetQuotaReturnsProjectQuota(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	getProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("getProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		return 200, nil
	}
	getQuotaByProjID = func(backingFsBlockDev string, projectID uint32) (uint64, error) {
		if backingFsBlockDev != "/dev/dm-0" {
			t.Fatalf("backingFsBlockDev = %q, want /dev/dm-0", backingFsBlockDev)
		}
		if projectID != 200 {
			t.Fatalf("projectID = %d, want 200", projectID)
		}
		return 4096, nil
	}

	drv := &driver{backingFsBlockDev: "/dev/dm-0"}
	got, err := drv.GetQuota("/var/lib/container/rootfs")
	if err != nil {
		t.Fatalf("GetQuota() error = %v", err)
	}
	if got.Value() != 4096 {
		t.Fatalf("quota value = %d, want 4096", got.Value())
	}
}

func TestDriverGetQuotaRejectsUnsetProjectID(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	getProjectID = func(string) (uint32, error) {
		return 0, nil
	}

	drv := &driver{backingFsBlockDev: "/dev/dm-0"}
	_, err := drv.GetQuota("/var/lib/container/rootfs")
	if !errors.Is(err, errProjectIDNotSet) {
		t.Fatalf("GetQuota() error = %v, want errProjectIDNotSet", err)
	}
}

func TestDriverEnsureQuotaPathInitializesMissingProjectID(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	var getProjectIDCalls int
	getProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("getProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		getProjectIDCalls++
		if getProjectIDCalls == 1 {
			return 0, nil
		}
		return 300, nil
	}
	allocateProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("allocateProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		return 300, nil
	}
	setProjectID = func(path string, projectID uint32) error {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("setProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		if projectID != 300 {
			t.Fatalf("projectID = %d, want 300", projectID)
		}
		return nil
	}
	populateProjectID = func(path string, projectID uint32) error {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("populateProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		if projectID != 300 {
			t.Fatalf("projectID = %d, want 300", projectID)
		}
		return nil
	}

	drv := &driver{logger: logr.Discard()}
	if err := drv.EnsureQuotaPath("/var/lib/container/rootfs"); err != nil {
		t.Fatalf("EnsureQuotaPath() error = %v", err)
	}
	if getProjectIDCalls != 2 {
		t.Fatalf("getProjectID call count = %d, want 2", getProjectIDCalls)
	}
}

func TestDriverEnsureQuotaPathReconcilesExistingProjectID(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	var getProjectIDCalls int
	getProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("getProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		getProjectIDCalls++
		return 200, nil
	}
	allocateProjectID = func(string) (uint32, error) {
		t.Fatal("allocateProjectID should not be called when project ID already exists")
		return 0, nil
	}
	setProjectID = func(string, uint32) error {
		t.Fatal("setProjectID should not be called when project ID already exists")
		return nil
	}
	populateProjectID = func(string, uint32) error {
		t.Fatal("populateProjectID should not be called when project ID already exists")
		return nil
	}

	drv := &driver{logger: logr.Discard()}
	if err := drv.EnsureQuotaPath("/var/lib/container/rootfs"); err != nil {
		t.Fatalf("EnsureQuotaPath() error = %v", err)
	}
	if getProjectIDCalls != 1 {
		t.Fatalf("getProjectID call count = %d, want 1", getProjectIDCalls)
	}
}

func TestDriverSetQuotaWritesProjectQuota(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	getProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("getProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		return 200, nil
	}
	setProjectID = func(string, uint32) error {
		t.Fatal("setProjectID should not be called when project ID already exists")
		return nil
	}
	populateProjectID = func(string, uint32) error {
		t.Fatal("populateProjectID should not be called when project ID already exists")
		return nil
	}
	setQuotaByProjID = func(backingFsBlockDev string, projectID uint32, size uint64) error {
		if backingFsBlockDev != "/dev/dm-0" {
			t.Fatalf("backingFsBlockDev = %q, want /dev/dm-0", backingFsBlockDev)
		}
		if projectID != 200 {
			t.Fatalf("projectID = %d, want 200", projectID)
		}
		if size != 8192 {
			t.Fatalf("size = %d, want 8192", size)
		}
		return nil
	}

	drv := &driver{backingFsBlockDev: "/dev/dm-0"}
	if err := drv.SetQuota("/var/lib/container/rootfs", resource.NewQuantity(8192, resource.BinarySI)); err != nil {
		t.Fatalf("SetQuota() error = %v", err)
	}
}

func TestDriverSetQuotaInitializesMissingProjectID(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	var getProjectIDCalls int
	getProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("getProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		getProjectIDCalls++
		if getProjectIDCalls == 1 {
			return 0, nil
		}
		return 250, nil
	}
	allocateProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("allocateProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		return 250, nil
	}
	setProjectID = func(path string, projectID uint32) error {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("setProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		if projectID != 250 {
			t.Fatalf("projectID = %d, want 250", projectID)
		}
		return nil
	}
	populateProjectID = func(path string, projectID uint32) error {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("populateProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		if projectID != 250 {
			t.Fatalf("projectID = %d, want 250", projectID)
		}
		return nil
	}
	setQuotaByProjID = func(backingFsBlockDev string, projectID uint32, size uint64) error {
		if backingFsBlockDev != "/dev/dm-0" {
			t.Fatalf("backingFsBlockDev = %q, want /dev/dm-0", backingFsBlockDev)
		}
		if projectID != 250 {
			t.Fatalf("projectID = %d, want 250", projectID)
		}
		if size != 8192 {
			t.Fatalf("size = %d, want 8192", size)
		}
		return nil
	}

	drv := &driver{backingFsBlockDev: "/dev/dm-0", logger: logr.Discard()}
	if err := drv.SetQuota("/var/lib/container/rootfs", resource.NewQuantity(8192, resource.BinarySI)); err != nil {
		t.Fatalf("SetQuota() error = %v", err)
	}
}

func TestDriverSetQuotaRejectsNonBinarySize(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	getProjectID = func(path string) (uint32, error) {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("getProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		return 200, nil
	}
	setProjectID = func(path string, projectID uint32) error {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("setProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		if projectID != 200 {
			t.Fatalf("projectID = %d, want 200", projectID)
		}
		return nil
	}
	populateProjectID = func(path string, projectID uint32) error {
		if path != "/var/lib/container/rootfs" {
			t.Fatalf("populateProjectID path = %q, want /var/lib/container/rootfs", path)
		}
		if projectID != 200 {
			t.Fatalf("projectID = %d, want 200", projectID)
		}
		return nil
	}

	drv := &driver{backingFsBlockDev: "/dev/dm-0"}
	err := drv.SetQuota("/var/lib/container/rootfs", resource.NewMilliQuantity(1, resource.DecimalSI))
	if !errors.Is(err, types.ErrSizeNotInBinaryFormat) {
		t.Fatalf("SetQuota() error = %v, want ErrSizeNotInBinaryFormat", err)
	}
}

func TestDefaultProjectIDAllocatorAssignsUniqueIDAfterScanningHome(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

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
	populateProjectID = func(path string, projectID uint32) error {
		if path != targetPath {
			t.Fatalf("populateProjectID path = %q, want %q", path, targetPath)
		}
		if projectID != 1001 {
			t.Fatalf("projectID = %d, want 1001", projectID)
		}
		return nil
	}

	drv := &driver{logger: logr.Discard()}
	if err := drv.EnsureQuotaPath(targetPath); err != nil {
		t.Fatalf("EnsureQuotaPath() error = %v", err)
	}
}

func overrideExt4Hooks() func() {
	prevStatPath := statPath
	prevSetProjectID := setProjectID
	prevGetProjectID := getProjectID
	prevAllocateProjectID := allocateProjectID
	prevGetQuotaByProjID := getQuotaByProjID
	prevSetQuotaByProjID := setQuotaByProjID
	prevCheckQuotaSupport := checkQuotaSupport
	prevReadDir := readDir
	prevWalkDirPath := walkDirPath
	prevSetFileProjectID := setFileProjectID
	prevPopulateProjectID := populateProjectID
	prevProjectQuotaState := projectQuotaState

	projectQuotaState = newProjectQuotaState()

	return func() {
		statPath = prevStatPath
		setProjectID = prevSetProjectID
		getProjectID = prevGetProjectID
		allocateProjectID = prevAllocateProjectID
		getQuotaByProjID = prevGetQuotaByProjID
		setQuotaByProjID = prevSetQuotaByProjID
		checkQuotaSupport = prevCheckQuotaSupport
		readDir = prevReadDir
		walkDirPath = prevWalkDirPath
		setFileProjectID = prevSetFileProjectID
		populateProjectID = prevPopulateProjectID
		projectQuotaState = prevProjectQuotaState
	}
}

type fakeFileInfo struct {
	mode os.FileMode
}

func (fi fakeFileInfo) Name() string       { return "fake" }
func (fi fakeFileInfo) Size() int64        { return 0 }
func (fi fakeFileInfo) Mode() os.FileMode  { return fi.mode }
func (fi fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (fi fakeFileInfo) IsDir() bool        { return false }
func (fi fakeFileInfo) Sys() any           { return nil }

func TestDriverEnsureQuotaPathInitializesExistingTree(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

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

	var getProjectIDCalls int
	getProjectID = func(path string) (uint32, error) {
		if path != root {
			t.Fatalf("getProjectID path = %q, want %q", path, root)
		}
		getProjectIDCalls++
		if getProjectIDCalls == 1 {
			return 0, nil
		}
		return 300, nil
	}
	allocateProjectID = func(path string) (uint32, error) {
		if path != root {
			t.Fatalf("allocateProjectID path = %q, want %q", path, root)
		}
		return 300, nil
	}

	var dirAssignments []string
	setProjectID = func(path string, projectID uint32) error {
		if projectID != 300 {
			t.Fatalf("projectID = %d, want 300", projectID)
		}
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

	drv := &driver{logger: logr.Discard()}
	if err := drv.EnsureQuotaPath(root); err != nil {
		t.Fatalf("EnsureQuotaPath() error = %v", err)
	}
	if getProjectIDCalls != 2 {
		t.Fatalf("getProjectID call count = %d, want 2", getProjectIDCalls)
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
}

func TestDriverEnsureQuotaPathReturnsExistingTreeError(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

	root := t.TempDir()
	filePath := filepath.Join(root, "existing-file")
	if err := os.WriteFile(filePath, []byte("data"), 0o600); err != nil {
		t.Fatalf("write existing file: %v", err)
	}

	getProjectID = func(path string) (uint32, error) {
		if path != root {
			t.Fatalf("getProjectID path = %q, want %q", path, root)
		}
		return 0, nil
	}
	allocateProjectID = func(path string) (uint32, error) {
		if path != root {
			t.Fatalf("allocateProjectID path = %q, want %q", path, root)
		}
		return 301, nil
	}
	setProjectID = func(path string, projectID uint32) error {
		if path != root {
			t.Fatalf("setProjectID path = %q, want %q", path, root)
		}
		if projectID != 301 {
			t.Fatalf("projectID = %d, want 301", projectID)
		}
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

	drv := &driver{logger: logr.Discard()}
	err := drv.EnsureQuotaPath(root)
	if err == nil {
		t.Fatal("expected error when propagating project ID to existing tree")
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("EnsureQuotaPath() error = %v, want %v", err, wantErr)
	}
}

func TestApplyProjectIDToExistingTreeSkipsSymlinks(t *testing.T) {
	restore := overrideExt4Hooks()
	defer restore()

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
