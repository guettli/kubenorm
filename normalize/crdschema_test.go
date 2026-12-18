package normalize

import (
	"bytes"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// processCRDSpec runs a CRD through Process and returns its spec as YAML.
func processCRDSpec(t *testing.T, crd string) string {
	t.Helper()

	resources, err := ParseYAML([]byte(crd), "crd.yaml")
	if err != nil {
		t.Fatal(err)
	}

	kept, err := (&Options{}).Process(resources)
	if err != nil {
		t.Fatal(err)
	}

	got, err := yaml.Marshal(kept[0].Unstructured().Object["spec"])
	if err != nil {
		t.Fatal(err)
	}

	return string(got)
}

// The api-server drops the empty omitempty fields and the null pointer
// fields of a CRD, for example the "properties: {}" of Strimzi's Kafka
// status.clusterSecurity. Pointer fields keep their empty value, and the
// values of default, example and enum are data, not schemas.
func TestPruneEmptyCRDFields(t *testing.T) {
	t.Parallel()

	crd := `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: kafkas.kafka.strimzi.io}
spec:
  group: kafka.strimzi.io
  names: {kind: Kafka, plural: kafkas, shortNames: [], categories: [], singular: ""}
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: false
    deprecated: false
    deprecationWarning: null
    additionalPrinterColumns:
    - {name: Ready, type: string, jsonPath: .status.ready, priority: 0, description: ""}
    selectableFields: []
    schema:
      openAPIV3Schema:
        type: object
        required: []
        description: ""
        properties:
          status:
            type: object
            nullable: false
            properties:
              clusterSecurity:
                type: object
                properties: {}
                x-kubernetes-preserve-unknown-fields: true
              keep:
                type: object
                x-kubernetes-preserve-unknown-fields: false
                default: {properties: {}, a: ""}
                example: {required: []}
                minimum: 0
                maximum: null
                x-kubernetes-validations:
                - {rule: "true", message: "", fieldPath: ""}
              env:
                type: array
                items:
                  oneOf:
                  - properties:
                      value: {}
                    required: [value]
                  - properties: {}
                    enum: []
                  properties:
                    value: {type: string}
              tuple:
                items:
                - {properties: {}}
                additionalItems: {required: []}
              maps:
                additionalProperties: {properties: {}, format: ""}
                patternProperties:
                  "^a": {enum: []}
                not: {anyOf: []}
                definitions:
                  d: {allOf: []}
                dependencies:
                  x: {required: []}
                  w: [z]
              properties: {}
`

	want := `group: kafka.strimzi.io
names:
  kind: Kafka
  plural: kafkas
scope: Namespaced
versions:
- additionalPrinterColumns:
  - jsonPath: .status.ready
    name: Ready
    type: string
  name: v1
  schema:
    openAPIV3Schema:
      properties:
        status:
          properties:
            clusterSecurity:
              type: object
              x-kubernetes-preserve-unknown-fields: true
            env:
              items:
                oneOf:
                - properties:
                    value: {}
                  required:
                  - value
                - {}
                properties:
                  value:
                    type: string
              type: array
            keep:
              default:
                a: ""
                properties: {}
              example:
                required: []
              minimum: 0
              type: object
              x-kubernetes-preserve-unknown-fields: false
              x-kubernetes-validations:
              - rule: "true"
            maps:
              additionalProperties: {}
              definitions:
                d: {}
              dependencies:
                w:
                - z
                x: {}
              not: {}
              patternProperties:
                ^a: {}
            properties: {}
            tuple:
              additionalItems: {}
              items:
              - {}
          type: object
      type: object
  served: true
  storage: false
`

	got := processCRDSpec(t, crd)
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	again := processCRDSpec(t, "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: kafkas.kafka.strimzi.io}\nspec:\n"+indent(got))
	if again != got {
		t.Errorf("not idempotent:\n%s", again)
	}
}

func indent(s string) string {
	var out strings.Builder
	for line := range strings.Lines(s) {
		out.WriteString("  " + line)
	}

	return out.String()
}

// A null schema in properties or allOf is the empty schema {} for the
// api-server (the values are not pointers). Removed as null, it would
// leave properties: {}, which the next run drops (found by
// FuzzIdempotent).
func TestPruneEmptyCRDFieldsNullSchema(t *testing.T) {
	t.Parallel()

	got := processCRDSpec(t, `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: a}
spec:
  versions:
  - schema:
      openAPIV3Schema:
        properties: {x: null}
        allOf: [null]
        items: [null]
`)

	want := `versions:
- schema:
    openAPIV3Schema:
      allOf:
      - {}
      items:
      - {}
      properties:
        x: {}
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Normalizing twice with the common config changes nothing for null
// schemas: null-fields-apiextensions must not leave an empty properties or
// dependencies behind (found by FuzzIdempotent).
func TestPruneEmptyCRDFieldsNullIdempotent(t *testing.T) {
	t.Parallel()

	cfg, err := LoadConfig(true, "")
	if err != nil {
		t.Fatal(err)
	}

	opts := &Options{Config: cfg}

	for _, schema := range []string{
		"properties: {x: null}",
		"patternProperties: {x: null}",
		"definitions: {x: null}",
		"oneOf: [null]",
		"anyOf: [null]",
		"dependencies: {a: null}",
		"dependencies: {a: null, b: [c]}",
		"properties: {x: {properties: {y: null}}}",
	} {
		in := `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: a}
spec:
  versions:
  - schema:
      openAPIV3Schema: {` + schema + `}
`

		first, ok := normRender(opts, []byte(in))
		if !ok || len(first) != 1 {
			t.Fatalf("%s: normalizing failed", schema)
		}

		for path, content := range first {
			second, ok := normRender(opts, content)
			if !ok || !bytes.Equal(second[path], content) {
				t.Errorf("%s: not idempotent:\nfirst:\n%s\nsecond:\n%s", schema, content, second[path])
			}
		}
	}
}
