package agent

import (
	"context"
	goerr "errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"

	"github.com/infrawaves-venus/venus-kit/pkg/utils"
	"github.com/infrawaves-venus/venus-kit/pkg/version"
)

// Exported identifiers used by the agent component.
const (
	// defaultPodRootFSQuotaAnnotationKey is the default annotation key used on a
	// Pod to declare a rootfs quota without defining a Quota resource. It can be
	// overridden via the annotation-key flag.
	defaultPodRootFSQuotaAnnotationKey = "rootfs.paas.infrawaves.com/quota"

	quotaReasonParseFailed       = "WrongQuotaFormat"
	quotaReasonModifiedSucceeded = "ModifiedSucceeded"
	quotaReasonModifiedFailed    = "ModifiedFailed"
	flagPodSelector              = "pod-selector"
	flagDefaultQuota             = "default-quota"
	flagAnnotationKey            = "annotation-key"
)

var (
	// ErrContainerQuotaNotSpecified indicates that no quota was specified for the target container.
	ErrContainerQuotaNotSpecified = goerr.New("container quota not specified")
	// ErrInvalidAnnotationKey indicates that the configured annotation key is not a valid Kubernetes annotation key.
	ErrInvalidAnnotationKey = goerr.New("annotation key is invalid")

	podObject   = new(corev1.Pod)
	quotaObject = new(v1alpha1.Quota)
)

// RegisterFlags registers the agent specific command line flags.
func RegisterFlags(pfs *pflag.FlagSet) {
	pfs.String(flagPodSelector, "", "Optional label selector used to scope cached Pods on the current node.")
	pfs.String(flagDefaultQuota, "", "Optional rootfs quota applied to Pods without annotation or matching Quota.")
	pfs.String(flagAnnotationKey, defaultPodRootFSQuotaAnnotationKey, "Annotation key read from a Pod to declare a rootfs quota.")
}

// RegisterCacheOption configures the shared Pod cache so it only watches Pods
// scheduled on nodeName, optionally further restricted by a label selector.
func RegisterCacheOption(nodeName string, options map[client.Object]cache.ByObject) (err error) {
	var fieldSelector fields.Selector
	if fieldSelector, err = fields.ParseSelector("spec.nodeName=" + nodeName); err != nil {
		return
	}
	var rawPodSelector string
	if rawPodSelector = viper.GetString(flagPodSelector); rawPodSelector == "" {
		options[podObject] = cache.ByObject{Field: fieldSelector}
		return
	}
	var labelSelector labels.Selector
	if labelSelector, err = labels.Parse(rawPodSelector); err != nil {
		return
	}
	options[podObject] = cache.ByObject{
		Label: labelSelector,
		Field: fieldSelector,
	}
	return
}

