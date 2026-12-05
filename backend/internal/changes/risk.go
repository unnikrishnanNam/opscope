package changes

import (
	"slices"
	"strings"

	"opscope/internal/store"
)

// Risk tags. They're an API, like the signal vocabulary: diagnosis (v1.10)
// scores suspects by them, so tags are added, never renamed.
const (
	TagImage      = "image"      // a container's image
	TagResources  = "resources"  // requests and limits
	TagProbes     = "probes"     // liveness, readiness, startup
	TagEnv        = "env"        // a container's environment
	TagConfig     = "config"     // a ConfigMap's or Secret's content, or which ones a pod uses
	TagCommand    = "command"    // a container's command, args or working directory
	TagSecurity   = "security"   // security contexts, service accounts, pull secrets, host namespaces
	TagSelector   = "selector"   // which pods a workload or Service selects
	TagReplicas   = "replicas"   // replicas, a Job's parallelism and completions
	TagPorts      = "ports"      // container and Service ports
	TagScheduling = "scheduling" // node selectors, affinity, tolerations, taints, cordons, placement
	TagStorage    = "storage"    // volumes, mounts, claims, classes
	TagRouting    = "routing"    // Services, Ingresses, Gateways and routes
	TagSchedule   = "schedule"   // a CronJob's schedule, suspending a CronJob or Job
	TagRestart    = "restart"    // kubectl rollout restart
	TagLifecycle  = "lifecycle"  // created, deleted, deletion started, finalizers
	TagMetadata   = "metadata"   // labels and annotations, when nothing else applies
	TagOther      = "other"      // any other field, so every change has a tag
)

// Tags lists every tag in the order changes show them.
var Tags = []string{TagImage, TagResources, TagProbes, TagEnv, TagConfig, TagCommand, TagSecurity,
	TagSelector, TagReplicas, TagPorts, TagScheduling, TagStorage, TagRouting, TagSchedule, TagRestart,
	TagLifecycle, TagMetadata, TagOther}

// A tagRule gives a tag to the fields whose path matches Pattern. A
// pattern's steps are map keys; "[]" is any element of a list, "*" any one
// step, "**" any number of steps (none included), and "a|b" either key.
// A field matches when its path matches the whole pattern, or when it's an
// object added, removed or replaced and one of its leaves does: adding a
// container is an image change, among others.
type tagRule struct {
	Resources []string // URL names; none for every kind
	Pattern   string
	Tag       string
}

const containers = "containers|initContainers|ephemeralContainers"

var tagRules = []tagRule{
	{nil, "** " + containers + " [] image", TagImage},
	{nil, "** " + containers + " [] imagePullPolicy", TagImage},
	{nil, "** " + containers + " [] resources **", TagResources},
	{nil, "** template spec resources|overhead **", TagResources},
	{[]string{"pods"}, "spec resources|overhead **", TagResources},
	{nil, "** " + containers + " [] livenessProbe|readinessProbe|startupProbe **", TagProbes},
	{nil, "** " + containers + " [] env|envFrom **", TagEnv},
	{nil, "** " + containers + " [] env [] valueFrom configMapKeyRef|secretKeyRef **", TagConfig},
	{nil, "** " + containers + " [] envFrom [] configMapRef|secretRef **", TagConfig},
	{nil, "** volumes [] configMap|secret|projected **", TagConfig},
	{[]string{"configmaps", "secrets"}, "data|binaryData|stringData|immutable|type **", TagConfig},
	{nil, "** " + containers + " [] command|args|workingDir **", TagCommand},
	{nil, "** securityContext **", TagSecurity},
	{nil, "** spec serviceAccountName|serviceAccount|automountServiceAccountToken|imagePullSecrets|hostNetwork|hostPID|hostIPC|hostUsers **", TagSecurity},
	{[]string{"serviceaccounts"}, "secrets|imagePullSecrets|automountServiceAccountToken **", TagSecurity},
	{nil, "spec selector **", TagSelector},
	{[]string{"deployments", "statefulsets", "replicasets"}, "spec replicas", TagReplicas},
	{[]string{"jobs"}, "spec parallelism|completions", TagReplicas},
	{nil, "** " + containers + " [] ports **", TagPorts},
	{[]string{"services"}, "spec ports **", TagPorts},
	{nil, "** nodeSelector|affinity|tolerations|topologySpreadConstraints|priorityClassName|priority|schedulerName|nodeName|runtimeClassName **", TagScheduling},
	{[]string{"nodes"}, "spec taints|unschedulable **", TagScheduling},
	{nil, "** volumes **", TagStorage},
	{nil, "** " + containers + " [] volumeMounts|volumeDevices **", TagStorage},
	{nil, "spec volumeClaimTemplates|persistentVolumeClaimRetentionPolicy **", TagStorage},
	{[]string{"persistentvolumeclaims", "persistentvolumes"}, "spec **", TagStorage},
	{[]string{"storageclasses"}, "provisioner|parameters|reclaimPolicy|volumeBindingMode|allowVolumeExpansion|mountOptions|allowedTopologies **", TagStorage},
	{[]string{"services", "ingresses", "gateways", "httproutes", "gatewayclasses"}, "spec **", TagRouting},
	{[]string{"cronjobs"}, "spec schedule|timeZone|suspend|startingDeadlineSeconds|concurrencyPolicy", TagSchedule},
	{[]string{"jobs"}, "spec suspend", TagSchedule},
	{nil, "** template metadata annotations kubectl.kubernetes.io/restartedAt", TagRestart},
	{nil, "metadata deletionTimestamp|deletionGracePeriodSeconds|finalizers **", TagLifecycle},
}

