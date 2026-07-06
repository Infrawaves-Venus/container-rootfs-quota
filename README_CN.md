# Container RootFS Quota

[English](README.md) | 简体中文

`container-rootfs-quota` 是一个 Kubernetes 节点侧 agent，用于给容器根文件系统
（rootfs）设置存储配额。它结合了以下三部分能力：

- 命名空间级的 `Quota` CRD
- Pod annotation：`rootfs.paas.infrawaves.com/quota`
- xfs/ext4 的 project quota 能力

## 概述

agent 会 watch `Quota` 资源和当前节点上的 Pod，解析目标容器的 rootfs 路径，然后通过
配置的 runtime 和 quota driver 读取或更新配额。

目前有两种声明配额的方式：

- **Pod annotation**：`rootfs.paas.infrawaves.com/quota`（默认 key，可通过
  `agent.annotationKey` 自定义）
- **Quota CRD**：通过 `spec.pod` 或 `spec.podSelector` 选择 Pod，并按容器名声明配额

当前实现状态：

- runtime：**docker** ✅
- runtime：**containerd** ✅
- quota driver：**xfs** ✅
- quota driver：**ext4** ✅
- validating webhook 逻辑：✅

关于 project ID 的分配机制（按 backing fs 唯一、非全局唯一）、如何复用 Docker 已设置的
project ID，以及与 Docker daemon 节点全局 quota 的差异，详见
[docs/project-id-and-quota_CN.md](docs/project-id-and-quota_CN.md)。

Helm chart 默认使用 **containerd** + **ext4**；docker 与 xfs 也已完整支持，可通过
`runtime.type` / `driver.type` 切换。

## 架构

```text
                      +----------------------+
                      |   kube-apiserver     |
                      +----------+-----------+
                                 |
                      watch      |      validate
                 Quota / Pod     |      Quota CREATE/UPDATE
                                 v
         +---------------------------------------------------+
         | container-rootfs-quota（DaemonSet，每节点一个）   |
         |                                                   |
         |  agent                                            |
         |  +---------------------------------------------+  |
         |  | controller-runtime reconciler               |  |
         |  | - 解析目标 Pod                              |  |
         |  | - 读取 Pod annotation / Quota spec          |  |
         |  | - 解析容器 rootfs 路径                      |  |
         |  | - 通过 driver 设置 quota                    |  |
         |  | - 回写 Quota.status                         |  |
         |  +---------------------------------------------+  |
         |                    |                              |
         |                    v                              |
         |   runtime resolver（docker | containerd）        |
         |                    |                              |
         |                    v                              |
         |     quota driver（xfs | ext4）                  |
         +---------------------------------------------------+
```

## 自定义资源

```yaml
apiVersion: paas.infrawaves.com/v1alpha1
kind: Quota
metadata:
  name: demo
  namespace: default
spec:
  pod: demo-pod
  sizeByContainer:
    app: 20Gi
status: {}
```

当前支持的字段：

| 字段 | 含义 |
| --- | --- |
| `spec.pod` | 按 Pod 名直接指定目标 |
| `spec.podSelector` | 按 label selector 选择目标 Pod |
| `spec.sizeByContainer` | 按容器名声明配额值 |

状态以列表形式回写到 `status.containers[]`，list-map key 为 `podName` +
`containerName`。每个节点 agent 通过 Server-Side Apply（field manager
`agent-<nodeName>`）只写自己负责的条目，多节点并发互不冲突。每个条目包含：

- `podName`、`containerName`、`nodeName`
- `previousQuota`、`currentQuota`
- `modifiedAt`
- `error`

## 项目结构

