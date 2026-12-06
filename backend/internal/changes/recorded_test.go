package changes_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"

	"opscope/internal/changes"
	"opscope/internal/collector"
	"opscope/internal/store"
)

// load reads a recorded object (testdata/record.sh) as the cache keeps it.
func load(t *testing.T, path string) runtime.Object {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	obj, _, err := scheme.Codecs.UniversalDeserializer().Decode(raw, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collector.Trim(obj); err != nil {
		t.Fatal(err)
	}
	return obj
}

func describe(t *testing.T, name, resource string) (changes.Description, bool) {
	t.Helper()
	d, ok, err := changes.Describe(resource, load(t, "testdata/"+name+"/before.json"), load(t, "testdata/"+name+"/after.json"))
	if err != nil {
		t.Fatal(err)
	}
	return d, ok
}

// Each case is one real change, recorded on a kind cluster by
// testdata/record.sh, made the way people and tools make it.
func TestRecordedChanges(t *testing.T) {
	cases := []struct {
		name, resource string
		class          string
		managers       []string
		source         *store.Source
		risk           []string
		summary        string
		paths          []string
	}{
		{"kubectl-edit", "deployments", changes.ClassPerson, []string{"kubectl-edit"}, nil,
			[]string{"resources"}, "memory limit 256Mi → 128Mi",
			[]string{"spec.template.spec.containers[web].resources.limits.memory"}},
		// The manifest applied still had 256Mi, so the apply also undid the
		// edit before it.
		{"kubectl-apply", "deployments", changes.ClassPerson, []string{"kubectl-client-side-apply"}, nil,
			[]string{"resources", "env"}, "memory limit 128Mi → 256Mi, env LOG_LEVEL changed",
			[]string{"spec.template.spec.containers[web].env[LOG_LEVEL].value", "spec.template.spec.containers[web].resources.limits.memory"}},
		{"kubectl-set-image", "deployments", changes.ClassPerson, []string{"kubectl-set"}, nil,
			[]string{"image"}, "image nginx:1.27.0 → nginx:1.27.1",
			[]string{"spec.template.spec.containers[web].image"}},
		{"kubectl-scale", "deployments", changes.ClassPerson, []string{"kubectl"}, nil,
			[]string{"replicas"}, "replicas 2 → 3", []string{"spec.replicas"}},
		{"kubectl-rollout-restart", "deployments", changes.ClassPerson, []string{"kubectl-rollout"}, nil,
			[]string{"restart"}, "restarted",
			[]string{"spec.template.metadata.annotations[kubectl.kubernetes.io/restartedAt]"}},
		{"hpa-scaling", "deployments", changes.ClassController, []string{"kube-controller-manager"}, nil,
			[]string{"replicas"}, "replicas 3 → 4", []string{"spec.replicas"}},
		{"helm-upgrade", "deployments", changes.ClassAutomation, []string{"helm"}, &store.Source{Tool: "helm", Name: "cart"},
			[]string{"image", "resources"}, "image nginx:1.27.0 → nginx:1.27.1, cpu limit 200m → 500m",
			[]string{"spec.template.spec.containers[cart].image", "spec.template.spec.containers[cart].resources.limits.cpu"}},
		{"argocd-sync", "deployments", changes.ClassAutomation, []string{"argocd-controller"}, &store.Source{Tool: "argocd", Name: "shop"},
			[]string{"image"}, "image nginx:1.27.0 → nginx:1.27.1",
			[]string{"spec.template.spec.containers[shop].image"}},
		{"configmap-keys", "configmaps", changes.ClassPerson, []string{"kubectl-patch"}, nil,
			[]string{"config"}, "key LOG_FORMAT changed, FEATURE_Y added, FEATURE_X removed",
			[]string{"data.FEATURE_X", "data.FEATURE_Y", "data.LOG_FORMAT"}},
		{"secret-key-added", "secrets", changes.ClassPerson, []string{"kubectl-patch"}, nil,
			[]string{"config"}, "key api-token added", []string{"data.api-token"}},
		// kubectl cordon sets unschedulable; the node controller adds the
		// taint in the same second.
		{"node-cordon", "nodes", changes.ClassPerson, []string{"kube-controller-manager", "kubectl"}, nil,
			[]string{"scheduling"}, "taints added, cordoned", []string{"spec.taints", "spec.unschedulable"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, ok := describe(t, c.name, c.resource)
			if !ok {
				t.Fatal("not recorded as a change")
			}
			if d.Op != store.OpUpdated {
				t.Errorf("op %q", d.Op)
			}
			if d.Actor.Class != c.class || !slices.Equal(d.Actor.Managers, c.managers) {
				t.Errorf("actor %s %v, want %s %v", d.Actor.Class, d.Actor.Managers, c.class, c.managers)
			}
			if !equalSource(d.Actor.Source, c.source) {
				t.Errorf("source %+v, want %+v", d.Actor.Source, c.source)
			}
			if len(d.Actor.Evidence) == 0 {
				t.Error("no evidence for the actor")
			}
			if !slices.Equal(d.Risk, c.risk) {
				t.Errorf("risk %v, want %v", d.Risk, c.risk)
			}
			if d.Summary != c.summary {
				t.Errorf("summary %q, want %q", d.Summary, c.summary)
			}
			var paths []string
			for _, f := range d.Diff {
				paths = append(paths, f.Path)
			}
			if !slices.Equal(paths, c.paths) {
				t.Errorf("paths %v, want %v", paths, c.paths)
			}
		})
	}
}

func equalSource(a, b *store.Source) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Updates the ledger doesn't record: only status moved while a rollout
// finished, and the same env in a different order. (Reordering env still
// changes the pod template's hash, so Kubernetes rolls the pods; the new
// ReplicaSet and pods are recorded as theirs.)
func TestRecordedNonChanges(t *testing.T) {
	for _, name := range []string{"status-only", "env-reordered"} {
		if d, ok := describe(t, name, "deployments"); ok {
			t.Errorf("%s: recorded as %q: %+v", name, d.Summary, d.Diff)
		}
	}
}

func TestCreationAndDeletion(t *testing.T) {
	pod := load(t, "testdata/pod-created.json")
	d, ok, err := changes.Describe("pods", nil, pod)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if d.Op != store.OpCreated || d.Summary != "created" || !slices.Equal(d.Risk, []string{"lifecycle"}) || d.Diff != nil {
		t.Errorf("creation: %+v", d)
	}
	if d.Actor.Class != changes.ClassController || !slices.Equal(d.Actor.Managers, []string{"kube-controller-manager"}) {
		t.Errorf("the ReplicaSet controller made the pod: %+v", d.Actor)
	}
	if _, ok := d.Object["status"]; ok || d.Object["spec"] == nil {
		t.Error("the version should be the normalized object, without status")
	}

	deployment := load(t, "testdata/helm-upgrade/after.json")
	d, ok, err = changes.Describe("deployments", deployment, nil)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if d.Op != store.OpDeleted || d.Summary != "deleted" || !slices.Equal(d.Risk, []string{"lifecycle"}) {
		t.Errorf("deletion: %+v", d)
	}
	if d.Actor.Class != changes.ClassUnknown || len(d.Actor.Managers) != 0 {
		t.Errorf("managedFields don't say who deletes: %+v", d.Actor)
	}
	if d.Actor.Source == nil || d.Actor.Source.Name != "cart" {
		t.Errorf("the source is still known from the last version: %+v", d.Actor.Source)
	}
}

// No ConfigMap or Secret value, nor its hash, is in what Describe gives the
// ledger to store, except the keyed hashes in the version's data.
func TestNoValuesInDescriptions(t *testing.T) {
	values := []string{"not-a-real-password", "not-a-real-token", "db.internal", "json", "text", "on", "off"}
	for _, c := range []struct{ name, resource string }{{"secret-key-added", "secrets"}, {"configmap-keys", "configmaps"}} {
		d, _ := describe(t, c.name, c.resource)
		for _, f := range d.Diff {
			if f.Old != nil || f.New != nil {
				t.Errorf("%s: %s has a value: %s → %s", c.name, f.Path, f.Old, f.New)
			}
		}
		b, _ := json.Marshal(d)
		for _, v := range values {
			for _, form := range []string{`"` + v + `"`, base64.StdEncoding.EncodeToString([]byte(v))} {
				if strings.Contains(string(b), form) {
					t.Errorf("%s: %s is in the description", c.name, form)
				}
			}
		}
	}
}
