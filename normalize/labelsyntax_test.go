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
			wantErr: `document 1 in in.yaml (Deployment gw): spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector.matchLabels.app: invalid label value "flex-gateway-\"omni-gw-tst-intern\"" (the quotes are part of the value): a valid label must be`,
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
			name:    "boolean in matchLabels",
			yaml:    "apiVersion: apps/v1\nkind: DaemonSet\nmetadata: {name: d}\nspec: {selector: {matchLabels: {app: y}}}\n",
			wantErr: `spec.selector.matchLabels.app: true is a boolean, not a string: quote it`,
		},
		{
			name:    "label key in matchLabels",
			yaml:    "apiVersion: apps/v1\nkind: DaemonSet\nmetadata: {name: d}\nspec: {selector: {matchLabels: {'a b': x}}}\n",
			wantErr: `spec.selector.matchLabels: invalid label key "a b"`,
		},
		{
			name:    "selector of a ReplicationController",
			yaml:    "apiVersion: v1\nkind: ReplicationController\nmetadata: {name: r}\nspec: {selector: {app: a b}}\n",
			wantErr: `spec.selector.app: invalid label value "a b"`,
		},
		{
			name:    "nodeSelector of a RuntimeClass",
			yaml:    "apiVersion: node.k8s.io/v1\nkind: RuntimeClass\nmetadata: {name: r}\nhandler: h\nscheduling: {nodeSelector: {a: b c}}\n",
			wantErr: `scheduling.nodeSelector.a: invalid label value "b c"`,
		},
		{
			name:    "labels of the pod template of a CronJob",
			yaml:    "apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: c}\nspec: {jobTemplate: {spec: {template: {metadata: {labels: {a: b c}}}}}}\n",
			wantErr: `spec.jobTemplate.spec.template.metadata.labels.a: invalid label value "b c"`,
		},
		{
			name:    "items of a List",
			yaml:    "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: c, labels: {a: b c}}}\n",
			wantErr: `metadata.labels.a: invalid label value "b c"`,
		},
		{
			name: "metadata of a jobTemplate, not validated by the api-server",
			yaml: "apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: c}\nspec: {jobTemplate: {metadata: {labels: {a: b c}}}}\n",
		},
		{
			name: "metadata of volumeClaimTemplates, not validated by the api-server",
			yaml: "apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: s}\nspec: {volumeClaimTemplates: [{metadata: {name: d, labels: {a: b c}}}]}\n",
		},
		{
			name: "selectors of HPA metrics, labels of the metrics backend",
			yaml: "apiVersion: autoscaling/v2\nkind: HorizontalPodAutoscaler\nmetadata: {name: h}\nspec: {metrics: [{type: External, external: {metric: {name: q, selector: {matchLabels: {queue_url: 'https://sqs/q'}}}}}]}\n",
		},
		{
			name: "directives of strategic merge patches",
			yaml: "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d, labels: {$patch: replace, a: b}}\nspec: {template: {spec: {nodeSelector: {$patch: replace}}}}\n",
		},
		{
			name: "SOPS-encrypted documents are not checked",
			yaml: "apiVersion: v1\nkind: Secret\nmetadata: {name: s, labels: {a: 'ENC[AES256_GCM,data:x]'}}\nsops: {mac: x, version: 3.9.0}\n",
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
