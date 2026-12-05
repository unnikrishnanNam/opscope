package changes

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"opscope/internal/collector"
)

// tree reads JSON as Normalize would, without the noise rules.
func tree(t *testing.T, s string) map[string]any {
	t.Helper()
	m, err := NormalizeJSON("", []byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func paths(fields []field) []string {
	var out []string
	for _, f := range fields {
		out = append(out, f.op+" "+render(f.path))
	}
	return out
}

func TestDiffMatchesListsByKey(t *testing.T) {
	a := tree(t, `{"spec":{"containers":[
		{"name":"web","image":"web:1","env":[{"name":"A","value":"1"},{"name":"B","value":"2"}],
		 "volumeMounts":[{"name":"config","mountPath":"/etc/web"},{"name":"config","mountPath":"/etc/extra"}]},
		{"name":"proxy","image":"envoy:1"}]}}`)
	b := tree(t, `{"spec":{"containers":[
		{"name":"proxy","image":"envoy:2"},
		{"name":"web","image":"web:1","env":[{"name":"B","value":"2"},{"name":"A","value":"1"},{"name":"C","value":"3"}],
		 "volumeMounts":[{"name":"config","mountPath":"/etc/extra"}]}]}}`)
	got := paths(diffTrees(a, b))
	want := []string{
		"change spec.containers[proxy].image",
		"add spec.containers[web].env[C]",
		// Two mounts of one volume: the name isn't unique, the mount path is.
		"remove spec.containers[web].volumeMounts[/etc/web]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestDiffWithoutAKey(t *testing.T) {
	a := tree(t, `{"spec":{"args":["--a","--b"],"rules":[{"host":"a"},{"host":"b"}],"tolerations":[{"operator":"Exists"}]}}`)
	b := tree(t, `{"spec":{"args":["--b","--a"],"rules":[{"host":"a"},{"host":"c"}],"tolerations":[{"operator":"Exists"},{"key":"x","operator":"Exists"}]}}`)
	got := paths(diffTrees(a, b))
	want := []string{
		"change spec.args",          // order matters in args: the whole list
		"change spec.rules[1].host", // same length, no key: by position
		"change spec.tolerations",   // one has no key: the whole list
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestDiffListsAFlatMapsKeys(t *testing.T) {
	a := tree(t, `{"metadata":{"name":"web"}}`)
	b := tree(t, `{"metadata":{"name":"web","labels":{"app":"web","app.kubernetes.io/name":"web"}},"spec":{"resources":{"limits":{"cpu":"1"}}}}`)
	got := paths(diffTrees(a, b))
	want := []string{
		"add metadata.labels.app",
		"add metadata.labels[app.kubernetes.io/name]",
		"add spec", // not flat: one addition
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestNumbersCompareAfterARoundTrip(t *testing.T) {
	a := tree(t, `{"spec":{"replicas":3,"x":1.5}}`)
	stored, _ := json.Marshal(a)
	b := tree(t, string(stored))
	if d := diffTrees(a, b); len(d) != 0 {
		t.Errorf("a tree read back from the store should equal the fresh one: %v", paths(d))
	}
}

func TestNoiseRules(t *testing.T) {
	rs := `{"apiVersion":"apps/v1","kind":"ReplicaSet","metadata":{"name":"web-1","resourceVersion":"%s","generation":%s,
		"annotations":{"deployment.kubernetes.io/revision":"%s","team":"shop"},
		"managedFields":[{"manager":"kube-controller-manager"}]},"spec":{"replicas":%s,"selector":{"matchLabels":{"app":"web"}}},
		"status":{"replicas":%s}}`
	fill := func(n string) string {
		return strings.NewReplacer("%s", n).Replace(rs)
	}
	a, _ := NormalizeJSON("replicasets", []byte(fill("1")))
	b, _ := NormalizeJSON("replicasets", []byte(fill("2")))
	if d := diffTrees(a, b); len(d) != 0 {
		t.Errorf("only noise changed: %v", paths(d))
	}
	if _, ok := a["status"]; ok {
		t.Error("status should be dropped")
	}
	if md := a["metadata"].(map[string]any); md["annotations"].(map[string]any)["team"] != "shop" {
		t.Error("other annotations stay")
	}

	pod := func(ip string) map[string]any {
		p, _ := NormalizeJSON("pods", []byte(`{"metadata":{"name":"web","annotations":{"cni.projectcalico.org/podIP":"`+ip+`"}}}`))
		return p
	}
	if d := diffTrees(pod(""), pod("10.0.0.1/32")); len(d) != 0 {
		t.Errorf("Calico's annotation is noise: %v", paths(d))
	}
	if _, ok := pod("1")["metadata"].(map[string]any)["annotations"]; ok {
		t.Error("annotations left empty by the rules should go")
	}
}

func TestRender(t *testing.T) {
	for _, c := range []struct {
		path []seg
		want string
	}{
		{[]seg{{key: "spec"}, {key: "containers"}, {key: "web", elem: true}, {key: "image"}}, "spec.containers[web].image"},
		{[]seg{{key: "metadata"}, {key: "annotations"}, {key: "kubectl.kubernetes.io/restartedAt"}}, "metadata.annotations[kubectl.kubernetes.io/restartedAt]"},
		{[]seg{{key: "data"}, {key: "app.properties"}}, "data[app.properties]"},
		{[]seg{{key: "spec"}, {key: "ports"}, {key: "8080", elem: true}}, "spec.ports[8080]"},
	} {
		if got := render(c.path); got != c.want {
			t.Errorf("render = %q, want %q", got, c.want)
		}
	}
}

func TestTheAnnotationIsTheCollectors(t *testing.T) {
	if keyHashesAnnotation != collector.KeyHashesAnnotation || contentHashAnnotation != collector.ContentHashAnnotation ||
		certNotAfterAnnotation != collector.CertNotAfterAnnotation {
		t.Error("the changes package's copies of the collector's annotations have drifted")
	}
}
