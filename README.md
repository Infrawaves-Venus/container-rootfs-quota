# Container RootFS Quota

English | [简体中文](README_CN.md)

`container-rootfs-quota` is a Kubernetes node agent that enforces per-container
root filesystem quotas through:

- a namespaced `Quota` CRD
- the pod annotation `rootfs.paas.infrawaves.com/quota`
- filesystem project-quota support from xfs/ext4

## Overview

The agent watches `Quota` resources and node-local Pods, resolves each
container's rootfs path from the configured container runtime, then reads or
updates the quota through the configured filesystem driver.

Two ways to declare a quota:

- **Pod annotation**: `rootfs.paas.infrawaves.com/quota` (default key, configurable
  via `agent.annotationKey`)
- **Quota CRD**: targets a Pod directly or via `podSelector`, with
  per-container quota values

Current implementation status:

- runtime: **docker** ✅
- runtime: **containerd** ✅
- filesystem driver: **xfs** ✅
- filesystem driver: **ext4** ✅
- validating webhook logic: ✅

For how project IDs are allocated (backing-fs scoped, not globally unique), how
existing Docker project IDs are reused, and how this differs from the Docker
daemon's node-global quota, see
[docs/project-id-and-quota.md](docs/project-id-and-quota.md).

The Helm chart defaults to **containerd** + **ext4**; docker and xfs are fully
supported alternatives selected via `runtime.type` / `driver.type`.

## Architecture

```text
                      +----------------------+
                      |   kube-apiserver     |
                      +----------+-----------+
                                 |
                  watches        |        validates
            Quota / Pod / Secret |        Quota CREATE/UPDATE
                                 v
         +---------------------------------------------------+
         | container-rootfs-quota (DaemonSet, one per node) |
         |                                                   |
         |  agent                                            |
         |  +---------------------------------------------+  |
         |  | controller-runtime reconciler               |  |
         |  | - resolves target Pods                      |  |
         |  | - reads pod annotation / Quota spec         |  |
         |  | - resolves container rootfs path            |  |
         |  | - applies quota via driver                  |  |
         |  | - updates Quota.status                      |  |
         |  +---------------------------------------------+  |
         |                    |                              |
         |                    v                              |
         |   runtime resolver (docker | containerd)         |
         |                    |                              |
         |                    v                              |
         |     quota driver (xfs | ext4)                    |
         +---------------------------------------------------+
```

## Custom Resource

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

Supported spec fields:

| Field | Purpose |
| --- | --- |
| `spec.pod` | Target a single Pod by name |
| `spec.podSelector` | Target Pods by label selector |
| `spec.sizeByContainer` | Per-container quota values |

Status is written back as a list under `status.containers[]`, keyed by
`podName` + `containerName`. Each node agent applies only its own entries via
Server-Side Apply (field manager `agent-<nodeName>`), so multiple nodes never
conflict. Each entry contains:

- `podName`, `containerName`, `nodeName`
- `previousQuota`, `currentQuota`
- `modifiedAt`
- `error`

## Project Layout

```text
.
├── cmd/agent/                        # cobra entrypoint
├── pkg/agent/                        # reconciler, cache filters, metrics, debug API
├── pkg/api/v1alpha1/                 # Quota CRD types + deepcopy
├── pkg/driver/                       # quota driver selection and implementations
│   ├── ext4/                         # implemented driver
│   ├── internal/projectquota/        # shared project-ID allocation/state
│   └── xfs/                          # implemented driver
├── pkg/exporter/                     # rootfs usage exporter
├── pkg/quota/                        # low-level quota syscalls (cgo / linux)
├── pkg/runtime/                      # runtime selection and implementations
│   ├── containerd/                   # implemented runtime
│   └── docker/                       # implemented runtime
├── pkg/validating/                   # validating webhook HTTP endpoint
├── charts/container-rootfs-quota/    # Helm chart
├── docs/                             # notes and operational docs
├── Dockerfile
└── Makefile
```

## Development Status

Implemented:

- `venus-kit`-based cobra / viper / controller-runtime bootstrap
- `Quota` CRD registration and generated manifest
- reconcile flow for Pod annotation + `Quota` CRD
- container rootfs path resolution for **docker** and **containerd**
- quota get/set flow for **xfs** and **ext4**
- validating webhook admission logic in `pkg/validating/webhook.go`
- rootfs usage exporter
- Helm chart for DaemonSet / RBAC / Certificate / webhook registration

