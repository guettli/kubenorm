package normalize

import (
	"encoding/json"
	"strings"
)

// trimJSONAnnotations removes the trailing whitespace of the values in
// metadata.annotations that are a JSON object or array on one line, like
// the kubectl.kubernetes.io/last-applied-configuration that kubectl writes
// with a newline at the end. The whitespace after a JSON value has no
// meaning, and without it the value is written on one line ('{"a":1}', see
// marshalYAML) instead of as a block scalar (|). Pretty-printed JSON keeps
// its block, other values keep their trailing newline: in text it may
// matter. Pod templates are not changed: that would roll out the pods.
func trimJSONAnnotations(obj map[string]any) {
	metadata, ok := obj[fieldMetadata].(map[string]any)
	if !ok {
		return
	}

	annotations, ok := metadata[fieldAnnotations].(map[string]any)
	if !ok {
		return
	}

	for key, value := range annotations {
		s, ok := value.(string)
		if !ok {
			continue
		}

		trimmed := strings.TrimRight(s, " \t\r\n")
		if trimmed == s || strings.ContainsAny(trimmed, "\r\n") || !isJSONObjectOrArray(trimmed) {
			continue
		}

		annotations[key] = trimmed
	}
}

func isJSONObjectOrArray(s string) bool {
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		return false
	}

	return json.Valid([]byte(s))
}
