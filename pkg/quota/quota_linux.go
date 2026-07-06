//go:build linux

// This file is derived from Moby (Docker):
// https://github.com/moby/moby/blob/master/daemon/internal/quota/projectquota.go
//
// Copyright 2012-2017 Docker, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// See the LICENSE and NOTICE files in the repository root for details.
//
// Modifications Copyright 2026 InfraWaves, licensed under the Apache License, Version 2.0.
//
// SPDX-License-Identifier: Apache-2.0

package quota

/*
#include <stdlib.h>
#include <dirent.h>
#include <linux/fs.h>
#include <linux/quota.h>
#include <linux/dqblk_xfs.h>

#ifndef FS_XFLAG_PROJINHERIT
struct fsxattr {
	__u32		fsx_xflags;
	__u32		fsx_extsize;
	__u32		fsx_nextents;
	__u32		fsx_projid;
	unsigned char	fsx_pad[12];
};
#define FS_XFLAG_PROJINHERIT	0x00000200
#endif
#ifndef FS_IOC_FSGETXATTR
#define FS_IOC_FSGETXATTR		_IOR ('X', 31, struct fsxattr)
#endif
#ifndef FS_IOC_FSSETXATTR
#define FS_IOC_FSSETXATTR		_IOW ('X', 32, struct fsxattr)
#endif

#ifndef PRJQUOTA
#define PRJQUOTA	2
#endif
#ifndef XFS_PROJ_QUOTA
#define XFS_PROJ_QUOTA	2
#endif
#ifndef Q_XSETPQLIM
#define Q_XSETPQLIM QCMD(Q_XSETQLIM, PRJQUOTA)
#endif
#ifndef Q_XGETPQUOTA
#define Q_XGETPQUOTA QCMD(Q_XGETQUOTA, PRJQUOTA)
#endif

const int Q_XGETQSTAT_PRJQUOTA = QCMD(Q_XGETQSTAT, PRJQUOTA);
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

var quotactlSyscall6 = unix.Syscall6

func free(p *C.char) {
	C.free(unsafe.Pointer(p))
}

func openDir(path string) (*C.DIR, error) {
	Cpath := C.CString(path)
	defer free(Cpath)

	dir := C.opendir(Cpath)
	if dir == nil {
		return nil, fmt.Errorf("failed to open dir: %s", path)
	}
	return dir, nil
}

func closeDir(dir *C.DIR) {
	if dir != nil {
		C.closedir(dir)
	}
}

func getDirFd(dir *C.DIR) uintptr {
	return uintptr(C.dirfd(dir))
}

// GetProjectID returns the project ID assigned to the directory at targetPath,
// read via the FS_IOC_FSGETXATTR ioctl.
func GetProjectID(targetPath string) (uint32, error) {
	dir, err := openDir(targetPath)
	if err != nil {
		return 0, err
	}
	defer closeDir(dir)

	var fsx C.struct_fsxattr
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, getDirFd(dir), C.FS_IOC_FSGETXATTR,
		uintptr(unsafe.Pointer(&fsx)))
	if errno != 0 {
		return 0, errors.Join(errno, fmt.Errorf("failed to get projid for %s", targetPath))
	}

	return uint32(fsx.fsx_projid), nil
}

// SetProjectID assigns projectID to the directory at targetPath via the
// FS_IOC_FSSETXATTR ioctl and sets the project-inherit flag.
func SetProjectID(targetPath string, projectID uint32) error {
	dir, err := openDir(targetPath)
	if err != nil {
		return err
	}
	defer closeDir(dir)

	var fsx C.struct_fsxattr
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, getDirFd(dir), C.FS_IOC_FSGETXATTR,
		uintptr(unsafe.Pointer(&fsx)))
	if errno != 0 {
		return errors.Join(errno, fmt.Errorf("failed to get fsxattr for %s", targetPath))
	}

	fsx.fsx_projid = C.__u32(projectID)
	fsx.fsx_xflags |= C.FS_XFLAG_PROJINHERIT

	_, _, errno = unix.Syscall(unix.SYS_IOCTL, getDirFd(dir), C.FS_IOC_FSSETXATTR,
		uintptr(unsafe.Pointer(&fsx)))
	if errno != 0 {
		return errors.Join(errno, fmt.Errorf("failed to set projid %d for %s", projectID, targetPath))
	}

	return nil
}

// SetFileProjectID assigns projectID to the file at targetPath via the
// FS_IOC_FSSETXATTR ioctl and verifies the value was applied.
func SetFileProjectID(targetPath string, projectID uint32) error {
	fd, err := unix.Open(targetPath, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", targetPath, err)
	}
	defer unix.Close(fd)

	var fsx C.struct_fsxattr
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), C.FS_IOC_FSGETXATTR,
		uintptr(unsafe.Pointer(&fsx)))
	if errno != 0 {
		return errors.Join(errno, fmt.Errorf("failed to get fsxattr for %s", targetPath))
	}

	fsx.fsx_projid = C.__u32(projectID)

	_, _, errno = unix.Syscall(unix.SYS_IOCTL, uintptr(fd), C.FS_IOC_FSSETXATTR,
		uintptr(unsafe.Pointer(&fsx)))
	if errno != 0 {
		return errors.Join(errno, fmt.Errorf("failed to set projid %d for %s", projectID, targetPath))
	}

	var verified C.struct_fsxattr
	_, _, errno = unix.Syscall(unix.SYS_IOCTL, uintptr(fd), C.FS_IOC_FSGETXATTR,
		uintptr(unsafe.Pointer(&verified)))
	if errno != 0 {
		return errors.Join(errno, fmt.Errorf("failed to verify fsxattr for %s", targetPath))
	}
	if uint32(verified.fsx_projid) != projectID {
		return fmt.Errorf("verify projid for %s: got %d, want %d",
			targetPath, uint32(verified.fsx_projid), projectID)
	}

	return nil
}

// GetQuotaByProjectID returns the xfs block hard-limit (in bytes) for the given
// project ID on backingFsBlockDev, using the Q_XGETPQUOTA quotactl.
func GetQuotaByProjectID(backingFsBlockDev string, projectID uint32) (uint64, error) {
	var d C.fs_disk_quota_t

	cs := C.CString(backingFsBlockDev)
	defer C.free(unsafe.Pointer(cs))

	_, _, errno := unix.Syscall6(unix.SYS_QUOTACTL, C.Q_XGETPQUOTA,
		uintptr(unsafe.Pointer(cs)), uintptr(C.__u32(projectID)),
		uintptr(unsafe.Pointer(&d)), 0, 0)
	if errno != 0 {
		return 0, errors.Join(errno, fmt.Errorf("failed to get quota limit for projid %d on %s",
			projectID, backingFsBlockDev))
	}

	return uint64(d.d_blk_hardlimit) * 512, nil
}

// SetQuotaByProjectID sets the xfs block hard/soft limit to size bytes for the given
// project ID on backingFsBlockDev, using the Q_XSETPQLIM quotactl.
func SetQuotaByProjectID(backingFsBlockDev string, projectID uint32, size uint64) error {
	var d C.fs_disk_quota_t
	d.d_version = C.FS_DQUOT_VERSION
	d.d_id = C.__u32(projectID)
	d.d_flags = C.XFS_PROJ_QUOTA

	d.d_fieldmask = C.FS_DQ_BHARD | C.FS_DQ_BSOFT
	d.d_blk_hardlimit = C.__u64(size / 512)
	d.d_blk_softlimit = d.d_blk_hardlimit

	cs := C.CString(backingFsBlockDev)
	defer C.free(unsafe.Pointer(cs))

	_, _, errno := unix.Syscall6(unix.SYS_QUOTACTL, C.Q_XSETPQLIM,
		uintptr(unsafe.Pointer(cs)), uintptr(d.d_id),
		uintptr(unsafe.Pointer(&d)), 0, 0)
	if errno != 0 {
		return errors.Join(errno, fmt.Errorf("failed to set quota limit for projid %d on %s",
			projectID, backingFsBlockDev))
	}

	return nil
}

// HasQuotaSupport reports whether xfs project quota is enabled and enforced on
// backingFsBlockDev.
func HasQuotaSupport(backingFsBlockDev string) (bool, error) {
	cs := C.CString(backingFsBlockDev)
	defer free(cs)
	var qstat C.fs_quota_stat_t

	_, _, errno := unix.Syscall6(unix.SYS_QUOTACTL, uintptr(C.Q_XGETQSTAT_PRJQUOTA), uintptr(unsafe.Pointer(cs)), 0, uintptr(unsafe.Pointer(&qstat)), 0, 0)
	if errno == 0 && qstat.qs_flags&C.FS_QUOTA_PDQ_ENFD > 0 && qstat.qs_flags&C.FS_QUOTA_PDQ_ACCT > 0 {
		return true, nil
	}

	switch {
	// These are the known fatal errors, consider all other errors (ENOTTY, etc.. not supporting quota)
	case errors.Is(errno, unix.EFAULT), errors.Is(errno, unix.ENOENT), errors.Is(errno, unix.ENOTBLK), errors.Is(errno, unix.EPERM):
	default:
		return false, nil
	}

	return false, errno
}

const (
	qGetInfo   = 0x800005
	dqfSysFile = 1 << 16
)

type ifDqinfo struct {
	dqiBgrace uint64
	dqiIgrace uint64
	dqiFlags  uint32
	dqiValid  uint32
}

// HasExt4ProjectQuotaSupport reports whether ext4 project quota (prjquota) is
// enabled on backingFsBlockDev.
func HasExt4ProjectQuotaSupport(backingFsBlockDev string) (bool, error) {
	devPath, err := unix.BytePtrFromString(backingFsBlockDev)
	if err != nil {
		return false, err
	}
	var info ifDqinfo
	_, _, errno := quotactlSyscall6(
		unix.SYS_QUOTACTL,
		qcmd(qGetInfo, prjQuota),
		uintptr(unsafe.Pointer(devPath)),
		0,
		uintptr(unsafe.Pointer(&info)),
		0,
		0,
	)
	if errno == 0 {
		return info.dqiFlags&dqfSysFile != 0, nil
	}
	switch {
	case errors.Is(errno, unix.EFAULT),
		errors.Is(errno, unix.EPERM):
		return false, errno
	default:
		// ESRCH: quota not enabled; EINVAL/ENOSYS etc. are also treated as unsupported
		return false, nil
	}
}
