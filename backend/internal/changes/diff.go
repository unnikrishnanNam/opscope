package changes

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"opscope/internal/store"
)

// Field ops.
const (
	OpAdd    = "add"
	OpRemove = "remove"
	OpChange = "change"
)

// seg is one step of a path: a map key, or an element of a list, named by
// its merge key's value or, in a list without one, by its index.
type seg struct {
	key  string
	elem bool
}

// field is a changed field, with its path as segments for the tag rules.
type field struct {
	path     []seg
	op       string
	old, new any
}

// mergeKeys are the fields that name an element of a list of objects, in
// the order they're tried: Kubernetes' own merge keys (containers, env,
// volumes and ports by name, mounts by path, tolerations and taints by key,
// owner references by UID). A list is matched by the first one that every
// element of both versions has, unique in each; otherwise by position. So
// reordering containers or env isn't a change, and paths read
// containers[web] rather than containers[0].
var mergeKeys = []string{"name", "mountPath", "devicePath", "uid", "containerPort", "port", "key", "ip"}

// diffTrees lists the fields that differ between two normalized trees.
func diffTrees(a, b map[string]any) []field {
	var out []field
	diffValue(nil, a, b, &out)
	return out
}

func diffValue(path []seg, a, b any, out *[]field) {
	switch av := a.(type) {
	case map[string]any:
		if bv, ok := b.(map[string]any); ok {
			diffMaps(path, av, bv, out)
			return
		}
	case []any:
		if bv, ok := b.([]any); ok {
			diffLists(path, av, bv, out)
			return
		}
	}
	if !reflect.DeepEqual(a, b) {
		*out = append(*out, field{path: path, op: OpChange, old: a, new: b})
	}
}

func diffMaps(path []seg, a, b map[string]any, out *[]field) {
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		p := append(slices.Clip(path), seg{key: k})
		av, inA := a[k]
		bv, inB := b[k]
		switch {
		case !inA:
			if m, ok := flatMap(bv); ok {
				diffMaps(p, nil, m, out)
				continue
			}
			*out = append(*out, field{path: p, op: OpAdd, new: bv})
		case !inB:
			if m, ok := flatMap(av); ok {
				diffMaps(p, m, nil, out)
				continue
			}
			*out = append(*out, field{path: p, op: OpRemove, old: av})
		default:
			diffValue(p, av, bv, out)
		}
	}
}

// flatMap reports whether v is a map of plain values, such as labels,
// annotations or a ConfigMap's data. One that appears or goes is listed key
// by key, so `kubectl rollout restart` adding a pod template's first
// annotation reads as its restartedAt.
func flatMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, false
	}
	for _, e := range m {
		switch e.(type) {
		case map[string]any, []any:
			return nil, false
		}
	}
	return m, true
}

func diffLists(path []seg, a, b []any, out *[]field) {
	if key := mergeKey(a, b); key != "" {
		byKey := func(list []any) map[string]any {
			m := make(map[string]any, len(list))
			for _, e := range list {
				m[keyValue(e, key)] = e
			}
			return m
		}
		am, bm := byKey(a), byKey(b)
		for _, e := range b { // in the new order, then what was removed
			k := keyValue(e, key)
			p := append(slices.Clip(path), seg{key: k, elem: true})
			if old, ok := am[k]; ok {
				diffValue(p, old, e, out)
			} else {
				*out = append(*out, field{path: p, op: OpAdd, new: e})
			}
		}
		for _, e := range a {
			k := keyValue(e, key)
			if _, ok := bm[k]; !ok {
				p := append(slices.Clip(path), seg{key: k, elem: true})
				*out = append(*out, field{path: p, op: OpRemove, old: e})
			}
		}
		return
	}
	if len(a) == len(b) && allMaps(a) && allMaps(b) {
		for i := range a {
			diffValue(append(slices.Clip(path), seg{key: fmt.Sprint(i), elem: true}), a[i], b[i], out)
		}
		return
	}
	// A list of plain values (args, finalizers) or of objects that grew or
	// shrank without a key: one change of the whole list.
	if !reflect.DeepEqual(a, b) {
		*out = append(*out, field{path: path, op: OpChange, old: a, new: b})
	}
}

func allMaps(list []any) bool {
	for _, e := range list {
		if _, ok := e.(map[string]any); !ok {
			return false
		}
	}
	return true
}

// mergeKey picks the key that names every element of both lists, uniquely
// in each, or "" if none does.
func mergeKey(a, b []any) string {
	if !allMaps(a) || !allMaps(b) || len(a)+len(b) == 0 {
		return ""
	}
	for _, key := range mergeKeys {
		if uniqueBy(a, key) && uniqueBy(b, key) {
			return key
		}
	}
	return ""
}

func uniqueBy(list []any, key string) bool {
	seen := make(map[string]bool, len(list))
	for _, e := range list {
		v := keyValue(e, key)
		if v == "" || seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}

func keyValue(e any, key string) string {
	m, _ := e.(map[string]any)
	switch v := m[key].(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return ""
}

var plainKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// render writes a path as people read it:
// spec.template.spec.containers[web].resources.limits.memory, with keys
// that aren't plain words in brackets: metadata.annotations[app.kubernetes.io/name].
func render(path []seg) string {
	var b strings.Builder
	for i, s := range path {
		switch {
		case s.elem || !plainKey.MatchString(s.key):
			b.WriteString("[" + s.key + "]")
		default:
			if i > 0 {
				b.WriteByte('.')
			}
			b.WriteString(s.key)
		}
	}
	return b.String()
}

// redacted reports whether a field's values are left out of the diff:
// a ConfigMap's or Secret's data, which normalized holds keyed hashes. The
// diff says a key changed, never what it holds or its hash.
func redacted(resource string, path []seg) bool {
	if resource != "configmaps" && resource != "secrets" || len(path) == 0 {
		return false
	}
	switch path[0].key {
	case "data", "binaryData", "stringData":
		return true
	}
	return false
}

// storeFields turns fields into the store's form.
func storeFields(resource string, fields []field) []store.Field {
	out := make([]store.Field, 0, len(fields))
	for _, f := range fields {
		sf := store.Field{Path: render(f.path), Op: f.op}
		if !redacted(resource, f.path) {
			sf.Old, sf.New = rawJSON(f.old), rawJSON(f.new)
		}
		out = append(out, sf)
	}
	return out
}

func rawJSON(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// Diff lists the fields that differ between two normalized versions of an
// object, for comparing any two versions (the History tab, last known
// good).
func Diff(resource string, a, b map[string]any) []store.Field {
	return storeFields(resource, diffTrees(a, b))
}
