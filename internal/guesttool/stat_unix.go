//go:build !windows

package guesttool

import "syscall"

func diskSpace(path string) (total, free int64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	return int64(st.Blocks * uint64(st.Bsize)), int64(st.Bavail * uint64(st.Bsize))
}
