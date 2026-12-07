package store

import (
	"strings"
	"testing"
)

func TestPersistenceFrom(t *testing.T) {
	// Trimmed from a pod's /proc/self/mountinfo, and a Docker container's.
	pod := strings.Join([]string{
		"1801 1700 0:300 / / rw,relatime - overlay overlay rw",
		"1802 1801 0:301 / /proc rw - proc proc rw",
		"1810 1801 253:1 /var/lib/kubelet/pods/9f1c/volumes/kubernetes.io~empty-dir/data /data rw - ext4 /dev/vda1 rw",
		"1811 1801 253:1 /var/lib/kubelet/pods/9f1c/volumes/kubernetes.io~csi/pvc-1/mount /claim rw - ext4 /dev/vdb rw",
		"1812 1801 253:1 /var/lib/docker/volumes/my\\040data/_data /docker\\040vol rw - ext4 /dev/vda1 rw",
	}, "\n")
	for _, tc := range []struct{ dir, want string }{
		{"/data", "empty_dir"},
		{"/data/sub", "empty_dir"},
		{"/claim", "volume"},
		{"/claimed", "container"}, // a prefix of the name isn't the same folder
		{"/docker vol", "volume"},
		{"/tmp", "container"},
	} {
		if got := persistenceFrom(strings.NewReader(pod), tc.dir); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.dir, got, tc.want)
		}
	}
	if got := persistenceFrom(strings.NewReader(""), "/data"); got != "unknown" {
		t.Errorf("no mounts: %s", got)
	}
}
