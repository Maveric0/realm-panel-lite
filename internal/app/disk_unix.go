//go:build linux || darwin

package app

import "syscall"

// diskUsage: bytes used and in all on the file system holding path (as df
// counts them: used is total minus free); 0, 0 if it cannot be read.
func diskUsage(path string) (used, total uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	bs := uint64(st.Bsize)
	total = uint64(st.Blocks) * bs
	free := uint64(st.Bfree) * bs
	if free > total {
		return 0, total
	}
	return total - free, total
}
