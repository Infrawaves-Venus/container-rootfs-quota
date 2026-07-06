package agent

import (
	"context"
	goerr "errors"
	"sort"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1"
	v1alpha1apply "github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1/applyconfiguration/api/v1alpha1"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

func (ag agent) handlePodContainer(
	ctx context.Context, logger logr.Logger, pod *corev1.Pod, size *resource.Quantity, container string) (
	previous *resource.Quantity, modified bool, err error) {

	logger = logger.WithValues("container", container, "size", size)
	var rootFSPath string
	if rootFSPath, err = ag.containerRuntime.GetContainerRootFSPath(ctx, pod, container); err != nil {
		logger.Error(err, "resolve container rootfs path failed")
		if !goerr.Is(err, types.ErrContainerNotCreated) && !goerr.Is(err, types.ErrContainerNotFound) {
			containerIDRetrievingFailure.WithLabelValues(ag.nodeName, pod.Name, pod.Namespace, container).Inc()
		}
		return
	}
	if err = ag.quotaDriver.EnsureQuotaPath(rootFSPath); err != nil {
		logger.Error(err, "initialize container quota path failed")
		quotaModificationFailure.WithLabelValues(ag.nodeName, pod.Name, pod.Namespace, container).Inc()
		return
	}
	if previous, err = ag.quotaDriver.GetQuota(rootFSPath); err != nil {
		logger.Error(err, "read current container quota failed")
		quotaRetrievingFailure.WithLabelValues(ag.nodeName, pod.Name, pod.Namespace, container).Inc()
		return
	}
	if previous.Equal(*size) {
		logger.V(4).Info("container quota already matches the requested value")
		return
	}
	modified = true
	if err = ag.quotaDriver.SetQuota(rootFSPath, size); err != nil {
		logger.Error(err, "update container quota failed")
		quotaModificationFailure.WithLabelValues(ag.nodeName, pod.Name, pod.Namespace, container).Inc()
		return
	}
	return
}

func (ag agent) handlePodInternal(ctx context.Context, logger logr.Logger, pod *corev1.Pod, size *resource.Quantity) (
	modifications map[string]*v1alpha1.QuotaModification, err error) {

	modifications = make(map[string]*v1alpha1.QuotaModification)
	for _, container := range pod.Spec.Containers {
		name := container.Name
		var modification *v1alpha1.QuotaModification
		if previous, modified, ee := ag.handlePodContainer(ctx, logger, pod, size, name); ee != nil {
			modification = &v1alpha1.QuotaModification{Error: new(ee.Error())}
			if previous != nil {
				modification.PreviousQuota = previous
			}
			err = goerr.Join(err, ee)
		} else {
			modification = &v1alpha1.QuotaModification{
				PreviousQuota: previous,
				CurrentQuota:  size,
			}
			if modified {
				modification.ModifiedAt = new(metav1.NewTime(time.Now()))
			}
		}
		modifications[name] = modification
	}
	return
}

func (ag agent) emitEventFromModifications(object runtime.Object, modifications map[string]*v1alpha1.QuotaModification) {
	for container, modification := range modifications {
		if modification.Error != nil {
			if previous := modification.PreviousQuota; previous != nil {
				ag.eventRecorder.Eventf(object, corev1.EventTypeWarning, quotaReasonModifiedFailed,
					"update container rootfs quota failed, container: %s, previous: %s, error: %s",
					container, previous, *modification.Error)
			} else {
				ag.eventRecorder.Eventf(object, corev1.EventTypeWarning, quotaReasonModifiedFailed,
					"update container rootfs quota failed, container: %s, error: %s",
					container, *modification.Error)
			}
		} else if modification.ModifiedAt != nil {
			ag.eventRecorder.Eventf(object, corev1.EventTypeNormal, quotaReasonModifiedSucceeded,
				"updated container rootfs quota, container: %s, previous: %s, current: %s",
				container, modification.PreviousQuota, modification.CurrentQuota)
		}
	}
}

func (ag agent) handlePod(ctx context.Context, logger logr.Logger, pod *corev1.Pod, size *resource.Quantity) error {
	modifications, err := ag.handlePodInternal(ctx, logger, pod, size)
	if len(modifications) > 0 {
		go ag.emitEventFromModifications(pod, modifications)
	}
	return err
}

func (ag agent) getPod(ctx context.Context, logger logr.Logger, name, namespace string) (pod *corev1.Pod, err error) {
	logger = logger.WithValues("pod", name)
	var pp corev1.Pod
	if err = ag.cache.Get(ctx, client.ObjectKey{Name: name, Namespace: namespace}, &pp); err != nil {
		if !errors.IsNotFound(err) {
			logger.Error(err, "get pod failed")
			return
		}
		err = nil
	}
	pod = &pp
	return
}

func (ag agent) listPod(ctx context.Context, logger logr.Logger, namespace string, selector *metav1.LabelSelector) (pods []*corev1.Pod, err error) {
	logger = logger.WithValues("selector", selector)
	var ls labels.Selector
	if ls, err = metav1.LabelSelectorAsSelector(selector); err != nil {
		logger.Error(err, "convert label selector to selector failed")
		return
	}
	var list corev1.PodList
	if err = ag.cache.List(
		ctx, &list, &client.ListOptions{LabelSelector: ls}, client.InNamespace(namespace)); err != nil {
		logger.Error(err, "list pods failed")
		return
	}
	if list.Items == nil {
		return
	}
	pods = make([]*corev1.Pod, 0, len(list.Items))
	for i := range list.Items {
		pods = append(pods, &list.Items[i])
	}
	return
}

func (ag agent) handleQuotaInternal(
	ctx context.Context, logger logr.Logger, quota *v1alpha1.Quota, pods []*corev1.Pod) (
	modifications map[string]map[string]*v1alpha1.QuotaModification, err error) {

	modifications = make(map[string]map[string]*v1alpha1.QuotaModification)
	for _, pod := range pods {
		// Only yield to the pod annotation for selector-based quotas.
		// A Quota that targets a specific pod by name has highest priority (rule #1).
		if quota.Spec.Pod == nil {
			if annotations := pod.Annotations; annotations != nil && annotations[ag.annotationKey] != "" {
				logger.Info("pod rootfs quota already specified by annotation", "pod", pod.Name)
				continue
			}
		}
		containerModifications := make(map[string]*v1alpha1.QuotaModification)
		for _, container := range pod.Spec.Containers {
			name := container.Name
			size, exist := quota.Spec.SizeByContainer[name]
			if !exist {
				logger.Error(ErrContainerQuotaNotSpecified, "get container quota failed",
					"container", name)
				continue
			}
			var modification *v1alpha1.QuotaModification
			if previous, modified, ee := ag.handlePodContainer(ctx, logger, pod, size, name); ee != nil {
				err = goerr.Join(err, ee)
				modification = &v1alpha1.QuotaModification{Error: new(ee.Error())}
				if previous != nil {
					modification.PreviousQuota = previous
				}
			} else {
				modification = &v1alpha1.QuotaModification{
					PreviousQuota: previous,
					CurrentQuota:  size,
				}
				if modified {
					modification.ModifiedAt = new(metav1.NewTime(time.Now()))
				}
			}
			containerModifications[name] = modification
		}
		if len(containerModifications) > 0 {
			go ag.emitEventFromModifications(quota, containerModifications)
			go ag.emitEventFromModifications(pod, containerModifications)
			modifications[pod.Name] = containerModifications
		}
	}
	return
}

func (ag agent) handleQuota(
	ctx context.Context, logger logr.Logger, quota *v1alpha1.Quota, pods []*corev1.Pod) (requeue bool, err error) {

	var modifications map[string]map[string]*v1alpha1.QuotaModification
	if modifications, err = ag.handleQuotaInternal(ctx, logger, quota, pods); err != nil {
		logger.Error(err, "handle quota internally failed")
	}

	statusEntries := make([]*v1alpha1apply.ContainerQuotaStatusApplyConfiguration, 0, len(modifications))
	for podName, containerMods := range modifications {
		for containerName, mod := range containerMods {
			entry := v1alpha1apply.ContainerQuotaStatus().
				WithPodName(podName).
				WithContainerName(containerName).
				WithNodeName(ag.nodeName)
			if mod.PreviousQuota != nil {
				entry = entry.WithPreviousQuota(*mod.PreviousQuota)
			}
			if mod.CurrentQuota != nil {
				entry = entry.WithCurrentQuota(*mod.CurrentQuota)
			}
			if mod.Error != nil {
				entry = entry.WithError(*mod.Error)
			}
			if mod.ModifiedAt != nil {
				entry = entry.WithModifiedAt(*mod.ModifiedAt)
			}
			statusEntries = append(statusEntries, entry)
		}
	}

	apply := v1alpha1apply.Quota(quota.Name, quota.Namespace).
		WithStatus(v1alpha1apply.QuotaStatus().WithContainers(statusEntries...))

	if ee := ag.client.SubResource("status").Apply(
		ctx, apply, client.FieldOwner("agent-"+ag.nodeName), client.ForceOwnership,
	); ee != nil {
		if errors.IsInternalError(ee) {
			requeue = true
		} else {
			err = goerr.Join(err, ee)
		}
	}
	return
}

func (ag agent) retrievePods(ctx context.Context, logger logr.Logger, quota *v1alpha1.Quota) (pods []*corev1.Pod, got bool, err error) {
	if pn := quota.Spec.Pod; pn != nil {
		var pod *corev1.Pod
		if pod, err = ag.getPod(ctx, logger, *pn, quota.Namespace); err != nil {
			return
		}
		if pod != nil {
			got = true
			pods = []*corev1.Pod{pod}
		}
	} else if ps := quota.Spec.PodSelector; ps != nil {
		pods, err = ag.listPod(ctx, logger, quota.Namespace, ps)
		got = len(pods) > 0
	}
	return
}

// containerNotCreatedRequeueFactor enlarges the base requeue interval when a
// container has not been created yet. Container creation may take a while, so
// retrying at the base interval wastes reconciles; back off by this factor
// instead until the container shows up.
const containerNotCreatedRequeueFactor = 10

// requeueDelayForError returns how long to wait before the next reconcile given
// the error that caused the current one to fail. A missing container gets a
// longer back-off; every other error retries at the base interval.
func (ag agent) requeueDelayForError(err error) time.Duration {
	if goerr.Is(err, types.ErrContainerNotCreated) {
		return containerNotCreatedRequeueFactor * ag.requeueAfter
	}
	return ag.requeueAfter
}

type quotaList []v1alpha1.Quota

func (ql quotaList) Len() int {
	return len(ql)
}

func (ql quotaList) Less(i, j int) bool {
	return ql[i].CreationTimestamp.Before(&ql[j].CreationTimestamp)
}

func (ql quotaList) Swap(i, j int) {
	ql[i], ql[j] = ql[j], ql[i]
}

func (ag agent) parseAnnotationSize(logger logr.Logger, pod *corev1.Pod) (
	size resource.Quantity, parseFailed bool, err error) {

	annotations := pod.Annotations
	if annotations == nil {
		logger.V(4).Info("pod annotations not exist")
		return
	}
	value, specified := annotations[ag.annotationKey]
	if !specified {
		logger.V(4).Info("rootfs quota not specified by pod annotation")
		return
	}
	if size, err = resource.ParseQuantity(value); err != nil {
		logger.Error(err, "parse rootfs quota annotation failed", "value", value)
		ag.eventRecorder.Eventf(pod, corev1.EventTypeWarning, quotaReasonParseFailed,
			"parse rootfs quota annotation failed, value: %s", value)
		parseFailed = true
		return
	}
	return
}

func (ag agent) matchQuotaForPod(logger logr.Logger, items []v1alpha1.Quota, pod *corev1.Pod) (
	quota v1alpha1.Quota, found bool) {

	for _, q := range items {
		if q.Spec.Pod != nil && *q.Spec.Pod == pod.Name {
			quota = q
			found = true
			return
		}
		if q.Spec.PodSelector == nil {
			continue
		}
		if len(pod.Labels) <= 0 {
			logger.V(4).Info("pod labels not available")
			continue
		}
		ls, lsErr := metav1.LabelSelectorAsSelector(q.Spec.PodSelector)
		if lsErr != nil {
			logger.Error(lsErr, "convert label selector to selector failed")
			continue
		}
		if ls.Matches(labels.Set(pod.Labels)) {
			quota = q
			found = true
			return
		}
	}
	return
}

func (ag agent) lookupQuotaFromList(ctx context.Context, logger logr.Logger, request reconcile.Request, pod *corev1.Pod) (
	quota v1alpha1.Quota, found bool, err error) {

	var list v1alpha1.QuotaList
	if err = ag.cache.List(ctx, &list, client.InNamespace(request.Namespace)); err != nil {
		ag.logger.Error(err, "list quota failed", "namespace", request.Namespace)
		return
	}
	if len(list.Items) <= 0 {
		return
	}
	sort.Sort(quotaList(list.Items))
	quota, found = ag.matchQuotaForPod(logger, list.Items, pod)
	return
}

func (ag agent) resolveAnnotationSize(logger logr.Logger, pod *corev1.Pod) (
	size resource.Quantity, stop bool, err error) {

	var parseFailed bool
	if size, parseFailed, err = ag.parseAnnotationSize(logger, pod); err != nil {
		if parseFailed {
			err = nil
		}
		stop = true
	}
	return
}
