package agent

import (
	goerr "errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

// Debugger exposes HTTP debug endpoints for inspecting the agent's view of
// pod rootfs quotas.
type Debugger struct {
	agent *agent
}

// RegisterRoute registers the debugger's HTTP handlers on the given gin engine.
func (db Debugger) RegisterRoute(mux *gin.Engine) {
	mux.GET("/namespaces/:namespace/pods/:pod/containers/:container/quota", func(ctx *gin.Context) {
		namespace := ctx.Param("namespace")
		podName := ctx.Param("pod")
		container := ctx.Param("container")
		var pod corev1.Pod
		if err := db.agent.client.Get(ctx, client.ObjectKey{Name: podName, Namespace: namespace}, &pod); err != nil {
			if errors.IsNotFound(err) {
				ctx.JSON(http.StatusNotFound, gin.H{"error": "pod not found"})
				return
			}
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if nm := pod.Spec.NodeName; nm != db.agent.nodeName {
			ctx.JSON(http.StatusMisdirectedRequest, gin.H{"error": fmt.Sprintf("pod on node %s", nm)})
			return
		}
		path, err := db.agent.containerRuntime.GetContainerRootFSPath(ctx, &pod, container)
		if err != nil {
			if goerr.Is(err, types.ErrContainerNotFound) {
				ctx.JSON(http.StatusNotFound, gin.H{"error": "container not found"})
				return
			}
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		size, err := db.agent.quotaDriver.GetQuota(path)
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		ctx.JSON(http.StatusOK, gin.H{"size": size})
	})
}
