package runtime

import (
	"errors"

	"github.com/go-logr/logr"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/runtime/containerd"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/runtime/docker"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

const (
	flagRuntimeType       = "runtime-type"
	runtimeTypeContainerd = "containerd"
	runtimeTypeDocker     = "docker"
	defaultRuntimeType    = runtimeTypeDocker
)

// ErrUnsupportedRuntimeType is returned when the configured runtime type is not known.
var ErrUnsupportedRuntimeType = errors.New("unsupported runtime type")

var runtimeFactory = map[string]func(logr.Logger) (types.ContainerRuntime, error){
	runtimeTypeContainerd: containerd.NewRuntime,
	runtimeTypeDocker:     docker.NewRuntime,
}

// RegisterFlags registers the runtime selection command line flags.
func RegisterFlags(pfs *pflag.FlagSet) {
	pfs.String(flagRuntimeType, defaultRuntimeType, "Container runtime used to resolve container rootfs paths.")
	containerd.RegisterFlags(pfs)
}

// NewRuntime instantiates the ContainerRuntime selected by command line flags.
func NewRuntime(logger logr.Logger) (types.ContainerRuntime, error) {
	runtimeType := viper.GetString(flagRuntimeType)
	ctor, supported := runtimeFactory[runtimeType]
	if !supported {
		return nil, ErrUnsupportedRuntimeType
	}
	return ctor(logger)
}
