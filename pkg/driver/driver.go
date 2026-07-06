package driver

import (
	"errors"

	"github.com/go-logr/logr"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/driver/ext4"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/driver/xfs"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

const (
	flagDriverType    = "driver-type"
	driverTypeExt4    = "ext4"
	driverTypeXfs     = "xfs"
	defaultDriverType = driverTypeXfs
)

// ErrUnsupportedDriverType is returned when the configured driver type is not known.
var ErrUnsupportedDriverType = errors.New("unsupported driver type")

var driverFactory = map[string]func(logr.Logger) (types.QuotaDriver, error){
	driverTypeExt4: ext4.NewDriver,
	driverTypeXfs:  xfs.NewDriver,
}

// RegisterFlags registers the driver selection command line flags.
func RegisterFlags(pfs *pflag.FlagSet) {
	pfs.String(flagDriverType, defaultDriverType, "Quota driver used to read and enforce rootfs quotas.")
}

// NewDriver instantiates the QuotaDriver implementation selected by command line flags.
func NewDriver(logger logr.Logger) (types.QuotaDriver, error) {
	runtimeType := viper.GetString(flagDriverType)
	ctor, supported := driverFactory[runtimeType]
	if !supported {
		return nil, ErrUnsupportedDriverType
	}
	return ctor(logger)
}
