package validating

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/go-logr/logr"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1"
)

// Webhook exposes the admission endpoints used to validate Quota resources.
type Webhook struct {
	logger logr.Logger
	client podGetter
}

type podGetter interface {
	Get(context.Context, types.NamespacedName, client.Object, ...client.GetOption) error
}

// NewWebhook constructs a Webhook bound to the supplied controller client.
func NewWebhook(logger logr.Logger, client podGetter) *Webhook {
	return &Webhook{
		logger: logger.WithName("validating"),
		client: client,
	}
}

// RegisterRoute wires the admission HTTP endpoints onto the provided gin engine.
func (vw Webhook) RegisterRoute(mux *gin.Engine) {
	mux.POST("/validate", vw.validate)
}

func (vw Webhook) validate(ctx *gin.Context) {
	var review admissionv1.AdmissionReview
	if err := ctx.ShouldBindJSON(&review); err != nil {
		vw.logger.Error(err, "decode admission review failed")
		ctx.JSON(http.StatusBadRequest, admissionReview(nil, denied(err.Error())))
		return
	}
	if review.Request == nil {
		ctx.JSON(http.StatusBadRequest, admissionReview(nil, denied("admission review request is required")))
		return
	}

	response := allowed()
	if err := vw.validateAdmissionRequest(ctx.Request.Context(), review.Request); err != nil {
		response = denied(err.Error())
	}
	response.UID = review.Request.UID
	ctx.JSON(http.StatusOK, admissionReview(&review, response))
}

func (vw Webhook) validateAdmissionRequest(ctx context.Context, request *admissionv1.AdmissionRequest) error {
	if request.Kind.Group != v1alpha1.GroupVersion.Group ||
		request.Kind.Version != v1alpha1.GroupVersion.Version ||
		request.Kind.Kind != "Quota" {
		return nil
	}
	if request.Operation == admissionv1.Delete {
		return nil
	}

	var quota v1alpha1.Quota
	if err := json.Unmarshal(request.Object.Raw, &quota); err != nil {
		return fmt.Errorf("decode quota: %w", err)
	}
	if quota.Namespace == "" {
		quota.Namespace = request.Namespace
	}
	if err := validateQuota(&quota); err != nil {
		return err
	}
	return vw.validateQuotaReferences(ctx, &quota)
}

func validateQuota(quota *v1alpha1.Quota) error {
	var errs []string
	if quota.Spec.Pod != nil && quota.Spec.PodSelector != nil {
		errs = append(errs, "spec.pod and spec.podSelector are mutually exclusive")
	}
	if quota.Spec.Pod == nil && quota.Spec.PodSelector == nil {
		errs = append(errs, "one of spec.pod or spec.podSelector is required")
	}
	errs = append(errs, validatePodTarget(quota)...)
	errs = append(errs, validateSizeByContainer(quota)...)
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func validatePodTarget(quota *v1alpha1.Quota) []string {
	var errs []string
	if quota.Spec.Pod != nil {
		pod := strings.TrimSpace(*quota.Spec.Pod)
		if pod == "" {
			errs = append(errs, "spec.pod must not be empty")
		} else if messages := validation.IsDNS1123Subdomain(pod); len(messages) > 0 {
			errs = append(errs, "spec.pod is invalid: "+strings.Join(messages, "; "))
		}
	}
	if quota.Spec.PodSelector != nil {
		if _, err := metav1.LabelSelectorAsSelector(quota.Spec.PodSelector); err != nil {
			errs = append(errs, "spec.podSelector is invalid: "+err.Error())
		}
	}
	return errs
}

func validateSizeByContainer(quota *v1alpha1.Quota) []string {
	var errs []string
	if len(quota.Spec.SizeByContainer) == 0 {
		errs = append(errs, "spec.sizeByContainer must contain at least one container quota")
	}
	for container, size := range quota.Spec.SizeByContainer {
		if strings.TrimSpace(container) == "" {
			errs = append(errs, "spec.sizeByContainer contains an empty container name")
		} else if messages := validation.IsDNS1123Label(container); len(messages) > 0 {
			errs = append(errs, fmt.Sprintf("spec.sizeByContainer[%q] has an invalid container name: %s",
				container, strings.Join(messages, "; ")))
		}
		if size == nil {
			errs = append(errs, fmt.Sprintf("spec.sizeByContainer[%q] must not be null", container))
			continue
		}
		if size.Sign() <= 0 {
			errs = append(errs, fmt.Sprintf("spec.sizeByContainer[%q] must be greater than zero", container))
		}
		if _, ok := size.AsInt64(); !ok {
			errs = append(errs, fmt.Sprintf("spec.sizeByContainer[%q] must fit in an int64 byte value", container))
		}
	}
	return errs
}

func (vw Webhook) validateQuotaReferences(ctx context.Context, quota *v1alpha1.Quota) error {
	if quota.Spec.Pod == nil {
		return nil
	}
	if vw.client == nil {
		return errors.New("kubernetes client is required to validate spec.pod references")
	}

	podName := strings.TrimSpace(*quota.Spec.Pod)
	pod := &corev1.Pod{}
	if err := vw.client.Get(ctx, types.NamespacedName{Namespace: quota.Namespace, Name: podName}, pod); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("spec.pod %q does not exist in namespace %q", podName, quota.Namespace)
		}
		return fmt.Errorf("get pod %q in namespace %q: %w", podName, quota.Namespace, err)
	}

	containerNames := make(map[string]struct{}, len(pod.Spec.Containers))
	for _, container := range pod.Spec.Containers {
		containerNames[container.Name] = struct{}{}
	}
	for container := range quota.Spec.SizeByContainer {
		if _, ok := containerNames[container]; !ok {
			return fmt.Errorf("spec.sizeByContainer[%q] does not match any container in pod %q", container, podName)
		}
	}
	return nil
}

func admissionReview(request *admissionv1.AdmissionReview, response *admissionv1.AdmissionResponse) admissionv1.AdmissionReview {
	review := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: admissionv1.SchemeGroupVersion.String(),
			Kind:       "AdmissionReview",
		},
		Response: response,
	}
	if request != nil {
		review.TypeMeta = request.TypeMeta
	}
	return review
}

func allowed() *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{Allowed: true}
}

func denied(message string) *admissionv1.AdmissionResponse {
	return &admissionv1.AdmissionResponse{
		Allowed: false,
		Result: &metav1.Status{
			Status:  metav1.StatusFailure,
			Message: message,
			Reason:  metav1.StatusReasonInvalid,
			Code:    http.StatusUnprocessableEntity,
		},
	}
}
