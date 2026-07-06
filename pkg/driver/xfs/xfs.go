package xfs

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/go-logr/logr"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/driver/internal/projectquota"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/quota"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

const (
	flagBackingFsBlockDev    = "backing-fs-block-dev"
	defaultBackingFsBlockDev = "/var/lib/docker/volumes/backingFsBlockDev"
)

var (
	errProjectIDNotSet = projectquota.ErrProjectIDNotSet

	getProjectID      = quota.GetProjectID
	setProjectID      = quota.SetProjectID
	getQuotaByProjID  = quota.GetQuotaByProjectID
	setQuotaByProjID  = quota.SetQuotaByProjectID
	hasQuotaSupport   = quota.HasQuotaSupport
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

// RegisterFlags registers the xfs driver specific command line flags.
func RegisterFlags(pfs *pflag.FlagSet) {
	pfs.String(flagBackingFsBlockDev, defaultBackingFsBlockDev,
		"Backing filesystem block device used for project-quota operations.")
}

// NewDriver returns an xfs based QuotaDriver implementation.
func NewDriver(logger logr.Logger) (drv types.QuotaDriver, err error) {
	backingFsBlockDev := viper.GetString(flagBackingFsBlockDev)
	var support bool
	if support, err = hasQuotaSupport(backingFsBlockDev); err != nil {
		return
	} else if !support {
		err = types.ErrQuotaNotSupported
		return
	}
	drv = &driver{
		backingFsBlockDev: backingFsBlockDev,
		logger:            logger.WithName("xfs"),
		quotas:            make(map[string]uint32),
	}
	return
}

type driver struct {
	sync.RWMutex
	backingFsBlockDev string
	logger            logr.Logger
	quotas            map[string]uint32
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
	dr.RLock()
	projectID, ok := dr.quotas[path]
	dr.RUnlock()
	if ok {
		return
	}

	if projectID, err = getProjectID(path); err != nil {
		return
	}
	if projectID == 0 {
		err = fmt.Errorf("%w: %s", errProjectIDNotSet, path)
		return
	}
	dr.cacheProjectID(path, projectID)
	return
}

func (dr *driver) ensureProjectID(path string) (projectID uint32, err error) {
	dr.RLock()
	projectID, ok := dr.quotas[path]
	dr.RUnlock()
	if ok {
		return
	}

	if projectID, err = getProjectID(path); err != nil {
		return
	}
	if projectID != 0 {
		dr.cacheProjectID(path, projectID)
		return
	}

	if err = dr.scanProjectIDs(quotaHomePath(path)); err != nil {
		return
	}

	state := projectQuotaState
	state.Lock()
	dr.RLock()
	projectID, ok = dr.quotas[path]
	dr.RUnlock()
	if ok {
		state.Unlock()
		return
	}
	projectID = state.NextProjectID
	if err = setProjectID(path, projectID); err != nil {
		state.Unlock()
		return
	}
	state.NextProjectID++
	state.Unlock()

	if err = populateProjectID(path, projectID); err != nil {
		return
	}

	dr.cacheProjectID(path, projectID)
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

func (dr *driver) cacheProjectID(path string, projectID uint32) {
	dr.Lock()
	if dr.quotas == nil {
		dr.quotas = make(map[string]uint32)
	}
	dr.quotas[path] = projectID
	dr.Unlock()

	state := projectQuotaState
	state.Lock()
	state.UpdateMinProjectID(projectID)
	state.Unlock()
}

func (dr *driver) scanProjectIDs(home string) error {
	state := projectQuotaState
	state.Lock()
	if _, ok := state.ScannedHomes[home]; ok {
		state.Unlock()
		return nil
	}
	state.ScannedHomes[home] = struct{}{}
	state.Unlock()

	if err := dr.scanProjectIDTree(home); err != nil {
		state.Lock()
		delete(state.ScannedHomes, home)
		state.Unlock()
		return err
	}
	return nil
}

func (dr *driver) scanProjectIDTree(home string) error {
	baseProjectID, err := getProjectID(home)
	if err != nil {
		return err
	}
	dr.cacheScannedProjectID(home, baseProjectID)

	files, err := readDir(home)
	if err != nil {
		return fmt.Errorf("read directory failed: %s: %w", home, err)
	}
	for _, file := range files {
		if !file.IsDir() {
			continue
		}
		path := filepath.Join(home, file.Name())
		projectID, err := dr.checkScannedProjectID(path)
		if err != nil {
			return err
		}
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
			if _, err := dr.checkScannedProjectID(filepath.Join(path, subfile.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (dr *driver) checkScannedProjectID(path string) (uint32, error) {
	projectID, err := getProjectID(path)
	if err != nil {
		return 0, err
	}
	dr.cacheScannedProjectID(path, projectID)
	return projectID, nil
}

func (dr *driver) cacheScannedProjectID(path string, projectID uint32) {
	if projectID == 0 {
		return
	}
	dr.Lock()
	if dr.quotas == nil {
		dr.quotas = make(map[string]uint32)
	}
	dr.quotas[path] = projectID
	dr.Unlock()

	state := projectQuotaState
	state.Lock()
	state.UpdateMinProjectID(projectID)
	state.Unlock()
}

func quotaHomePath(targetPath string) string {
	return projectquota.HomePath(targetPath)
}
