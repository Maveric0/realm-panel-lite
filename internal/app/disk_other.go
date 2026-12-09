//go:build !linux && !darwin

package app

func diskUsage(path string) (used, total uint64) { return 0, 0 }
