package dem

import "golang.org/x/sys/windows"

func diskSpaceAvailable(directory string, required uint64) bool {
	path, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		return false
	}
	var available uint64
	return windows.GetDiskFreeSpaceEx(path, &available, nil, nil) == nil && available >= required
}