This implementation has been validated in production on real Linux nodes,
including the containerd overlay flow and the ext4 `prjquota` flow against a
real backing block device.

## Roadmap

The current implementation requires **every node in the Kubernetes cluster to
share the same data-disk configuration** — the same runtime data root (e.g.
`/var/lib/containerd`) and the same backing-fs block device (e.g.
`/dev/nvme0n1p3`) on all nodes. These settings are delivered as global Helm
chart values today and applied uniformly to every node.

Future work will add per-node configuration so that different nodes can have
their own data-disk layouts (different runtime data roots, different backing-fs
block devices, etc.), accommodating hardware-heterogeneous clusters.

Future work will also **reduce the agent's privileges to the minimum
necessary**. The DaemonSet currently runs with `securityContext.privileged:
true` (see [Security Context and Privileges](#security-context-and-privileges)).
The goal is to replace blanket `privileged` access with only the specific Linux
capabilities and host mounts the quota syscalls actually require (for example a
narrowed `capabilities.add` set such as `SYS_ADMIN` / `SYS_RESOURCE`, plus
tightly scoped `hostPath` mounts), so the agent follows the principle of least
privilege.

## Security Context and Privileges

The agent DaemonSet currently runs as a **privileged container**
(`securityContext.privileged: true`). This is required because enforcing
per-container rootfs quotas is fundamentally a host-level, kernel-level
operation:

- **Filesystem quota syscalls.** The driver issues `quotactl(2)` and
  project-ID `ioctl`s (`FS_IOC_FSSETXATTR` / `FS_IOC_FSGETXATTR`) directly
  against the backing block device. These calls require `CAP_SYS_ADMIN` and
  `CAP_SYS_RESOURCE`.
- **Host block-device access.** The ext4 driver operates on the raw backing-fs
  block device (e.g. `/dev/nvme0n1p3`) mounted into the container.
- **Host mount / PID namespace access.** The containerd runtime resolves a
  container's overlay `upperdir` by reading host PID 1 mountinfo (`hostPID` +
  host `/proc`), and the data-root mount uses `mountPropagation: Bidirectional`.

Because of the above, the chart sets `privileged: true` on the agent container
today.

> **Note:** `privileged: true` is broader than what the agent strictly needs.
> Narrowing this to the minimum required capabilities and host mounts is
> planned — see [Roadmap](#roadmap).

## Building

Because quota operations rely on cgo and Linux quota syscalls, **native Windows
builds are not a valid verification path** on this workstation.

Use the containerized toolchain instead.

### Regenerate code

```bash
make generate
make manifests
```

On Windows, `make generate` prints `controller-gen` warnings and a
`failed executing generator` / `not all generators ran successfully` error from the
apply-configuration generator. This is expected: that generator emits import paths with the
OS path separator (`\`) on Windows. `hack/fix-applyconfiguration` rewrites them afterward and
runs only on Windows, so the output is safe to ignore as long as `make generate` exits 0.

### Vendoring (`-mod=vendor`)

Both the [Dockerfile](Dockerfile) image build (via `make agent` / `make build`)
and the example `docker run` commands below pass `-mod=vendor`. This makes the
build use the local `vendor/` directory instead of downloading modules from the
network, which **speeds up container builds and removes the per-build dependency
download**.

The `vendor/` directory is intentionally **not** committed (it is listed in
[.gitignore](.gitignore)). Because of this, you must populate it once before any
container-based build with `-mod=vendor` can succeed:

```bash
go mod vendor
```

If you would rather not vendor, you can simply **drop `-mod=vendor`** from the
`go build` line in the [Dockerfile](Dockerfile) and from the `docker run`
commands below; Go will then download modules normally at build time.

### klog fork and the `replace` directive

This project builds on [`venus-kit`](https://github.com/infrawaves-venus/venus-kit),
which depends on a fork of `k8s.io/klog/v2`. Our [go.mod](go.mod) therefore
repeats the same `replace` line:

```go
replace k8s.io/klog/v2 => github.com/tedli/klog/v2 v2.0.0-20260407032038-5a4969b5a1c1
```

The fork adds an HTTP API (`klog.Configure`) that lets operators change the log
level of a running process at runtime — useful during an incident to temporarily
raise verbosity without restarting the agent, then lower it again.

`replace` directives in Go only take effect in the **main module** being built.
When `venus-kit` is consumed as a dependency, its own `replace` is ignored by the
Go toolchain, so every downstream service must repeat the same line in its
`go.mod`. This is a Go hard constraint, not a choice. Keeping the fork under the
original `k8s.io/klog/v2` module path is required so that indirect dependencies
(`client-go`, `controller-runtime`, …) share the same global klog state and can
also be tuned at runtime. See the
[venus-kit README](https://github.com/infrawaves-venus/venus-kit/blob/main/README.md#klog-fork-and-the-replace-directive)
for the upstream rationale.

### Build with Dockerized Go

PowerShell:

```powershell
docker run --rm -ti --entrypoint go `
  -v ${PWD}:/go/src/github.com/infrawaves-venus/container-rootfs-quota `
  -w /go/src/github.com/infrawaves-venus/container-rootfs-quota `
  golang:1.26.2-trixie `
  build -mod=vendor ./cmd/agent
```

### Run tests with Dockerized Go

```powershell
docker run --rm -ti --entrypoint go `
  -v ${PWD}:/go/src/github.com/infrawaves-venus/container-rootfs-quota `
  -w /go/src/github.com/infrawaves-venus/container-rootfs-quota `
  golang:1.26.2-trixie `
  test -mod=vendor ./...
```

## Installing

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

Prerequisites:

- Kubernetes v1.25+
- `cert-manager`
- a `ClusterIssuer` referenced by `clusterIssuerName` (default: `selfsigned`)
  for the validating webhook certificate. The webhook HTTPS server (provided by
  `venus-kit`) hot-reloads this certificate from disk on the next TLS handshake
  after cert-manager rotates it, so renewals take effect without restarting the
  agent pods.
- host access to the configured runtime socket and data root
- filesystem project quota enabled on the target nodes

`driver.backingFsBlockDev` is **required** and has no default. It must point at
the mounted block device used for project-quota operations, for example
`/dev/dm-0`. The chart aborts installation when it is left empty, so pass it via
`--set driver.backingFsBlockDev=<device>` or set it in your values file.

`agent.podSelector` is empty by default, which considers every Pod on the node
for quota. If you only want Pods carrying specific labels to be subject to quota,
set `agent.podSelector` to a label selector, for example
`--set agent.podSelector="resource.example.com/instance-name,resource.example.com/managed=true"`.

`agent.annotationKey` defaults to `rootfs.paas.infrawaves.com/quota` and is the
Pod annotation the agent reads to declare a rootfs quota. You can customize it to
fit your own annotation convention, for example
`--set agent.annotationKey="rootfs.example.com/quota"`.

## Helm Chart Notes

The chart now includes:

- `DaemonSet`
- `RBAC`
- `Certificate`
- `ValidatingWebhookConfiguration`

The webhook is configured with:

- `webhook.enabled: true`
- `webhook.failurePolicy: Fail`

`pkg/validating/webhook.go` returns proper AdmissionReview responses, so the
webhook fails closed: `Quota` CREATE/UPDATE is rejected when the agent is
unreachable. Set `webhook.failurePolicy: Ignore` if you prefer fail-open
behavior.

## Example Quota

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

Or annotate a Pod directly (the annotation key is the default, configurable via
`agent.annotationKey`):

```yaml
metadata:
  annotations:
    rootfs.paas.infrawaves.com/quota: 10Gi
```

## Documentation

- [Project ID Allocation and Quota Mechanism](docs/project-id-and-quota.md)
- [Enabling ext4 Project Quota (Root Filesystem)](docs/enable-ext4-project-quota.md)

## Acknowledgments

`pkg/quota/quota_linux.go` is derived from the
[Moby (Docker)](https://github.com/moby/moby) project, specifically
[`daemon/internal/quota/projectquota.go`](https://github.com/moby/moby/blob/master/daemon/internal/quota/projectquota.go),
Copyright 2012-2017 Docker, Inc., licensed under the Apache License, Version 2.0.
See [NOTICE](NOTICE) for attribution details.

## License

Licensed under the Apache License, Version 2.0. See [LICENSE](LICENSE) and
[NOTICE](NOTICE) for details.
