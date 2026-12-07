package changes

import (
	"encoding/json"
	"slices"
	"testing"

	"opscope/internal/store"
)

func TestTags(t *testing.T) {
	for _, c := range []struct {
		resource string
		a, b     string
		want     []string
	}{
		{"deployments", `{"spec":{"template":{"spec":{"containers":[{"name":"web","image":"a"}]}}}}`,
			`{"spec":{"template":{"spec":{"containers":[{"name":"web","image":"a"},{"name":"proxy","image":"b","ports":[{"containerPort":80}]}]}}}}`,
			[]string{"image", "ports"}}, // a container added: what it brings
		{"deployments", `{"spec":{"template":{"spec":{"containers":[{"name":"web","env":[{"name":"A","value":"1"}]}]}}}}`,
			`{"spec":{"template":{"spec":{"containers":[{"name":"web","env":[{"name":"A","valueFrom":{"configMapKeyRef":{"name":"c","key":"k"}}}]}]}}}}`,
			[]string{"env", "config"}},
		{"deployments", `{"spec":{"template":{"spec":{"volumes":[{"name":"c","configMap":{"name":"a"}}]}}}}`,
			`{"spec":{"template":{"spec":{"volumes":[{"name":"c","configMap":{"name":"b"}}]}}}}`,
			[]string{"config", "storage"}},
		{"deployments", `{"spec":{"selector":{"matchLabels":{"app":"a"}}}}`, `{"spec":{"selector":{"matchLabels":{"app":"b"}}}}`,
			[]string{"selector"}},
		{"services", `{"spec":{"selector":{"app":"a"},"ports":[{"port":80}]}}`, `{"spec":{"selector":{"app":"b"},"ports":[{"port":8080}]}}`,
			[]string{"selector", "ports", "routing"}},
		{"cronjobs", `{"spec":{"schedule":"* * * * *"}}`, `{"spec":{"schedule":"0 * * * *"}}`, []string{"schedule"}},
		{"deployments", `{"metadata":{"labels":{"a":"1"}}}`, `{"metadata":{"labels":{"a":"2"}}}`, []string{"metadata"}},
		// The template's restartedAt is a restart, not metadata.
		{"deployments", `{"spec":{"template":{"metadata":{"labels":{"a":"1"}}}}}`,
			`{"spec":{"template":{"metadata":{"labels":{"a":"1"},"annotations":{"kubectl.kubernetes.io/restartedAt":"now"}}}}}`,
			[]string{"restart"}},
		{"deployments", `{"spec":{"strategy":{"type":"Recreate"}}}`, `{"spec":{"strategy":{"type":"RollingUpdate"}}}`, []string{"other"}},
		{"persistentvolumeclaims", `{"spec":{"resources":{"requests":{"storage":"1Gi"}}}}`, `{"spec":{"resources":{"requests":{"storage":"2Gi"}}}}`,
			[]string{"storage"}}, // a claim's resources aren't a container's
		{"pods", `{"spec":{}}`, `{"spec":{"nodeName":"n1"}}`, []string{"scheduling"}},
		{"secrets", cached(`{"a":"h1"}`), cached(`{"a":"h2"}`), []string{"config"}},
	} {
		a, _ := NormalizeJSON(c.resource, []byte(c.a))
		b, _ := NormalizeJSON(c.resource, []byte(c.b))
		got := tagsOf(c.resource, store.OpUpdated, diffTrees(a, b))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %s → %s: %v, want %v", c.resource, c.a, c.b, got, c.want)
		}
	}
}

func TestEveryTagIsListed(t *testing.T) {
	for _, r := range append(slices.Clone(tagRules), fallbackRules...) {
		if !slices.Contains(Tags, r.Tag) {
			t.Errorf("%s isn't in Tags", r.Tag)
		}
	}
}

