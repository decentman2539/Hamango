package reader

import "syscall"

func indexPreviewFreeBytes(path string) (uint64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, err
	}
	// Exclude blocks reserved for the superuser, even in a root container.
	return fs.Bavail * uint64(fs.Bsize), nil
}
