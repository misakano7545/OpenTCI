//go:build !windows

package console

import "syscall"

func diskUsage(path string) (diskStat, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return diskStat{}, false
	}
	total := st.Blocks * uint64(st.Bsize)
	free := st.Bavail * uint64(st.Bsize)
	return diskStat{Mount: path, Total: total, Free: free, Used: total - free}, true
}