// fallbackRules apply to a field only when no rule above did.
var fallbackRules = []tagRule{
	{nil, "metadata labels|annotations|ownerReferences **", TagMetadata},
	{nil, "** template metadata **", TagMetadata},
}

// compiled patterns, split once.
type compiledRule struct {
	tagRule
	steps []string
}

func compile(rules []tagRule) []compiledRule {
	out := make([]compiledRule, len(rules))
	for i, r := range rules {
		out[i] = compiledRule{r, strings.Fields(r.Pattern)}
	}
	return out
}

var (
	compiledTags     = compile(tagRules)
	compiledFallback = compile(fallbackRules)
)

// tagsOf gives a change's tags: lifecycle for a creation or deletion, and
// for an update the tags of every field it touches.
func tagsOf(resource, op string, fields []field) []string {
	set := map[string]bool{}
	if op == store.OpCreated || op == store.OpDeleted {
		set[TagLifecycle] = true
	}
	for _, f := range fields {
		for t := range fieldTags(resource, f) {
			set[t] = true
		}
	}
	var out []string
	for _, t := range Tags {
		if set[t] {
			out = append(out, t)
		}
	}
	return out
}

func fieldTags(resource string, f field) map[string]bool {
	paths := leafPaths(generic(f.path), f.old)
	paths = append(paths, leafPaths(generic(f.path), f.new)...)
	tags := map[string]bool{}
	apply := func(rules []compiledRule) {
		for _, r := range rules {
			if len(r.Resources) > 0 && !slices.Contains(r.Resources, resource) {
				continue
			}
			for _, p := range paths {
				if match(r.steps, p) {
					tags[r.Tag] = true
					break
				}
			}
		}
	}
	apply(compiledTags)
	if len(tags) == 0 {
		apply(compiledFallback)
	}
	if len(tags) == 0 {
		tags[TagOther] = true
	}
	return tags
}

// generic is a path as the rules see it: list elements are "[]".
func generic(path []seg) []string {
	out := make([]string, len(path))
	for i, s := range path {
		if s.elem {
			out[i] = "[]"
		} else {
			out[i] = s.key
		}
	}
	return out
}

// leafPaths lists the paths of a value's leaves under prefix: the prefix
// itself for a plain value, or an empty object or list.
func leafPaths(prefix []string, v any) [][]string {
	var out [][]string
	var walk func(p []string, v any)
	walk = func(p []string, v any) {
		switch t := v.(type) {
		case map[string]any:
			if len(t) == 0 {
				out = append(out, p)
			}
			for k, e := range t {
				walk(append(slices.Clip(p), k), e)
			}
		case []any:
			if len(t) == 0 {
				out = append(out, p)
			}
			for _, e := range t {
				walk(append(slices.Clip(p), "[]"), e)
			}
		default:
			out = append(out, p)
		}
	}
	walk(prefix, v)
	return out
}

// match reports whether path matches the pattern's steps.
func match(steps, path []string) bool {
	if len(steps) == 0 {
		return len(path) == 0
	}
	switch steps[0] {
	case "**":
		for i := 0; i <= len(path); i++ {
			if match(steps[1:], path[i:]) {
				return true
			}
		}
		return false
	case "*":
		return len(path) > 0 && match(steps[1:], path[1:])
	}
	if len(path) == 0 {
		return false
	}
	if !slices.Contains(strings.Split(steps[0], "|"), path[0]) {
		return false
	}
	return match(steps[1:], path[1:])
}
