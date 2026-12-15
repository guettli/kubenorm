package normalize

import (
	"github.com/guettli/kubenorm/internal/builtinfields"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// pruneEmptyBuiltinFields removes the fields of a built-in object that the
// api-server drops because they are empty ("", false, 0, {}, [] or null),
// for example selector: {} of a Service or matchLabels: {}. The table is
// generated from the types of k8s.io/api; fields it does not know (a newer
// api-server) are kept.
func pruneEmptyBuiltinFields(obj map[string]any) {
	apiVersion, _ := obj[fieldAPIVersion].(string)
	kind, _ := obj[fieldKind].(string)

	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil {
		return
	}

	typ, ok := builtinfields.Kinds[gv.WithKind(kind)]
	if !ok {
		return
	}

	pruneEmptyTyped(obj, typ)
}

func pruneEmptyTyped(obj map[string]any, typ string) {
	fields := builtinfields.Types[typ]

	for key, value := range obj {
		f, ok := fields[key]
		if !ok {
			continue
		}

		if isEmptyJSON(value, f.Empty) {
			delete(obj, key)

			continue
		}

		if f.Type == "" {
			continue
		}

		switch {
		case f.List:
			list, _ := value.([]any)
			for _, item := range list {
				pruneEmptyTypedValue(item, f.Type)
			}
		case f.Map:
			for _, item := range asMap(value) {
				pruneEmptyTypedValue(item, f.Type)
			}
		default:
			pruneEmptyTypedValue(value, f.Type)
		}
	}
}

func pruneEmptyTypedValue(value any, typ string) {
	m := asMap(value)
	if m == nil {
		return
	}

	pruneEmptyTyped(m, typ)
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
