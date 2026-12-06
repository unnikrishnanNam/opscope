package changes

import (
	"maps"
	"strings"

	"sigs.k8s.io/yaml"
)

// Row is one line of a side-by-side diff of two versions as YAML.
type Row struct {
	// Op is same, changed (a line on each side), removed (left only),
	// added (right only), or skip: Count unchanged lines left out.
	Op    string `json:"op"`
	Left  string `json:"left,omitempty"`
	Right string `json:"right,omitempty"`
	// LeftLine and RightLine are 1-based line numbers; 0 where a side has
	// no line.
	LeftLine  int `json:"leftLine,omitempty"`
	RightLine int `json:"rightLine,omitempty"`
	Count     int `json:"count,omitempty"`
}

// Row ops.
const (
	RowSame    = "same"
	RowChanged = "changed"
	RowRemoved = "removed"
	RowAdded   = "added"
	RowSkip    = "skip"
)

// context is how many unchanged lines show around a change; longer runs
// are folded into one skip row.
const contextLines = 3

// maxLines bounds the line diff, which takes time and memory in the
// product of the two lengths. Objects longer than this are shown changed
// as a whole.
const maxLines = 3000

// YAML writes a normalized object as YAML, keys sorted, as the detail
// page's YAML tab shows objects.
func YAML(tree map[string]any) string {
	b, err := yaml.Marshal(tree)
	if err != nil {
		return ""
	}
	return string(b)
}

// SideBySide lines two texts up, matching the lines they share (a longest
// common subsequence), with only the changed parts and a few lines around
// them: the rest is folded.
func SideBySide(a, b string) []Row {
	left, right := lines(a), lines(b)
	var ops []Row
	if len(left) > maxLines || len(right) > maxLines {
		for i, l := range left {
			ops = append(ops, Row{Op: RowRemoved, Left: l, LeftLine: i + 1})
		}
		for j, r := range right {
			ops = append(ops, Row{Op: RowAdded, Right: r, RightLine: j + 1})
		}
	} else {
		ops = align(left, right)
	}
	return fold(pair(ops))
}

func lines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// align is the classic LCS table, walked back into same, removed and added
// lines.
func align(a, b []string) []Row {
	n, m := len(a), len(b)
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []Row
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, Row{Op: RowSame, Left: a[i], Right: b[j], LeftLine: i + 1, RightLine: j + 1})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, Row{Op: RowRemoved, Left: a[i], LeftLine: i + 1})
			i++
		default:
			out = append(out, Row{Op: RowAdded, Right: b[j], RightLine: j + 1})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, Row{Op: RowRemoved, Left: a[i], LeftLine: i + 1})
	}
	for ; j < m; j++ {
		out = append(out, Row{Op: RowAdded, Right: b[j], RightLine: j + 1})
	}
	return out
}

// pair puts a run of removed lines beside the run of added lines that
// follows it, as changed rows: "memory: 512Mi" beside "memory: 256Mi".
func pair(rows []Row) []Row {
	var out []Row
	for k := 0; k < len(rows); {
		if rows[k].Op != RowRemoved {
			out = append(out, rows[k])
			k++
			continue
		}
		var removed, added []Row
		for k < len(rows) && rows[k].Op == RowRemoved {
			removed = append(removed, rows[k])
			k++
		}
		for k < len(rows) && rows[k].Op == RowAdded {
			added = append(added, rows[k])
			k++
		}
		for x := 0; x < max(len(removed), len(added)); x++ {
			switch {
			case x < len(removed) && x < len(added):
				out = append(out, Row{Op: RowChanged, Left: removed[x].Left, LeftLine: removed[x].LeftLine,
					Right: added[x].Right, RightLine: added[x].RightLine})
			case x < len(removed):
				out = append(out, removed[x])
			default:
				out = append(out, added[x])
			}
		}
	}
	return out
}

// fold keeps contextLines unchanged lines either side of each change and folds
// the rest into skip rows.
func fold(rows []Row) []Row {
	keep := make([]bool, len(rows))
	for k, r := range rows {
		if r.Op == RowSame {
			continue
		}
		for x := max(0, k-contextLines); x <= min(len(rows)-1, k+contextLines); x++ {
			keep[x] = true
		}
	}
	var out []Row
	for k := 0; k < len(rows); {
		if keep[k] {
			out = append(out, rows[k])
			k++
			continue
		}
		start := k
		for k < len(rows) && !keep[k] {
			k++
		}
		out = append(out, Row{Op: RowSkip, Count: k - start, LeftLine: rows[start].LeftLine, RightLine: rows[start].RightLine})
	}
	return out
}

// Placeholders for a ConfigMap's or Secret's values, which history keeps
// only as keyed hashes and never shows.
const (
	ValueNotKept     = "(value not kept)"
	ValueChanged     = "(value not kept, changed)"
	valueFieldsNamed = "data"
)

// Masked returns copies of two versions of a ConfigMap or Secret with each
// value replaced by a placeholder that says whether it changed between
// them. Other kinds are returned as they are. Hashes never leave the
// store.
func Masked(resource string, from, to map[string]any) (map[string]any, map[string]any) {
	if resource != "configmaps" && resource != "secrets" {
		return from, to
	}
	from, to = maps.Clone(from), maps.Clone(to)
	for _, field := range []string{valueFieldsNamed, "binaryData"} {
		a, _ := from[field].(map[string]any)
		b, _ := to[field].(map[string]any)
		ma, mb := map[string]any{}, map[string]any{}
		for k, v := range a {
			ma[k] = ValueNotKept
			if w, ok := b[k]; ok {
				if w == v {
					mb[k] = ValueNotKept
				} else {
					mb[k] = ValueChanged
				}
			}
		}
		for k := range b {
			if _, ok := mb[k]; !ok {
				mb[k] = ValueNotKept
			}
		}
		if a != nil {
			from[field] = ma
		}
		if b != nil {
			to[field] = mb
		}
	}
	return from, to
}
