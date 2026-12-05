package changes

import (
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/store"
)

// Where a change came from, read from the metadata the tools put on what
// they manage. Argo CD and Flux come first: when either deploys a Helm
// chart, the object carries Helm's annotations too, but the Application or
// Kustomization is where it's changed.
const (
	argoTrackingAnnotation = "argocd.argoproj.io/tracking-id" // "app:group/Kind:namespace/name"
	argoInstanceLabel      = "argocd.argoproj.io/instance"
	instanceLabel          = "app.kubernetes.io/instance" // Argo CD's default tracking label
	fluxKustomizationLabel = "kustomize.toolkit.fluxcd.io/name"
	fluxHelmReleaseLabel   = "helm.toolkit.fluxcd.io/name"
	helmReleaseAnnotation  = "meta.helm.sh/release-name"
)

// sourceOf reads the release or application an object belongs to, with
// the evidence for it. app.kubernetes.io/instance is only Argo CD's when an
// Argo CD manager has written the object: Helm charts set it too.
func sourceOf(obj runtime.Object) (*store.Source, string) {
	m, err := meta.Accessor(obj)
	if err != nil {
		return nil, ""
	}
	labels, annotations := m.GetLabels(), m.GetAnnotations()
	if v := annotations[argoTrackingAnnotation]; v != "" {
		app, _, _ := strings.Cut(v, ":")
		return &store.Source{Tool: "argocd", Name: app}, argoTrackingAnnotation + ": " + v
	}
	if v := labels[argoInstanceLabel]; v != "" {
		return &store.Source{Tool: "argocd", Name: v}, argoInstanceLabel + ": " + v
	}
	if v := labels[instanceLabel]; v != "" && writtenByArgo(m.GetManagedFields()) {
		return &store.Source{Tool: "argocd", Name: v}, instanceLabel + ": " + v + ", written by Argo CD"
	}
	if v := labels[fluxKustomizationLabel]; v != "" {
		return &store.Source{Tool: "flux", Name: v}, fluxKustomizationLabel + ": " + v
	}
	if v := labels[fluxHelmReleaseLabel]; v != "" {
		return &store.Source{Tool: "flux", Name: v}, fluxHelmReleaseLabel + ": " + v
	}
	if v := annotations[helmReleaseAnnotation]; v != "" {
		return &store.Source{Tool: "helm", Name: v}, helmReleaseAnnotation + ": " + v
	}
	return nil, ""
}

func writtenByArgo(entries []metav1.ManagedFieldsEntry) bool {
	for _, e := range entries {
		if strings.HasPrefix(e.Manager, "argocd-") {
			return true
		}
	}
	return false
}
