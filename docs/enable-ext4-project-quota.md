# Enabling ext4 Project Quota (Root Filesystem)

English | [简体中文](enable-ext4-project-quota_CN.md)

## Background

container-rootfs-quota needs filesystem project quota support to set disk quotas
on container rootfs directories. ext4 has supported project quota since Linux
4.5+, but the filesystem feature flag must be enabled manually.

Because the root filesystem cannot be unmounted at runtime,
`tune2fs -O project,quota` fails with "The quota feature may only be changed when
the filesystem is unmounted". The operation therefore has to be performed from a
LiveCD while the filesystem is unmounted.

## Prerequisites

- Linux kernel >= 4.5
- ext4 filesystem
- LiveCD / LiveUSB boot media (an Ubuntu Server ISO is sufficient)
- For a remote server, out-of-band management access such as IPMI/iLO/VNC

## Procedure

### 1. Edit /etc/fstab (in the normal system)

Add `prjquota` to the root partition's mount options:

```
# Before
/dev/mapper/ubuntu--vg-ubuntu--lv / ext4 defaults 0 1

# After
/dev/mapper/ubuntu--vg-ubuntu--lv / ext4 defaults,prjquota 0 1
```

> **Warning:** Do not reboot yet! The filesystem does not have the quota feature
> enabled, and mounting with prjquota will make the root partition read-only.

### 2. Boot from the LiveCD

Set the machine to boot from the LiveCD/LiveUSB and enter the Live environment.

### 3. Activate LVM (if applicable)

```bash
sudo apt install lvm2 -y   # may not be preinstalled in the LiveCD environment
sudo vgchange -ay
```

Confirm the LV is visible:

```bash
sudo lvs
```

### 4. Enable the project quota feature

```bash
sudo tune2fs -O project,quota /dev/mapper/ubuntu--vg-ubuntu--lv
```

### 5. Confirm the feature is enabled

```bash
sudo tune2fs -l /dev/mapper/ubuntu--vg-ubuntu--lv | grep -i feature
```

The output should contain `project` and `quota`.

### 6. Reboot back into the normal system

```bash
sudo reboot
```

Remove the LiveCD boot media and boot normally from disk.

### 7. Verify

```bash
# Confirm the mount options include prjquota
mount | grep ' / '
# Expected: /dev/mapper/ubuntu--vg-ubuntu--lv on / type ext4 (rw,relatime,prjquota)

# Confirm quota status
repquota -Ps /
```

## Verifying quota functionality

```bash
# Create a test directory
mkdir -p /tmp/quota-test

# Set a project ID (requires root)
# Use the ext4test tool or an equivalent command
./ext4test -dev /dev/dm-0 -dir /tmp/quota-test -projid 200 -size 10485760

# Test writes as a non-root user (root holds CAP_SYS_RESOURCE and is not limited by quota)
chmod 777 /tmp/quota-test
su - testuser -c "dd if=/dev/zero of=/tmp/quota-test/bigfile bs=1M count=20"
# Expected: after writing about 10MB, "Disk quota exceeded"

# Clean up
rm -rf /tmp/quota-test
```

## Notes

1. **root is not limited:** ext4's VFS quota does not enforce hard limits on
   processes that hold `CAP_SYS_RESOURCE` (i.e. root). Processes inside
   Kubernetes containers usually do not have that capability, so quotas take
   effect normally in production.

2. **Differences from xfs:**
   - xfs project quota enforces the hard limit even on root
   - ext4 uses the standard `quotactl` (`Q_SETQUOTA`/`Q_GETQUOTA`), while xfs
     uses the XFS-specific interface (`Q_XSETQLIM`/`Q_XGETQUOTA`)
   - ext4 quota block size is 1024 bytes, xfs is 512 bytes

3. **Device path:** `quotactl` requires a block device path (such as `/dev/dm-0`
   or `/dev/mapper/ubuntu--vg-ubuntu--lv`); either works.

4. **Rollback:** to disable the quota feature, the operation must again be done
   from a LiveCD:
   ```bash
   sudo tune2fs -O ^project,^quota /dev/mapper/ubuntu--vg-ubuntu--lv
   ```
   and remove `prjquota` from `/etc/fstab`.

## Disaster recovery

If a mistake makes the root partition read-only (fstab has prjquota configured
but the feature is not enabled):

**Option 1: repair from a LiveCD**
1. Boot from the LiveCD
2. Activate LVM: `sudo vgchange -ay`
3. Mount the root partition: `sudo mount /dev/mapper/ubuntu--vg-ubuntu--lv /mnt`
4. Edit fstab to remove prjquota: `sudo vi /mnt/etc/fstab`
5. Unmount and reboot: `sudo umount /mnt && sudo reboot`

**Option 2: repair within the read-only system (if you can log in)**
```bash
mount -o remount,rw /
vi /etc/fstab   # remove prjquota
reboot
```
