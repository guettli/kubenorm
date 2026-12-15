// Package podselector finds the label selectors in pod specs which select
// pods: the terms of pod affinity and pod anti-affinity and the topology
// spread constraints. The labels of a pod are written twice, in the pod
// template and in such a selector, so a typo is easy, and the selector
// then silently matches nothing.
//
// It works on unstructured objects (map[string]any, as decoded from YAML or
// JSON) and knows where the pod template of the built-in workloads and of
// Argo Rollouts is, and which selectors can be checked: SelectorsOf returns
// those which select pods in the namespace of the pod, without labels
// which a controller adds; AllSelectorsOf also those which select pods in
// other namespaces (namespaces, namespaceSelector), which need the labels
// of the namespaces. kubenorm checks the former against the pods of its
// input, konmon all against the pods of a cluster.
package podselector

import (
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Template is the pod of a workload: a Pod, or the template of a
// Deployment, a CronJob, ...
type Template struct {
	Namespace string
	// Path of the pod template in the object ("" for a Pod), e.g.
	// "spec.template".
	Path   string
	Labels labels.Set
	// ExtraLabels are labels which a controller adds to some of the pods:
	// the canary, stable, active and preview metadata of an Argo Rollout.
	ExtraLabels []labels.Set
	// Spec is the pod spec; nil if there is none.
	Spec map[string]any
}

// LabelSets returns the label sets the pods of the template can have:
// Labels, and Labels with each of ExtraLabels.
func (t Template) LabelSets() []labels.Set {
	sets := make([]labels.Set, 0, 1+len(t.ExtraLabels))
	sets = append(sets, t.Labels)

	for _, extra := range t.ExtraLabels {
		sets = append(sets, labels.Merge(t.Labels, extra))
	}

	return sets
}

// rolloutMetadata are the paths of the labels an Argo Rollout adds to its
// canary, stable, active or preview pods.
var rolloutMetadata = []string{
	"spec.strategy.canary.canaryMetadata",
	"spec.strategy.canary.stableMetadata",
	"spec.strategy.blueGreen.activeMetadata",
	"spec.strategy.blueGreen.previewMetadata",
}

// autoLabels are labels that controllers add to the pods they create, so
// they are not in the pod template.
var autoLabels = []string{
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
	"rollouts-pod-template-hash",
}

// IsAutoLabel reports whether controllers add the label key to the pods
// they create (pod-template-hash, job-name, ...): it is not in the pod
// template. A selector with such a label is not checked.
func IsAutoLabel(key string) bool {
	return slices.Contains(autoLabels, key)
}

const (
	groupApps       = "apps"
	groupExtensions = "extensions"
	specTemplate    = "spec.template"
)

// templatePaths are the paths of the pod templates of the workloads, ""
// for a Pod.
var templatePaths = map[schema.GroupKind]string{
	{Kind: "Pod"}:                                "",
	{Kind: "PodTemplate"}:                        "template",
	{Kind: "ReplicationController"}:              specTemplate,
	{Group: groupApps, Kind: "Deployment"}:       specTemplate,
	{Group: groupApps, Kind: "ReplicaSet"}:       specTemplate,
	{Group: groupApps, Kind: "StatefulSet"}:      specTemplate,
	{Group: groupApps, Kind: "DaemonSet"}:        specTemplate,
	{Group: groupExtensions, Kind: "Deployment"}: specTemplate,
	{Group: groupExtensions, Kind: "ReplicaSet"}: specTemplate,
	{Group: groupExtensions, Kind: "DaemonSet"}:  specTemplate,
	{Group: "batch", Kind: "Job"}:                specTemplate,
	{Group: "batch", Kind: "CronJob"}:            "spec.jobTemplate.spec.template",
	{Group: "argoproj.io", Kind: "Rollout"}:      specTemplate,
}

// TemplatePath returns the path of the pod template of a built-in workload
// kind or an Argo Rollout ("" for a Pod), and false for other kinds.
func TemplatePath(gk schema.GroupKind) (string, bool) {
	path, ok := templatePaths[gk]
	return path, ok
}

// TemplateOf returns the pod template of a built-in workload, an Argo
// Rollout or a Pod, and false for other objects and a workload without
// template (a Rollout with workloadRef).
func TemplateOf(obj map[string]any) (Template, bool) {
	apiVersion, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
	metadata, _ := obj["metadata"].(map[string]any)
	namespace, _ := metadata["namespace"].(string)

	group, _, found := strings.Cut(apiVersion, "/")
	if !found {
		group = ""
	}

	path, ok := templatePaths[schema.GroupKind{Group: group, Kind: kind}]
	if !ok {
		return Template{}, false
	}

	pod := At(obj, path)
	if pod == nil {
		return Template{}, false
	}

	podMetadata, _ := pod["metadata"].(map[string]any)
	podLabels, _ := podMetadata["labels"].(map[string]any)
	spec, _ := pod["spec"].(map[string]any)

	t := Template{Namespace: namespace, Path: path, Labels: StringLabels(podLabels), Spec: spec}

	if group == "argoproj.io" {
		for _, p := range rolloutMetadata {
			extra, _ := At(obj, p)["labels"].(map[string]any)
			if len(extra) > 0 {
				t.ExtraLabels = append(t.ExtraLabels, StringLabels(extra))
			}
		}
	}

	return t, true
}

// At returns the map at a dotted path of obj (obj for ""), nil if there is
// none.
func At(obj map[string]any, path string) map[string]any {
	if path == "" {
		return obj
	}

	m := obj
	for k := range strings.SplitSeq(path, ".") {
		m, _ = m[k].(map[string]any)
	}

	return m
}

// StringLabels returns the string values of a label map; other values
// (YAML's y, on, numbers) are left out.
func StringLabels(m map[string]any) labels.Set {
	set := labels.Set{}

	for k, v := range m {
		if s, ok := v.(string); ok {
			set[k] = s
		}
	}

	return set
}

// Selector is a label selector of a pod spec that selects pods, and the
// namespaces of the pods it selects.
type Selector struct {
	// Path of the term or constraint's labelSelector, e.g.
	// "spec.template.spec.topologySpreadConstraints[0].labelSelector".
	Path          string
	LabelSelector metav1.LabelSelector
	Selector      labels.Selector
	// Namespaces are the namespaces of the selected pods: those of the
	// term's namespaces, or the namespace of the pod if the term has
	// neither namespaces nor a namespaceSelector (also "" for a pod without
	// namespace, as rendered by helm template: it can be in any).
	Namespaces []string
	// NamespaceLabelSelector is the term's namespaceSelector, which selects
	// further namespaces by their labels ({} selects all); nil if the term
	// has none. NamespaceSelector is the same, parsed.
	NamespaceLabelSelector *metav1.LabelSelector
	NamespaceSelector      labels.Selector
}

// OwnNamespaceOnly reports whether the selector selects only pods in the
// namespace of the pod, ns.
func (s Selector) OwnNamespaceOnly(ns string) bool {
	return s.NamespaceSelector == nil && len(s.Namespaces) > 0 &&
		!slices.ContainsFunc(s.Namespaces, func(n string) bool { return n != ns })
}

// InNamespace reports whether the selector selects pods in the namespace
// ns with the labels nsLabels. nsLabels are all labels of the namespace,
// including kubernetes.io/metadata.name, which the API server sets and
// namespaceSelectors often use.
func (s Selector) InNamespace(ns string, nsLabels labels.Set) bool {
	return slices.Contains(s.Namespaces, ns) || (s.NamespaceSelector != nil && s.NamespaceSelector.Matches(nsLabels))
}

// SelectorsOf returns the selectors of the pod affinity, pod anti-affinity
// and topology spread constraints of a pod spec at path which select pods
// in the namespace of the pod. Selectors that cannot be checked are left
// out: they use labels that a controller adds, select nothing (nil) or
// everything ({}), or are invalid. matchLabelKeys and mismatchLabelKeys add
// conditions that the pod itself fulfills, so they are ignored.
func SelectorsOf(spec map[string]any, path, namespace string) []Selector {
	all := AllSelectorsOf(spec, path, namespace)

	return slices.DeleteFunc(all, func(s Selector) bool { return !s.OwnNamespaceOnly(namespace) })
}

// AllSelectorsOf is SelectorsOf, also with the selectors which select pods
// in other namespaces: by namespaces, or by a namespaceSelector. For a pod
// without namespace (""), a selector of its own namespace has the
// Namespaces [""].
func AllSelectorsOf(spec map[string]any, path, namespace string) []Selector {
	var selectors []Selector

	add := func(term map[string]any, at string, affinityTerm bool) {
		if s, ok := termSelector(term, namespace, affinityTerm); ok {
			s.Path = join(at, "labelSelector")
			selectors = append(selectors, s)
		}
	}

	affinity, _ := spec["affinity"].(map[string]any)

	for _, kind := range []string{"podAffinity", "podAntiAffinity"} {
		a, _ := affinity[kind].(map[string]any)
		at := join(join(path, "affinity"), kind)

		required, _ := a["requiredDuringSchedulingIgnoredDuringExecution"].([]any)
		for i, t := range required {
			term, _ := t.(map[string]any)
			add(term, fmt.Sprintf("%s.requiredDuringSchedulingIgnoredDuringExecution[%d]", at, i), true)
		}

		preferred, _ := a["preferredDuringSchedulingIgnoredDuringExecution"].([]any)
		for i, t := range preferred {
			weighted, _ := t.(map[string]any)
			term, _ := weighted["podAffinityTerm"].(map[string]any)
			add(term, fmt.Sprintf("%s.preferredDuringSchedulingIgnoredDuringExecution[%d].podAffinityTerm", at, i), true)
		}
	}

	constraints, _ := spec["topologySpreadConstraints"].([]any)
	for i, c := range constraints {
		constraint, _ := c.(map[string]any)
		add(constraint, fmt.Sprintf("%s[%d]", join(path, "topologySpreadConstraints"), i), false)
	}

	return selectors
}

func join(path, key string) string {
	if path == "" {
		return key
	}

	return path + "." + key
}

// termSelector returns the label selector of an affinity term or (not
// affinityTerm) a topology spread constraint of a pod in namespace, if it
// can be checked. A topology spread constraint has no namespaces and no
// namespaceSelector: it selects pods of the own namespace.
func termSelector(term map[string]any, namespace string, affinityTerm bool) (Selector, bool) {
	if term == nil {
		return Selector{}, false
	}

	var (
		namespaces      []string
		nsLabelSelector *metav1.LabelSelector
		nsSelector      labels.Selector
	)

	if affinityTerm {
		var ok bool

		namespaces, ok = termNamespaces(term["namespaces"])
		if !ok {
			return Selector{}, false
		}

		if raw := term["namespaceSelector"]; raw != nil {
			nsLabelSelector, nsSelector, ok = parseLabelSelector(raw)
			if !ok {
				return Selector{}, false
			}
		}
	}

	if len(namespaces) == 0 && nsSelector == nil {
		namespaces = []string{namespace}
	}

	raw, ok := term["labelSelector"].(map[string]any)
	if !ok || len(raw) == 0 {
		return Selector{}, false
	}

	ls, selector, ok := parseLabelSelector(raw)
	if !ok || selector.Empty() {
		return Selector{}, false
	}

	requirements, _ := selector.Requirements()
	for _, r := range requirements {
		if IsAutoLabel(r.Key()) {
			return Selector{}, false
		}
	}

	return Selector{
		LabelSelector: *ls, Selector: selector, Namespaces: namespaces,
		NamespaceLabelSelector: nsLabelSelector, NamespaceSelector: nsSelector,
	}, true
}

// termNamespaces returns the namespaces of an affinity term, and false if
// they are not a list of strings.
func termNamespaces(raw any) ([]string, bool) {
	if raw == nil {
		return nil, true
	}

	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}

	namespaces := make([]string, 0, len(list))

	for _, n := range list {
		s, ok := n.(string)
		if !ok {
			return nil, false
		}

		namespaces = append(namespaces, s)
	}

	return namespaces, true
}

// parseLabelSelector parses a label selector, false if it is invalid.
//
//nolint:ireturn // labels.Selector is an interface
func parseLabelSelector(raw any) (*metav1.LabelSelector, labels.Selector, bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, nil, false
	}

	var ls metav1.LabelSelector

	err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, &ls)
	if err != nil {
		return nil, nil, false
	}

	selector, err := metav1.LabelSelectorAsSelector(&ls)
	if err != nil {
		return nil, nil, false
	}

	return &ls, selector, true
}
