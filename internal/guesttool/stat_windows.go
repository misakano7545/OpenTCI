//go:build windows

package guesttool

func diskSpace(path string) (total, free int64) { return 0, 0 }
