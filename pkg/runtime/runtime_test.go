package runtime

import (
	"testing"

	"github.com/spf13/pflag"
)

func TestRegisterFlagsDefaultsToDocker(t *testing.T) {
	fs := pflag.NewFlagSet("runtime", pflag.ContinueOnError)
	RegisterFlags(fs)

	got, err := fs.GetString(flagRuntimeType)
	if err != nil {
		t.Fatalf("GetString(%q) failed: %v", flagRuntimeType, err)
	}
	if got != defaultRuntimeType {
		t.Fatalf("default runtime type = %q, want %q", got, defaultRuntimeType)
	}
	if got != runtimeTypeDocker {
		t.Fatalf("default runtime type = %q, want docker", got)
	}
}
