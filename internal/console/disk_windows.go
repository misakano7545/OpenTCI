//go:build windows

package console

func diskUsage(path string) (diskStat, bool) {
	return diskStat{Mount: path}, false
}
