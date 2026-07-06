package main

import (
	"errors"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlmgr "sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/agent"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/driver"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/driver/xfs"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/exporter"
	containerruntime "github.com/infrawaves-venus/container-rootfs-quota/pkg/runtime"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/validating"

	"github.com/infrawaves-venus/venus-kit/pkg/app"
	"github.com/infrawaves-venus/venus-kit/pkg/constants"
	basemgr "github.com/infrawaves-venus/venus-kit/pkg/manager"
	"github.com/infrawaves-venus/venus-kit/pkg/metrics"
	"github.com/infrawaves-venus/venus-kit/pkg/version"
)

var (
	ErrNodeNameNotSpecified = errors.New("node name not specified")
)

func newRootCommand() *cobra.Command {
	var init func() error
	cmd := &cobra.Command{
		Use:   version.Name,
		Short: "Kubernetes container rootfs quota agent.",
		Long: "A Kubernetes node agent that enforces container root filesystem quotas " +
			"through a Quota CRD and the rootfs.paas.infrawaves.com/quota pod annotation.",
		FParseErrWhitelist: cobra.FParseErrWhitelist{
			UnknownFlags: true,
		},
		CompletionOptions: cobra.CompletionOptions{
			DisableDefaultCmd: true,
		},
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, _ []string) (err error) {
			var base app.Base
			if base, err = app.BaseContext(app.WithInit(init)); err != nil {
				return
			}

			if base.NodeName == "" {
				err = ErrNodeNameNotSpecified
				base.Logger.Error(err, "node identity missing")
				return
			}

			cacheOptions := make(map[client.Object]cache.ByObject)
			if err = agent.RegisterCacheOption(base.NodeName, cacheOptions); err != nil {
				base.Logger.Error(err, "register quota cache selectors failed")
				return
			}

			var mgr ctrlmgr.Manager
			var cfg *rest.Config
			var scheme *runtime.Scheme
			if mgr, cfg, scheme, err = basemgr.NewManager(base.RootLogger, cacheOptions,
				clientgoscheme.AddToScheme, v1alpha1.AddToScheme); err != nil {
				base.Logger.Error(err, "create manager failed")
				return
			}

			webhook := validating.NewWebhook(base.RootLogger, mgr.GetClient())
			base.HTTPGin.RegisterRoute(webhook.RegisterRoute)

			if err = mgr.Add(base.HTTPGin); err != nil {
				base.Logger.Error(err, "register gin server to manager failed")
				return
			}

			var cri types.ContainerRuntime
			if cri, err = containerruntime.NewRuntime(base.RootLogger); err != nil {
				base.Logger.Error(err, "create container runtime failed")
				return
			}

			var drv types.QuotaDriver
			if drv, err = driver.NewDriver(base.RootLogger); err != nil {
				base.Logger.Error(err, "create driver failed")
				return
			}

			requeueDuration := viper.GetDuration(constants.FlagControllerRequeueDuration)
			var debugger *agent.Debugger
			if debugger, err = agent.RegisterToManager(
				base.RootLogger, base.NodeName, mgr, scheme, cfg, requeueDuration, cri, drv); err != nil {
				base.Logger.Error(err, "register quota controller with manager failed")
				return
			}
			base.HTTPGin.RegisterRoute(debugger.RegisterRoute)

			metrics.RegisterScrapeHook(exporter.NewScrapeHook(base.RootLogger, mgr.GetCache(), base.NodeName, cri))

			base.Logger.Info("agent started")
			defer base.Logger.Info("agent finished")
			if err = mgr.Start(base.Ctx); err != nil {
				base.Logger.Error(err, "start manager failed")
				return
			}
			return
		},
	}

	init = app.PrepareFlags(version.Name, cmd,
		basemgr.RegisterFlags,
		containerruntime.RegisterFlags,
		xfs.RegisterFlags,
		driver.RegisterFlags,
		agent.RegisterFlags,
		func(pfs *pflag.FlagSet) {
			pfs.Duration(constants.FlagControllerRequeueDuration, constants.DefaultControllerRequeueDuration,
				"Delay before retrying status conflicts or transient quota updates.")
		})
	return cmd
}

func main() {
	_ = newRootCommand().Execute()
}
