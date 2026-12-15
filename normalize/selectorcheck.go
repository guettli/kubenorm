package normalize

import (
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
// anti-affinity and topology spread constraints of a pod spec at path.
// Selectors that cannot be checked are left out: they select pods in other
// namespaces, use labels that come from the pod (matchLabelKeys) or from a
// controller, select nothing (nil) or everything ({}).
func podSelectorsOf(spec map[string]any, path string) []podSelector {
	var selectors []podSelector

	add := func(term map[string]any, at string) {
		selectors = append(selectors, termSelector(term, at)...)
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

// filterNormalizeAndCheck is filterAndNormalize, and warns about pod
// selectors that match no pod, see warnUnmatchedPodSelectors.
func (o *Options) filterNormalizeAndCheck(candidates []candidate) ([]Resource, []Skipped, error) {
	if o.Warn == nil {
		return o.filterAndNormalize(candidates)
	}

	podLabels := podLabelsByNamespace(candidates)

	kept, skipped, err := o.filterAndNormalize(candidates)
	if err != nil {
		return nil, nil, err
	}

	o.warnUnmatchedPodSelectors(kept, podLabels)

	return kept, skipped, nil
}

// podLabelsByNamespace returns the labels of the pod templates of the
// resources, by namespace. It runs before normalization, which removes
// labels like helm.sh/chart, and on all resources of the input, also the
// ones a filter skips (the Pods of a cluster dump).
func podLabelsByNamespace(candidates []candidate) map[string][]labels.Set {
	byNamespace := map[string][]labels.Set{}

	for _, c := range candidates {
		for _, t := range podTemplatesOf(c.resource.Object) {
			byNamespace[t.namespace] = append(byNamespace[t.namespace], t.labels)
		}
	}

	return byNamespace
}

// termSelector returns the label selector of an affinity term or topology
// spread constraint at path, or nothing if it cannot be checked.
func termSelector(term map[string]any, path string) []podSelector {
	if term == nil || term["namespaces"] != nil || term["namespaceSelector"] != nil ||
		term["matchLabelKeys"] != nil || term["mismatchLabelKeys"] != nil {
		return nil
	}

	raw, ok := term["labelSelector"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}

	var ls metav1.LabelSelector

	err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &ls)
	if err != nil {
		return nil
	}

	selector, err := metav1.LabelSelectorAsSelector(&ls)
	if err != nil || selector.Empty() {
		return nil
	}

	requirements, _ := selector.Requirements()
	for _, r := range requirements {
		if slices.Contains(autoPodLabels, r.Key()) {
			return nil
		}
	}

	return []podSelector{{path: joinPath(path, "labelSelector"), selector: selector}}
}

// warnUnmatchedPodSelectors warns about pod affinity, pod anti-affinity and
// topology spread selectors of the kept resources that match no pod of the
// input in their namespace. The label values are written twice, in the pod
// template and in the selector, so a typo is easy, and the selector then
// silently matches nothing.
func (o *Options) warnUnmatchedPodSelectors(kept []Resource, podLabels map[string][]labels.Set) {
	for _, r := range kept {
		for _, t := range podTemplatesOf(r.Object) {
			for _, s := range podSelectorsOf(t.spec, joinPath(t.path, "spec")) {
				if slices.ContainsFunc(podLabels[t.namespace], func(set labels.Set) bool { return s.selector.Matches(set) }) {
					continue
				}

				o.warnf("%s: %s (%s) matches no pod of the input in its namespace, the labels of its pod are: %s",
					describe(r), s.path, s.selector, formatLabels(t.labels))
			}
		}
	}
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
