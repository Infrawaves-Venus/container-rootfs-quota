//go:build linux

package quota

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	qGetQuota  = 0x800007
	qSetQuota  = 0x800008
	prjQuota   = 2
	qifBLimits = 1

	quotaBlockSize = 1024
)

func qcmd(cmd, typ int) uintptr {
	return uintptr((cmd << 8) | (typ & 0x00ff))
}

// ifDqblk matches the kernel struct if_dqblk from linux/quota.h.
// Used by the generic quota interface (Q_GETQUOTA/Q_SETQUOTA).
type ifDqblk struct {
	dqbBhardlimit uint64
	dqbBsoftlimit uint64
	dqbCurspace   uint64
	dqbIhardlimit uint64
	dqbIsoftlimit uint64
	dqbCurinodes  uint64
	dqbBtime      uint64
	dqbItime      uint64
	dqbValid      uint32
}

// GetExt4QuotaByProjectID returns the ext4 block hard-limit (in bytes) for the given
// project ID on backingFsBlockDev, using the Q_GETQUOTA quotactl.
func GetExt4QuotaByProjectID(backingFsBlockDev string, projectID uint32) (uint64, error) {
	devPath, err := unix.BytePtrFromString(backingFsBlockDev)
	if err != nil {
		return 0, err
	}

	var d ifDqblk
	_, _, errno := unix.Syscall6(unix.SYS_QUOTACTL,
		qcmd(qGetQuota, prjQuota),
		uintptr(unsafe.Pointer(devPath)),
		uintptr(projectID),
		uintptr(unsafe.Pointer(&d)), 0, 0)
	if errno != 0 {
		return 0, errors.Join(errno, fmt.Errorf("failed to get ext4 quota for projid %d on %s",
			projectID, backingFsBlockDev))
	}

	return d.dqbBhardlimit * quotaBlockSize, nil
}

// SetExt4QuotaByProjectID sets the ext4 block hard/soft limit to size bytes for the given
// project ID on backingFsBlockDev, using the Q_SETQUOTA quotactl.
func SetExt4QuotaByProjectID(backingFsBlockDev string, projectID uint32, size uint64) error {
	devPath, err := unix.BytePtrFromString(backingFsBlockDev)
	if err != nil {
		return err
	}

	var d ifDqblk
	d.dqbBhardlimit = size / quotaBlockSize
	d.dqbBsoftlimit = d.dqbBhardlimit
	d.dqbValid = qifBLimits

	_, _, errno := unix.Syscall6(unix.SYS_QUOTACTL,
		qcmd(qSetQuota, prjQuota),
		uintptr(unsafe.Pointer(devPath)),
		uintptr(projectID),
		uintptr(unsafe.Pointer(&d)), 0, 0)
	if errno != 0 {
		return errors.Join(errno, fmt.Errorf("failed to set ext4 quota for projid %d on %s",
			projectID, backingFsBlockDev))
	}

	return nil
}
