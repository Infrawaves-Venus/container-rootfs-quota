//go:build linux

package exporter

import (
	"golang.org/x/sys/unix"
)

func getUsage(path string) (usage float64, err error) {
	buf := new(unix.Statfs_t)
	if err = unix.Statfs(path, buf); err != nil {
		return
	}
	available := float64(buf.Bavail)
	total := float64(buf.Blocks)
	inUsing := total - available
	usage = inUsing / total
	return
}
