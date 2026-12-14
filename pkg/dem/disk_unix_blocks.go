//go:build darwin || linux || freebsd

package dem

import "golang.org/x/sys/unix"

func availableBlocks(stat unix.Statfs_t) (uint64, uint64) {
	if stat.Bavail <= 0 || stat.Bsize <= 0 {
		return 0, 0
	}
	return uint64(stat.Bavail), uint64(stat.Bsize)
}
