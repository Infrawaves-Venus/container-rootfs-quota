# AGENTS.md

This file provides guidance to AI agents when working with code in this
repository.

## What this project is

`container-rootfs-quota` is a Kubernetes node agent that enforces per-container
root filesystem quotas by combining:

- a namespaced `Quota` CRD (`paas.infrawaves.com/v1alpha1`)
- the pod annotation `rootfs.paas.infrawaves.com/quota`
- filesystem quota primitives from xfs/ext4

The process model, flag handling, logging, HTTP server, and controller-runtime
integration follow `venus-kit` conventions shared by sibling repositories
under `github.com/infrawaves-venus/*`.

Both container runtimes (`docker`, `containerd`) and both filesystem drivers
(`xfs`, `ext4`) are implemented, as is the `Quota` validating webhook. The Helm
chart currently defaults to `runtime.type: containerd` and `driver.type: ext4`.

## Architecture cheat sheet

Entrypoint and wiring:

- `cmd/agent/main.go` — cobra root command. Uses
  `github.com/infrawaves-venus/venus-kit/pkg/app.BaseContext` to obtain a
  `logr.Logger`, a Gin HTTP server, and a base context. Then:
  1. Builds controller-runtime cache selectors via `agent.RegisterCacheOption(...)`.
  2. Creates the controller manager through `venus-kit/pkg/manager.NewManager`.
  3. Registers the shared Gin server as a manager runnable.
  4. Registers the placeholder validating webhook route at `/validate`.
  5. Resolves the container runtime via `pkg/runtime.NewRuntime`.
  6. Resolves the quota driver via `pkg/driver.NewDriver`.
  7. Registers the reconciler with `agent.RegisterToManager`.
  8. Registers the rootfs usage exporter from `pkg/exporter`.
  9. Starts the manager.

Controller:

- `pkg/agent/controller.go`
  - Watches both `Quota` objects and node-local `Pod` objects.
  - Narrows the pod cache to the current node and, optionally, an additional
    label selector from `--pod-selector`.
  - Applies quotas from the pod annotation first when present.
  - Otherwise resolves matching `Quota` objects through `.spec.pod` or
    `.spec.podSelector`.
  - Requeues transient container-not-created cases.

Quota application:

- `pkg/agent/agent.go`
  - Resolves the target container rootfs path from the selected runtime.
  - Reads the previous quota from the selected driver.
  - Skips no-op updates when the quota is already correct.
  - Writes status back to `Quota.status.containers` via Server-Side Apply, using
    a per-node field manager (`agent-<nodeName>`) so concurrent nodes never
    conflict.
  - Emits Kubernetes events for success/failure.

Drivers and runtimes:

- `pkg/runtime/docker/docker.go` — implemented; derives rootfs paths from the
  Docker graph driver metadata.
- `pkg/runtime/containerd/containerd.go` — implemented; resolves the writable
  overlay layer by parsing host PID 1 mountinfo for the runtime-v2 task's
  overlay mount and returning the parent of its `upperdir`. The design note on
  `GetContainerRootFSPath` records why mountinfo is preferred over the CRI
  mounts field (does not expose the rootfs upperdir) and the snapshotter API
  (heavy containerd client + socket/privilege coupling for an identical result).
- `pkg/driver/xfs/xfs.go` — implemented; uses project IDs plus xfs quota APIs.
- `pkg/driver/ext4/ext4.go` — implemented; validates `--backing-fs-block-dev`,
  checks ext4 project-quota support, then drives project IDs through
  `pkg/quota/ext4_linux.go`.
- `pkg/driver/internal/projectquota/` — shared project-ID allocation/state used
  by both drivers.
- `pkg/quota/quota_linux.go` — shared cgo-based project ID and xfs quota calls.
- `pkg/quota/ext4_linux.go` — ext4-specific low-level quota syscalls.

API:

- `pkg/api/v1alpha1/quota_types.go` — `Quota`, `QuotaList`, `QuotaSpec`,
  `QuotaStatus`, `ContainerQuotaStatus`, `QuotaModification`. Status is a
  list-map `status.containers[]` keyed by `podName` + `containerName`; the CRD
  short name is `cq`.
- `pkg/api/v1alpha1/groupversion_info.go` — group/version registration
- `pkg/api/v1alpha1/zz_generated.deepcopy.go` — generated; never hand-edit

Validation:

