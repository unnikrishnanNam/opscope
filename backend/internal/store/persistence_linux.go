package store

import (
	"os"
	"path/filepath"
)

// Persistence says whether dir outlives the pod or container Opscope runs
// in, from the mount it lives on (/proc/self/mountinfo):
//   - "empty_dir": a Kubernetes emptyDir, wiped when the pod is replaced
//   - "volume": any other mount, such as a PersistentVolumeClaim or a
//     Docker volume
//   - "container": no mount of its own, so it's in the container's own
//     filesystem and goes with the container
//   - "unknown": it couldn't be told
func Persistence(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "unknown"
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return "unknown"
	}
	defer f.Close()
	return persistenceFrom(f, abs)
}