// RegisterToManager builds the reconciler dependencies and registers the controllers with the manager.
func RegisterToManager(
	logger logr.Logger, nodeName string,
	mgr manager.Manager, scheme *runtime.Scheme, cfg *rest.Config, requeueDuration time.Duration,
	containerRuntime types.ContainerRuntime, quotaDriver types.QuotaDriver) (debugger *Debugger, err error) {

	logger = logger.WithName("agent")
	var eg typedcorev1.EventsGetter
	if eg, err = typedcorev1.NewForConfig(cfg); err != nil {
		logger.Error(err, "new event getter failed")
		return
	}
	broadcaster := record.NewBroadcaster()
	broadcaster.StartRecordingToSink(&typedcorev1.EventSinkImpl{
		Interface: eg.Events(""),
	})
	var defaultQuota *resource.Quantity
	if defaultQuota, err = defaultQuotaFromConfig(); err != nil {
		logger.Error(err, "parse default pod rootfs quota failed")
		return
	}
	var annotationKey string
	if annotationKey, err = annotationKeyFromConfig(); err != nil {
		logger.Error(err, "parse pod rootfs quota annotation key failed")
		return
	}
	ctr := &agent{
		client:           mgr.GetClient(),
		cache:            mgr.GetCache(),
		nodeName:         nodeName,
		eventRecorder:    broadcaster.NewRecorder(scheme, corev1.EventSource{Component: version.Name}),
		containerRuntime: containerRuntime,
		quotaDriver:      quotaDriver,
		logger:           logger,
		requeueAfter:     requeueDuration,
		defaultQuota:     defaultQuota,
		annotationKey:    annotationKey,
	}

	// Quota-driven reconciler: reacts to Quota objects and to Pod changes that
	// may affect selector-based quotas.
	if err = ctrl.NewControllerManagedBy(mgr).
		For(quotaObject).
		Watches(podObject, handler.EnqueueRequestsFromMapFunc(podToQuotas(ctr))).
		Complete(&quotaReconciler{agent: ctr}); err != nil {
		logger.Error(err, "register quota controller with manager failed")
		return
	}

	// Pod-driven reconciler: handles annotation and default-quota paths, but
	// defers to the quota reconciler when a specific-pod Quota matches.
	if err = ctrl.NewControllerManagedBy(mgr).
		For(podObject).
		Complete(&podReconciler{agent: ctr}); err != nil {
		logger.Error(err, "register pod controller with manager failed")
		return
	}

	debugger = &Debugger{agent: ctr}
	return
}

// agent holds the shared dependencies used by both reconcilers.
type agent struct {
	client           client.Client
	cache            cache.Cache
	nodeName         string
	eventRecorder    record.EventRecorder
	containerRuntime types.ContainerRuntime
	quotaDriver      types.QuotaDriver
	logger           logr.Logger
	requeueAfter     time.Duration
	defaultQuota     *resource.Quantity
	annotationKey    string
}

type quotaReconciler struct {
	*agent
}

func (qr *quotaReconciler) Reconcile(ctx context.Context, request reconcile.Request) (result reconcile.Result, err error) {
	logger := qr.logger.WithValues("namespace", request.Namespace, "quota", request.Name)

	var quota v1alpha1.Quota
	if err = qr.client.Get(ctx, request.NamespacedName, &quota); err != nil {
		if errors.IsNotFound(err) {
			err = nil
			return
		}
		logger.Error(err, "get quota failed")
		return
	}

	pods, got, err := qr.retrievePods(ctx, logger, &quota)
	if err != nil {
		logger.Error(err, "retrieve pods failed")
		return
	}
	if !got {
		logger.V(4).Info("no pods on current node for quota")
		return
	}

	requeue, err := qr.handleQuota(ctx, logger, &quota, pods)
	if err != nil {
		logger.Error(err, "handle quota failed")
		result.RequeueAfter = qr.requeueDelayForError(err)
		err = nil
		return
	}
	if requeue {
		result.RequeueAfter = qr.requeueAfter
	}
	return
}

type podReconciler struct {
	*agent
}

