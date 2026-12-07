package changes

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"opscope/internal/store"
)

// summarize writes a change as one line: "memory limit 512Mi → 256Mi",
// "image web:1.4 → web:1.5", "keys LOG_LEVEL and DB_HOST changed". The
// first two things it says are named; the rest are counted.
func summarize(resource, op string, fields []field) string {
	switch op {
	case store.OpCreated:
		return "created"
	case store.OpDeleted:
		return "deleted"
	}
	// The riskiest fields first, in the tags' order: an image change isn't
	// left among "8 more changes" behind a strategy's maxSurge.
	fields = slices.Clone(fields)
	slices.SortStableFunc(fields, func(a, b field) int {
		return tagRank(resource, a) - tagRank(resource, b)
	})
	var phrases []string
	lists := map[string]*keyList{} // keys of one kind, said together
	var order []string
	addKey := func(what, key, op string) {
		l := lists[what]
		if l == nil {
			l = &keyList{what: what}
			lists[what] = l
			order = append(order, what)
			phrases = append(phrases, "\x00"+what) // filled in below
		}
		l.add(key, op)
	}
	for _, f := range fields {
		what, key, ok := keyed(resource, f.path)
		if ok {
			op := f.op
			if last := f.path[len(f.path)-1]; what == "env" && (!last.elem || last.key != key) {
				op = OpChange // a field inside the variable: the variable changed
			}
			addKey(what, key, op)
			continue
		}
		p := phrase(f)
		if !slices.Contains(phrases, p) {
			phrases = append(phrases, p)
		}
	}
	for i, p := range phrases {
		if what, ok := strings.CutPrefix(p, "\x00"); ok {
			phrases[i] = lists[what].String()
		}
	}
	// Labels and annotations last: they usually come along with the change
	// that matters (Helm's and Argo CD's own annotations).
	var front, back []string
	for _, p := range phrases {
		if strings.HasPrefix(p, "label") || strings.HasPrefix(p, "annotation") {
			back = append(back, p)
		} else {
			front = append(front, p)
		}
	}
	phrases = append(front, back...)
	switch n := len(phrases); {
	case n == 0:
		return "updated"
	case n <= 2:
		return strings.Join(phrases, ", ")
	case n == 3:
		return phrases[0] + ", " + phrases[1] + " and 1 more change"
	default:
		return fmt.Sprintf("%s, %s and %d more changes", phrases[0], phrases[1], n-2)
	}
}

// keyed reports whether a field is one of a set of named keys that read
// best together: a ConfigMap's or Secret's keys, env variables, labels and
// annotations.
func keyed(resource string, path []seg) (what, key string, ok bool) {
	g := generic(path)
	for i := range len(g) - 1 {
		if g[i] == "env" && path[i+1].elem {
			return "env", path[i+1].key, true
		}
	}
	switch {
	case (resource == "configmaps" || resource == "secrets") && len(g) == 2 && (g[0] == "data" || g[0] == "binaryData"):
		return "key", path[1].key, true
	case len(g) == 3 && g[0] == "metadata" && g[1] == "labels":
		return "label", path[2].key, true
	case len(g) == 3 && g[0] == "metadata" && g[1] == "annotations":
		return "annotation", path[2].key, true
	}
	return "", "", false
}

// keyList is "keys A and B changed, C added".
type keyList struct {
	what string
	keys map[string][]string // by verb: changed, added, removed
}

func (l *keyList) add(key, op string) {
	verb := map[string]string{OpChange: "changed", OpAdd: "added", OpRemove: "removed"}[op]
	if l.keys == nil {
		l.keys = map[string][]string{}
	}
	if !slices.Contains(l.keys[verb], key) {
		l.keys[verb] = append(l.keys[verb], key)
	}
}

// String says what changed first, then what was added and removed.
func (l *keyList) String() string {
	var parts []string
	for _, verb := range []string{"changed", "added", "removed"} {
		keys := l.keys[verb]
		if len(keys) == 0 {
			continue
		}
		i := len(parts)
		var names string
		switch len(keys) {
		case 1:
			names = keys[0]
		case 2:
			names = keys[0] + " and " + keys[1]
		default:
			names = fmt.Sprintf("%d", len(keys))
		}
		noun := l.what
		if len(keys) > 1 && noun != "env" {
			noun += "s"
		}
		switch {
		case len(keys) > 2 && i == 0:
			parts = append(parts, fmt.Sprintf("%s %s %s", names, noun, verb))
		case len(keys) > 2:
			parts = append(parts, fmt.Sprintf("%s %s", names, verb))
		case i == 0:
			parts = append(parts, fmt.Sprintf("%s %s %s", noun, names, verb))
		default:
			parts = append(parts, fmt.Sprintf("%s %s", names, verb))
		}
	}
	return strings.Join(parts, ", ")
}

