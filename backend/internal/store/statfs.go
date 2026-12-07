//go:build unix

package store

import "syscall"

// FilesystemSize is the size in bytes of the filesystem dir is on, or 0 if
// it can't be read.
func FilesystemSize(dir string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0
	}
	// The field types differ between Linux and macOS, hence the conversions.
	return int64(st.Blocks) * int64(st.Bsize)
}
