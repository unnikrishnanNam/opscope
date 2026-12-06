package changes

import (
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"opscope/internal/store"
)

func TestManagerClass(t *testing.T) {
	for manager, want := range map[string]string{
		"kubectl":                       ClassPerson,
		"kubectl-client-side-apply":     ClassPerson,
		"kubectl-edit":                  ClassPerson,
		"k9s":                           ClassPerson,
		"helm":                          ClassAutomation,
		"argocd-controller":             ClassAutomation,
		"argocd-application-controller": ClassAutomation, // before *-controller
		"kustomize-controller":          ClassAutomation,
		"helm-controller":               ClassAutomation,
		"pulumi-kubernetes-a1b2c3":      ClassAutomation,
		"kube-controller-manager":       ClassController,
		"kube-scheduler":                ClassController,
		"cert-manager-controller":       ClassController,
		"prometheus-operator":           ClassController,
		"operator":                      ClassController, // Calico's
		"Mozilla":                       ClassUnknown,
		"my-script":                     ClassUnknown,
	} {
		if got := ManagerClass(manager); got != want {
			t.Errorf("%s: %s, want %s", manager, got, want)
		}
	}
}

func deployment(entries ...metav1.ManagedFieldsEntry) *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", ManagedFields: entries}}
}

func managed(manager, subresource string, at time.Time) metav1.ManagedFieldsEntry {
	t := metav1.NewTime(at)
	return metav1.ManagedFieldsEntry{Manager: manager, Operation: metav1.ManagedFieldsOperationUpdate, Subresource: subresource, Time: &t}
}

func TestActorFromMovedEntries(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	old := deployment(managed("helm", "", t0), managed("kube-controller-manager", "status", t0))
	// The controller's status write moved too; status isn't recorded, so
	// neither is its writer.
	new := deployment(managed("helm", "", t0), managed("kubectl-edit", "", t1), managed("kube-controller-manager", "status", t1))
	a := actorOf(old, new, false)
	if a.Class != ClassPerson || !slices.Equal(a.Managers, []string{"kubectl-edit"}) {
		t.Errorf("got %+v", a)
	}

	// A person and a controller in the same change: the person is why.
	new = deployment(managed("helm", "", t0), managed("kubectl", "", t1), managed("kube-controller-manager", "", t1))
	if a := actorOf(old, new, false); a.Class != ClassPerson || len(a.Managers) != 2 {
		t.Errorf("got %+v", a)
	}
}

func TestActorWhenNothingMoved(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	// Two writes in one second: the time doesn't move. The newest entry
	// stands in, and the evidence says so.
	old := deployment(managed("helm", "", t0), managed("kubectl-set", "", t0.Add(time.Second)))
	a := actorOf(old, old.DeepCopy(), false)
	if a.Class != ClassPerson || !slices.Equal(a.Managers, []string{"kubectl-set"}) {
		t.Errorf("got %+v", a)
	}
	if !slices.ContainsFunc(a.Evidence, func(e string) bool { return e == "no managedFields entry moved; the newest stands in" }) {
		t.Errorf("evidence %v", a.Evidence)
	}
}

func TestSource(t *testing.T) {
	for _, c := range []struct {
		labels, annotations map[string]string
		managers            []string
		want                *store.Source
	}{
		{nil, map[string]string{"meta.helm.sh/release-name": "shop"}, nil, &store.Source{Tool: "helm", Name: "shop"}},
		// A Helm chart Flux installed: Flux is where it's changed.
		{map[string]string{"helm.toolkit.fluxcd.io/name": "shop-release"}, map[string]string{"meta.helm.sh/release-name": "shop"}, nil,
			&store.Source{Tool: "flux", Name: "shop-release"}},
		{map[string]string{"kustomize.toolkit.fluxcd.io/name": "apps"}, nil, nil, &store.Source{Tool: "flux", Name: "apps"}},
		{nil, map[string]string{"argocd.argoproj.io/tracking-id": "shop:apps/Deployment:shop/web"}, nil, &store.Source{Tool: "argocd", Name: "shop"}},
		// Helm charts set app.kubernetes.io/instance too: it's Argo CD's
		// only when Argo CD wrote the object.
		{map[string]string{"app.kubernetes.io/instance": "shop"}, nil, []string{"helm"}, nil},
		{map[string]string{"app.kubernetes.io/instance": "shop"}, nil, []string{"argocd-controller"}, &store.Source{Tool: "argocd", Name: "shop"}},
	} {
		d := deployment()
		d.Labels, d.Annotations = c.labels, c.annotations
		for _, m := range c.managers {
			d.ManagedFields = append(d.ManagedFields, metav1.ManagedFieldsEntry{Manager: m})
		}
		got, _ := sourceOf(d)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%v %v %v: got %+v, want %+v", c.labels, c.annotations, c.managers, got, c.want)
		}
	}
}

func TestScaleThroughTheSubresource(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	// kubectl scale and the HPA write through the scale subresource, whose
	// entries have no time: a second scale moves nothing.
	scale := metav1.ManagedFieldsEntry{Manager: "kubectl", Operation: metav1.ManagedFieldsOperationUpdate, Subresource: "scale"}
	old := deployment(managed("kubectl-rollout", "", t0), scale)
	new := old.DeepCopy()
	if a := actorOf(old, new, true); !slices.Equal(a.Managers, []string{"kubectl"}) || a.Class != ClassPerson {
		t.Errorf("live: %+v", a)
	}
	if a := actorSince(new, t0.Add(time.Hour), true); !slices.Equal(a.Managers, []string{"kubectl"}) {
		t.Errorf("after a gap: %+v", a)
	}
	// Anything else changed: the scale entry doesn't stand in.
	if a := actorOf(old, new, false); !slices.Equal(a.Managers, []string{"kubectl-rollout"}) {
		t.Errorf("not only replicas: %+v", a)
	}
}