```text
.
├── cmd/agent/                        # cobra 入口
├── pkg/agent/                        # controller、cache filter、metrics、debug API
├── pkg/api/v1alpha1/                 # Quota CRD 类型和 deepcopy
├── pkg/driver/                       # quota driver 选择与实现
│   ├── ext4/                         # 已实现
│   ├── internal/projectquota/        # 共享的 project-ID 分配/状态
│   └── xfs/                          # 已实现
├── pkg/exporter/                     # rootfs usage exporter
├── pkg/quota/                        # 底层 quota syscall（linux/cgo）
├── pkg/runtime/                      # runtime 选择与实现
│   ├── containerd/                   # 已实现
│   └── docker/                       # 已实现
├── pkg/validating/                   # validating webhook HTTP endpoint
├── charts/container-rootfs-quota/    # Helm chart
├── docs/                             # 说明文档
├── Dockerfile
└── Makefile
```

## 当前进展

已完成：

- 基于 `venus-kit` 的 cobra / viper / controller-runtime 启动流程
- `Quota` CRD 注册与 CRD manifest 生成
- Pod annotation + `Quota` CRD 的 reconcile 主流程
- **docker** 与 **containerd** 的容器 rootfs 路径解析
- **xfs** 与 **ext4** 的 quota get/set 主流程
- `pkg/validating/webhook.go` 中的 admission 校验逻辑
- rootfs usage exporter
- Helm chart：DaemonSet / RBAC / Certificate / webhook 注册

本实现已在真实 Linux 节点的生产环境中得到验证，包括 containerd overlay 流程，以及
对接真实块设备的 ext4 `prjquota` 流程。

## 后续规划

当前实现要求整个 Kubernetes 集群内**所有节点的数据盘配置保持一致**，即所有节点的
runtime data root（如 `/var/lib/containerd`）与 backing fs 块设备（如
`/dev/nvme0n1p3`）都相同。这些配置目前通过 Helm chart 的全局 values 下发，
所有节点共用同一份。

后续会开发按节点区分配置的能力，以支持不同节点拥有各自不同的数据盘配置（不同的
runtime data root、不同的 backing fs 块设备等），从而适配硬件异构的集群。

