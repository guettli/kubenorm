package normalize

import (
	"slices"
	"strings"
	"testing"
)

func TestWarnUnmatchedPodSelectors(t *testing.T) {
	t.Parallel()

	deployment := func(name, podLabels, affinity string) string {
		return `
apiVersion: apps/v1
kind: Deployment
metadata: {name: ` + name + `, namespace: ns}
spec:
  selector: {matchLabels: ` + podLabels + `}
  template:
    metadata: {labels: ` + podLabels + `}
    spec:
      containers: [{name: c, image: i}]
` + affinity + "\n---\n"
	}

	antiAffinity := func(term string) string {
		return `      affinity:
        podAntiAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
          - {topologyKey: kubernetes.io/hostname, ` + term + `}`
	}

	tests := []struct {
		name, yaml string
		want       []string
	}{
		{
			name: "typo in the anti-affinity",
			yaml: deployment("gw", "{app: gw-intern}", antiAffinity("labelSelector: {matchLabels: {app: gw-intrn}}")),
			want: []string{"Deployment ns/gw from in.yaml: spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector (app=gw-intrn) matches no pod of the input in its namespace, the labels of its pod are: app=gw-intern"},
		},
		{
			name: "matches the own pod",
			yaml: deployment("gw", "{app: gw, version: '1'}", antiAffinity("labelSelector: {matchLabels: {app: gw}}")),
		},
		{
			name: "matches the pod of another workload",
			yaml: deployment("web", "{app: web}", `      affinity:
        podAffinity:
          preferredDuringSchedulingIgnoredDuringExecution:
          - weight: 1
            podAffinityTerm: {topologyKey: kubernetes.io/hostname, labelSelector: {matchExpressions: [{key: app, operator: In, values: [cache]}]}}`) +
				"apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: cache, namespace: ns}\nspec: {template: {metadata: {labels: {app: cache}}}}\n",
		},
		{
			name: "preferred term and topology spread constraint",
			yaml: deployment("web", "{app: web}", `      affinity:
        podAffinity:
          preferredDuringSchedulingIgnoredDuringExecution:
          - weight: 1
            podAffinityTerm: {topologyKey: kubernetes.io/hostname, labelSelector: {matchLabels: {app: cache}}}
      topologySpreadConstraints:
      - {maxSkew: 1, topologyKey: zone, whenUnsatisfiable: DoNotSchedule, labelSelector: {matchLabels: {app: wbe}}}`),
			want: []string{
				"spec.template.spec.affinity.podAffinity.preferredDuringSchedulingIgnoredDuringExecution[0].podAffinityTerm.labelSelector (app=cache) matches no pod",
				"spec.template.spec.topologySpreadConstraints[0].labelSelector (app=wbe) matches no pod",
			},
		},
		{
			name: "a pod in another namespace does not count",
			yaml: deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: cache}}")) +
				"apiVersion: v1\nkind: Pod\nmetadata: {name: cache, namespace: other, labels: {app: cache}}\n",
			want: []string{"(app=cache) matches no pod"},
		},
		{
			name: "a Pod of the input counts, also if it is skipped",
			yaml: deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: cache}}")) +
				"apiVersion: v1\nkind: Pod\nmetadata: {name: cache-0, namespace: ns, labels: {app: cache}}\n",
		},
		{
			name: "the pod template of a CronJob",
			yaml: `
apiVersion: batch/v1
kind: CronJob
metadata: {name: c, namespace: ns}
spec:
  jobTemplate:
    spec:
      template:
        metadata: {labels: {app: c}}
        spec:
          topologySpreadConstraints:
          - {maxSkew: 1, topologyKey: zone, whenUnsatisfiable: DoNotSchedule, labelSelector: {matchLabels: {app: x}}}
`,
			want: []string{"CronJob ns/c from in.yaml: spec.jobTemplate.spec.template.spec.topologySpreadConstraints[0].labelSelector (app=x)"},
		},
		{
			name: "not checked: other namespaces",
			yaml: deployment("a", "{app: a}", antiAffinity("labelSelector: {matchLabels: {app: x}}, namespaces: [other]")) +
				deployment("b", "{app: b}", antiAffinity("labelSelector: {matchLabels: {app: x}}, namespaceSelector: {}")),
		},
		{
			name: "not checked: labels of controllers and matchLabelKeys",
			yaml: deployment("a", "{app: a}", antiAffinity("labelSelector: {matchLabels: {pod-template-hash: abc}}")) +
				deployment("b", "{app: b}", antiAffinity("labelSelector: {matchLabels: {app: x}}, matchLabelKeys: [pod-template-hash]")),
		},
		{
			name: "not checked: empty and missing selectors",
			yaml: deployment("a", "{app: a}", antiAffinity("labelSelector: {}")) +
				deployment("b", "{app: b}", antiAffinity("labelSelector: null")),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			resources, err := ParseYAML([]byte(tt.yaml), "in.yaml")
			if err != nil {
				t.Fatal(err)
			}

			cfg, err := LoadConfig(true, "")
			if err != nil {
				t.Fatal(err)
			}

			var warnings []string

			opts := &Options{Config: cfg, Warn: func(msg string) { warnings = append(warnings, msg) }}

			_, err = opts.Process(resources)
			if err != nil {
				t.Fatal(err)
			}

			if len(warnings) != len(tt.want) {
				t.Fatalf("got %d warnings, want %d:\n%s", len(warnings), len(tt.want), strings.Join(warnings, "\n"))
			}

			for _, want := range tt.want {
				if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, want) }) {
					t.Errorf("no warning contains %q:\n%s", want, strings.Join(warnings, "\n"))
				}
			}
		})
	}
}