// phrase says what happened to one field.
func phrase(f field) string {
	g := generic(f.path)
	last := g[len(g)-1]
	switch {
	case last == "image" && len(g) >= 3 && g[len(g)-2] == "[]":
		return fromTo("image", shortImage(f.old), shortImage(f.new), f.op)
	case len(g) >= 3 && g[len(g)-3] == "resources" && (g[len(g)-2] == "limits" || g[len(g)-2] == "requests"):
		kind := strings.TrimSuffix(g[len(g)-2], "s") // limit, request
		return fromTo(last+" "+kind, plain(f.old), plain(f.new), f.op)
	case len(g) >= 3 && g[0] == "spec" && g[1] == "selector":
		return fromTo("selector "+f.path[len(f.path)-1].key, plain(f.old), plain(f.new), f.op)
	case len(g) == 2 && g[0] == "spec" && (last == "replicas" || last == "parallelism"):
		return fromTo(last, plain(f.old), plain(f.new), f.op)
	case last == "kubectl.kubernetes.io/restartedAt":
		return "restarted"
	case len(g) == 2 && g[0] == "spec" && last == "unschedulable":
		if plain(f.new) == "true" {
			return "cordoned"
		}
		return "uncordoned"
	case len(g) == 2 && g[0] == "spec" && last == "nodeName" && f.op == OpAdd:
		return "scheduled to " + plain(f.new)
	case len(g) == 2 && g[0] == "metadata" && last == "deletionTimestamp" && f.op == OpAdd:
		return "deletion started"
	case len(g) == 2 && g[0] == "metadata" && last == "deletionGracePeriodSeconds":
		return "deletion started"
	case len(g) == 2 && g[0] == "metadata" && last == "finalizers":
		return "finalizers changed"
	case last == "livenessProbe" || last == "readinessProbe" || last == "startupProbe":
		return strings.TrimSuffix(last, "Probe") + " probe " + verb(f.op)
	case len(g) >= 3 && slices.Contains([]string{"livenessProbe", "readinessProbe", "startupProbe"}, g[len(g)-2]):
		return strings.TrimSuffix(g[len(g)-2], "Probe") + " probe changed"
	case last == "[]" && len(g) >= 2 && (g[len(g)-2] == "containers" || g[len(g)-2] == "initContainers"):
		noun := "container"
		if g[len(g)-2] == "initContainers" {
			noun = "init container"
		}
		return noun + " " + f.path[len(f.path)-1].key + " " + verb(f.op)
	}
	return fromTo(name(f.path), plain(f.old), plain(f.new), f.op)
}

// name is how a field is called in a phrase: its own key, or for a list
// element, the list's key and the element's: "tolerations[dedicated]".
func name(path []seg) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i].elem {
			continue
		}
		return render(path[i:])
	}
	return render(path)
}

// fromTo is "what old → new", or with one side missing "what new added"
// and "what old removed". Values longer than a short line aren't quoted.
func fromTo(what, old, new, op string) string {
	const max = 40
	switch op {
	case OpAdd:
		if new != "" && len(new) <= max {
			return what + " " + new + " added"
		}
		return what + " added"
	case OpRemove:
		if old != "" && len(old) <= max {
			return what + " " + old + " removed"
		}
		return what + " removed"
	}
	if old != "" && new != "" && len(old) <= max && len(new) <= max {
		return what + " " + old + " → " + new
	}
	return what + " changed"
}

func verb(op string) string {
	return map[string]string{OpChange: "changed", OpAdd: "added", OpRemove: "removed"}[op]
}

// plain is a plain value as text: a string without quotes, a number or a
// bool; "" for objects and lists, which a phrase doesn't quote.
func plain(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		return fmt.Sprint(t)
	}
	return ""
}

// shortImage drops an image reference's registry and path, keeping its
// name and tag: registry.example.com/shop/web:1.4 is web:1.4.
func shortImage(v any) string {
	s := plain(v)
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// tagRank is where a field's first tag comes in Tags.
func tagRank(resource string, f field) int {
	best := len(Tags)
	for t := range fieldTags(resource, f) {
		if i := slices.Index(Tags, t); i >= 0 && i < best {
			best = i
		}
	}
	return best
}
