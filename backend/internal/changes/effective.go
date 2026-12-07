package changes

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"

	"opscope/internal/bus"
	"opscope/internal/collector"
	"opscope/internal/store"
)

// containerStart is what a container started with: its image, the digest
// the image resolved to, and a fingerprint of each ConfigMap and Secret it
// reads ("configmap/web-config" → its content hash; "" when Opscope can't
// read it, as with Secrets without the Secret role). Kept in memory only.
type containerStart struct {
	image   string
	imageID string
	config  map[string]string
}

// startKey names a container across its workload's pods: a rollout's new
// pods are compared with the old ones' last start, so a ConfigMap edited at
// 10:00 shows up when the first container starts with it at 14:00.
func (c *ledgerCluster) startKey(pod *corev1.Pod, container string) (key string, workload *entry) {
	if e := c.index[string(pod.UID)]; e != nil {
		if ref := c.ownerRef(e); ref != nil {
			return ref.UID + "/" + container, c.index[ref.UID]
		}
	}
	return string(pod.UID) + "/" + container, nil
}

// effective records, for each container that started in this update, what
// it started with, when that differs from the last start of the same
// container in the same workload. A crash loop restarts with the same image
// and config, and writes nothing. When a workload's pods report a new
// digest for the same image reference, the workload gets an image change:
// the registry moved the tag; nobody changed the object.
func (l *Ledger) effective(c *ledgerCluster, v bus.ObjectChanged) {
	pod, ok := v.New.(*corev1.Pod)
	if !ok {
		return
	}
	old, _ := v.Old.(*corev1.Pod)
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.State.Running == nil || startedAt(old, cs.Name).Equal(cs.State.Running.StartedAt.Time) {
			continue
		}
		cur := l.startOf(c, pod, cs)
		key, workload := c.startKey(pod, cs.Name)
		prev, had := c.started[key]
		c.started[key] = cur
		if workload != nil {
			l.digest(c, workload, pod, cs.Name, cur, v.Seen)
		}
		if !had {
			continue // nothing to compare with
		}
		l.recordStart(c, pod, cs, prev, cur, v)
	}
}

func (l *Ledger) recordStart(c *ledgerCluster, pod *corev1.Pod, cs corev1.ContainerStatus, prev, cur containerStart, v bus.ObjectChanged) {
	var fields []store.Field
	var risk, what []string
	if prev.imageID != cur.imageID {
		f := store.Field{Path: "containers[" + cs.Name + "].imageID", Op: OpChange, Old: rawJSON(prev.imageID), New: rawJSON(cur.imageID)}
		if prev.imageID == "" {
			f.Op, f.Old = OpAdd, nil
		}
		fields = append(fields, f)
		risk = append(risk, TagImage)
		what = append(what, "image "+shortDigest(cur.imageID))
	}
	var changed []string
	for _, ref := range slices.Sorted(maps.Keys(union(prev.config, cur.config))) {
		before, inPrev := prev.config[ref]
		after, inCur := cur.config[ref]
		op := OpChange
		switch {
		case !inPrev:
			op = OpAdd
		case !inCur:
			op = OpRemove
		case before == after:
			continue
		}
		// Which ConfigMaps and Secrets changed, never their hashes.
		fields = append(fields, store.Field{Path: "containers[" + cs.Name + "].config[" + ref + "]", Op: op})
		changed = append(changed, ref)
	}
	if len(changed) > 0 {
		risk = append(risk, TagConfig)
		what = append(what, "changed "+strings.Join(changed, ", "))
	}
	if len(fields) == 0 {
		return
	}
	e := c.index[string(pod.UID)]
	ref := refOf("pods", pod)
	var owner *store.Ref
	version, ownerUID := 0, ""
	if e != nil {
		owner, version, ownerUID = c.ownerRef(e), e.version, e.owner
	}
	at := cs.State.Running.StartedAt.Time
	change := &store.Change{
		ID:              changeID(c.id, ref.UID, cs.Name+"@"+at.UTC().Format(time.RFC3339), store.OpEffective),
		Cluster:         c.id,
		Resource:        ref,
		Owner:           owner,
		Op:              store.OpEffective,
		Version:         version,
		ResourceVersion: v.ResourceVersion,
		Seen:            v.Seen,
		Actor: store.Actor{Class: ClassController, Managers: []string{"kubelet"},
			Evidence: []string{fmt.Sprintf("containerStatuses[%s].state.running.startedAt %s", cs.Name, at.UTC().Format(time.RFC3339))}},
		Risk:    orderTags(risk),
		Summary: cs.Name + " started with " + strings.Join(what, " and "),
		Diff:    fields,
	}
	c.pending = append(c.pending, pending{change: change, at: v.Seen, owner: ownerUID})
}

// digest notices an image reference that resolves to a new digest in a
// workload's pods, once per workload, container and digest.
func (l *Ledger) digest(c *ledgerCluster, workload *entry, pod *corev1.Pod, container string, cur containerStart, seen time.Time) {
	if cur.image == "" || cur.imageID == "" || workload.deleted {
		return
	}
	key := workload.ref.UID + "/" + container + "/" + cur.image
	prev, had := c.digests[key]
	c.digests[key] = cur.imageID
	if !had || prev == cur.imageID {
		return
	}
	change := &store.Change{
		ID:              changeID(c.id, workload.ref.UID, cur.image+"@"+cur.imageID, "digest"),
		Cluster:         c.id,
		Resource:        workload.ref,
		Op:              store.OpUpdated,
		Version:         workload.version,
		ResourceVersion: workload.rv,
		Seen:            seen,
		Actor: store.Actor{Class: ClassUnknown, Evidence: []string{
			fmt.Sprintf("pod %s container %s reported imageID %s for %s", pod.Name, container, cur.imageID, cur.image),
			"the object didn't change; the image reference resolves to a new digest"}},
		Risk:    []string{TagImage},
		Summary: fmt.Sprintf("%s now resolves to %s (was %s)", shortImage(cur.image), shortDigest(cur.imageID), shortDigest(prev)),
		Diff: []store.Field{{Path: "containers[" + container + "].imageID", Op: OpChange,
			Old: rawJSON(prev), New: rawJSON(cur.imageID)}},
	}
	c.pending = append(c.pending, pending{change: change, at: seen})
}

