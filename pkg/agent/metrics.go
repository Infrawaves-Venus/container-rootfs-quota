package agent

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/infrawaves-venus/venus-kit/pkg/metrics"
)

var (
	quotaModificationFailure = metrics.Register(func(registry promauto.Factory) *prometheus.CounterVec {
		return registry.NewCounterVec(prometheus.CounterOpts{
			Name: "container_rootfs_quota_modification_failure",
			Help: "Total number of container rootfs quota update failures",
		}, []string{"node_name", "pod", "namespace", "container"})
	})
	quotaRetrievingFailure = metrics.Register(func(registry promauto.Factory) *prometheus.CounterVec {
		return registry.NewCounterVec(prometheus.CounterOpts{
			Name: "container_rootfs_quota_retrieving_failure",
			Help: "Total number of container rootfs quota read failures",
		}, []string{"node_name", "pod", "namespace", "container"})
	})
	containerIDRetrievingFailure = metrics.Register(func(registry promauto.Factory) *prometheus.CounterVec {
		return registry.NewCounterVec(prometheus.CounterOpts{
			Name: "container_id_retrieving_failure",
			Help: "Total number of container ID lookup failures",
		}, []string{"node_name", "pod", "namespace", "container"})
	})
)
