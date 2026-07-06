package validating

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/go-logr/logr"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1"
)

func TestValidateQuotaAcceptsPodQuota(t *testing.T) {
	pod := "demo-pod"
	quota := &v1alpha1.Quota{
		Spec: v1alpha1.QuotaSpec{
			Pod: &pod,
			SizeByContainer: map[string]*resource.Quantity{
				"app": resource.NewQuantity(1<<30, resource.BinarySI),
			},
		},
	}

	if err := validateQuota(quota); err != nil {
		t.Fatalf("validateQuota() error = %v", err)
	}
}

func TestValidateQuotaAcceptsSelectorQuota(t *testing.T) {
	quota := &v1alpha1.Quota{
		Spec: v1alpha1.QuotaSpec{
			PodSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"app": "demo"},
			},
			SizeByContainer: map[string]*resource.Quantity{
				"sidecar": resource.NewQuantity(512<<20, resource.BinarySI),
			},
		},
	}

	if err := validateQuota(quota); err != nil {
		t.Fatalf("validateQuota() error = %v", err)
	}
}

func TestValidateQuotaRejectsInvalidSpecs(t *testing.T) {
	pod := "demo"
	zero := resource.MustParse("0")
	negative := resource.MustParse("-1Gi")

	tests := []struct {
		name  string
		quota v1alpha1.Quota
		want  string
	}{
		{
			name: "missing target",
			quota: v1alpha1.Quota{Spec: v1alpha1.QuotaSpec{
				SizeByContainer: map[string]*resource.Quantity{
					"app": resource.NewQuantity(1, resource.BinarySI),
				},
			}},
			want: "one of spec.pod or spec.podSelector is required",
		},
		{
			name: "both targets",
			quota: v1alpha1.Quota{Spec: v1alpha1.QuotaSpec{
				Pod:         &pod,
				PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "demo"}},
				SizeByContainer: map[string]*resource.Quantity{
					"app": resource.NewQuantity(1, resource.BinarySI),
				},
			}},
			want: "mutually exclusive",
		},
		{
			name: "empty sizes",
			quota: v1alpha1.Quota{Spec: v1alpha1.QuotaSpec{
				Pod:             &pod,
				SizeByContainer: map[string]*resource.Quantity{},
			}},
			want: "spec.sizeByContainer must contain at least one container quota",
		},
		{
			name: "zero size",
			quota: v1alpha1.Quota{Spec: v1alpha1.QuotaSpec{
				Pod: &pod,
				SizeByContainer: map[string]*resource.Quantity{
					"app": &zero,
				},
			}},
			want: "must be greater than zero",
		},
		{
			name: "negative size",
			quota: v1alpha1.Quota{Spec: v1alpha1.QuotaSpec{
				Pod: &pod,
				SizeByContainer: map[string]*resource.Quantity{
					"app": &negative,
				},
			}},
			want: "must be greater than zero",
		},
		{
			name: "bad container name",
			quota: v1alpha1.Quota{Spec: v1alpha1.QuotaSpec{
				Pod: &pod,
				SizeByContainer: map[string]*resource.Quantity{
					"Bad_Name": resource.NewQuantity(1, resource.BinarySI),
				},
			}},
			want: "invalid container name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateQuota(&tt.quota)
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("validateQuota() error = %q, want substring %q", err.Error(), tt.want)
			}
		})
	}
}

func TestValidateEndpointReturnsAdmissionReview(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pod := "demo"
	namespace := "default"
	quota := v1alpha1.Quota{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha1.GroupVersion.String(),
			Kind:       "Quota",
		},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
		},
		Spec: v1alpha1.QuotaSpec{
			Pod: &pod,
			SizeByContainer: map[string]*resource.Quantity{
				"app": resource.NewQuantity(1<<20, resource.BinarySI),
			},
		},
	}
	response := callValidate(t, quota, podWithContainers(namespace, pod, "app"))

	if response.Response == nil {
		t.Fatal("expected admission response")
	}
	if response.Response.UID != types.UID("12345") {
		t.Fatalf("response UID = %q, want 12345", response.Response.UID)
	}
	if !response.Response.Allowed {
		t.Fatalf("expected allowed response, got %#v", response.Response.Result)
	}
}

func TestValidateEndpointDeniesInvalidQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)
	quota := v1alpha1.Quota{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha1.GroupVersion.String(),
			Kind:       "Quota",
		},
		Spec: v1alpha1.QuotaSpec{},
	}
	response := callValidate(t, quota)

	if response.Response == nil {
		t.Fatal("expected admission response")
	}
	if response.Response.Allowed {
		t.Fatal("expected denied response")
	}
	if response.Response.Result == nil || !strings.Contains(response.Response.Result.Message, "spec.pod") {
		t.Fatalf("unexpected denial result: %#v", response.Response.Result)
	}
}

func TestValidateEndpointDeniesMissingPod(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pod := "missing"
	quota := v1alpha1.Quota{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha1.GroupVersion.String(),
			Kind:       "Quota",
		},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "default",
		},
		Spec: v1alpha1.QuotaSpec{
			Pod: &pod,
			SizeByContainer: map[string]*resource.Quantity{
				"app": resource.NewQuantity(1<<20, resource.BinarySI),
			},
		},
	}
	response := callValidate(t, quota)

	if response.Response == nil {
		t.Fatal("expected admission response")
	}
	if response.Response.Allowed {
		t.Fatal("expected denied response")
	}
	if response.Response.Result == nil || !strings.Contains(response.Response.Result.Message, "does not exist") {
		t.Fatalf("unexpected denial result: %#v", response.Response.Result)
	}
}

func TestValidateEndpointDeniesMissingContainer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	pod := "demo"
	namespace := "default"
	quota := v1alpha1.Quota{
		TypeMeta: metav1.TypeMeta{
			APIVersion: v1alpha1.GroupVersion.String(),
			Kind:       "Quota",
		},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
		},
		Spec: v1alpha1.QuotaSpec{
			Pod: &pod,
			SizeByContainer: map[string]*resource.Quantity{
				"worker": resource.NewQuantity(1<<20, resource.BinarySI),
			},
		},
	}
	response := callValidate(t, quota, podWithContainers(namespace, pod, "app"))

	if response.Response == nil {
		t.Fatal("expected admission response")
	}
	if response.Response.Allowed {
		t.Fatal("expected denied response")
	}
	if response.Response.Result == nil || !strings.Contains(response.Response.Result.Message, "does not match any container") {
		t.Fatalf("unexpected denial result: %#v", response.Response.Result)
	}
}

func callValidate(t *testing.T, quota v1alpha1.Quota, pods ...*corev1.Pod) admissionv1.AdmissionReview {
	t.Helper()

	raw, err := json.Marshal(quota)
	if err != nil {
		t.Fatalf("marshal quota: %v", err)
	}
	request := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{
			APIVersion: admissionv1.SchemeGroupVersion.String(),
			Kind:       "AdmissionReview",
		},
		Request: &admissionv1.AdmissionRequest{
			UID:       types.UID("12345"),
			Operation: admissionv1.Create,
			Kind: metav1.GroupVersionKind{
				Group:   v1alpha1.GroupVersion.Group,
				Version: v1alpha1.GroupVersion.Version,
				Kind:    "Quota",
			},
			Object: runtime.RawExtension{Raw: raw},
		},
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("marshal admission review: %v", err)
	}

	router := gin.New()
	NewWebhook(logr.Discard(), newPodClient(pods...)).RegisterRoute(router)
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var response admissionv1.AdmissionReview
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	return response
}

func podWithContainers(namespace, name string, containers ...string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
		},
	}
	for _, container := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: container})
	}
	return pod
}

type podClient struct {
	pods map[types.NamespacedName]*corev1.Pod
}

func newPodClient(pods ...*corev1.Pod) podClient {
	client := podClient{pods: make(map[types.NamespacedName]*corev1.Pod, len(pods))}
	for _, pod := range pods {
		client.pods[types.NamespacedName{Namespace: pod.Namespace, Name: pod.Name}] = pod
	}
	return client
}

func (c podClient) Get(_ context.Context, key types.NamespacedName, obj client.Object, _ ...client.GetOption) error {
	pod, ok := c.pods[key]
	if !ok {
		return apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, key.Name)
	}
	target, ok := obj.(*corev1.Pod)
	if !ok {
		return apierrors.NewBadRequest("podClient only supports Pods")
	}
	pod.DeepCopyInto(target)
	return nil
}
