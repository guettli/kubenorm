package normalize

import (
	"testing"
)

// The api-server prunes the fields a CRD schema does not know and null in
// non-nullable fields. x-kubernetes-preserve-unknown-fields,
// additionalProperties and embedded resources keep their fields.
func TestPruneByCRDSchema(t *testing.T) {
	t.Parallel()

	got := processYAML(t, `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: widgets.example.com}
spec:
  group: example.com
  names: {kind: Widget, plural: widgets}
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              a: {type: string}
              withDefault: {type: string, default: x}
              opt: {type: string, nullable: true}
              free:
                type: object
                x-kubernetes-preserve-unknown-fields: true
                properties:
                  known: {type: object, properties: {b: {type: string}}}
              labels:
                type: object
                additionalProperties: {type: string}
              list:
                type: array
                items: {type: object, properties: {c: {type: string}}}
              template:
                type: object
                x-kubernetes-embedded-resource: true
                properties: {spec: {type: object, properties: {d: {type: string}}}}
  - name: v2
    served: true
    storage: false
    schema:
      openAPIV3Schema:
        type: object
        x-kubernetes-preserve-unknown-fields: true
---
apiVersion: example.com/v1
kind: Widget
metadata: {name: w1, namespace: ns}
spec:
  a: null
  withDefault: null
  opt: null
  typo: 1
  free:
    anything: 1
    known: {b: "", unknown: 1}
  labels: {x: "1", "y": null}
  list:
  - {c: "", unknown: 1}
  template:
    apiVersion: v1
    kind: Pod
    metadata: {name: p}
    spec: {d: "", unknown: 1}
    unknown: 1
unknown: 1
---
apiVersion: example.com/v2
kind: Widget
metadata: {name: w2, namespace: ns}
spec:
  typo: 1
`)

	want := `---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names:
    kind: Widget
    plural: widgets
  scope: Namespaced
  versions:
  - name: v1
    schema:
      openAPIV3Schema:
        properties:
          spec:
            properties:
              a:
                type: string
              free:
                properties:
                  known:
                    properties:
                      b:
                        type: string
                    type: object
                type: object
                x-kubernetes-preserve-unknown-fields: true
              labels:
                additionalProperties:
                  type: string
                type: object
              list:
                items:
                  properties:
                    c:
                      type: string
                  type: object
                type: array
              opt:
                nullable: true
                type: string
              template:
                properties:
                  spec:
                    properties:
                      d:
                        type: string
                    type: object
                type: object
                x-kubernetes-embedded-resource: true
              withDefault:
                default: x
                type: string
            type: object
        type: object
    served: true
    storage: true
  - name: v2
    schema:
      openAPIV3Schema:
        type: object
        x-kubernetes-preserve-unknown-fields: true
    served: true
    storage: false
---
apiVersion: example.com/v1
kind: Widget
metadata:
  name: w1
  namespace: ns
spec:
  free:
    anything: 1
    known:
      b: ""
  labels:
    x: "1"
  list:
  - c: ""
  opt: null
  template:
    apiVersion: v1
    kind: Pod
    metadata:
      name: p
    spec:
      d: ""
---
apiVersion: example.com/v2
kind: Widget
metadata:
  name: w2
  namespace: ns
spec:
  typo: 1
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
