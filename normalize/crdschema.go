package normalize

// emptySchemaFields are the map and list fields of JSONSchemaProps (package
// k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1) tagged
// omitempty. The api-server stores a CRD as these Go types, so an empty one
// (for example "properties: {}") is gone when the CRD is read back.
var emptySchemaFields = []string{
	"properties", "patternProperties", "definitions", "dependencies",
	"required", "enum", "allOf", "oneOf", "anyOf",
	"x-kubernetes-list-map-keys", "x-kubernetes-validations",
}

// pruneEmptyCRDSchemaFields removes the empty emptySchemaFields from the
// openAPIV3Schema of every version of a CRD.
func pruneEmptyCRDSchemaFields(obj map[string]any) {
	spec := asMap(obj["spec"])
	versions, _ := spec["versions"].([]any)

	for _, v := range versions {
		pruneEmptySchemaFields(asMap(asMap(asMap(v)["schema"])["openAPIV3Schema"]))
	}
}

// pruneEmptySchemaFields removes the empty emptySchemaFields from schema and
// every schema below it. Only schema positions are walked: a property named
// "properties" with the schema {} is kept.
func pruneEmptySchemaFields(schema map[string]any) {
	if schema == nil {
		return
	}

	for _, key := range emptySchemaFields {
		v, ok := schema[key]
		if ok && isEmptyCollection(v) {
			delete(schema, key)
		}
	}

	for _, key := range []string{"properties", "patternProperties", "definitions"} {
		for _, sub := range asMap(schema[key]) {
			pruneEmptySchemaFields(asMap(sub))
		}
	}

	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
		list, _ := schema[key].([]any)
		for _, sub := range list {
			pruneEmptySchemaFields(asMap(sub))
		}
	}

	// items is a schema or a list of schemas, additionalProperties a schema
	// or a bool; dependencies values are a schema or a list of names.
	pruneEmptySchemaFields(asMap(schema["not"]))
	pruneEmptySchemaFields(asMap(schema["additionalProperties"]))
	pruneEmptySchemaFields(asMap(schema["additionalItems"]))

	switch items := schema["items"].(type) {
	case map[string]any:
		pruneEmptySchemaFields(items)
	case []any:
		for _, sub := range items {
			pruneEmptySchemaFields(asMap(sub))
		}
	}

	for _, dep := range asMap(schema["dependencies"]) {
		pruneEmptySchemaFields(asMap(dep))
	}
}

func isEmptyCollection(v any) bool {
	switch typed := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	}

	return false
}
