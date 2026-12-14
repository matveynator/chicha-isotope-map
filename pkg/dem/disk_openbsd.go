package dem

import "golang.org/x/sys/unix"

func availableBlocks(stat unix.Statfs_t) (uint64, uint64) {
	if stat.F_bavail <= 0 {
		return 0, 0
	}
	return uint64(stat.F_bavail), uint64(stat.F_bsize)
}
