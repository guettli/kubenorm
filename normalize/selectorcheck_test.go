package normalize

import (
	"errors"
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
			name: "not checked: labels of controllers",
			yaml: deployment("a", "{app: a}", antiAffinity("labelSelector: {matchLabels: {pod-template-hash: abc}}")) +
				deployment("b", "{app: b}", antiAffinity("labelSelector: {matchExpressions: [{key: pod-template-generation, operator: Exists}]}")),
		},
		{
			name: "checked: matchLabelKeys, namespaces empty or only the own",
			yaml: deployment("a", "{app: a}", antiAffinity("labelSelector: {matchLabels: {app: x}}, matchLabelKeys: [pod-template-hash]")) +
				deployment("b", "{app: b}", antiAffinity("labelSelector: {matchLabels: {app: w}}, namespaces: []")) +
				deployment("c", "{app: c}", antiAffinity("labelSelector: {matchLabels: {app: z}}, namespaces: [ns]")),
			want: []string{"(app=x) matches no pod", "(app=w) matches no pod", "(app=z) matches no pod"},
		},
		{
			name: "matchExpressions",
			yaml: deployment("a", "{app: a, tier: web}", antiAffinity("labelSelector: {matchExpressions: [{key: app, operator: NotIn, values: [b]}, {key: tier, operator: Exists}]}")) +
				deployment("b", "{app: b}", antiAffinity("labelSelector: {matchExpressions: [{key: tier, operator: DoesNotExist}, {key: app, operator: In, values: [c]}]}")),
			want: []string{"Deployment ns/b from in.yaml: spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector (app in (c),!tier) matches no pod"},
		},
		{
			name: "without namespace: matches a pod in any namespace",
			yaml: strings.ReplaceAll(deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: cache}}")), "namespace: ns", "") +
				"apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: cache, namespace: default}\nspec: {template: {metadata: {labels: {app: cache}}}}\n",
		},
		{
			name: "a pod without namespace can be in any namespace",
			yaml: deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: cache}}")) +
				"apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: cache}\nspec: {template: {metadata: {labels: {app: cache}}}}\n",
		},
		{
			name: "resources with a controller are checked at the controller",
			yaml: deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: wbe}}")) +
				strings.Replace(strings.Replace(deployment("web-123", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: wbe}}")), "kind: Deployment", "kind: ReplicaSet", 1),
					"namespace: ns}", "namespace: ns, ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web, uid: u, controller: true}]}", 1),
			want: []string{"Deployment ns/web from in.yaml"},
		},
		{
			name: "the pods of a custom resource with spec.template count",
			yaml: deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: canary}}")) +
				"apiVersion: apps.openshift.io/v1\nkind: DeploymentConfig\nmetadata: {name: canary, namespace: ns}\nspec: {template: {metadata: {labels: {app: canary}}, spec: {affinity: {podAntiAffinity: {requiredDuringSchedulingIgnoredDuringExecution: [{topologyKey: h, labelSelector: {matchLabels: {app: nothing}}}]}}}}}\n",
		},
		{
			name: "an Argo Rollout is checked, and its pods count",
			yaml: deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: canary}}")) +
				"apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: canary, namespace: ns}\nspec: {template: {metadata: {labels: {app: canary}}, spec: {affinity: {podAntiAffinity: {requiredDuringSchedulingIgnoredDuringExecution: [{topologyKey: h, labelSelector: {matchLabels: {app: nothing}}}]}}}}}\n",
			want: []string{"Rollout ns/canary from in.yaml"},
		},
		{
			name: "the canary labels of an Argo Rollout count",
			yaml: "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: web, namespace: ns}\nspec: {strategy: {canary: {canaryMetadata: {labels: {role: canary}}}}, template: {metadata: {labels: {app: web}}, spec: {affinity: {podAntiAffinity: {requiredDuringSchedulingIgnoredDuringExecution: [{topologyKey: h, labelSelector: {matchLabels: {app: web, role: canary}}}]}}}}}\n",
		},
		{
			name: "namespaces of a resource without namespace",
			yaml: strings.ReplaceAll(deployment("web", "{app: web}", antiAffinity("labelSelector: {matchLabels: {app: x}}, namespaces: [ns]")), "namespace: ns", ""),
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

func TestStrictPodSelectors(t *testing.T) {
	t.Parallel()

	resources, err := ParseYAML([]byte(`
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: ns, labels: {app: a}}
spec:
  topologySpreadConstraints:
  - {maxSkew: 1, topologyKey: zone, whenUnsatisfiable: DoNotSchedule, labelSelector: {matchLabels: {app: b}}}
`), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	// Without the common config, which skips Pods.
	opts := &Options{StrictPodSelectors: true}

	_, err = opts.Process(resources)
	if !errors.Is(err, ErrUnmatchedPodSelector) || !strings.Contains(err.Error(), "spec.topologySpreadConstraints[0].labelSelector (app=b) matches no pod") {
		t.Fatalf("got %v", err)
	}
}

// A selector may contain labels that the common config removes from the pod
// template: the normalized output must pass the check again.
func TestPodSelectorsWithRemovedLabels(t *testing.T) {
	t.Parallel()

	cfg, err := LoadConfig(true, "")
	if err != nil {
		t.Fatal(err)
	}

	in := `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: ns}
spec:
  selector: {matchLabels: {app: web}}
  template:
    metadata: {labels: {app: web, helm.sh/chart: web-1.0.0, app.kubernetes.io/managed-by: Helm}}
    spec:
      containers: [{name: c, image: i}]
      topologySpreadConstraints:
      - maxSkew: 1
        topologyKey: zone
        whenUnsatisfiable: DoNotSchedule
        labelSelector: {matchLabels: {app: web, helm.sh/chart: web-1.0.0, app.kubernetes.io/managed-by: Helm}}
`

	for range 2 {
		resources, err := ParseYAML([]byte(in), "in.yaml")
		if err != nil {
			t.Fatal(err)
		}

		resources, err = (&Options{Config: cfg, StrictPodSelectors: true}).Process(resources)
		if err != nil {
			t.Fatal(err)
		}

		rendered, err := Render(resources)
		if err != nil {
			t.Fatal(err)
		}

		if len(rendered) != 1 {
			t.Fatalf("got %d files", len(rendered))
		}

		for _, out := range rendered {
			in = string(out)
		}

		// Removed from the pod template, but not from the selector.
		if strings.Count(in, "helm.sh/chart") != 1 {
			t.Fatalf("unexpected output:\n%s", in)
		}
	}

	// A typo in a label that stays is still found.
	i := strings.LastIndex(in, "app: web")
	in = in[:i] + "app: wbe" + in[i+len("app: web"):]

	resources, err := ParseYAML([]byte(in), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	_, err = (&Options{Config: cfg, StrictPodSelectors: true}).Process(resources)
	if !errors.Is(err, ErrUnmatchedPodSelector) {
		t.Fatalf("got %v\n%s", err, in)
	}
}
