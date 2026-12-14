//go:build !darwin && !linux && !freebsd && !openbsd && !windows

package dem

func diskSpaceAvailable(string, uint64) bool { return false }
