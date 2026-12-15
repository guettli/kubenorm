// Package podselector finds the label selectors in pod specs which select
// pods: the terms of pod affinity and pod anti-affinity and the topology
// spread constraints. The labels of a pod are written twice, in the pod
// template and in such a selector, so a typo is easy, and the selector
// then silently matches nothing.
//
// It works on unstructured objects (map[string]any, as decoded from YAML or
// JSON) and knows where the pod template of the built-in workloads is, and
// which selectors can be checked without a cluster: those which select
// pods in the namespace of the pod, without labels which a controller adds.
// kubenorm checks them against the pods of its input, konmon against the
// pods of a cluster.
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
	// Spec is the pod spec; nil if there is none.
	Spec map[string]any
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
}

// TemplatePath returns the path of the pod template of a built-in workload
// kind ("" for a Pod), and false for other kinds.
func TemplatePath(gk schema.GroupKind) (string, bool) {
	path, ok := templatePaths[gk]
	return path, ok
}

// TemplateOf returns the pod template of a built-in workload or a Pod, and
// false for other objects and a workload without template.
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

	return Template{Namespace: namespace, Path: path, Labels: StringLabels(podLabels), Spec: spec}, true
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

// Selector is a label selector of a pod spec that selects pods in the
// namespace of the pod.
type Selector struct {
	// Path of the term or constraint's labelSelector, e.g.
	// "spec.template.spec.topologySpreadConstraints[0].labelSelector".
	Path          string
	LabelSelector metav1.LabelSelector
	Selector      labels.Selector
}

// SelectorsOf returns the selectors of the pod affinity, pod anti-affinity
// and topology spread constraints of a pod spec at path. Selectors that
// cannot be checked are left out: they select pods in other namespaces
// (namespaces, namespaceSelector), use labels that a controller adds,
// select nothing (nil) or everything ({}), or are invalid.
// matchLabelKeys and mismatchLabelKeys add conditions that the pod itself
// fulfills, so they are ignored.
func SelectorsOf(spec map[string]any, path, namespace string) []Selector {
	var selectors []Selector

	add := func(term map[string]any, at string) {
		if s, ok := termSelector(term, namespace); ok {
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
		add(constraint, fmt.Sprintf("%s[%d]", join(path, "topologySpreadConstraints"), i))
	}

	return selectors
}

func join(path, key string) string {
	if path == "" {
		return key
	}

	return path + "." + key
}

// termSelector returns the label selector of an affinity term or topology
// spread constraint of a pod in namespace, if it can be checked.
func termSelector(term map[string]any, namespace string) (Selector, bool) {
	if term == nil || term["namespaceSelector"] != nil || !ownNamespaceOnly(term["namespaces"], namespace) {
		return Selector{}, false
	}

	raw, ok := term["labelSelector"].(map[string]any)
	if !ok || len(raw) == 0 {
		return Selector{}, false
	}

	var ls metav1.LabelSelector

	err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &ls)
	if err != nil {
		return Selector{}, false
	}

	selector, err := metav1.LabelSelectorAsSelector(&ls)
	if err != nil || selector.Empty() {
		return Selector{}, false
	}

	requirements, _ := selector.Requirements()
	for _, r := range requirements {
		if IsAutoLabel(r.Key()) {
			return Selector{}, false
		}
	}

	return Selector{LabelSelector: ls, Selector: selector}, true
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
