package normalize

import "k8s.io/apimachinery/pkg/runtime/schema"

// crdSchemaOf returns the schema of the known CRD of obj, for its version,
// or nil. The api-server prunes a custom resource by it (the structural
// pruning of k8s.io/apiextensions-apiserver):
//   - fields the schema does not know, unless
//     x-kubernetes-preserve-unknown-fields is set,
//   - null in a field that is not nullable. Without a default it is pruned;
//     with one the api-server sets the default, which the default rule of
//     the CRD removes again. Both end as an absent field.
//
// apiVersion, kind and metadata of the object (and of embedded resources)
// are kept.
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

func pruneBySchema(v any, s map[string]any) {
	if s == nil {
		return
	}

	switch typed := v.(type) {
	case map[string]any:
		embedded, _ := s["x-kubernetes-embedded-resource"].(bool)
		pruneObjectBySchema(typed, s, embedded)
	case []any:
		items := asMap(s["items"])
		for _, item := range typed {
			pruneBySchema(item, items)
		}
	}
}

// pruneObjectBySchema prunes the map m. A resource (the root and embedded
// resources) keeps apiVersion, kind and metadata.
func pruneObjectBySchema(m, s map[string]any, resource bool) {
	properties := asMap(s["properties"])
	additional := s["additionalProperties"]
	additionalSchema := asMap(additional)
	allowAdditional, _ := additional.(bool)
	preserve, _ := s["x-kubernetes-preserve-unknown-fields"].(bool)

	for key, value := range m {
		if resource && (key == fieldAPIVersion || key == fieldKind || key == fieldMetadata) {
			continue
		}

		sub, known := properties[key]
		if !known && additionalSchema != nil {
			sub, known = additionalSchema, true
		}

		if !known {
			if !allowAdditional && !preserve {
				delete(m, key)
			}

			continue
		}

		if value == nil {
			if nullable, _ := asMap(sub)["nullable"].(bool); !nullable {
				delete(m, key)
			}

			continue
		}

		pruneBySchema(value, asMap(sub))
	}
}
