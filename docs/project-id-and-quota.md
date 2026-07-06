# Project ID Allocation and Quota Mechanism

English | [简体中文](project-id-and-quota_CN.md)

This document explains how container-rootfs-quota allocates a project ID for a
container's rootfs directory, the scope within which a project ID is unique, and
its relationship to and differences from the Docker daemon's built-in quota
capability.

## What is a project ID

Project quota works by tagging a directory/file inode with a `project ID` (i.e.
`fsxattr.fsx_projid`), then setting a quota limit on the filesystem keyed by
`(backing block device, project ID)`. On write, the kernel accumulates usage per
project ID and rejects writes once the hard limit is exceeded.

A project ID therefore has two key properties:

- It is an attribute stored in the **inode metadata** (set via the
  `FS_IOC_FSSETXATTR` ioctl).
- Quotas take effect along the `(block device, project ID)` dimension (set via
  `quotactl`).

Corresponding code:

- `pkg/quota/quota_linux.go`: `GetProjectID` / `SetProjectID` read and write
  `fsx_projid` on the inode; `SetQuotaByProjectID` / `GetQuotaByProjectID`
  operate on quotas keyed by block device + project ID.
- `SetProjectID` also sets `FS_XFLAG_PROJINHERIT`, so newly created children
  under the directory automatically inherit the project ID.

## A project ID is unique per backing fs, not globally

A project ID is a `uint32`, and its uniqueness is only meaningful **within a
single backing filesystem (block device)**:

- On the same block device, two different project IDs are metered
  independently.
- The same project ID value on **different block devices** is entirely
  unrelated — they are two independent quota spaces.

So when allocating a project ID there is no need to guarantee global uniqueness
across nodes or filesystems; it only needs to avoid colliding with project IDs
already in use on the target backing fs.

### Allocation algorithm

The allocation logic lives in
`pkg/driver/internal/projectquota/state.go` (`StateTracker`) together with each
driver's `ensureProjectID` / scan flow (`pkg/driver/ext4/ext4.go`,
`pkg/driver/xfs/xfs.go`):

1. **Reuse first**: call `GetProjectID` on the target path first. If it already
   has a non-zero project ID (e.g. the directory was set before, or was set by
   the Docker daemon — see below), reuse it directly instead of allocating a new
   one.
2. **Scan the home directory on first use**: if the target path has no project
   ID yet, scan the existing project IDs under its home directory (the parent of
   the rootfs, such as the overlay2 root or the Docker volumes root) and raise
   `NextProjectID` to "the largest observed project ID + 1"
   (`UpdateMinProjectID`). This ensures a newly allocated ID will not collide
   with IDs already in use on that backing fs.
3. **Allocate and apply**: take `NextProjectID` as the new ID, write it to the
   target directory's inode, recursively apply the same project ID to existing
   subdirectories and files (`ApplyProjectIDToTree`), then increment
   `NextProjectID`.

> This "scan existing directories for the largest ID, then allocate above it"
> strategy matches the behavior of the Docker overlay2 quota driver, so the two
> can coexist on the same backing fs without overwriting each other.

## Relationship with Docker

### Scenario 1: the Docker daemon has quota enabled itself

If the Docker daemon has project quota enabled itself (for example, overlay2 with
`--storage-opt overlay2.size=` or `storage-opts` in `daemon.json`), then Docker
has already allocated and written a project ID to the container's rootfs
directory at container creation time.

In this case container-rootfs-quota **does not re-allocate**; following the
"reuse first" logic above it directly reuses the project ID already set by Docker
(in `ensureProjectID`, a non-zero return from `GetProjectID` means reuse), and
only changes the quota limit associated with that project ID to the value we
want. This neither conflicts with Docker's ID space nor disrupts the accounting
Docker has already established when adjusting the limit.

### Scenario 2: the Docker daemon does not have quota enabled

If Docker (or containerd) has not set a project ID on the rootfs, the rootfs
directory's project ID is 0, and container-rootfs-quota follows the allocation
flow above, scanning the home directory and allocating a new project ID itself.

## Differences from the Docker daemon's quota limit

Even when the Docker daemon ships with quota capability, it differs fundamentally
from container-rootfs-quota in terms of "limit capability":

| Dimension | Docker daemon quota | container-rootfs-quota |
| --- | --- | --- |
| Limit granularity | **Node-global**: the default size in `--storage-opt overlay2.size` / `daemon.json` applies uniformly to all containers on the node | **Per-container**: different quotas can be set per Pod / container |
| Adjustment timing | Largely fixed at container creation; changing the default usually requires editing daemon config and restarting | **Adjustable at runtime**: by editing the `Quota` CRD or Pod annotation, the agent reconciles online and changes the limit without recreating the container |
| Configuration entry point | Docker daemon config | Kubernetes `Quota` CRD / Pod annotation `rootfs.paas.infrawaves.com/quota` |

In other words:

- Docker's quota is more like "setting one uniform default limit for all
  containers on this node".
- container-rootfs-quota can set different quotas for an **individual
  container** and supports **dynamic runtime adjustment** that takes effect as
  soon as it is changed, without restarting the daemon or recreating the
  Pod/container.
