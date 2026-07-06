package containerd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/go-logr/logr"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	corev1 "k8s.io/api/core/v1"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

const (
	containerIDContainerdPrefix = "containerd://"
	containerdPrefixLength      = len(containerIDContainerdPrefix)
	defaultNamespace            = "k8s.io"
	defaultRuntimeStateRoot     = "/run/containerd/io.containerd.runtime.v2.task"
	defaultHostProcRoot         = "/host/proc"
	defaultHostMountInfoPID     = "1"
	flagHostProcRoot            = "containerd-host-proc-root"
	flagRuntimeStateRoot        = "containerd-runtime-state-root"
	rootFSDirectoryName         = "rootfs"
)

// ErrRootFSPathNotFound is returned when the container exists but its writable
// snapshot path cannot be resolved from the containerd runtime mount.
var ErrRootFSPathNotFound = errors.New("containerd rootfs path not found")

// RegisterFlags registers containerd runtime flags.
func RegisterFlags(pfs *pflag.FlagSet) {
	pfs.String(flagHostProcRoot, defaultHostProcRoot, "Path where the host /proc filesystem is mounted.")
	pfs.String(flagRuntimeStateRoot, defaultRuntimeStateRoot, "Path to containerd runtime v2 task state root.")
}

// NewRuntime returns a ContainerRuntime backed by containerd runtime state.
func NewRuntime(logger logr.Logger) (types.ContainerRuntime, error) {
	hostProcRoot := viper.GetString(flagHostProcRoot)
	if hostProcRoot == "" {
		hostProcRoot = defaultHostProcRoot
	}
	runtimeStateRoot := viper.GetString(flagRuntimeStateRoot)
	if runtimeStateRoot == "" {
		runtimeStateRoot = defaultRuntimeStateRoot
	}
	return &crt{
		logger:           logger,
		namespace:        defaultNamespace,
		runtimeStateRoot: runtimeStateRoot,
		hostProcRoot:     hostProcRoot,
		readFile:         os.ReadFile,
	}, nil
}

type crt struct {
	logger           logr.Logger
	namespace        string
	runtimeStateRoot string
	hostProcRoot     string
	readFile         func(string) ([]byte, error)
}

// GetContainerRootFSPath resolves a container's writable overlay layer on the
// host by parsing the host PID 1 mountinfo for the overlay mount that the
// containerd runtime-v2 task creates at <runtimeStateRoot>/<namespace>/<id>/rootfs,
// then returning the parent of its upperdir (the snapshot directory).
//
// This intentionally reads the live mount table instead of the containerd CRI
// or snapshotter APIs:
//   - The CRI mounts field only describes pod-spec volume mounts and never
//     exposes the rootfs overlay upperdir, so it cannot answer this question.
//   - The overlay snapshotter API is the authoritative source, but it pulls in
//     the heavy containerd gRPC client and needs socket access plus extra
//     privileges for a value identical to what mountinfo already reports.
//   - mountinfo is the ground truth of what is actually mounted and written to,
//     which is exactly what the quota must target, behind a read-only
//     /host/proc dependency.
//
// Trade-off: it assumes the overlay mount is visible in PID 1's mount namespace
// (true for containerd + runc runtime-v2 tasks) and is overlayfs-specific.
func (rt *crt) GetContainerRootFSPath(ctx context.Context, pod *corev1.Pod, containerName string) (string, error) {
	_ = ctx
	logger := rt.logger.WithValues("pod", pod.Name, "namespace", pod.Namespace, "name", containerName)

	containerID, err := containerIDFromPodStatus(pod, containerName)
	if err != nil {
		return "", err
	}
	logger = logger.WithValues("containerID", containerID)

	rootFSMountPoint := rt.containerRootFSPath(containerID)
	mountInfoPath := rt.hostMountInfoPath()
	logger = logger.WithValues("rootFSMountPoint", rootFSMountPoint, "mountInfoPath", mountInfoPath)

	upperDir, err := rt.overlayUpperDir(mountInfoPath, rootFSMountPoint)
	if err != nil {
		logger.Error(err, "resolve containerd writable snapshot failed", "mountInfoPath", mountInfoPath)
		return "", err
	}
	return path.Dir(upperDir), nil
}

func containerIDFromPodStatus(pod *corev1.Pod, containerName string) (string, error) {
	if cs := pod.Status.ContainerStatuses; len(cs) > 0 {
		for _, c := range cs {
			if c.Name != containerName {
				continue
			}
			if !strings.HasPrefix(c.ContainerID, containerIDContainerdPrefix) ||
				len(c.ContainerID) <= containerdPrefixLength {
				return "", types.ErrContainerNotCreated
			}
			return c.ContainerID[containerdPrefixLength:], nil
		}
	}
	return "", types.ErrContainerNotFound
}

func (rt *crt) containerRootFSPath(containerID string) string {
	return path.Join(rt.runtimeStateRoot, rt.namespace, containerID, rootFSDirectoryName)
}

func (rt *crt) hostMountInfoPath() string {
	return path.Join(rt.hostProcRoot, defaultHostMountInfoPID, "mountinfo")
}

func (rt *crt) overlayUpperDir(mountInfoPath, mountPoint string) (string, error) {
	readFile := rt.readFile
	if readFile == nil {
		readFile = os.ReadFile
	}

	data, err := readFile(mountInfoPath)
	if err != nil {
		return "", fmt.Errorf("read mountinfo: %w", err)
	}

	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		entry, err := parseMountInfo(line)
		if err != nil {
			return "", err
		}
		if entry.mountPoint != mountPoint || entry.fsType != "overlay" {
			continue
		}
		upperDir, ok := mountOption(entry.superOptions, "upperdir")
		if !ok || upperDir == "" {
			return "", fmt.Errorf("%w: overlay upperdir is missing for %s in %s", ErrRootFSPathNotFound, mountPoint, mountInfoPath)
		}
		return unescapeMountInfoPath(upperDir), nil
	}
	return "", fmt.Errorf("%w: %s in %s", ErrRootFSPathNotFound, mountPoint, mountInfoPath)
}

type mountInfoEntry struct {
	mountPoint   string
	fsType       string
	superOptions string
}

func parseMountInfo(line string) (mountInfoEntry, error) {
	before, after, ok := strings.Cut(line, " - ")
	if !ok {
		return mountInfoEntry{}, fmt.Errorf("parse mountinfo: separator not found in %q", line)
	}

	fields := strings.Fields(before)
	if len(fields) < 5 {
		return mountInfoEntry{}, fmt.Errorf("parse mountinfo: invalid mount fields in %q", line)
	}
	trailing := strings.Fields(after)
	if len(trailing) < 3 {
		return mountInfoEntry{}, fmt.Errorf("parse mountinfo: invalid filesystem fields in %q", line)
	}

	return mountInfoEntry{
		mountPoint:   unescapeMountInfoPath(fields[4]),
		fsType:       trailing[0],
		superOptions: trailing[2],
	}, nil
}

func mountOption(options, key string) (string, bool) {
	prefix := key + "="
	for _, option := range strings.Split(options, ",") {
		if strings.HasPrefix(option, prefix) {
			return strings.TrimPrefix(option, prefix), true
		}
	}
	return "", false
}

func unescapeMountInfoPath(value string) string {
	replacer := strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	)
	return replacer.Replace(value)
}
