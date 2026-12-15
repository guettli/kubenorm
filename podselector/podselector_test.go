package podselector_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/guettli/kubenorm/podselector"
	"k8s.io/apimachinery/pkg/labels"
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
		name, yaml, path, labels, sets string
		ok                             bool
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
		{
			name: "argo rollout",
			yaml: "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: r, namespace: ns}\n" +
				"spec: {strategy: {blueGreen: {previewMetadata: {labels: {role: preview}}}}, template: {metadata: {labels: {app: r}}, spec: {}}}",
			path: "spec.template", labels: "app=r", sets: "app=r|app=r,role=preview", ok: true,
		},
		{name: "argo rollout with workloadRef", yaml: "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: r}\nspec: {workloadRef: {kind: Deployment, name: d}}"},
		{name: "custom resource", yaml: "apiVersion: apps.openshift.io/v1\nkind: DeploymentConfig\nmetadata: {name: r}\nspec: {template: {}}"},
		{name: "no template", yaml: "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d}\nspec: {}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tmpl, ok := podselector.TemplateOf(parse(t, tc.yaml))
			if ok != tc.ok || tmpl.Path != tc.path || (ok && tmpl.Labels.String() != tc.labels) {
				t.Errorf("got %+v, %v", tmpl, ok)
			}

			if tc.sets != "" {
				var sets []string
				for _, set := range tmpl.LabelSets() {
					sets = append(sets, set.String())
				}

				if got := strings.Join(sets, "|"); got != tc.sets {
					t.Errorf("LabelSets: got %s, want %s", got, tc.sets)
				}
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

func TestAllSelectorsOf(t *testing.T) {
	t.Parallel()

	spec := parse(t, `
affinity:
  podAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
    - {topologyKey: h, labelSelector: {matchLabels: {app: a}}}
    - {topologyKey: h, labelSelector: {matchLabels: {app: b}}, namespaces: [ns]}
    - {topologyKey: h, labelSelector: {matchLabels: {app: c}}, namespaces: [other, ns]}
    - {topologyKey: h, labelSelector: {matchLabels: {app: d}}, namespaceSelector: {}}
    - {topologyKey: h, labelSelector: {matchLabels: {app: e}}, namespaces: [x], namespaceSelector: {matchLabels: {team: t}}}
    - {topologyKey: h, labelSelector: {matchLabels: {app: f}}, namespaceSelector: {matchExpressions: [{key: k, operator: Bad}]}}
    - {topologyKey: h, labelSelector: {matchLabels: {app: g}}, namespaces: [1]}
    - {topologyKey: h, labelSelector: {matchLabels: {app: h}}, namespaceSelector: null}
    - {topologyKey: h, labelSelector: {matchLabels: {app: i}}, namespaces: []}
    - {topologyKey: h, labelSelector: {matchLabels: {app: j}}, namespaces: [], namespaceSelector: {matchLabels: {team: t}}}
  podAntiAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
    - weight: 1
      podAffinityTerm: {topologyKey: h, labelSelector: {matchLabels: {app: k}}, namespaces: [other]}
topologySpreadConstraints:
- {topologyKey: z, maxSkew: 1, labelSelector: {matchLabels: {app: l}}, namespaces: [other], namespaceSelector: {}}
`)

	type scope struct {
		own                     bool
		inNS, inOther, inTeamNS bool
	}

	want := map[string]scope{
		"app=a": {own: true, inNS: true},
		"app=b": {own: true, inNS: true},
		"app=c": {inNS: true, inOther: true},
		"app=d": {inNS: true, inOther: true, inTeamNS: true},
		"app=e": {inTeamNS: true},
		"app=h": {own: true, inNS: true},
		"app=i": {own: true, inNS: true},
		"app=j": {inTeamNS: true},
		"app=k": {inOther: true},
		"app=l": {own: true, inNS: true},
	}

	selectors := podselector.AllSelectorsOf(spec, "spec", "ns")
	if len(selectors) != len(want) {
		t.Fatalf("got %d selectors, want %d", len(selectors), len(want))
	}

	for _, s := range selectors {
		w, ok := want[s.Selector.String()]
		got := scope{
			own:      s.OwnNamespaceOnly("ns"),
			inNS:     s.InNamespace("ns", nil),
			inOther:  s.InNamespace("other", labels.Set{"team": "u"}),
			inTeamNS: s.InNamespace("t", labels.Set{"team": "t"}),
		}

		if !ok || got != w {
			t.Errorf("%s: got %+v, want %+v", s.Selector, got, w)
		}
	}

	own := podselector.SelectorsOf(spec, "spec", "ns")
	if len(own) != 5 {
		t.Errorf("SelectorsOf: got %d selectors, want 5", len(own))
	}

	if s := podselector.AllSelectorsOf(spec, "spec", ""); !s[0].OwnNamespaceOnly("") || !slices.Equal(s[0].Namespaces, []string{""}) {
		t.Errorf("without namespace: got %+v", s[0])
	}
}
