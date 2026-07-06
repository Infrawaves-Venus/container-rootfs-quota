package containerd

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

func TestNewRuntimeReturnsRuntime(t *testing.T) {
	rt, err := NewRuntime(logr.Discard())
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	if rt == nil {
		t.Fatal("NewRuntime() returned nil runtime")
	}
}

func TestGetContainerRootFSPathReturnsOverlayUpperDirParent(t *testing.T) {
	containerID := "2f7f6c4c8b27"
	rt := &crt{
		logger:           logr.Discard(),
		namespace:        "k8s.io",
		runtimeStateRoot: "/run/containerd/io.containerd.runtime.v2.task",
		hostProcRoot:     "/host/proc",
		readFile: func(name string) ([]byte, error) {
			switch name {
			case "/host/proc/1/mountinfo":
				return []byte(strings.Join([]string{
					`100 29 0:88 / /proc rw,relatime - proc proc rw`,
					`456 29 0:93 / /run/containerd/io.containerd.runtime.v2.task/k8s.io/2f7f6c4c8b27/rootfs rw,relatime - overlay overlay rw,lowerdir=/lower,upperdir=/var/lib/containerd/io.containerd.snapshotter.v1.overlayfs/snapshots/42/fs,workdir=/var/lib/containerd/io.containerd.snapshotter.v1.overlayfs/snapshots/42/work`,
				}, "\n")), nil
			default:
				t.Fatalf("readFile(%q), want host mountinfo path", name)
				return nil, nil
			}
		},
	}
	pod := podWithContainerID("app", containerIDContainerdPrefix+containerID)

	got, err := rt.GetContainerRootFSPath(context.Background(), pod, "app")
	if err != nil {
		t.Fatalf("GetContainerRootFSPath() error = %v", err)
	}
	want := "/var/lib/containerd/io.containerd.snapshotter.v1.overlayfs/snapshots/42"
	if got != want {
		t.Fatalf("GetContainerRootFSPath() = %q, want %q", got, want)
	}
}

func TestGetContainerRootFSPathReturnsContainerErrors(t *testing.T) {
	tests := []struct {
		name          string
		pod           *corev1.Pod
		containerName string
		want          error
	}{
		{
			name:          "missing status",
			pod:           podWithContainerID("app", containerIDContainerdPrefix+"abc"),
			containerName: "worker",
			want:          types.ErrContainerNotFound,
		},
		{
			name:          "empty container id",
			pod:           podWithContainerID("app", containerIDContainerdPrefix),
			containerName: "app",
			want:          types.ErrContainerNotCreated,
		},
		{
			name:          "wrong runtime prefix",
			pod:           podWithContainerID("app", "docker://abc"),
			containerName: "app",
			want:          types.ErrContainerNotCreated,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := &crt{logger: logr.Discard()}
			_, err := rt.GetContainerRootFSPath(context.Background(), tt.pod, tt.containerName)
			if !errors.Is(err, tt.want) {
				t.Fatalf("GetContainerRootFSPath() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestGetContainerRootFSPathReturnsNotFoundWhenMountMissing(t *testing.T) {
	rt := &crt{
		logger:           logr.Discard(),
		namespace:        "k8s.io",
		runtimeStateRoot: "/run/containerd/io.containerd.runtime.v2.task",
		hostProcRoot:     "/host/proc",
		readFile: func(name string) ([]byte, error) {
			switch name {
			case "/host/proc/1/mountinfo":
				return []byte(`100 29 0:88 / / rw,relatime - tmpfs tmpfs rw`), nil
			default:
				t.Fatalf("readFile(%q), want host mountinfo path", name)
				return nil, nil
			}
		},
	}
	pod := podWithContainerID("app", containerIDContainerdPrefix+"abc")

	_, err := rt.GetContainerRootFSPath(context.Background(), pod, "app")
	if !errors.Is(err, ErrRootFSPathNotFound) {
		t.Fatalf("GetContainerRootFSPath() error = %v, want %v", err, ErrRootFSPathNotFound)
	}
}

func TestParseMountInfoUnescapesPaths(t *testing.T) {
	entry, err := parseMountInfo(`456 29 0:93 / /run/containerd/io.containerd.runtime.v2.task/k8s.io/id/rootfs rw,relatime - overlay overlay rw,upperdir=/var/lib/containerd/snapshots/a\040b/fs,workdir=/work`)
	if err != nil {
		t.Fatalf("parseMountInfo() error = %v", err)
	}
	if entry.mountPoint != "/run/containerd/io.containerd.runtime.v2.task/k8s.io/id/rootfs" {
		t.Fatalf("mountPoint = %q", entry.mountPoint)
	}
	upperDir, ok := mountOption(entry.superOptions, "upperdir")
	if !ok {
		t.Fatal("upperdir option not found")
	}
	if got := unescapeMountInfoPath(upperDir); got != "/var/lib/containerd/snapshots/a b/fs" {
		t.Fatalf("upperdir = %q", got)
	}
}

func podWithContainerID(name, containerID string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "demo"},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: name, ContainerID: containerID},
			},
		},
	}
}
