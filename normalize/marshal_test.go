package normalize

import (
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestMarshalYAMLDeterministic(t *testing.T) {
	t.Parallel()

	// yaml.v2 orders these keys differently depending on Go's map order.
	obj := map[string]any{"0A00": 1, "56": 1, "000170x711": 1, "1000100": 1, "metadata": 1}

	first, err := marshalYAML(obj)
	if err != nil {
		t.Fatal(err)
	}

	for range 200 {
		got, err := marshalYAML(obj)
		if err != nil {
			t.Fatal(err)
		}

		if string(got) != string(first) {
			t.Fatalf("output changed:\n%s\nvs\n%s", first, got)
		}
	}
}

func TestMarshalYAMLLikeKubectl(t *testing.T) {
	t.Parallel()

	obj := map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "a", "labels": map[string]any{"a10": "x", "a2": "y", "B": "z"}},
		"data":       map[string]any{"file-10.txt": "", "file-2.txt": "yes", "n": "1", "f": 1.5, "i": int64(7)},
		"list":       []any{map[string]any{"z": nil, "a": true}, "s"},
	}

	want, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}

	got, err := marshalYAML(obj)
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != string(want) {
		t.Errorf("got:\n%s\nwant (sigs.k8s.io/yaml):\n%s", got, want)
	}
}

func TestMarshalYAMLJSONOnOneLine(t *testing.T) {
	t.Parallel()

	long := `{"command": ["sh", "-c", "echo it's a long command line that yaml.v2 would fold after about eighty columns"]}`
	obj := map[string]any{
		"a":    long,
		"list": []any{long, map[string]any{"b": long}},
		"text": "a long text with spaces that yaml.v2 folds after about eighty columns, as it did before",
	}

	out, err := marshalYAML(obj)
	if err != nil {
		t.Fatal(err)
	}

	quoted := `'` + strings.ReplaceAll(long, `'`, `''`) + `'`
	want := "a: " + quoted + "\nlist:\n- " + quoted + "\n- b: " + quoted + "\n" +
		"text: a long text with spaces that yaml.v2 folds after about eighty columns, as it\n  did before\n"

	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	var back map[string]any

	err = yaml.Unmarshal(out, &back)
	if err != nil {
		t.Fatal(err)
	}

	if back["a"] != long {
		t.Errorf("value changed: %q", back["a"])
	}
}

func TestSingleQuotedOneLine(t *testing.T) {
	t.Parallel()

	for _, s := range []string{
		`{"a":1}`,               // no space: yaml.v2 does not fold it
		"{\"a\": 1}\n",          // line break
		"{\"a\": 1,\r\"b\": 2}", // line break
		"not json at all",       // text
		`{not json}`,            // invalid JSON
		`"a b"`,                 // JSON, but not an object or array
	} {
		_, ok := singleQuotedOneLine(s)
		if ok {
			t.Errorf("%q: want no one-line scalar", s)
		}
	}

	got, ok := singleQuotedOneLine(`["it's", "x"]`)
	if !ok || string(got) != `'["it''s", "x"]'` {
		t.Errorf("got %q, %v", got, ok)
	}
}