func TestSummaries(t *testing.T) {
	for _, c := range []struct {
		resource, a, b, want string
	}{
		{"configmaps", cached(`{"A":"1","B":"1","C":"1","D":"1"}`), cached(`{"A":"2","B":"2","C":"2","D":"1","E":"1"}`),
			"3 keys changed, E added"},
		{"configmaps", cached(`{"A":"1","B":"1"}`), cached(`{"A":"2","B":"2"}`), "keys A and B changed"},
		{"deployments", `{"spec":{"template":{"spec":{"containers":[{"name":"web","env":[{"name":"A","value":"1"},{"name":"B","value":"1"}]}]}}}}`,
			`{"spec":{"template":{"spec":{"containers":[{"name":"web","env":[{"name":"A","value":"2"},{"name":"B","valueFrom":{"x":"y"}}]}]}}}}`,
			"env A and B changed"},
		{"deployments", `{"spec":{"template":{"spec":{"containers":[{"name":"web","image":"r.io/a/web:1","resources":{"limits":{"memory":"1Gi"}}}]}}}}`,
			`{"spec":{"template":{"spec":{"containers":[{"name":"web","image":"r.io/a/web:2","resources":{"limits":{"memory":"2Gi","cpu":"1"}},"readinessProbe":{"httpGet":{"path":"/"}}}]}}}}`,
			"image web:1 → web:2, cpu limit 1 added and 2 more changes"},
		{"deployments", `{"spec":{"template":{"spec":{"containers":[{"name":"web"}]}}}}`,
			`{"spec":{"template":{"spec":{"containers":[{"name":"web"},{"name":"proxy"}]}}}}`, "container proxy added"},
		{"deployments", `{"spec":{"minReadySeconds":0}}`, `{"spec":{"minReadySeconds":10}}`, "minReadySeconds 0 → 10"},
		{"deployments", `{"metadata":{"labels":{"a":"1"}}}`, `{"metadata":{"labels":{"a":"2","b":"1"}}}`, "label a changed, b added"},
		// The image first, though "strategy" comes before "template".
		{"deployments", `{"spec":{"strategy":{"type":"RollingUpdate","rollingUpdate":{"maxSurge":"25%"}},"template":{"spec":{"containers":[{"name":"web","image":"web:1"}]}}}}`,
			`{"spec":{"strategy":{"type":"Recreate"},"template":{"spec":{"containers":[{"name":"web","image":"web:2"}]}}}}`,
			"image web:1 → web:2, maxSurge 25% removed and 1 more change"},
		// Argo CD's tracking annotation comes along; the selector is the news.
		{"services", `{"metadata":{"name":"shop"},"spec":{"selector":{"app":"shop"}}}`,
			`{"metadata":{"name":"shop","annotations":{"argocd.argoproj.io/tracking-id":"x"}},"spec":{"selector":{"app":"shopp"}}}`,
			"selector app shop → shopp, annotation argocd.argoproj.io/tracking-id added"},
	} {
		a, _ := NormalizeJSON(c.resource, []byte(c.a))
		b, _ := NormalizeJSON(c.resource, []byte(c.b))
		if got := summarize(c.resource, store.OpUpdated, diffTrees(a, b)); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// cached is a ConfigMap or Secret as the cache keeps it: its values
// dropped, a hash of each in the annotation. hashes is the JSON of key → hash.
func cached(hashes string) string {
	var m map[string]string
	json.Unmarshal([]byte(hashes), &m)
	data := map[string]string{}
	for k := range m {
		data[k] = ""
	}
	b, _ := json.Marshal(map[string]any{
		"metadata": map[string]any{"annotations": map[string]string{keyHashesAnnotation: hashes}},
		"data":     data,
	})
	return string(b)
}

func TestValuesWithoutHashesAreDropped(t *testing.T) {
	cm, _ := NormalizeJSON("configmaps", []byte(`{"data":{"password":"hunter2"},"stringData":{"x":"y"}}`))
	b, _ := json.Marshal(cm)
	if string(b) != `{"data":{"password":""}}` {
		t.Errorf("a value with no hash shouldn't stay: %s", b)
	}
}

func TestADeletionTimeMovingIsntAChange(t *testing.T) {
	a, _ := NormalizeJSON("pods", []byte(`{"metadata":{"deletionTimestamp":"2026-12-05T18:04:06Z","deletionGracePeriodSeconds":30}}`))
	b, _ := NormalizeJSON("pods", []byte(`{"metadata":{"deletionTimestamp":"2026-12-05T18:03:37Z","deletionGracePeriodSeconds":0}}`))
	if f := dropDeletionMoves(diffTrees(a, b)); len(f) != 0 {
		t.Errorf("got %v", paths(f))
	}
	c, _ := NormalizeJSON("pods", []byte(`{"metadata":{}}`))
	if f := dropDeletionMoves(diffTrees(c, a)); len(f) != 2 {
		t.Errorf("deletion starting is a change: %v", paths(f))
	}
}
