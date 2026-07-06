package docker

import (
	"context"
	"path"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

// NewRuntime returns a ContainerRuntime backed by a Docker engine client.
func NewRuntime(logger logr.Logger) (rt types.ContainerRuntime, err error) {
	var dc *client.Client
	if dc, err = client.NewClientWithOpts(client.FromEnv); err != nil {
		return
	}
	rt = &crt{logger: logger, client: dc}
	return
}

type crt struct {
	client *client.Client
	logger logr.Logger
}

const (
	containerIDDockerPrefix = "docker://"
	dockerPrefixLength      = len(containerIDDockerPrefix)
	graphDriverWorkDirKey   = "WorkDir"
)

func (rt *crt) GetContainerRootFSPath(ctx context.Context, pod *corev1.Pod, containerName string) (rootFSPath string, err error) {
	logger := rt.logger.WithValues("pod", pod.Name, "namespace", pod.Namespace, "name", containerName)
	var containerID string
	if cs := pod.Status.ContainerStatuses; len(cs) > 0 {
		for _, c := range cs {
			if c.Name == containerName {
				if len(c.ContainerID) < dockerPrefixLength {
					err = types.ErrContainerNotCreated
					return
				}
				containerID = c.ContainerID[dockerPrefixLength:]
				break
			}
		}
	}
	if containerID == "" {
		err = types.ErrContainerNotFound
		return
	}
	logger = logger.WithValues("containerID", containerID)
	var obj container.InspectResponse
	if obj, err = rt.client.ContainerInspect(ctx, containerID); err != nil {
		logger.Error(err, "inspect container failed")
		return
	}
	rootFSPath = rootFSPathFromGraphDriver(obj.GraphDriver.Data)
	return
}

func rootFSPathFromGraphDriver(data map[string]string) string {
	return path.Dir(data[graphDriverWorkDirKey])
}