后续也会**将 agent 的权限收敛到最小必需范围**。当前 DaemonSet 以
`securityContext.privileged: true` 运行（参见[安全上下文与权限](#安全上下文与权限)）。
目标是用 quota syscall 实际所需的特定 Linux capabilities 和 host 挂载（例如收敛后的
`capabilities.add`，如 `SYS_ADMIN` / `SYS_RESOURCE`，以及范围严格受限的 `hostPath`
挂载）来替代笼统的 `privileged` 权限，使 agent 遵循最小权限原则。

## 安全上下文与权限

agent DaemonSet 当前以**特权容器**（`securityContext.privileged: true`）运行。
这是必需的，因为对每个容器的 rootfs 配额进行管控本质上是主机级、内核级的
操作：

- **文件系统配额 syscall。** driver 直接对 backing 块设备发起 `quotactl(2)`
  以及 project-ID 的 `ioctl`（`FS_IOC_FSSETXATTR` / `FS_IOC_FSGETXATTR`）。
  这些调用需要 `CAP_SYS_ADMIN` 和 `CAP_SYS_RESOURCE`。
- **主机块设备访问。** ext4 driver 需要操作挂载进容器的原始 backing-fs
  块设备（如 `/dev/nvme0n1p3`）。
- **主机 mount / PID namespace 访问。** containerd runtime 通过读取主机 PID 1 的
  mountinfo（`hostPID` + 主机 `/proc`）来解析容器的 overlay `upperdir`，
  同时 data-root 挂载使用 `mountPropagation: Bidirectional`。

基于以上原因，chart 目前在 agent 容器上设置了 `privileged: true`。

> **注意：** `privileged: true` 比 agent 严格所需的权限更宽。将其收敛为所需的
> 最小 capabilities 与 host 挂载已在规划中 — 参见[后续规划](#后续规划)。

## 构建

由于 quota 调用依赖 cgo 和 Linux quota syscall，**当前 Windows 开发机不适合原生
`go build` 作为验证手段**。

请使用容器化 Go 工具链。

### 重新生成代码

```bash
make generate
make manifests
```

在 Windows 上，`make generate` 会打印 `controller-gen` 警告以及 apply-configuration 生成器的
`failed executing generator` / `not all generators ran successfully` 错误。这是预期行为：该生成器在
Windows 上会用操作系统路径分隔符（`\`）生成 import 路径。`hack/fix-applyconfiguration` 随后会将其修正，
且仅在 Windows 上执行，因此只要 `make generate` 的退出码为 0，这些输出即可忽略。

### 依赖 vendoring（`-mod=vendor`）

[Dockerfile](Dockerfile) 镜像构建（通过 `make agent` / `make build`）以及下面的
示例 `docker run` 命令都使用了 `-mod=vendor`。它让构建直接使用本地的 `vendor/`
目录，而不是从网络下载模块，从而**加快容器构建速度并省去每次构建时的依赖下载**。

`vendor/` 目录有意**不**纳入版本控制（已列入 [.gitignore](.gitignore)）。因此，在任何
基于容器的 `-mod=vendor` 构建之前，必须先执行一次以下命令来生成该目录：

```bash
go mod vendor
```

如果你不想使用 vendor，也可以直接从 [Dockerfile](Dockerfile) 的 `go build` 行以及下面的
`docker run` 命令中**去掉 `-mod=vendor`**；这样 Go 会在构建时按常规方式下载模块。

### klog fork 与 `replace` 指令

本项目基于 [`venus-kit`](https://github.com/infrawaves-venus/venus-kit) 构建，而
`venus-kit` 依赖 `k8s.io/klog/v2` 的一个 fork。因此本项目的 [go.mod](go.mod) 也需要
重复同一条 `replace`：

```go
replace k8s.io/klog/v2 => github.com/tedli/klog/v2 v2.0.0-20260407032038-5a4969b5a1c1
```

该 fork 增加了一个 HTTP API（`klog.Configure`），允许运维在进程运行时动态调整日志
级别 —— 在故障排查时无需重启 agent 即可临时提高日志详细程度，排查完成后再调回。

Go 的 `replace` 指令只在被构建的**主模块**中生效。当 `venus-kit` 作为依赖被引用时，
它自己的 `replace` 会被 Go 工具链忽略，因此每个下游服务都必须在自己的 `go.mod` 里
重复同一条。这是 Go 的硬性约束，而非可选项。将该 fork 保留在原始的 `k8s.io/klog/v2`
模块路径下也是必需的，这样间接依赖（`client-go`、`controller-runtime` 等）才能共享
同一份全局 klog 状态，并同样支持运行时调节。上游的详细说明参见
[venus-kit README](https://github.com/infrawaves-venus/venus-kit/blob/main/README.md#klog-fork-and-the-replace-directive)。

### 使用容器化 Go 构建

PowerShell：

```powershell
docker run --rm -ti --entrypoint go `
  -v ${PWD}:/go/src/github.com/infrawaves-venus/container-rootfs-quota `
  -w /go/src/github.com/infrawaves-venus/container-rootfs-quota `
  golang:1.26.2-trixie `
  build -mod=vendor ./cmd/agent
```

### 使用容器化 Go 测试

```powershell
docker run --rm -ti --entrypoint go `
  -v ${PWD}:/go/src/github.com/infrawaves-venus/container-rootfs-quota `
  -w /go/src/github.com/infrawaves-venus/container-rootfs-quota `
  golang:1.26.2-trixie `
  test -mod=vendor ./...
```

## 安装

```bash
## containerd
helm upgrade --install container-rootfs-quota charts/container-rootfs-quota \
  -n paas-system \
  --create-namespace \
  --set agent.image=docker.io/library/container-rootfs-quota:v1.0 \
  --set runtime.type=containerd \
  --set driver.type=ext4 \
  --set driver.backingFsBlockDev=xxxx \
  --set agent.defaultQuota=64Mi

## docker
helm upgrade --install container-rootfs-quota charts/container-rootfs-quota \
  -n paas-system \
  --create-namespace \
  --set agent.image=docker.io/library/container-rootfs-quota:v1.0 \
  --set runtime.type=docker \
  --set driver.type=ext4 \
  --set driver.backingFsBlockDev=xxxxxx \
  --set runtime.docker.dataRoot=/var/lib/docker \
  --set agent.defaultQuota=64Mi
```

前置条件：

- Kubernetes v1.25+
- 已安装 `cert-manager`
- 存在 `clusterIssuerName` 指定的 `ClusterIssuer`（默认 `selfsigned`），用于签发
  validating webhook 证书。webhook 的 HTTPS server（由 `venus-kit` 提供）会在
  cert-manager 轮换证书后，于下一次 TLS 握手时从磁盘热加载新证书，因此续期无需
  重启 agent pod 即可生效。
- 节点上可访问配置的 runtime socket 和 data root
- 节点文件系统已启用 project quota

`driver.backingFsBlockDev` 为**必填**项，没有默认值。它必须指向用于 project quota
操作的已挂载块设备，例如 `/dev/dm-0`。当该值为空时 chart 会终止安装，请通过
`--set driver.backingFsBlockDev=<device>` 或在 values 文件中显式设置。

`agent.podSelector` 默认为空，此时节点上的所有 Pod 都会纳入 quota 限制。如果只想让满足
特定 label 的 Pod 才受 quota 限制，可以将 `agent.podSelector` 设置为对应的 label
选择器，例如
`--set agent.podSelector="resource.example.com/instance-name,resource.example.com/managed=true"`。

`agent.annotationKey` 默认为 `rootfs.paas.infrawaves.com/quota`，是 agent 读取以声明
rootfs 配额的 Pod annotation。可以将其自定义为符合自己 annotation 规范的 key，例如
`--set agent.annotationKey="rootfs.example.com/quota"`。

## Helm Chart 说明

chart 当前已包含：

- `DaemonSet`
- `RBAC`
- `Certificate`
- `ValidatingWebhookConfiguration`

chart 中 webhook 的默认配置为：

- `webhook.enabled: true`
- `webhook.failurePolicy: Fail`

`pkg/validating/webhook.go` 已能正确返回 AdmissionReview，因此 webhook 采用
fail-closed：当 agent 不可达时，`Quota` 的 CREATE/UPDATE 会被拒绝。若希望
fail-open，可将 `webhook.failurePolicy` 设为 `Ignore`。

## 配额示例

```yaml
apiVersion: paas.infrawaves.com/v1alpha1
kind: Quota
metadata:
  name: nginx-rootfs
  namespace: default
spec:
  podSelector:
    matchLabels:
      app: nginx
  sizeByContainer:
    nginx: 10Gi
```

或者直接给 Pod 打 annotation（annotation key 为默认值，可通过 `agent.annotationKey`
自定义）：

```yaml
metadata:
  annotations:
    rootfs.paas.infrawaves.com/quota: 10Gi
```

## 文档

- [Project ID 生成与配额机制](docs/project-id-and-quota_CN.md)
- [启用 ext4 Project Quota（根文件系统）](docs/enable-ext4-project-quota_CN.md)

## 致谢

`pkg/quota/quota_linux.go` 改编自
[Moby (Docker)](https://github.com/moby/moby) 项目，具体为
[`daemon/internal/quota/projectquota.go`](https://github.com/moby/moby/blob/master/daemon/internal/quota/projectquota.go)，
Copyright 2012-2017 Docker, Inc.，基于 Apache License 2.0 授权。归属信息详见
[NOTICE](NOTICE)。

## 许可证

本项目基于 Apache License 2.0 开源，详见 [LICENSE](LICENSE) 和 [NOTICE](NOTICE)。
