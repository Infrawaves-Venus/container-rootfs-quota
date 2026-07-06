package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"

	"github.com/infrawaves-venus/container-rootfs-quota/pkg/api/v1alpha1"
	"github.com/infrawaves-venus/container-rootfs-quota/pkg/types"
)

// fakeRuntime is a test double for types.ContainerRuntime.
type fakeRuntime struct {
	path string
	err  error
}

func (r fakeRuntime) GetContainerRootFSPath(_ context.Context, _ *corev1.Pod, _ string) (string, error) {
	return r.path, r.err
}

// Compile-time guarantees that the fakes satisfy the production interfaces.
var (
	_ types.ContainerRuntime = fakeRuntime{}
	_ types.QuotaDriver      = (*fakeDriver)(nil)
)

// fakeDriver is a test double for types.QuotaDriver. It records SetQuota calls
// and returns a configurable existing quota.
type fakeDriver struct {
	ensureErr error
	existing  *resource.Quantity
	getErr    error
	setErr    error

	setCalls int
}

func (d *fakeDriver) EnsureQuotaPath(string) error { return d.ensureErr }

func (d *fakeDriver) GetQuota(string) (*resource.Quantity, error) {
	if d.getErr != nil {
		return nil, d.getErr
	}
	if d.existing != nil {
		return d.existing, nil
	}
	return resource.NewQuantity(0, resource.BinarySI), nil
}

func (d *fakeDriver) SetQuota(string, *resource.Quantity) error {
	d.setCalls++
	return d.setErr
}

func newPod(name string, containers ...string) *corev1.Pod {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}}
	for _, c := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: c})
	}
	return pod
}

func TestHandlePodInternalAppliesQuota(t *testing.T) {
	driver := &fakeDriver{existing: resource.NewQuantity(0, resource.BinarySI)}
	ag := agent{
		nodeName:         "node-1",
		containerRuntime: fakeRuntime{path: "/rootfs"},
		quotaDriver:      driver,
		eventRecorder:    record.NewFakeRecorder(10),
	}

	size := resource.NewQuantity(1<<30, resource.BinarySI)
	pod := newPod("demo", "app")

	mods, err := ag.handlePodInternal(context.Background(), logr.Discard(), pod, size)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mods) != 1 {
		t.Fatalf("modifications = %d, want 1", len(mods))
	}
	mod, ok := mods["app"]
	if !ok {
		t.Fatal("missing modification for container app")
	}
	if mod.Error != nil {
		t.Errorf("unexpected modification error: %s", *mod.Error)
	}
	if mod.ModifiedAt == nil {
		t.Error("ModifiedAt = nil, want set after applying a changed quota")
	}
	if driver.setCalls != 1 {
		t.Errorf("SetQuota calls = %d, want 1", driver.setCalls)
	}
}

func TestHandlePodInternalSkipsWhenAlreadyCorrect(t *testing.T) {
	size := resource.NewQuantity(1<<30, resource.BinarySI)
	driver := &fakeDriver{existing: size}
	ag := agent{
		nodeName:         "node-1",
		containerRuntime: fakeRuntime{path: "/rootfs"},
		quotaDriver:      driver,
		eventRecorder:    record.NewFakeRecorder(10),
	}

	pod := newPod("demo", "app")
	mods, err := ag.handlePodInternal(context.Background(), logr.Discard(), pod, size)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if driver.setCalls != 0 {
		t.Errorf("SetQuota calls = %d, want 0 (no-op)", driver.setCalls)
	}
	if mods["app"].ModifiedAt != nil {
		t.Error("ModifiedAt should be nil for a no-op update")
	}
}

func TestHandlePodInternalRecordsError(t *testing.T) {
	runtimeErr := errors.New("resolve boom")
	ag := agent{
		nodeName:         "node-1",
		containerRuntime: fakeRuntime{err: runtimeErr},
		quotaDriver:      &fakeDriver{},
		eventRecorder:    record.NewFakeRecorder(10),
	}

	pod := newPod("demo", "app")
	size := resource.NewQuantity(1<<30, resource.BinarySI)
	mods, err := ag.handlePodInternal(context.Background(), logr.Discard(), pod, size)
	if err == nil {
		t.Fatal("expected joined error, got nil")
	}
	mod := mods["app"]
	if mod.Error == nil {
		t.Fatal("modification error = nil, want set")
	}
	if *mod.Error != runtimeErr.Error() {
		t.Errorf("modification error = %q, want %q", *mod.Error, runtimeErr.Error())
	}
}

