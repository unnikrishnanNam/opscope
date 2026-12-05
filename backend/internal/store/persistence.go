package store

import (
	"bufio"
	"io"
	"strings"
)

// persistenceFrom reads /proc/self/mountinfo from r and says how the
// absolute path dir is kept (see Persistence).
func persistenceFrom(r io.Reader, dir string) string {
	// The mount whose mount point is the longest prefix of dir holds it.
	best, bestRoot := "", ""
	s := bufio.NewScanner(r)
	for s.Scan() {
		// 36 35 98:0 /root /mnt/point rw,... - ext4 /dev/x rw
		fields := strings.Fields(s.Text())
		if len(fields) < 5 {
			continue
		}
		root, point := unescape(fields[3]), unescape(fields[4])
		if (dir == point || strings.HasPrefix(dir, strings.TrimSuffix(point, "/")+"/")) && len(point) > len(best) {
			best, bestRoot = point, root
		}
	}
	switch {
	case best == "":
		return "unknown"
	case strings.Contains(bestRoot, "kubernetes.io~empty-dir"):
		return "empty_dir"
	case best == "/":
		return "container"
	default:
		return "volume"
	}
}

// unescape undoes mountinfo's octal escapes for space, tab, newline and
// backslash.
func unescape(s string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}
