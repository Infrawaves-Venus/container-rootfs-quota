package docker

import "testing"

func TestRootFSPathFromGraphDriverReturnsDiffParent(t *testing.T) {
	got := rootFSPathFromGraphDriver(map[string]string{
		graphDriverWorkDirKey: "/var/lib/docker/overlay2/layer-id/work",
	})
	want := "/var/lib/docker/overlay2/layer-id"
	if got != want {
		t.Fatalf("rootFSPathFromGraphDriver() = %q, want %q", got, want)
	}
}
