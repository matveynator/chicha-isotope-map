//go:build darwin || linux || freebsd || openbsd

package dem

import "golang.org/x/sys/unix"

func diskSpaceAvailable(directory string, required uint64) bool {
	var stat unix.Statfs_t
	if unix.Statfs(directory, &stat) != nil {
		return false
	}
	blocks, blockSize := availableBlocks(stat)
	return blockSize > 0 && blocks >= (required+blockSize-1)/blockSize
}
