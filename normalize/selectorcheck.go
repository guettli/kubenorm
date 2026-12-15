package normalize

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// podTemplate is the pod of a workload: a Pod, or the template of a
// Deployment, a CronJob, ...
type podTemplate struct {
	namespace string
	// path of the pod template ("" for a Pod), for messages.
	path   string
	labels labels.Set
	spec   map[string]any
}

// autoPodLabels are labels that controllers add to the pods they create, so
// they are not in the pod template. A selector with one of them is not
// checked.
var autoPodLabels = []string{
	"pod-template-hash",
	"controller-revision-hash",
	"statefulset.kubernetes.io/pod-name",
	"apps.kubernetes.io/pod-index",
	"pod-template-generation",
	"controller-uid",
	"job-name",
	"batch.kubernetes.io/controller-uid",
	"batch.kubernetes.io/job-name",
	"batch.kubernetes.io/job-completion-index",
}

const (
	groupApps       = "apps"
	groupExtensions = "extensions"
	specTemplate    = "spec.template"

	kindReplicationController = "ReplicationController"
)

// podTemplatePaths are the paths of the pod templates of the workloads, ""
// for a Pod.
//
//nolint:goconst // a table of kinds, constants would not make it clearer
var podTemplatePaths = map[schema.GroupKind]string{
	{Kind: "Pod"}:                                "",
	{Kind: "PodTemplate"}:                        "template",
	{Kind: kindReplicationController}:            specTemplate,
	{Group: groupApps, Kind: "Deployment"}:       specTemplate,
	{Group: groupApps, Kind: "ReplicaSet"}:       specTemplate,
	{Group: groupApps, Kind: "StatefulSet"}:      specTemplate,
	{Group: groupApps, Kind: "DaemonSet"}:        specTemplate,
	{Group: groupExtensions, Kind: "Deployment"}: specTemplate,
	{Group: groupExtensions, Kind: "ReplicaSet"}: specTemplate,
	{Group: groupExtensions, Kind: "DaemonSet"}:  specTemplate,
	{Group: "batch", Kind: "Job"}:                specTemplate,
	{Group: "batch", Kind: "CronJob"}:            "spec.jobTemplate.spec.template",
}

// podTemplatesOf returns the pod template of a built-in workload.
func podTemplatesOf(u map[string]any) []podTemplate {
	apiVersion, _ := u[fieldAPIVersion].(string)
	kind, _ := u[fieldKind].(string)
	metadata, _ := u[fieldMetadata].(map[string]any)
	namespace, _ := metadata[fieldNamespace].(string)

	path, ok := podTemplatePaths[schema.GroupKind{Group: getGroup(apiVersion), Kind: kind}]
	if !ok {
		return nil
	}

	pod := u

	if path != "" {
		for k := range strings.SplitSeq(path, ".") {
			pod, _ = pod[k].(map[string]any)
		}
	}

	if pod == nil {
		return nil
	}

	podMetadata, _ := pod[fieldMetadata].(map[string]any)
	podLabels, _ := podMetadata[fieldLabels].(map[string]any)
	spec, _ := pod["spec"].(map[string]any)

	set := labels.Set{}

	for k, v := range podLabels {
		if s, ok := v.(string); ok {
			set[k] = s
		}
	}

	return []podTemplate{{namespace: namespace, path: path, labels: set, spec: spec}}
}

// podSelector is a label selector of a pod spec that selects pods in the
// namespace of the pod.
type podSelector struct {
	path     string
	selector labels.Selector
}

// podSelectorsOf returns the selectors of the pod affinity, pod
// anti-affinity and topology spread constraints of a pod spec at path, in
// namespace. Selectors that cannot be checked are left out: they select
// pods in other namespaces, use labels that a controller adds, select
// nothing (nil) or everything ({}).
func podSelectorsOf(spec map[string]any, path, namespace string) []podSelector {
	var selectors []podSelector

	add := func(term map[string]any, at string) {
		if selector, ok := termSelector(term, namespace); ok {
			selectors = append(selectors, podSelector{path: joinPath(at, "labelSelector"), selector: selector})
		}
	}

	affinity, _ := spec["affinity"].(map[string]any)

	for _, kind := range []string{"podAffinity", "podAntiAffinity"} {
		a, _ := affinity[kind].(map[string]any)
		at := joinPath(joinPath(path, "affinity"), kind)

		required, _ := a["requiredDuringSchedulingIgnoredDuringExecution"].([]any)
		for i, t := range required {
			term, _ := t.(map[string]any)
			add(term, fmt.Sprintf("%s.requiredDuringSchedulingIgnoredDuringExecution[%d]", at, i))
		}

		preferred, _ := a["preferredDuringSchedulingIgnoredDuringExecution"].([]any)
		for i, t := range preferred {
			weighted, _ := t.(map[string]any)
			term, _ := weighted["podAffinityTerm"].(map[string]any)
			add(term, fmt.Sprintf("%s.preferredDuringSchedulingIgnoredDuringExecution[%d].podAffinityTerm", at, i))
		}
	}

	constraints, _ := spec["topologySpreadConstraints"].([]any)
	for i, c := range constraints {
		constraint, _ := c.(map[string]any)
		add(constraint, fmt.Sprintf("%s[%d]", joinPath(path, "topologySpreadConstraints"), i))
	}

	return selectors
}

// ErrUnmatchedPodSelector is returned by Process with StrictPodSelectors
// for a pod selector that matches no pod of the input.
var ErrUnmatchedPodSelector = errors.New("pod selectors that match no pod of the input")

