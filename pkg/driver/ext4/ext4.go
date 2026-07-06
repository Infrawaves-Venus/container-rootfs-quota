package ext4

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/go-logr/logr"
	"github.com/spf13/viper"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/driver/internal/projectquota"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/quota"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

const (
	flagBackingFsBlockDev = "backing-fs-block-dev"
)

var (
	errProjectIDNotSet = projectquota.ErrProjectIDNotSet

	statPath          = os.Stat
	setProjectID      = quota.SetProjectID
	getProjectID      = quota.GetProjectID
	allocateProjectID = allocateProjectIDFromQuotaHome
	getQuotaByProjID  = quota.GetExt4QuotaByProjectID
	setQuotaByProjID  = quota.SetExt4QuotaByProjectID
	checkQuotaSupport = quota.HasExt4ProjectQuotaSupport
	readDir           = os.ReadDir
	walkDirPath       = filepath.WalkDir
	setFileProjectID  = quota.SetFileProjectID
	populateProjectID = applyProjectIDToExistingTree
	projectQuotaState = newProjectQuotaState()
)

// newProjectQuotaState returns a fresh project-quota state tracker. It exists so
// tests can reset shared allocation state between runs.
func newProjectQuotaState() *projectquota.StateTracker {
	return projectquota.NewState()
}

// NewDriver returns an ext4 based QuotaDriver implementation.
func NewDriver(logger logr.Logger) (drv types.QuotaDriver, err error) {
	backingFsBlockDev := viper.GetString(flagBackingFsBlockDev)
	if err = validateBackingFsBlockDev(backingFsBlockDev); err != nil {
		return
	}
	var support bool
	if support, err = checkQuotaSupport(backingFsBlockDev); err != nil {
		err = fmt.Errorf("%w: check ext4 project quota support on %s: %w",
			types.ErrQuotaNotSupported, backingFsBlockDev, err)
		return
	} else if !support {
		err = fmt.Errorf("%w: ext4 project quota is not enabled on %s",
			types.ErrQuotaNotSupported, backingFsBlockDev)
		return
	}
	drv = &driver{
		backingFsBlockDev: backingFsBlockDev,
		logger:            logger.WithName("ext4"),
	}
	return
}

type driver struct {
	backingFsBlockDev string
	logger            logr.Logger
}

func (dr *driver) EnsureQuotaPath(path string) error {
	_, err := dr.ensureProjectID(path)
	return err
}

func (dr *driver) GetQuota(path string) (size *resource.Quantity, err error) {
	var id uint32
	if id, err = dr.getProjectID(path); err != nil {
		return
	}
	var value uint64
	if value, err = getQuotaByProjID(dr.backingFsBlockDev, id); err != nil {
		return
	}
	size = resource.NewQuantity(int64(value), resource.BinarySI)
	return
}

func (dr *driver) SetQuota(path string, size *resource.Quantity) (err error) {
	var id uint32
	if id, err = dr.ensureProjectID(path); err != nil {
		return
	}
	value, ok := size.AsInt64()
	if !ok {
		err = types.ErrSizeNotInBinaryFormat
		return
	}
	err = setQuotaByProjID(dr.backingFsBlockDev, id, uint64(value))
	return
}

func (dr *driver) getProjectID(path string) (projectID uint32, err error) {
	if projectID, err = getProjectID(path); err != nil {
		return
	}
	if projectID == 0 {
		err = fmt.Errorf("%w: %s", errProjectIDNotSet, path)
	}
	return
}

func (dr *driver) ensureProjectID(path string) (projectID uint32, err error) {
	if projectID, err = getProjectID(path); err != nil {
		return
	}
	if projectID != 0 {
		return
	}

	if projectID, err = allocateProjectID(path); err != nil {
		return
	}
	if projectID == 0 {
		err = fmt.Errorf("%w: allocated zero project id for %s", errProjectIDNotSet, path)
		return
	}
	if err = setProjectID(path, projectID); err != nil {
		return
	}
	if err = populateProjectID(path, projectID); err != nil {
		return
	}

	var verified uint32
	if verified, err = getProjectID(path); err != nil {
		return
	}
	if verified != projectID {
		err = fmt.Errorf("verify project id for %s: got %d, want %d", path, verified, projectID)
		return
	}

	dr.logger.V(2).Info("assigned project ID to quota path", "path", path, "projectID", projectID)
	return
}

func applyProjectIDToExistingTree(rootPath string, projectID uint32) error {
	return projectquota.ApplyProjectIDToTree(walkDirPath, dirOps{}, rootPath, projectID)
}

// dirOps adapts the package-level project-ID setters to the projectquota.DirOps
// seam used by the shared tree walk.
type dirOps struct{}

func (dirOps) SetProjectID(path string, projectID uint32) error {
	return setProjectID(path, projectID)
}

func (dirOps) SetFileProjectID(path string, projectID uint32) error {
	return setFileProjectID(path, projectID)
}

func allocateProjectIDFromQuotaHome(targetPath string) (uint32, error) {
	home := quotaHomePath(targetPath)
	state := projectQuotaState
	state.Lock()
	defer state.Unlock()

	if _, ok := state.ScannedHomes[home]; !ok {
		if err := scanProjectIDTreeLocked(home); err != nil {
			return 0, err
		}
		state.ScannedHomes[home] = struct{}{}
	}

	projectID := state.NextProjectID
	state.NextProjectID++
	return projectID, nil
}

func scanProjectIDTreeLocked(home string) error {
	baseProjectID, err := getProjectID(home)
	if err != nil {
		return err
	}
	projectQuotaState.UpdateMinProjectID(baseProjectID)

	files, err := readDir(home)
	if err != nil {
		return fmt.Errorf("read directory failed: %s: %w", home, err)
	}
	for _, file := range files {
		if !file.IsDir() {
			continue
		}
		path := filepath.Join(home, file.Name())
		projectID, err := getProjectID(path)
		if err != nil {
			return err
		}
		projectQuotaState.UpdateMinProjectID(projectID)
		if projectID > 0 && projectID != baseProjectID {
			continue
		}

		subfiles, err := readDir(path)
		if err != nil {
			return fmt.Errorf("read directory failed: %s: %w", path, err)
		}
		for _, subfile := range subfiles {
			if !subfile.IsDir() {
				continue
			}
			projectID, err := getProjectID(filepath.Join(path, subfile.Name()))
			if err != nil {
				return err
			}
			projectQuotaState.UpdateMinProjectID(projectID)
		}
	}
	return nil
}

func quotaHomePath(targetPath string) string {
	return projectquota.HomePath(targetPath)
}

func validateBackingFsBlockDev(path string) error {
	if path == "" {
		return errors.New("backing filesystem block device not specified")
	}

	info, err := statPath(path)
	if err != nil {
		return err
	}
	mode := info.Mode()
	if mode&os.ModeDevice == 0 || mode&os.ModeCharDevice != 0 {
		return fmt.Errorf("backing filesystem path %q is not a block device", path)
	}
	return nil
}
