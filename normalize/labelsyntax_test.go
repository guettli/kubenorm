package normalize

import (
	"strings"
	"testing"
)

func TestCheckLabelSyntax(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, yaml, wantErr string
	}{
		{
			name: "quotes in a matchLabels value of an affinity",
			yaml: `
apiVersion: apps/v1
kind: Deployment
metadata: {name: gw, namespace: ns}
spec:
  template:
    spec:
      affinity:
        podAntiAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
          - labelSelector:
              matchLabels:
                app: flex-gateway-"omni-gw-tst-intern"
            topologyKey: kubernetes.io/hostname
`,
			wantErr: `document 1 in in.yaml (Deployment gw): spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector.matchLabels.app: invalid label value "flex-gateway-\"omni-gw-tst-intern\"": a valid label must be`,
		},
		{
			name:    "metadata.labels of a custom resource",
			yaml:    "apiVersion: example.com/v1\nkind: Thing\nmetadata: {name: t, labels: {app: a b}}\n",
			wantErr: `metadata.labels.app: invalid label value "a b"`,
		},
		{
			name:    "label key",
			yaml:    "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, labels: {a/b/c: x}}\n",
			wantErr: `metadata.labels: invalid label key "a/b/c"`,
		},
		{
			name:    "pod template labels",
			yaml:    "apiVersion: batch/v1\nkind: Job\nmetadata: {name: j}\nspec: {template: {metadata: {labels: {app: -x}}}}\n",
			wantErr: `spec.template.metadata.labels.app: invalid label value "-x"`,
		},
		{
			name:    "selector of a Service",
			yaml:    "apiVersion: v1\nkind: Service\nmetadata: {name: s}\nspec: {selector: {app: a!}}\n",
			wantErr: `spec.selector.app: invalid label value "a!"`,
		},
		{
			name:    "nodeSelector",
			yaml:    "apiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec: {nodeSelector: {zone: a:b}}\n",
			wantErr: `spec.nodeSelector.zone: invalid label value "a:b"`,
		},
		{
			name: "valid labels",
			yaml: `
apiVersion: apps/v1
kind: Deployment
metadata: {name: d, labels: {app.kubernetes.io/name: d, empty: ""}}
spec:
  selector: {matchLabels: {app: d}}
  template:
    metadata: {labels: {app: d}}
    spec: {nodeSelector: {kubernetes.io/os: linux}}
`,
		},
		{
			name: "free-form maps of custom resources are not searched",
			yaml: "apiVersion: helm.toolkit.fluxcd.io/v2\nkind: HelmRelease\nmetadata: {name: h}\nspec: {values: {matchLabels: {app: '{{ .Release.Name }}'}}}\n",
		},
		{
			name: "opaque parameters of resource.k8s.io are not searched",
			yaml: "apiVersion: resource.k8s.io/v1\nkind: DeviceClass\nmetadata: {name: d}\nspec: {config: [{opaque: {driver: x, parameters: {nodeSelector: {a: 'b c'}}}}]}\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := ParseYAML([]byte(tt.yaml), "in.yaml")
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				return
			}

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got error %v, want it to contain %s", err, tt.wantErr)
			}
		})
	}
}