// filterNormalizeAndCheck is filterAndNormalize, and checks the pod
// selectors of the kept resources, see unmatchedPodSelectors.
func (o *Options) filterNormalizeAndCheck(candidates []candidate) ([]Resource, []Skipped, error) {
	if o.Warn == nil && !o.StrictPodSelectors {
		return o.filterAndNormalize(candidates)
	}

	pods := newPodIndex(candidates)

	kept, skipped, err := o.filterAndNormalize(candidates)
	if err != nil {
		return nil, nil, err
	}

	unmatched := pods.unmatchedPodSelectors(kept)
	if len(unmatched) == 0 {
		return kept, skipped, nil
	}

	if o.StrictPodSelectors {
		return nil, nil, fmt.Errorf("%w:\n  %s", ErrUnmatchedPodSelector, strings.Join(unmatched, "\n  "))
	}

	for _, msg := range unmatched {
		o.warnf("%s", msg)
	}

	return kept, skipped, nil
}

// podIndex holds the pods of the input. It is built before normalization,
// which removes labels like helm.sh/chart and ownerReferences, from all
// resources of the input, also the ones a filter skips (the Pods of a
// cluster dump).
type podIndex struct {
	// labels are the distinct label sets of the pods, by namespace. ""
	// (rendered without namespace) can be any namespace.
	labels map[string][]labels.Set
	// owned are the resources (see describe) with a controller, like the
	// ReplicaSets of a Deployment or the Jobs of a CronJob in a dump: their
	// selectors are the ones of the controller, checked there.
	owned map[string]bool
}

func newPodIndex(candidates []candidate) podIndex {
	idx := podIndex{labels: map[string][]labels.Set{}, owned: map[string]bool{}}
	seen := map[string]bool{}

	for _, c := range candidates {
		if c.resource.Object == nil {
			continue
		}

		if metav1.GetControllerOfNoCopy(c.resource.Unstructured()) != nil {
			idx.owned[describe(c.resource)] = true
		}

		for _, t := range podTemplatesOf(c.resource.Object) {
			key := t.namespace + "\x00" + t.labels.String()
			if !seen[key] {
				seen[key] = true

				idx.labels[t.namespace] = append(idx.labels[t.namespace], t.labels)
			}
		}
	}

	return idx
}

// matches reports whether the selector matches a pod in namespace.
func (idx podIndex) matches(selector labels.Selector, namespace string) bool {
	match := func(set labels.Set) bool { return selector.Matches(set) }

	if namespace == "" {
		for _, sets := range idx.labels {
			if slices.ContainsFunc(sets, match) {
				return true
			}
		}

		return false
	}

	return slices.ContainsFunc(idx.labels[namespace], match) || slices.ContainsFunc(idx.labels[""], match)
}

// termSelector returns the label selector of an affinity term or topology
// spread constraint of a pod in namespace, if it can be checked.
// matchLabelKeys and mismatchLabelKeys add conditions that the pod itself
// fulfills, so they are ignored.
//
//nolint:ireturn // labels.Selector is an interface
func termSelector(term map[string]any, namespace string) (labels.Selector, bool) {
	if term == nil || term["namespaceSelector"] != nil || !ownNamespaceOnly(term["namespaces"], namespace) {
		return nil, false
	}

	raw, ok := term["labelSelector"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil, false
	}

	var ls metav1.LabelSelector

	err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &ls)
	if err != nil {
		return nil, false
	}

	selector, err := metav1.LabelSelectorAsSelector(&ls)
	if err != nil || selector.Empty() {
		return nil, false
	}

	requirements, _ := selector.Requirements()
	for _, r := range requirements {
		if slices.Contains(autoPodLabels, r.Key()) {
			return nil, false
		}
	}

	return selector, true
}

// ownNamespaceOnly reports whether the namespaces of an affinity term
// select only the namespace of the pod: none, or only its own.
func ownNamespaceOnly(namespaces any, namespace string) bool {
	list, _ := namespaces.([]any)
	if namespaces != nil && list == nil {
		return false
	}

	for _, n := range list {
		if n != namespace || namespace == "" {
			return false
		}
	}

	return true
}

// unmatchedPodSelectors returns a message for each pod affinity, pod
// anti-affinity and topology spread selector of the kept resources that
// matches no pod of the input in its namespace. The label values are
// written twice, in the pod template and in the selector, so a typo is
// easy, and the selector then silently matches nothing.
func (idx podIndex) unmatchedPodSelectors(kept []Resource) []string {
	var unmatched []string

	for _, r := range kept {
		if idx.owned[describe(r)] {
			continue
		}

		for _, t := range podTemplatesOf(r.Object) {
			for _, s := range podSelectorsOf(t.spec, joinPath(t.path, "spec"), t.namespace) {
				if idx.matches(s.selector, t.namespace) {
					continue
				}

				unmatched = append(unmatched, fmt.Sprintf("%s: %s (%s) matches no pod of the input in its namespace, the labels of its pod are: %s",
					describe(r), s.path, s.selector, formatLabels(t.labels)))
			}
		}
	}

	return unmatched
}

func formatLabels(set labels.Set) string {
	if len(set) == 0 {
		return "none"
	}

	parts := make([]string, 0, len(set))
	for _, k := range slices.Sorted(maps.Keys(set)) {
		parts = append(parts, k+"="+set[k])
	}

	return strings.Join(parts, ",")
}