func TestHandleQuotaInternalSkipsAnnotatedPodForSelectorQuota(t *testing.T) {
	driver := &fakeDriver{}
	ag := agent{
		nodeName:         "node-1",
		containerRuntime: fakeRuntime{path: "/rootfs"},
		quotaDriver:      driver,
		eventRecorder:    record.NewFakeRecorder(10),
		annotationKey:    defaultPodRootFSQuotaAnnotationKey,
	}

	// Selector-based quota (Spec.Pod == nil) must yield to a pod annotation.
	quota := &v1alpha1.Quota{
		Spec: v1alpha1.QuotaSpec{
			PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "demo"}},
			SizeByContainer: map[string]*resource.Quantity{
				"app": resource.NewQuantity(1<<30, resource.BinarySI),
			},
		},
	}
	pod := newPod("demo", "app")
	pod.Annotations = map[string]string{defaultPodRootFSQuotaAnnotationKey: "2Gi"}

	mods, err := ag.handleQuotaInternal(context.Background(), logr.Discard(), quota, []*corev1.Pod{pod})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mods) != 0 {
		t.Errorf("modifications = %v, want empty (annotation wins)", mods)
	}
	if driver.setCalls != 0 {
		t.Errorf("SetQuota calls = %d, want 0", driver.setCalls)
	}
}

func TestHandleQuotaInternalAppliesSizeByContainer(t *testing.T) {
	driver := &fakeDriver{existing: resource.NewQuantity(0, resource.BinarySI)}
	ag := agent{
		nodeName:         "node-1",
		containerRuntime: fakeRuntime{path: "/rootfs"},
		quotaDriver:      driver,
		eventRecorder:    record.NewFakeRecorder(10),
	}

	podName := "demo"
	quota := &v1alpha1.Quota{
		Spec: v1alpha1.QuotaSpec{
			Pod: &podName,
			SizeByContainer: map[string]*resource.Quantity{
				"app": resource.NewQuantity(1<<30, resource.BinarySI),
				// "sidecar" intentionally omitted -> skipped, not an error
			},
		},
	}
	pod := newPod(podName, "app", "sidecar")

	mods, err := ag.handleQuotaInternal(context.Background(), logr.Discard(), quota, []*corev1.Pod{pod})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	containerMods, ok := mods[podName]
	if !ok {
		t.Fatalf("missing modifications for pod %q", podName)
	}
	if _, ok := containerMods["app"]; !ok {
		t.Error("missing modification for container app")
	}
	if _, ok := containerMods["sidecar"]; ok {
		t.Error("sidecar should be skipped (no size specified)")
	}
	if driver.setCalls != 1 {
		t.Errorf("SetQuota calls = %d, want 1", driver.setCalls)
	}
}

func TestEmitEventFromModifications(t *testing.T) {
	recorder := record.NewFakeRecorder(10)
	ag := agent{eventRecorder: recorder}

	errMsg := "set boom"
	mods := map[string]*v1alpha1.QuotaModification{
		"ok": {
			PreviousQuota: resource.NewQuantity(0, resource.BinarySI),
			CurrentQuota:  resource.NewQuantity(1<<30, resource.BinarySI),
			ModifiedAt:    new(metav1.NewTime(time.Now())),
		},
		"failed": {
			Error:         &errMsg,
			PreviousQuota: resource.NewQuantity(0, resource.BinarySI),
		},
	}

	ag.emitEventFromModifications(&v1alpha1.Quota{}, mods)

	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case ev := <-recorder.Events:
			switch {
			case contains(ev, quotaReasonModifiedSucceeded):
				got["ok"] = true
			case contains(ev, quotaReasonModifiedFailed):
				got["failed"] = true
			}
		default:
			t.Fatalf("expected 2 events, only got %d", i)
		}
	}
	if !got["ok"] || !got["failed"] {
		t.Errorf("missing expected events, got = %v", got)
	}
}

func contains(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
