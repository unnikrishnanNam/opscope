// Package changes works out what changed between two versions of an object,
// who changed it and what kind of change it was: the normalization, diff,
// actors and risk tags the ledger records. Everything here is a pure
// function of the objects it's given.
package changes

import (
	"bytes"
	"encoding/json"
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
)

// Annotations Opscope's cache adds to its own copies (see the collector's
// transform). They're never on the cluster's objects.
const (
	contentHashAnnotation  = "opscope/content-hash"
	certNotAfterAnnotation = "opscope/cert-not-after"
	// keyHashesAnnotation holds a ConfigMap's or Secret's per-key hashes on
	// the cached copy, as a JSON object of key → hash. Normalize moves them
	// into data, so a diff says which keys changed.
	keyHashesAnnotation = "opscope/key-hashes"
)

// A noiseRule is a field dropped before diffing: one that changes without
// anyone setting it, or that's recorded some other way.
type noiseRule struct {
	Resource string   // the URL name, e.g. "pods"; "" for every kind
	Path     []string // map keys from the top of the object
	Why      string
}

// noise is the table of noise rules. Adding a rule is adding an entry.
// Everything under status is dropped: status is what the Signal engine
// reads. kubectl.kubernetes.io/restartedAt is kept: it's how
// `kubectl rollout restart` shows up.
var noise = []noiseRule{
	{"", []string{"apiVersion"}, "the kind is recorded with the object's reference"},
	{"", []string{"kind"}, "the kind is recorded with the object's reference"},
	{"", []string{"status"}, "what the cluster reports, not what anyone set"},
	{"", []string{"metadata", "resourceVersion"}, "changes with every write"},
	{"", []string{"metadata", "generation"}, "changes with every spec write"},
	{"", []string{"metadata", "managedFields"}, "the actor is recorded separately"},
	{"", []string{"metadata", "selfLink"}, "deprecated, derived from the name"},
	{"", []string{"metadata", "annotations", "kubectl.kubernetes.io/last-applied-configuration"}, "a copy of the object; the cache drops it too"},
	{"", []string{"metadata", "annotations", contentHashAnnotation}, "Opscope's own; the keys' hashes are in data"},
	{"", []string{"metadata", "annotations", certNotAfterAnnotation}, "Opscope's own"},
	{"", []string{"metadata", "annotations", keyHashesAnnotation}, "Opscope's own; moved into data"},

	{"deployments", []string{"metadata", "annotations", "deployment.kubernetes.io/revision"}, "the Deployment controller's counter"},
	{"daemonsets", []string{"metadata", "annotations", "deprecated.daemonset.template.generation"}, "the DaemonSet controller's counter"},
	{"replicasets", []string{"spec", "replicas"}, "the Deployment controller's rollout steps"},
	{"replicasets", []string{"metadata", "annotations", "deployment.kubernetes.io/revision"}, "the Deployment controller's counter"},
	{"replicasets", []string{"metadata", "annotations", "deployment.kubernetes.io/revision-history"}, "the Deployment controller's counter"},
	{"replicasets", []string{"metadata", "annotations", "deployment.kubernetes.io/desired-replicas"}, "the Deployment controller's rollout steps"},
	{"replicasets", []string{"metadata", "annotations", "deployment.kubernetes.io/max-replicas"}, "the Deployment controller's rollout steps"},
	{"pods", []string{"metadata", "annotations", "cni.projectcalico.org/containerID"}, "set by Calico when the pod's network is set up"},
	{"pods", []string{"metadata", "annotations", "cni.projectcalico.org/podIP"}, "set by Calico when the pod's network is set up"},
	{"pods", []string{"metadata", "annotations", "cni.projectcalico.org/podIPs"}, "set by Calico when the pod's network is set up"},
	{"pods", []string{"metadata", "annotations", "k8s.v1.cni.cncf.io/network-status"}, "set by Multus when the pod's network is set up"},
	{"pods", []string{"metadata", "annotations", "kubernetes.io/config.seen"}, "when the kubelet last read a static pod's file"},
}

// Normalize turns an object as the cache keeps it into the JSON tree the
// ledger diffs and stores: trimmed by the noise rules, with a ConfigMap's
// or Secret's per-key hashes in place of its values. Numbers are
// json.Number, so a tree read back from the store compares equal to a
// fresh one.
func Normalize(resource string, obj runtime.Object) (map[string]any, error) {
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("normalizing %s: %w", resource, err)
	}
	return NormalizeJSON(resource, raw)
}

// NormalizeJSON is Normalize for an object that's already JSON.
func NormalizeJSON(resource string, raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree map[string]any
	if err := dec.Decode(&tree); err != nil {
		return nil, fmt.Errorf("normalizing %s: %w", resource, err)
	}
	if resource == "configmaps" || resource == "secrets" {
		foldKeyHashes(tree)
	}
	for _, r := range noise {
		if r.Resource == "" || r.Resource == resource {
			drop(tree, r.Path)
		}
	}
	prune(tree)
	return tree, nil
}

// foldKeyHashes puts each key's hash where its value was, so changing a
// value changes the tree, and drops data whose keys have no hash: a value
// or an emptied one never stays in the tree. stringData is write-only and
// never comes back from the API; it's dropped too.
func foldKeyHashes(tree map[string]any) {
	hashes := map[string]string{}
	if md, ok := tree["metadata"].(map[string]any); ok {
		if a, ok := md["annotations"].(map[string]any); ok {
			if s, ok := a[keyHashesAnnotation].(string); ok {
				_ = json.Unmarshal([]byte(s), &hashes)
			}
		}
	}
	for _, field := range []string{"data", "binaryData"} {
		m, ok := tree[field].(map[string]any)
		if !ok {
			continue
		}
		for key := range m {
			if h, ok := hashes[key]; ok {
				m[key] = h
			} else {
				m[key] = ""
			}
		}
	}
	delete(tree, "stringData")
}

// drop deletes the field at path, if it's there.
func drop(tree map[string]any, path []string) {
	m := tree
	for i, key := range path {
		if i == len(path)-1 {
			delete(m, key)
			return
		}
		next, ok := m[key].(map[string]any)
		if !ok {
			return
		}
		m = next
	}
}

// prune removes maps left empty by the rules (an object whose only
// annotation was dropped has no annotations), so an annotation appearing
// with a dropped one isn't a change.
func prune(m map[string]any) {
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			prune(sub)
			if len(sub) == 0 {
				delete(m, k)
			}
		}
	}
}
