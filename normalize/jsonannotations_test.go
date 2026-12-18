package normalize

import "testing"

func TestTrimJSONAnnotations(t *testing.T) {
	t.Parallel()

	tests := map[string]struct{ in, want string }{
		"object":        {"{\"a\":1}\n", `{"a":1}`},
		"array":         {"[1,2]\n", "[1,2]"},
		"whitespace":    {"{}\r\n \t\n", "{}"},
		"pretty":        {"{\n  \"a\": 1\n}\n", "{\n  \"a\": 1\n}\n"},
		"spaces only":   {"[] ", "[]"},
		"no newline":    {`{"a":1}`, `{"a":1}`},
		"text":          {"line\n", "line\n"},
		"number":        {"1\n", "1\n"},
		"string":        {"\"s\"\n", "\"s\"\n"},
		"invalid":       {"{not json}\n", "{not json}\n"},
		"leading space": {" {}\n", " {}\n"},
		"two documents": {"{}\n{}\n", "{}\n{}\n"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			annotations := map[string]any{"a": tc.in}
			obj := map[string]any{
				fieldMetadata: map[string]any{fieldAnnotations: annotations},
			}

			trimJSONAnnotations(obj)

			got := annotations["a"]
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTrimJSONAnnotationsWithoutAnnotations(t *testing.T) {
	t.Parallel()

	trimJSONAnnotations(map[string]any{})
	trimJSONAnnotations(map[string]any{fieldMetadata: map[string]any{}})

	annotations := map[string]any{"n": 1}
	trimJSONAnnotations(map[string]any{fieldMetadata: map[string]any{fieldAnnotations: annotations}})

	if annotations["n"] != 1 {
		t.Errorf("non-string value changed: %v", annotations["n"])
	}
}
