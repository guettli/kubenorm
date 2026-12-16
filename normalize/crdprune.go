package normalize

import (
	"maps"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// crdSchemaOf returns the schema of the known CRD of obj, for its version,
// or nil. The api-server prunes a custom resource by it, see
// pruneResource.
func (o *Options) crdSchemaOf(obj map[string]any) map[string]any {
	if o.Config == nil || len(o.Config.crdSchemas) == 0 {
		return nil
	}

	apiVersion, _ := obj[fieldAPIVersion].(string)
	kind, _ := obj[fieldKind].(string)

	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return nil
	}

	return o.Config.crdSchemas[crdVersion{gv.Group, kind, gv.Version}]
}

// structural is a view of a CRD schema with what the pruning needs, like
// structuralschema.Structural of k8s.io/apiextensions-apiserver.
type structural map[string]any

func (s structural) properties() map[string]any { return asMap(s["properties"]) }

func (s structural) property(key string) (structural, bool) {
	p, ok := s.properties()[key]

	return structural(asMap(p)), ok
}

// additional returns the schema of additionalProperties: ok is false if
// there is none (absent or false); true gives a nil schema.
func (s structural) additional() (structural, bool) {
	switch a := s["additionalProperties"].(type) {
	case map[string]any:
		return structural(a), true
	case bool:
		return nil, a
	}

	return nil, false
}

func (s structural) items() structural { return structural(asMap(s["items"])) }

func (s structural) flag(name string) bool {
	b, _ := s[name].(bool)

	return b
}

func (s structural) defaultValue() any { return s["default"] }

// pruneResource prunes a custom resource like the api-server does with
// pruning.PruneWithOptions(obj, schema, isResourceRoot=true) and
// PruneNonNullableNullsWithoutDefaults. Instead of the latter's later
// Default, a null with a default becomes the default right away; the
// default rules of the CRD then remove it where it is a property. The
// removed unknown fields are recorded in unknown.
func pruneResource(obj map[string]any, schema map[string]any, unknown *unknownFields) {
	root := structural(maps.Clone(schema))
	root["x-kubernetes-embedded-resource"] = true

	pruneUnknown(obj, root, nil, unknown)
	pruneNulls(obj, root)
}

var resourceMetaFields = map[string]bool{fieldAPIVersion: true, fieldKind: true, fieldMetadata: true}

// pruneUnknown is prune of pruning/algorithm.go. The metadata of an
// embedded resource is stored as ObjectMeta, like schemaobjectmeta.Coerce
// does.
func pruneUnknown(x any, s structural, path []any, unknown *unknownFields) {
	if s != nil && s.flag("x-kubernetes-preserve-unknown-fields") {
		skipPruneUnknown(x, s, path, unknown)

		return
	}

	switch typed := x.(type) {
	case map[string]any:
		if s == nil {
			for k, v := range typed {
				unknown.add(path, k, v)
			}

			clear(typed)

			return
		}

		for k, v := range typed {
			if s.flag("x-kubernetes-embedded-resource") && resourceMetaFields[k] {
				pruneEmbeddedMetadata(k, v, path, unknown)

				continue
			}

			if prop, ok := s.property(k); ok {
				pruneUnknown(v, prop, appendPath(path, k), unknown)

				continue
			}

			if additional, ok := s.additional(); ok {
				pruneUnknown(v, additional, appendPath(path, k), unknown)

				continue
			}

			unknown.add(path, k, v)
			delete(typed, k)
		}
	case []any:
		var items structural
		if s != nil {
			items = s.items()
		}

		for i, v := range typed {
			pruneUnknown(v, items, appendPath(path, i), unknown)
		}
	}
}

// pruneEmbeddedMetadata prunes the field key of an embedded resource if it
// is metadata.
func pruneEmbeddedMetadata(key string, value any, path []any, unknown *unknownFields) {
	if key != fieldMetadata {
		return
	}

	pruneTypedValue(value, objectMetaType, appendPath(path, key), unknown)
}

// skipPruneUnknown is skipPrune of pruning/algorithm.go: unknown fields
// stay, known ones are pruned by their schema.
func skipPruneUnknown(x any, s structural, path []any, unknown *unknownFields) {
	if s == nil {
		return
	}

	switch typed := x.(type) {
	case map[string]any:
		for k, v := range typed {
			if s.flag("x-kubernetes-embedded-resource") && resourceMetaFields[k] {
				pruneEmbeddedMetadata(k, v, path, unknown)

				continue
			}

			if prop, ok := s.property(k); ok {
				pruneUnknown(v, prop, appendPath(path, k), unknown)

				continue
			}

			if additional, ok := s.additional(); ok {
				pruneUnknown(v, additional, appendPath(path, k), unknown)
			}
		}
	case []any:
		for i, v := range typed {
			skipPruneUnknown(v, s.items(), appendPath(path, i), unknown)
		}
	}
}

// schemaOfField is getSchemaForField of defaulting/prunenulls.go.
func schemaOfField(key string, s structural) structural {
	if s == nil {
		return nil
	}

	if prop, ok := s.property(key); ok {
		return prop
	}

	additional, _ := s.additional()

	return additional
}

// isNonNullableNull reports whether x is null where the schema s does not
// allow it.
func isNonNullableNull(x any, s structural) bool {
	return x == nil && s != nil && !s.flag("nullable")
}

// pruneNulls is PruneNonNullableNullsWithoutDefaults of
// defaulting/prunenulls.go, plus the null handling of Default of
// defaulting/algorithm.go: a non-nullable null with a default becomes the
// default.
func pruneNulls(x any, s structural) {
	switch typed := x.(type) {
	case map[string]any:
		for k, v := range typed {
			sub := schemaOfField(k, s)
			if !isNonNullableNull(v, sub) {
				pruneNulls(v, sub)

				continue
			}

			def := sub.defaultValue()
			if def == nil {
				delete(typed, k)

				continue
			}

			typed[k] = deepCopy(def)
		}
	case []any:
		var items structural
		if s != nil {
			items = s.items()
		}

		for i, v := range typed {
			if isNonNullableNull(v, items) && items.defaultValue() != nil {
				typed[i] = deepCopy(items.defaultValue())

				continue
			}

			pruneNulls(v, items)
		}
	}
}
