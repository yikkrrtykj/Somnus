//go:build linux || darwin

package storage

import "syscall"

// diskFree is the space an unprivileged process can still write at path.
func diskFree(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}
