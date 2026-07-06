package exporter

import (
	"context"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"

	"github.com/infrawaves-venus/venus-kit/pkg/metrics"
)

// NewScrapeHook returns a metrics.ScrapeHook that reports rootfs usage metrics
// on demand, i.e. only when the metrics endpoint is scraped.
func NewScrapeHook(logger logr.Logger, cache cache.Cache, nodeName string, runtime types.ContainerRuntime) metrics.ScrapeHook {
	ep := &exporter{
		logger:   logger.WithName("usage"),
		cache:    cache,
		runtime:  runtime,
		nodeName: nodeName,
	}
	return ep.export
}

var (
	containerRootFSUsage = metrics.Register(func(registry promauto.Factory) *prometheus.GaugeVec {
		return registry.NewGaugeVec(prometheus.GaugeOpts{
			Name: "container_rootfs_usage",
			Help: "Current container rootfs usage ratio",
		}, []string{"node_name", "pod", "namespace", "container"})
	})
	containerRootFSUsageRetrievingFailure = metrics.Register(func(registry promauto.Factory) *prometheus.CounterVec {
		return registry.NewCounterVec(prometheus.CounterOpts{
			Name: "container_rootfs_usage_retrieving_failure",
			Help: "Total number of container rootfs usage collection failures",
		}, []string{"node_name", "pod", "namespace", "container"})
	})
)

type exporter struct {
	logger   logr.Logger
	cache    cache.Cache
	runtime  types.ContainerRuntime
	nodeName string
}

func (ep exporter) export(ctx context.Context) { // never propagate err, since it should not break exporting
	var list corev1.PodList
	var err error
	if err = ep.cache.List(ctx, &list); err != nil {
		ep.logger.Error(err, "list pods failed")
		return
	}
	if len(list.Items) <= 0 {
		return
	}
	for i := range list.Items {
		pod := &list.Items[i]
		for _, container := range pod.Spec.Containers {
			logger := ep.logger.WithValues(
				"pod", pod.Name, "namespace", pod.Namespace, "container", container.Name)
			var path string
			if path, err = ep.runtime.GetContainerRootFSPath(ctx, pod, container.Name); err != nil {
				logger.Error(err, "get container rootfs path failed")
				containerRootFSUsageRetrievingFailure.WithLabelValues(
					ep.nodeName, pod.Name, pod.Namespace, container.Name).Inc()
				continue
			}
			var usage float64
			if usage, err = getUsage(path); err != nil {
				logger.Error(err, "get usage failed")
				containerRootFSUsageRetrievingFailure.WithLabelValues(
					ep.nodeName, pod.Name, pod.Namespace, container.Name).Inc()
				continue
			}
			containerRootFSUsage.WithLabelValues(ep.nodeName, pod.Name, pod.Namespace, container.Name).Set(usage)
		}
	}
}
