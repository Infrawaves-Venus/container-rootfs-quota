package driver

import (
	"testing"

	"github.com/spf13/pflag"
)

func TestRegisterFlagsDefaultsToXFS(t *testing.T) {
	fs := pflag.NewFlagSet("driver", pflag.ContinueOnError)
	RegisterFlags(fs)

	got, err := fs.GetString(flagDriverType)
	if err != nil {
		t.Fatalf("GetString(%q) failed: %v", flagDriverType, err)
	}
	if got != defaultDriverType {
		t.Fatalf("default driver type = %q, want %q", got, defaultDriverType)
	}
	if got != driverTypeXfs {
		t.Fatalf("default driver type = %q, want xfs", got)
	}
}
