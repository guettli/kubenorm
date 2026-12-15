package podselector_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/guettli/kubenorm/podselector"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

func parse(t *testing.T, s string) map[string]any {
	t.Helper()

	var obj map[string]any

	err := yaml.Unmarshal([]byte(s), &obj)
	if err != nil {
		t.Fatal(err)
	}

	return obj
}

func TestTemplateOf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, yaml, path, labels string
		ok                       bool
	}{
		{
			name: "deployment",
			yaml: "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d, namespace: ns}\n" +
				"spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}",
			path: "spec.template", labels: "app=web", ok: true,
		},
		{
			name: "cronjob",
			yaml: "apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: c, namespace: ns}\n" +
				"spec: {jobTemplate: {spec: {template: {metadata: {labels: {app: job, on: true}}}}}}",
			path: "spec.jobTemplate.spec.template", labels: "app=job", ok: true,
		},
		{
			name:   "pod",
			yaml:   "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: ns, labels: {app: p}}\nspec: {}",
			labels: "app=p", ok: true,
		},
		{name: "custom resource", yaml: "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: r}\nspec: {template: {}}"},
		{name: "no template", yaml: "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d}\nspec: {}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tmpl, ok := podselector.TemplateOf(parse(t, tc.yaml))
			if ok != tc.ok || tmpl.Path != tc.path || (ok && tmpl.Labels.String() != tc.labels) {
				t.Errorf("got %+v, %v", tmpl, ok)
			}
		})
	}

	if path, ok := podselector.TemplatePath(schema.GroupKind{Group: "batch", Kind: "Job"}); !ok || path != "spec.template" {
		t.Errorf("TemplatePath(Job) = %q, %v", path, ok)
	}
}

func TestSelectorsOf(t *testing.T) {
	t.Parallel()

	spec := parse(t, `
affinity:
  podAntiAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
    - {topologyKey: h, labelSelector: {matchLabels: {app: web}}}
    - {topologyKey: h, labelSelector: {matchLabels: {app: web}}, namespaces: [ns]}
    - {topologyKey: h, labelSelector: {matchLabels: {app: web}}, namespaces: [other]}
    - {topologyKey: h, labelSelector: {matchLabels: {app: web}}, namespaceSelector: {}}
    - {topologyKey: h, labelSelector: {matchLabels: {pod-template-hash: abc}}}
    - {topologyKey: h, labelSelector: {}}
    - {topologyKey: h}
  podAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
    - weight: 1
      podAffinityTerm: {topologyKey: h, labelSelector: {matchExpressions: [{key: app, operator: In, values: [cache]}]}}
topologySpreadConstraints:
- {topologyKey: z, maxSkew: 1, labelSelector: {matchLabels: {app: web}}, matchLabelKeys: [pod-template-hash]}
`)

	selectors := podselector.SelectorsOf(spec, "spec", "ns")

	got := make([]string, 0, len(selectors))
	for _, s := range selectors {
		got = append(got, fmt.Sprintf("%s (%s)", s.Path, s.Selector))
	}

	want := []string{
		"spec.affinity.podAffinity.preferredDuringSchedulingIgnoredDuringExecution[0].podAffinityTerm.labelSelector (app in (cache))",
		"spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector (app=web)",
		"spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[1].labelSelector (app=web)",
		"spec.topologySpreadConstraints[0].labelSelector (app=web)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}

	if !podselector.IsAutoLabel("job-name") || podselector.IsAutoLabel("app") {
		t.Error("IsAutoLabel")
	}
}
