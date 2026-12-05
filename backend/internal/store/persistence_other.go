//go:build !linux

package store

// Persistence can only be told on Linux, where the image runs; on a
// developer's machine /data is an ordinary folder that stays.
func Persistence(dir string) string { return "unknown" }