func (pr *podReconciler) Reconcile(ctx context.Context, request reconcile.Request) (result reconcile.Result, err error) {
	logger := pr.logger.WithValues("namespace", request.Namespace, "pod", request.Name)

	var pod corev1.Pod
	if err = pr.client.Get(ctx, request.NamespacedName, &pod); err != nil {
		if errors.IsNotFound(err) {
			err = nil
			return
		}
		logger.Error(err, "get pod failed")
		return
	}

	size, stop, err := pr.resolveAnnotationSize(logger, &pod)
	if err != nil {
		logger.Error(err, "resolve annotation failed")
		return
	}
	if stop {
		return
	}

	// Look up any Quota that claims this pod according to the same
	// match semantics used by podToQuotas.
	quota, found, err := pr.lookupQuotaFromList(ctx, logger, request, &pod)
	if err != nil {
		logger.Error(err, "lookup quota failed")
		return
	}
	if found && quota.Spec.Pod != nil && *quota.Spec.Pod == pod.Name {
		// Specific-pod Quota has highest priority and is handled by the
		// quota-driven reconciler. Defer regardless of annotation.
		logger.V(4).Info("deferring to specific-pod quota", "quota", quota.Name)
		return
	}

	// Annotation present and valid: apply it (wins over selector-based Quota).
	if !size.IsZero() {
		if err = pr.handlePod(ctx, logger, &pod, &size); err != nil {
			logger.Error(err, "handle pod failed")
			result.RequeueAfter = pr.requeueDelayForError(err)
			err = nil
		}
		return
	}

	// No annotation: selector-based Quota is handled by the quota-driven
	// reconciler via podToQuotas.
	if found {
		logger.V(4).Info("deferring to selector quota", "quota", quota.Name)
		return
	}

	// No matching Quota: apply the default quota if configured.
	if pr.defaultQuota == nil {
		logger.V(4).Info("rootfs quota not specified")
		return
	}
	logger.V(4).Info("using default rootfs quota")
	if err = pr.handlePod(ctx, logger, &pod, pr.defaultQuota); err != nil {
		logger.Error(err, "handle pod failed")
		result.RequeueAfter = pr.requeueDelayForError(err)
		err = nil
	}
	return
}

// podToQuotas returns the Quota keys that should reconcile when a Pod changes.
// It matches a pod against Quota objects in the same namespace by .spec.pod or
// .spec.podSelector. Pods that only have an annotation or fall back to the
// default quota map to an empty set, because those paths are handled by the
// pod-driven reconciler.
func podToQuotas(ag *agent) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		pod, ok := obj.(*corev1.Pod)
		if !ok {
			return nil
		}
		logger := ag.logger.WithValues("namespace", pod.Namespace, "pod", pod.Name)

		var list v1alpha1.QuotaList
		if err := ag.cache.List(ctx, &list, client.InNamespace(pod.Namespace)); err != nil {
			logger.Error(err, "list quota failed")
			return nil
		}
		if len(list.Items) == 0 {
			return nil
		}

		sort.Sort(quotaList(list.Items))
		quota, found := ag.matchQuotaForPod(logger, list.Items, pod)
		if !found {
			return nil
		}
		return []reconcile.Request{{NamespacedName: client.ObjectKey{
			Namespace: quota.Namespace,
			Name:      quota.Name,
		}}}
	}
}

func defaultQuotaFromConfig() (*resource.Quantity, error) {
	raw := strings.TrimSpace(viper.GetString(flagDefaultQuota))
	if raw == "" {
		return nil, nil
	}
	size, err := resource.ParseQuantity(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flagDefaultQuota, err)
	}
	if size.Sign() <= 0 {
		return nil, fmt.Errorf("%s must be greater than zero", flagDefaultQuota)
	}
	return &size, nil
}

func annotationKeyFromConfig() (string, error) {
	key := strings.TrimSpace(viper.GetString(flagAnnotationKey))
	if key == "" {
		return "", fmt.Errorf("%w: %s must not be empty", ErrInvalidAnnotationKey, flagAnnotationKey)
	}
	// A Kubernetes annotation key has the form "<prefix>/<name>"; validate the
	// prefix segment as a DNS subdomain using the shared venus-kit helper.
	prefix, name, hasPrefix := strings.Cut(key, "/")
	if !hasPrefix {
		return "", fmt.Errorf("%w: %s %q must include a %q-separated prefix", ErrInvalidAnnotationKey, flagAnnotationKey, key, "/")
	}
	if name == "" {
		return "", fmt.Errorf("%w: %s %q must include a name after the prefix", ErrInvalidAnnotationKey, flagAnnotationKey, key)
	}
	if err := utils.ValidateAnnotationKeyPrefix(prefix); err != nil {
		return "", fmt.Errorf("%w: %s: %v", ErrInvalidAnnotationKey, flagAnnotationKey, err)
	}
	return key, nil
}
