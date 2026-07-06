# Project ID 生成与配额机制

[English](project-id-and-quota.md) | 简体中文

本文说明 container-rootfs-quota 如何为容器 rootfs 目录分配 project ID，project ID
的唯一性范围，以及与 Docker daemon 自带 quota 能力之间的关系与差异。

## 什么是 project ID

project quota 的工作方式是：给目录/文件的 inode 打上一个 `project ID`（即
`fsxattr.fsx_projid`），再以 `(backing 块设备, project ID)` 为 key 在文件系统上设置
配额上限。内核在写入时按 project ID 累加用量，超过 hard limit 即拒绝写入。

因此 project ID 有两个关键性质：

- 它是存储在 **inode 元数据**里的属性（通过 `FS_IOC_FSSETXATTR` ioctl 设置）。
- 配额是按 `(块设备, project ID)` 维度生效的（通过 `quotactl` 设置）。

对应代码：

- `pkg/quota/quota_linux.go`：`GetProjectID` / `SetProjectID` 读写 inode 上的
  `fsx_projid`；`SetQuotaByProjectID` / `GetQuotaByProjectID` 以块设备 + project ID
  为 key 操作配额。
- `SetProjectID` 同时会设置 `FS_XFLAG_PROJINHERIT`，使目录下新建的子项自动继承该
  project ID。

## project ID 不是全局唯一，而是 backing fs 唯一

project ID 是一个 `uint32`，它的唯一性只在 **单个 backing 文件系统（块设备）范围内**
有意义：

- 同一块设备上，两个不同的 project ID 互相独立计量。
- **不同块设备**上的相同 project ID 数值彼此完全无关——它们是两套独立的配额空间。

所以分配 project ID 时无需保证跨节点、跨文件系统的全局唯一，只需保证在目标
backing fs 上不与已被占用的 project ID 冲突即可。

### 分配算法

分配逻辑见 `pkg/driver/internal/projectquota/state.go`（`StateTracker`）以及各
driver 的 `ensureProjectID` / scan 流程（`pkg/driver/ext4/ext4.go`、
`pkg/driver/xfs/xfs.go`）：

1. **先复用**：对目标路径先调用 `GetProjectID`。如果已经有非 0 的 project ID
   （例如目录此前已被设置过，或被 Docker daemon 设置过，见下文），直接复用，不再
   分配新的。
2. **首次扫描 home**：若目标路径还没有 project ID，则扫描其所在的 home 目录（rootfs
   的上级目录，如 overlay2 的根、Docker 的 volumes 根）下已存在的 project ID，把
   `NextProjectID` 抬高到「已观察到的最大 project ID + 1」（`UpdateMinProjectID`）。
   这样新分配的 ID 不会与该 backing fs 上已被占用的 ID 冲突。
3. **分配并下发**：取 `NextProjectID` 作为新 ID，写入目标目录 inode，并递归地把同一
   project ID 应用到已存在的子目录和文件（`ApplyProjectIDToTree`），随后 `NextProjectID++`。

> 该「扫描已有目录找最大 ID 再向上分配」的策略与 Docker overlay2 quota 驱动的做法
> 一致，因此两者可以在同一个 backing fs 上共存而不互相覆盖。

## 与 Docker 的关系

### 场景一：Docker daemon 自身开启了 quota

如果 Docker daemon 自己也启用了 project quota（例如 overlay2 配合
`--storage-opt overlay2.size=` 或 `daemon.json` 中的 `storage-opts`），那么 Docker 在
创建容器时已经给容器的 rootfs 目录分配并写入了 project ID。

此时 container-rootfs-quota **不会重新分配**，而是按上文「先复用」逻辑直接沿用
Docker 已经设置好的 project ID（`ensureProjectID` 中 `GetProjectID` 返回非 0 即复用），
只是把该 project ID 对应的配额上限改成我们期望的值。这样既不会与 Docker 的 ID 空间
冲突，也能在 Docker 已建立的计量基础上调整限额。

### 场景二：Docker daemon 未开启 quota

如果 Docker（或 containerd）没有给 rootfs 设置 project ID，则 rootfs 目录的
project ID 为 0，container-rootfs-quota 走上文的分配流程，自行扫描 home 并分配一个
新的 project ID。

## 与 Docker daemon quota limit 的差异

即便 Docker daemon 自带 quota 能力，它与 container-rootfs-quota 在「限额能力」上有本质
区别：

| 维度 | Docker daemon quota | container-rootfs-quota |
| --- | --- | --- |
| 限额粒度 | **节点全局**：`--storage-opt overlay2.size` / `daemon.json` 中的默认 size 对该节点上所有容器统一生效 | **单容器级**：可按 Pod / 容器分别设置不同配额 |
| 调整时机 | 基本在容器创建时确定，调整默认值通常需要改 daemon 配置并重启 | **运行时可调整**：通过修改 `Quota` CRD 或 Pod annotation，agent 在线 reconcile 后即可改限额，无需重建容器 |
| 配置入口 | Docker daemon 配置 | Kubernetes `Quota` CRD / Pod annotation `rootfs.paas.infrawaves.com/quota` |

也就是说：

- Docker 的 quota 更像是「给本节点所有容器设一个统一的默认上限」。
- container-rootfs-quota 能针对**单个容器**设置不同的配额，并且支持**运行时动态调整**，
  改完即生效，无需重启 daemon、也无需重建 Pod/容器。
