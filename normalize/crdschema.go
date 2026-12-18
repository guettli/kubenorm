package normalize

// The api-server stores a CRD as the Go types of package
// k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1. A field tagged
// omitempty is gone when the CRD is read back if it was empty: "", false,
// 0, an empty map or list. A pointer field is gone if it was null. Pointer
// fields keep their empty value (x-kubernetes-preserve-unknown-fields:
// false, items: {}, minimum: 0, ...), so they are not listed here.

// emptySchemaFields are the omitempty fields of JSONSchemaProps.
var emptySchemaFields = []string{
	"id", "$schema", "$ref", "description", fieldType, "format", "title", "pattern",
	"exclusiveMaximum", "exclusiveMinimum", "uniqueItems", "nullable",
	"x-kubernetes-embedded-resource", "x-kubernetes-int-or-string",
	"properties", "patternProperties", "definitions", "dependencies",
	"required", "enum", "allOf", "oneOf", "anyOf",
	"x-kubernetes-list-map-keys", "x-kubernetes-validations",
}

// emptyValidationRuleFields are the omitempty fields of ValidationRule
// (rule is required and kept).
var emptyValidationRuleFields = []string{"message", "messageExpression", "fieldPath"}

// emptyNamesFields are the omitempty fields of CustomResourceDefinitionNames.
var emptyNamesFields = []string{"singular", "shortNames", "listKind", "categories"}

// emptyVersionFields are the omitempty fields of CustomResourceDefinitionVersion.
var emptyVersionFields = []string{"deprecated", "additionalPrinterColumns", "selectableFields"}

// emptyPrinterColumnFields are the omitempty fields of
// CustomResourceColumnDefinition.
var emptyPrinterColumnFields = []string{"format", "description", "priority"}

// pruneEmptyCRDFields removes the fields of a CRD that the api-server drops
// because they are empty.
func pruneEmptyCRDFields(obj map[string]any) {
	spec := asMap(obj["spec"])
	if spec == nil {
		return
	}

	pruneEmpty(asMap(spec["names"]), emptyNamesFields)

	versions, _ := spec["versions"].([]any)
	for _, v := range versions {
		version := asMap(v)
		if version == nil {
			continue
		}

		pruneNull(version)
		pruneEmpty(version, emptyVersionFields)

		columns, _ := version["additionalPrinterColumns"].([]any)
		for _, c := range columns {
			pruneEmpty(asMap(c), emptyPrinterColumnFields)
		}

		pruneEmptySchemaFields(asMap(asMap(version["schema"])["openAPIV3Schema"]))
	}
}

// pruneEmptySchemaFields removes the empty fields from schema and every
// schema below it. Only schema positions are walked: a property named
// "properties" with the schema {} is kept, and so are the values of
// default, example and enum.
func pruneEmptySchemaFields(schema map[string]any) {
	if schema == nil {
		return
	}

	pruneNull(schema)
	pruneEmpty(schema, emptySchemaFields)

	rules, _ := schema["x-kubernetes-validations"].([]any)
	for _, r := range rules {
		pruneNull(asMap(r))
		pruneEmpty(asMap(r), emptyValidationRuleFields)
	}

	// The values of these maps and lists are JSONSchemaProps, not pointers:
	// the api-server stores null as the empty schema {}. Removing null
	// instead (rule null-fields-apiextensions) would leave properties: {},
	// which the next run drops.
	for _, key := range []string{"properties", "patternProperties", "definitions"} {
		m := asMap(schema[key])
		for name, sub := range m {
			if sub == nil {
				m[name] = map[string]any{}

				continue
			}

			pruneEmptySchemaFields(asMap(sub))
		}
	}

	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
		list, _ := schema[key].([]any)
		pruneEmptySchemaList(list)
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
		pruneEmptySchemaList(items)
	}

	// The values of dependencies are JSONSchemaPropsOrStringArray, which
	// keeps null. Rule null-fields-apiextensions removes it; here, so that
	// an emptied dependencies goes too and the next run changes nothing.
	if deps := asMap(schema["dependencies"]); deps != nil {
		for name, dep := range deps {
			if dep == nil {
				delete(deps, name)

				continue
			}

			pruneEmptySchemaFields(asMap(dep))
		}

		if len(deps) == 0 {
			delete(schema, "dependencies")
		}
	}
}

// pruneEmptySchemaList prunes a list of schemas; null becomes {}, see
// pruneEmptySchemaFields.
func pruneEmptySchemaList(list []any) {
	for i, sub := range list {
		if sub == nil {
			list[i] = map[string]any{}

			continue
		}

		pruneEmptySchemaFields(asMap(sub))
	}
}

// pruneEmpty removes the keys of m whose value is null, "", false, 0, {}
// or [].
func pruneEmpty(m map[string]any, keys []string) {
	for _, key := range keys {
		v, ok := m[key]
		if ok && isZeroValue(v) {
			delete(m, key)
		}
	}
}

// pruneNull removes the keys of m whose value is null: every field of the
// CRD types is omitempty or a pointer.
func pruneNull(m map[string]any) {
	for key, v := range m {
		if v == nil {
			delete(m, key)
		}
	}
}

func isZeroValue(v any) bool {
	switch typed := v.(type) {
	case nil:
		return true
	case string:
		return typed == ""
	case bool:
		return !typed
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case map[string]any:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	}

	return false
}
