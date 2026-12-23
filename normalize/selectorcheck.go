package normalize

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/guettli/kubenorm/podselector"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// podTemplatesOf returns the pod template of a built-in workload or an Argo
// Rollout.
func podTemplatesOf(u map[string]any) []podselector.Template {
	t, ok := podselector.TemplateOf(u)
	if !ok {
		return nil
	}

	return []podselector.Template{t}
}

// ErrUnmatchedPodSelector is returned by Process with StrictPodSelectors
// for a pod selector that matches no pod of the input.
var ErrUnmatchedPodSelector = errors.New("pod selectors that match no pod of the input")

// filterNormalizeAndCheck is filterAndNormalize, and checks the kept
// resources for rejected kinds and Helm hooks (see checkRejected) and their
// pod selectors (see unmatchedPodSelectors).
func (o *Options) filterNormalizeAndCheck(candidates []candidate) ([]Resource, []Skipped, error) {
	err := o.checkRejected(candidates)
	if err != nil {
		return nil, nil, err
	}

	if o.Warn == nil && !o.StrictPodSelectors {
		return o.filterAndNormalize(candidates)
	}

	pods := newPodIndex(candidates)

	kept, skipped, err := o.filterAndNormalize(candidates)
	if err != nil {
		return nil, nil, err
	}

	unmatched := o.unmatchedPodSelectors(kept, pods)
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

		for _, t := range indexedPodTemplatesOf(c.resource.Object) {
			for _, set := range t.LabelSets() {
				key := t.Namespace + "\x00" + set.String()
				if !seen[key] {
					seen[key] = true

					idx.labels[t.Namespace] = append(idx.labels[t.Namespace], set)
				}
			}
		}
	}

	return idx
}

// indexedPodTemplatesOf returns the pod templates of a built-in workload or
// an Argo Rollout, and of another custom resource with spec.template (an
// OpenShift DeploymentConfig): its pods can be selected, but its own
// selectors are not checked, their meaning is not known.
func indexedPodTemplatesOf(u map[string]any) []podselector.Template {
	if templates := podTemplatesOf(u); templates != nil {
		return templates
	}

	spec, _ := u["spec"].(map[string]any)
	template, _ := spec["template"].(map[string]any)
	podMetadata, _ := template[fieldMetadata].(map[string]any)

	podLabels, ok := podMetadata[fieldLabels].(map[string]any)
	if !ok {
		return nil
	}

	metadata, _ := u[fieldMetadata].(map[string]any)
	namespace, _ := metadata[fieldNamespace].(string)

	return []podselector.Template{{Namespace: namespace, Labels: podselector.StringLabels(podLabels)}}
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

// unmatchedPodSelectors returns a message for each pod affinity, pod
// anti-affinity and topology spread selector of the kept resources that
// matches no pod of the input in its namespace. The label values are
// written twice, in the pod template and in the selector, so a typo is
// easy, and the selector then silently matches nothing.
func (o *Options) unmatchedPodSelectors(kept []Resource, idx podIndex) []string {
	var unmatched []string

	removed := podLabelRemovals{o: o, cache: map[string]bool{}}

	for _, r := range kept {
		if idx.owned[describe(r)] {
			continue
		}

		for _, t := range podTemplatesOf(r.Object) {
			for _, s := range podselector.SelectorsOf(t.Spec, joinPath(t.Path, "spec"), t.Namespace) {
				selector, ok := removed.without(r.Object, t.Path, s.Selector)
				if !ok || idx.matches(selector, t.Namespace) {
					continue
				}

				unmatched = append(unmatched, fmt.Sprintf("%s: %s (%s) matches no pod of the input in its namespace, the labels of its pod are: %s",
					describe(r), s.Path, s.Selector, formatLabels(t.Labels)))
			}
		}
	}

	return unmatched
}

// podLabelRemovals knows which pod template labels the config removes,
// like helm.sh/chart. A selector may contain them: in the normalized
// output they are still in the selector, but not in the pod template.
type podLabelRemovals struct {
	o     *Options
	cache map[string]bool
}

// without returns the selector without the requirements of labels that
// the config removes from the pod template at path of obj, and false if
// none is left.
//
//nolint:ireturn // labels.Selector is an interface
func (p podLabelRemovals) without(obj map[string]any, path string, selector labels.Selector) (labels.Selector, bool) {
	requirements, _ := selector.Requirements()
	kept := labels.NewSelector()
	n := 0

	for _, r := range requirements {
		value := "x"
		if values := r.Values().List(); len(values) > 0 {
			value = values[0]
		}

		if p.removes(obj, path, r.Key(), value) {
			continue
		}

		kept = kept.Add(r)
		n++
	}

	return kept, n > 0
}

// removes reports whether normalizing removes the label key=value from the
// pod template at path of a resource of the kind of obj.
func (p podLabelRemovals) removes(obj map[string]any, path, key, value string) bool {
	apiVersion, _ := obj[fieldAPIVersion].(string)
	kind, _ := obj[fieldKind].(string)

	cacheKey := strings.Join([]string{apiVersion, kind, path, key, value}, "\x00")
	if removed, ok := p.cache[cacheKey]; ok {
		return removed
	}

	probe := map[string]any{fieldAPIVersion: apiVersion, fieldKind: kind, fieldMetadata: map[string]any{fieldName: "probe"}}

	pod := probe

	if path != "" {
		for k := range strings.SplitSeq(path, ".") {
			child := map[string]any{}
			pod[k] = child
			pod = child
		}
	}

	podMetadata, _ := pod[fieldMetadata].(map[string]any)
	if podMetadata == nil {
		podMetadata = map[string]any{}
		pod[fieldMetadata] = podMetadata
	}

	podMetadata[fieldLabels] = map[string]any{key: value}

	removed := false

	_, err := p.o.normalize(probe, nil)
	if err == nil {
		podMetadata, _ = podselector.At(probe, path)["metadata"].(map[string]any)
		podLabels, _ := podMetadata["labels"].(map[string]any)
		_, kept := podselector.StringLabels(podLabels)[key]
		removed = !kept
	}

	p.cache[cacheKey] = removed

	return removed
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