// seedStarts takes what running containers started with as the starting
// point, after a first list or a gap: nothing to compare them with, so
// nothing is recorded.
func (l *Ledger) seedStarts(c *ledgerCluster, pods []runtime.Object) {
	for _, o := range pods {
		pod, ok := o.(*corev1.Pod)
		if !ok {
			continue
		}
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Running == nil {
				continue
			}
			cur := l.startOf(c, pod, cs)
			key, workload := c.startKey(pod, cs.Name)
			if _, ok := c.started[key]; !ok {
				c.started[key] = cur
			}
			if workload != nil && cur.image != "" && cur.imageID != "" {
				k := workload.ref.UID + "/" + cs.Name + "/" + cur.image
				if _, ok := c.digests[k]; !ok {
					c.digests[k] = cur.imageID
				}
			}
		}
	}
}

// startOf reads what a container started with.
func (l *Ledger) startOf(c *ledgerCluster, pod *corev1.Pod, cs corev1.ContainerStatus) containerStart {
	s := containerStart{imageID: cs.ImageID, config: map[string]string{}}
	var spec *corev1.Container
	for i := range pod.Spec.Containers {
		if pod.Spec.Containers[i].Name == cs.Name {
			spec = &pod.Spec.Containers[i]
		}
	}
	if spec == nil {
		return s
	}
	s.image = spec.Image
	refs := map[string]bool{}
	for _, env := range spec.Env {
		if f := env.ValueFrom; f != nil {
			if f.ConfigMapKeyRef != nil {
				refs["configmap/"+f.ConfigMapKeyRef.Name] = true
			}
			if f.SecretKeyRef != nil {
				refs["secret/"+f.SecretKeyRef.Name] = true
			}
		}
	}
	for _, from := range spec.EnvFrom {
		if from.ConfigMapRef != nil {
			refs["configmap/"+from.ConfigMapRef.Name] = true
		}
		if from.SecretRef != nil {
			refs["secret/"+from.SecretRef.Name] = true
		}
	}
	mounted := map[string]bool{}
	for _, m := range spec.VolumeMounts {
		mounted[m.Name] = true
	}
	for _, vol := range pod.Spec.Volumes {
		if !mounted[vol.Name] {
			continue
		}
		if vol.ConfigMap != nil {
			refs["configmap/"+vol.ConfigMap.Name] = true
		}
		if vol.Secret != nil {
			refs["secret/"+vol.Secret.SecretName] = true
		}
		if vol.Projected != nil {
			for _, src := range vol.Projected.Sources {
				if src.ConfigMap != nil {
					refs["configmap/"+src.ConfigMap.Name] = true
				}
				if src.Secret != nil {
					refs["secret/"+src.Secret.Name] = true
				}
			}
		}
	}
	for ref := range refs {
		s.config[ref] = l.contentOf(c, pod.Namespace, ref)
	}
	return s
}

// contentOf fingerprints a ConfigMap or Secret from the cache: the
// ConfigMap's content hash, or a hash of the Secret's keyed hashes. ""
// when it isn't cached (no Secret role) or doesn't exist.
func (l *Ledger) contentOf(c *ledgerCluster, namespace, ref string) string {
	kind, name, _ := strings.Cut(ref, "/")
	resource, annotation := "configmaps", collector.ContentHashAnnotation
	if kind == "secret" {
		resource, annotation = "secrets", collector.KeyHashesAnnotation
	}
	objs, ok := l.feed.Cached(c.id, resource)
	if !ok {
		return ""
	}
	for _, o := range objs {
		m, err := meta.Accessor(o)
		if err != nil || m.GetNamespace() != namespace || m.GetName() != name {
			continue
		}
		v := m.GetAnnotations()[annotation]
		if v == "" {
			return ""
		}
		h := sha256.Sum256([]byte(v))
		return hex.EncodeToString(h[:8])
	}
	return ""
}

func startedAt(pod *corev1.Pod, container string) time.Time {
	if pod == nil {
		return time.Time{}
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name == container && cs.State.Running != nil {
			return cs.State.Running.StartedAt.Time
		}
	}
	return time.Time{}
}

func union(a, b map[string]string) map[string]string {
	out := maps.Clone(a)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, b)
	return out
}

func orderTags(tags []string) []string {
	var out []string
	for _, t := range Tags {
		if slices.Contains(tags, t) {
			out = append(out, t)
		}
	}
	return out
}

// shortDigest is a digest's first twelve hex digits: sha256:4f1a2b3c4d5e.
func shortDigest(imageID string) string {
	_, d, ok := strings.Cut(imageID, "@")
	if !ok {
		d = imageID
	}
	if algo, hexpart, ok := strings.Cut(d, ":"); ok && len(hexpart) > 12 {
		return algo + ":" + hexpart[:12]
	}
	return d
}
