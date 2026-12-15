package normalize

import (
	"testing"

	"sigs.k8s.io/yaml"
)

// The api-server drops empty omitempty fields of a CRD schema, for example
// the "properties: {}" of Strimzi's Kafka status.clusterSecurity.
func TestPruneEmptyCRDSchemaFields(t *testing.T) {
	t.Parallel()

	resources, err := ParseYAML([]byte(`
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: kafkas.kafka.strimzi.io}
spec:
  group: kafka.strimzi.io
  names: {kind: Kafka, plural: kafkas}
  scope: Namespaced
  versions:
  - name: v1
    schema:
      openAPIV3Schema:
        type: object
        required: []
        properties:
          status:
            type: object
            properties:
              clusterSecurity:
                type: object
                properties: {}
                x-kubernetes-preserve-unknown-fields: true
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
              properties: {}
`), "crd.yaml")
	if err != nil {
		t.Fatal(err)
	}

	kept, err := (&Options{}).Process(resources)
	if err != nil {
		t.Fatal(err)
	}

	got, err := yaml.Marshal(asMap(kept[0].Unstructured().Object["spec"])["versions"])
	if err != nil {
		t.Fatal(err)
	}

	want := `- name: v1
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
            properties: {}
          type: object
      type: object
`
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
