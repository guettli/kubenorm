package normalize

import (
	"testing"

	"sigs.k8s.io/yaml"
)

// processYAML runs the YAML through Process (without the common config)
// and returns the kept resources as YAML, in their order.
func processYAML(t *testing.T, in string) string {
	t.Helper()

	resources, err := ParseYAML([]byte(in), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	kept, err := (&Options{}).Process(resources)
	if err != nil {
		t.Fatal(err)
	}

	out := ""

	for _, r := range kept {
		b, err := yaml.Marshal(r.Unstructured().Object)
		if err != nil {
			t.Fatal(err)
		}

		out += "---\n" + string(b)
	}

	return out
}

// The api-server drops the empty omitempty fields of built-in kinds; the
// empty values of pointer and struct fields stay. The table knows every
// version, also the old autoscaling/v1.
func TestPruneEmptyBuiltinFields(t *testing.T) {
	t.Parallel()

	got := processYAML(t, `
apiVersion: v1
kind: Service
metadata: {name: s, namespace: ns}
spec:
  selector: {}
  ports: [{port: 80, name: "", nodePort: 0}]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: np, namespace: ns}
spec:
  podSelector: {matchLabels: {}}
  ingress:
  - from:
    - podSelector: {matchLabels: {}, matchExpressions: []}
      namespaceSelector: {}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: d, namespace: ns}
spec:
  paused: false
  replicas: null
  template:
    spec:
      overhead: {}
      hostNetwork: false
      # No field of PodSpec: unknown fields (a newer api-server) are kept.
      ingressClassName: ""
      containers:
      - name: c
        stdin: false
        resources: {limits: {}}
        securityContext: {privileged: false, capabilities: {}}
        env:
        - {name: E, value: ""}
        # Invalid (a number in a string field): kept, the api-server rejects it.
        - {name: F, value: 0}
        ports:
        - {containerPort: 80, hostPort: 0.0}
---
apiVersion: autoscaling/v1
kind: HorizontalPodAutoscaler
metadata: {name: h, namespace: ns}
spec:
  scaleTargetRef: {kind: Deployment, name: d, apiVersion: ""}
  minReplicas: 0
  maxReplicas: 2
---
apiVersion: example.com/v1
kind: Unknown
metadata: {name: u, namespace: ns}
spec:
  selector: {}
`)

	want := `---
apiVersion: v1
kind: Service
metadata:
  name: s
  namespace: ns
spec:
  ports:
  - port: 80
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: np
  namespace: ns
spec:
  ingress:
  - from:
    - namespaceSelector: {}
      podSelector: {}
  podSelector: {}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: d
  namespace: ns
spec:
  template:
    spec:
      containers:
      - env:
        - name: E
        - name: F
          value: 0
        name: c
        ports:
        - containerPort: 80
        resources: {}
        securityContext:
          capabilities: {}
          privileged: false
      ingressClassName: ""
---
apiVersion: autoscaling/v1
kind: HorizontalPodAutoscaler
metadata:
  name: h
  namespace: ns
spec:
  maxReplicas: 2
  minReplicas: 0
  scaleTargetRef:
    kind: Deployment
    name: d
---
apiVersion: example.com/v1
kind: Unknown
metadata:
  name: u
  namespace: ns
spec:
  selector: {}
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// keepFields protects a field from the pruning like from removeFields.
func TestPruneEmptyBuiltinFields_KeepFields(t *testing.T) {
	t.Parallel()

	cfg, err := ParseConfig("keep.yaml", []byte(`
keepFields:
  - kind: Service
    fields:
      - spec.selector
`))
	if err != nil {
		t.Fatal(err)
	}

	resources, err := ParseYAML([]byte(`
apiVersion: v1
kind: Service
metadata: {name: s, namespace: ns}
spec:
  selector: {}
  externalIPs: []
`), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	kept, err := (&Options{Config: cfg}).Process(resources)
	if err != nil {
		t.Fatal(err)
	}

	spec := asMap(kept[0].Unstructured().Object["spec"])
	if _, ok := spec["selector"]; !ok || len(spec) != 1 {
		t.Errorf("spec = %v, want only selector: {}", spec)
	}
}