- `pkg/validating/webhook.go` implements the `/validate` admission handler for
  `Quota` CREATE/UPDATE: it enforces `spec.pod`/`spec.podSelector` mutual
  exclusion, DNS-name validity, a non-empty `spec.sizeByContainer`, and verifies
  the referenced Pod exists. The chart ships the matching
  `ValidatingWebhookConfiguration` with `failurePolicy: Fail`.
- The webhook is served over the shared venus-kit HTTPS server
  (`base.HTTPGin`, wired in `cmd/agent/main.go`). That server loads its TLS
  cert via venus-kit `pkg/tls` `CertReloader`, which reloads the cert/key on the
  next handshake after cert-manager rotates the files on disk. Certificate
  renewals therefore need no pod restart; the agent gets this for free from the
  venus-kit dependency and registers no TLS logic of its own.

Observability:

- `pkg/exporter/usage.go` exports per-container rootfs usage metrics.
- `venus-kit` already wires `/healthz`, `/readyz`, `/metrics`, `/version`, and
  optional `/debug/pprof`.

## Helm chart

The authoritative chart lives at:

- `charts/container-rootfs-quota/`

The chart follows standard `venus-kit` conventions:

- use `.Release.Name` instead of a custom `.Values.name`
- render a config file via `ConfigMap`
- mount TLS material under `/etc/infrawaves/pki`
- keep venus-kit manager/server flags explicit in `values.yaml`
- keep RBAC in its own template file
- keep generated CRDs in `charts/container-rootfs-quota/templates/`

Important defaults (`values.yaml`):

- `runtime.type: containerd`
- `driver.type: ext4` (requires `driver.backingFsBlockDev` to point at a real
  mounted block device)
- `webhook.failurePolicy: Fail`

Switching `runtime.type` to `docker` or `driver.type` to `xfs` is fully
supported; both alternatives are implemented.

## Build and test

This repository uses cgo for quota syscalls. **Native Windows builds are not a
supported verification path.** On this workstation, use containerized builds.

Preferred verification flows:

```bash
# regenerate deepcopy + CRD manifest
# (on Windows this prints expected controller-gen warnings/errors; hack/fix-applyconfiguration
#  repairs the apply-configuration output and runs only on Windows — ignore if exit code is 0)
make generate manifests

# render the chart
helm template debug charts/container-rootfs-quota

# containerized package build from PowerShell
docker run --rm -ti --entrypoint go \
  -v ${PWD}:/go/src/github.com/infrawaves-venus/container-rootfs-quota \
  -w /go/src/github.com/infrawaves-venus/container-rootfs-quota \
  golang:1.26.2-trixie \
  build -mod=vendor path-to-package
```

Use the same containerized pattern for `go test` when Linux/cgo code must be
compiled.

## Conventions

- **Module path:** `github.com/infrawaves-venus/container-rootfs-quota`
- **Command name:** `agent`
- **Logging:** `logr.Logger` only; prefer structured fields via `WithValues`
- **Flags/config:** cobra → pflag → viper, with `venus-kit` config loading from
  `/etc/infrawaves/agent.yaml` plus `IV_*` environment variables
- **Generated files:** never hand-edit
  - `pkg/api/v1alpha1/zz_generated.deepcopy.go`
  - `charts/container-rootfs-quota/templates/paas.infrawaves.com_quotas.yaml`
- **Vendoring:** keep `-mod=vendor` working
- **No new dependencies** unless explicitly requested

## Status

Implementation of the runtimes, drivers, and webhook is complete and has been
validated in production on real Linux nodes, including:

1. containerd runtime — overlay `upperdir` discovery against a live containerd +
   runc node (host `/proc` mounted, runtime-v2 task layout).
2. ext4 driver — the full project-quota flow on an ext4 filesystem with
   `prjquota` enabled and a real `backingFsBlockDev`.

## Things to avoid

- Do **not** revert this repo back to the pre-venus-kit scaffolding style.
- Do **not** assume Windows-native `go build` is a valid proof of correctness.
- Do **not** hand-edit generated CRD/deepcopy output.
- Do **not** rename external API surfaces (CRD group/version, annotation key)
  casually; these are compatibility-sensitive.

## When in doubt

- Follow the `venus-kit` config/manager/server conventions already used across
 this repository (see `cmd/agent/main.go` and `charts/container-rootfs-quota/`).
