package changes

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/store"
)

// Actor classes.
const (
	ClassPerson     = "person"     // someone ran a command: kubectl, k9s
	ClassAutomation = "automation" // a deployment tool: Helm, Argo CD, Flux, Terraform
	ClassController = "controller" // the cluster's own controllers and operators
	ClassUnknown    = "unknown"    // a manager the table doesn't know; its name is still shown
)

// A managerRule maps field managers to a class. Name matches a manager
// exactly; a trailing "*" matches any manager it starts with, a leading
// "*" any it ends with. The first rule that matches wins, so exact names
// come before patterns. A rule pack (v1.13) can add rows.
type managerRule struct {
	Name  string
	Class string
}

var managers = []managerRule{
	{"kubectl", ClassPerson},
	{"kubectl-*", ClassPerson}, // kubectl-client-side-apply, -edit, -patch, -rollout, -scale, -set, -label, -create, …
	{"k9s", ClassPerson},
	{"helm", ClassAutomation},
	{"argocd-controller", ClassAutomation},
	{"argocd-application-controller", ClassAutomation},
	{"kustomize-controller", ClassAutomation}, // Flux
	{"helm-controller", ClassAutomation},      // Flux
	{"terraform-provider-kubernetes", ClassAutomation},
	{"Terraform", ClassAutomation},
	{"pulumi-kubernetes*", ClassAutomation},
	{"kube-controller-manager", ClassController},
	{"kube-scheduler", ClassController},
	{"kubelet", ClassController},
	{"operator", ClassController}, // Calico's Tigera operator, among others
	{"*-controller", ClassController},
	{"*-operator", ClassController},
}

// ManagerClass is the class of one field manager.
func ManagerClass(manager string) string {
	for _, r := range managers {
		switch {
		case strings.HasSuffix(r.Name, "*"):
			if strings.HasPrefix(manager, strings.TrimSuffix(r.Name, "*")) {
				return r.Class
			}
		case strings.HasPrefix(r.Name, "*"):
			if strings.HasSuffix(manager, strings.TrimPrefix(r.Name, "*")) {
				return r.Class
			}
		case r.Name == manager:
			return r.Class
		}
	}
	return ClassUnknown
}

// classRank orders classes when a change has several managers: a person's
// command or a deployment tool is why the change happened; a controller
// writing in the same second is more likely following it.
var classRank = map[string]int{ClassPerson: 0, ClassAutomation: 1, ClassUnknown: 2, ClassController: 3}

// managedKey names a managedFields entry: a manager can have one entry per
// operation and subresource.
type managedKey struct{ manager, operation, subresource string }

func entries(obj runtime.Object) map[managedKey]metav1.ManagedFieldsEntry {
	m, err := meta.Accessor(obj)
	if err != nil {
		return nil
	}
	out := map[managedKey]metav1.ManagedFieldsEntry{}
	for _, e := range m.GetManagedFields() {
		if e.Subresource == "status" {
			continue // status isn't recorded, so neither is who wrote it
		}
		out[managedKey{e.Manager, string(e.Operation), e.Subresource}] = e
	}
	return out
}

func entryTime(e metav1.ManagedFieldsEntry) time.Time {
	if e.Time == nil {
		return time.Time{}
	}
	return e.Time.Time
}

// actorOf works out who made a change from the objects' managedFields:
// the entries that are new or whose time moved. For a created object
// that's every entry. A deletion isn't in managedFields at all, so its
// actor is unknown. When nothing moved (two writes in the same second,
// which is managedFields' resolution), the newest entries stand in, and the
// evidence says so.
func actorOf(oldObj, newObj runtime.Object, replicasOnly bool) store.Actor {
	src := oldObj
	if newObj != nil {
		src = newObj
	}
	source, sourceEvidence := sourceOf(src)
	actor := store.Actor{Class: ClassUnknown, Source: source}
	if newObj == nil {
		actor.Evidence = append(actor.Evidence, "a deletion isn't recorded in managedFields")
		if sourceEvidence != "" {
			actor.Evidence = append(actor.Evidence, sourceEvidence)
		}
		return actor
	}

	now := entries(newObj)
	var before map[managedKey]metav1.ManagedFieldsEntry
	if oldObj != nil {
		before = entries(oldObj)
	}
	var moved []metav1.ManagedFieldsEntry
	for k, e := range now {
		if prev, ok := before[k]; !ok || !entryTime(prev).Equal(entryTime(e)) {
			moved = append(moved, e)
		}
	}
	fallback := false
	scaled := false
	if len(moved) == 0 && replicasOnly {
		moved = scaleEntries(now)
		scaled = len(moved) > 0
	}
	if len(moved) == 0 && len(now) > 0 {
		fallback = true
		var newest time.Time
		for _, e := range now {
			if t := entryTime(e); t.After(newest) {
				newest = t
			}
		}
		for _, e := range now {
			if entryTime(e).Equal(newest) {
				moved = append(moved, e)
			}
		}
	}
	slices.SortFunc(moved, func(a, b metav1.ManagedFieldsEntry) int {
		return strings.Compare(a.Manager+a.Subresource+string(a.Operation), b.Manager+b.Subresource+string(b.Operation))
	})

	best := ""
	for _, e := range moved {
		if !slices.Contains(actor.Managers, e.Manager) {
			actor.Managers = append(actor.Managers, e.Manager)
		}
		if c := ManagerClass(e.Manager); best == "" || classRank[c] < classRank[best] {
			best = c
		}
		actor.Evidence = append(actor.Evidence, entryEvidence(e))
	}
	if best != "" {
		actor.Class = best
	}
	if fallback {
		actor.Evidence = append(actor.Evidence, "no managedFields entry moved; the newest stands in")
	}
	if scaled {
		actor.Evidence = append(actor.Evidence, scaleEvidence)
	}
	if sourceEvidence != "" {
		actor.Evidence = append(actor.Evidence, sourceEvidence)
	}
	return actor
}

