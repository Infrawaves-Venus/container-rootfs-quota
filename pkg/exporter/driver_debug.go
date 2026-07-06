//go:build !linux

package exporter

func getUsage(_ string) (float64, error) {
	return 0.0, nil
}
