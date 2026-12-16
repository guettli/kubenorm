package normalize

import (
	"github.com/guettli/kubenorm/internal/builtinfields"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// objectMetaType is the type of metadata in builtinfields.Types.
const objectMetaType = "apimachinery/pkg/apis/meta/v1.ObjectMeta"

// unknownField is a field that the api-server drops because its type has
// no such field: a typo, or a field of a newer api-server.
type unknownField struct {
	path  []any // map keys and list indexes
	value any
}

// unknownFields collects the unknown fields that the pruning removes.
type unknownFields []unknownField

func (u *unknownFields) add(path []any, key string, value any) {
	*u = append(*u, unknownField{path: appendPath(path, key), value: value})
}

// appendPath returns path with elem appended, without sharing the backing
// array of path.
func appendPath(path []any, elem any) []any {
	out := make([]any, len(path), len(path)+1)
	copy(out, path)

	return append(out, elem)
}

// pruneBuiltinFields removes the fields of a built-in object that the
// api-server drops: the empty ones ("", false, 0, {}, [] or null, for
// example selector: {} of a Service or matchLabels: {}) and the unknown
// ones, which it records in unknown. The table is generated from the types
// of k8s.io/api. Of a CRD (its types are not in the table), only metadata
// is known. Other kinds are left alone: a custom resource is pruned by its
// CRD (see pruneResource), and a document of another tool (a Backstage
// catalog-info.yaml) never reaches an api-server.
func pruneBuiltinFields(obj map[string]any, unknown *unknownFields) {
	typ, ok := builtinTypeOf(obj)
	if ok {
		pruneTyped(obj, typ, nil, unknown)

		return
	}

	if !isCRD(&unstructured.Unstructured{Object: obj}) {
		return
	}

	pruneTypedValue(obj[fieldMetadata], objectMetaType, []any{fieldMetadata}, unknown)
}

func builtinTypeOf(obj map[string]any) (string, bool) {
	apiVersion, _ := obj[fieldAPIVersion].(string)
	kind, _ := obj[fieldKind].(string)

	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return "", false
	}

	typ, ok := builtinfields.Kinds[gv.WithKind(kind)]

	return typ, ok
}

func pruneTyped(obj map[string]any, typ string, path []any, unknown *unknownFields) {
	fields := builtinfields.Types[typ]

	for key, value := range obj {
		f, ok := fields[key]
		if !ok {
			unknown.add(path, key, value)
			delete(obj, key)

			continue
		}

		if isEmptyJSON(value, f.Empty) {
			delete(obj, key)

			continue
		}

		if f.Type == "" {
			continue
		}

		fieldPath := appendPath(path, key)

		switch {
		case f.List:
			list, _ := value.([]any)
			for i, item := range list {
				pruneTypedValue(item, f.Type, appendPath(fieldPath, i), unknown)
			}
		case f.Map:
			for k, item := range asMap(value) {
				pruneTypedValue(item, f.Type, appendPath(fieldPath, k), unknown)
			}
		default:
			pruneTypedValue(value, f.Type, fieldPath, unknown)
		}
	}
}

func pruneTypedValue(value any, typ string, path []any, unknown *unknownFields) {
	m := asMap(value)
	if m == nil {
		return
	}

	pruneTyped(m, typ, path, unknown)
}

// isEmptyJSON reports whether v is the empty value of the JSON type
// empty (see builtinfields.Field) or null. A value of another type is
// invalid and kept: the api-server rejects it.
func isEmptyJSON(v any, empty string) bool {
	if empty == "" {
		return false
	}

	if v == nil {
		return true
	}

	switch typed := v.(type) {
	case string:
		return empty == builtinfields.EmptyString && typed == ""
	case bool:
		return empty == builtinfields.EmptyBool && !typed
	case int64:
		return empty == builtinfields.EmptyNumber && typed == 0
	case float64:
		return empty == builtinfields.EmptyNumber && typed == 0
	case map[string]any:
		return empty == builtinfields.EmptyObject && len(typed) == 0
	case []any:
		return empty == builtinfields.EmptyArray && len(typed) == 0
	}

	return false
}