func entryEvidence(e metav1.ManagedFieldsEntry) string {
	s := fmt.Sprintf("managedFields: %s %s", e.Manager, e.Operation)
	if e.Subresource != "" {
		s += " on " + e.Subresource
	}
	if t := entryTime(e); !t.IsZero() {
		s += " at " + t.UTC().Format(time.RFC3339)
	}
	return s
}

// actorSince works out who changed an object while Opscope wasn't
// watching, from the object as it is now: the managers that wrote since
// the gap began (managedFields times are to the second). With none, the
// newest stand in, as in actorOf.
func actorSince(obj runtime.Object, from time.Time, replicasOnly bool) store.Actor {
	source, sourceEvidence := sourceOf(obj)
	actor := store.Actor{Class: ClassUnknown, Source: source}
	from = from.Truncate(time.Second)
	var moved, all []metav1.ManagedFieldsEntry
	var newest time.Time
	for _, e := range entries(obj) {
		all = append(all, e)
		if t := entryTime(e); !t.Before(from) {
			moved = append(moved, e)
		}
		if t := entryTime(e); t.After(newest) {
			newest = t
		}
	}
	scaled := false
	if len(moved) == 0 && replicasOnly {
		moved = scaleEntries(entries(obj))
		scaled = len(moved) > 0
	}
	if len(moved) == 0 {
		for _, e := range all {
			if entryTime(e).Equal(newest) {
				moved = append(moved, e)
			}
		}
		if len(moved) > 0 {
			actor.Evidence = append(actor.Evidence, "no managedFields entry is newer than the gap; the newest stands in")
		}
	}
	slices.SortFunc(moved, func(a, b metav1.ManagedFieldsEntry) int {
		return strings.Compare(a.Manager+a.Subresource+string(a.Operation), b.Manager+b.Subresource+string(b.Operation))
	})
	best := ""
	for _, e := range moved {
		if !slices.Contains(actor.Managers, e.Manager) {
			actor.Managers = append(actor.Managers, e.Manager)
		}
		if c := ManagerClass(e.Manager); best == "" || classRank[c] < classRank[best] {
			best = c
		}
		actor.Evidence = append(actor.Evidence, entryEvidence(e))
	}
	if best != "" {
		actor.Class = best
	}
	if scaled {
		actor.Evidence = append(actor.Evidence, scaleEvidence)
	}
	if sourceEvidence != "" {
		actor.Evidence = append(actor.Evidence, sourceEvidence)
	}
	return actor
}

const scaleEvidence = "only replicas changed: whoever wrote through the scale subresource, whose managedFields entries carry no time"

// scaleEntries are the entries written through the scale subresource
// (kubectl scale, the HPA). Their time is never set, so when only replicas
// changed and no other entry moved, they're who did it.
func scaleEntries(all map[managedKey]metav1.ManagedFieldsEntry) []metav1.ManagedFieldsEntry {
	var out []metav1.ManagedFieldsEntry
	for k, e := range all {
		if k.subresource == "scale" {
			out = append(out, e)
		}
	}
	return out
}

// replicasOnly reports whether a change touched nothing but spec.replicas.
func replicasOnly(fields []field) bool {
	for _, f := range fields {
		if g := generic(f.path); len(g) != 2 || g[0] != "spec" || g[1] != "replicas" {
			return false
		}
	}
	return len(fields) > 0
}
