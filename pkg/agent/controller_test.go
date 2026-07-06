package agent

import (
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/spf13/viper"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

func TestDefaultQuotaFromConfig(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		wantNil bool
		wantErr bool
		wantStr string
	}{
		{name: "unset returns nil", value: "", wantNil: true},
		{name: "whitespace returns nil", value: "   ", wantNil: true},
		{name: "valid quantity", value: "1Gi", wantStr: "1Gi"},
		{name: "zero rejected", value: "0", wantErr: true},
		{name: "negative rejected", value: "-1Gi", wantErr: true},
		{name: "garbage rejected", value: "notaquantity", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.Set(flagDefaultQuota, tt.value)

			got, err := defaultQuotaFromConfig()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (value=%q)", tt.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantNil {
				if got != nil {
					t.Fatalf("expected nil quantity, got %v", got)
				}
				return
			}
			if got == nil {
				t.Fatal("expected non-nil quantity, got nil")
			}
			if got.String() != tt.wantStr {
				t.Errorf("quantity = %s, want %s", got.String(), tt.wantStr)
			}
		})
	}
}

func TestRequeueDelayForError(t *testing.T) {
	ag := agent{requeueAfter: 5 * time.Second}

	if got := ag.requeueDelayForError(types.ErrContainerNotCreated); got != containerNotCreatedRequeueFactor*5*time.Second {
		t.Errorf("ErrContainerNotCreated delay = %v, want %v", got, containerNotCreatedRequeueFactor*5*time.Second)
	}
	if got := ag.requeueDelayForError(types.ErrContainerNotFound); got != 5*time.Second {
		t.Errorf("other error delay = %v, want %v", got, 5*time.Second)
	}
}

func TestMatchQuotaForPod(t *testing.T) {
	podName := "demo-pod"
	otherPod := "other-pod"

	byName := v1alpha1.Quota{
		ObjectMeta: metav1.ObjectMeta{Name: "by-name"},
		Spec:       v1alpha1.QuotaSpec{Pod: &podName},
	}
	bySelector := v1alpha1.Quota{
		ObjectMeta: metav1.ObjectMeta{Name: "by-selector"},
		Spec: v1alpha1.QuotaSpec{
			PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "demo"}},
		},
	}
	byOtherName := v1alpha1.Quota{
		ObjectMeta: metav1.ObjectMeta{Name: "by-other-name"},
		Spec:       v1alpha1.QuotaSpec{Pod: &otherPod},
	}

	ag := agent{logger: logr.Discard()}

	tests := []struct {
		name      string
		items     []v1alpha1.Quota
		pod       *corev1.Pod
		wantFound bool
		wantQuota string
	}{
		{
			name:  "matches by pod name",
			items: []v1alpha1.Quota{byName},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: podName},
			},
			wantFound: true,
			wantQuota: "by-name",
		},
		{
			name:  "matches by label selector",
			items: []v1alpha1.Quota{bySelector},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: podName, Labels: map[string]string{"app": "demo"}},
			},
			wantFound: true,
			wantQuota: "by-selector",
		},
		{
			name:  "first matching quota in iteration order wins",
			items: []v1alpha1.Quota{byName, bySelector},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: podName, Labels: map[string]string{"app": "demo"}},
			},
			wantFound: true,
			wantQuota: "by-name",
		},
		{
			name:  "no match for unrelated pod",
			items: []v1alpha1.Quota{byOtherName, bySelector},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: podName, Labels: map[string]string{"app": "nope"}},
			},
			wantFound: false,
		},
		{
			name:  "selector skipped when pod has no labels",
			items: []v1alpha1.Quota{bySelector},
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: podName},
			},
			wantFound: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			quota, found := ag.matchQuotaForPod(logr.Discard(), tt.items, tt.pod)
			if found != tt.wantFound {
				t.Fatalf("found = %v, want %v", found, tt.wantFound)
			}
			if found && quota.Name != tt.wantQuota {
				t.Errorf("quota = %s, want %s", quota.Name, tt.wantQuota)
			}
		})
	}
}

func TestParseAnnotationSize(t *testing.T) {
	ag := agent{eventRecorder: record.NewFakeRecorder(10), annotationKey: defaultPodRootFSQuotaAnnotationKey}

	tests := []struct {
		name            string
		annotations     map[string]string
		wantSize        string
		wantParseFailed bool
		wantErr         bool
	}{
		{
			name:        "nil annotations returns zero",
			annotations: nil,
			wantSize:    "0",
		},
		{
			name:        "missing key returns zero",
			annotations: map[string]string{"other": "value"},
			wantSize:    "0",
		},
		{
			name:        "valid annotation parses",
			annotations: map[string]string{defaultPodRootFSQuotaAnnotationKey: "2Gi"},
			wantSize:    "2Gi",
		},
		{
			name:            "invalid annotation flags parse failure",
			annotations:     map[string]string{defaultPodRootFSQuotaAnnotationKey: "bogus"},
			wantParseFailed: true,
			wantErr:         true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Annotations: tt.annotations}}
			size, parseFailed, err := ag.parseAnnotationSize(logr.Discard(), pod)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if parseFailed != tt.wantParseFailed {
				t.Errorf("parseFailed = %v, want %v", parseFailed, tt.wantParseFailed)
			}
			if !tt.wantErr && size.String() != tt.wantSize {
				t.Errorf("size = %s, want %s", size.String(), tt.wantSize)
			}
		})
	}
}

func TestResolveAnnotationSize(t *testing.T) {
	ag := agent{eventRecorder: record.NewFakeRecorder(10), annotationKey: defaultPodRootFSQuotaAnnotationKey}

	t.Run("valid annotation does not stop", func(t *testing.T) {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:        "p",
			Annotations: map[string]string{defaultPodRootFSQuotaAnnotationKey: "1Gi"},
		}}
		size, stop, err := ag.resolveAnnotationSize(logr.Discard(), pod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if stop {
			t.Error("stop = true, want false")
		}
		if size.String() != "1Gi" {
			t.Errorf("size = %s, want 1Gi", size.String())
		}
	})

	t.Run("parse failure stops and swallows error", func(t *testing.T) {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name:        "p",
			Annotations: map[string]string{defaultPodRootFSQuotaAnnotationKey: "bogus"},
		}}
		_, stop, err := ag.resolveAnnotationSize(logr.Discard(), pod)
		if err != nil {
			t.Fatalf("parse failure should swallow error, got %v", err)
		}
		if !stop {
			t.Error("stop = false, want true")
		}
	})
}
