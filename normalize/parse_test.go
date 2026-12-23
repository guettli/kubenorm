package normalize

import (
	"strings"
	"testing"
)

func TestParseYAML_Errors(t *testing.T) {
	t.Parallel()

	const cm = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: ns}\n"

	for _, tc := range []struct {
		name, source, doc, want string
	}{
		// Document numbers count comment-only documents, like a reader
		// does; they counted the non-empty documents only.
		{
			name: "comment-only document counts", source: "in.yaml",
			doc:  "# only a comment\n---\n" + cm + "---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: off}\n",
			want: "document 3 in in.yaml (ConfigMap c): metadata.namespace: false is a boolean",
		},
		{
			name: "comment-only document counts in a List", source: "in.yaml",
			doc:  "# only a comment\n---\napiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: c, namespace: off}}\n",
			want: "document 2 in in.yaml (ConfigMap c): metadata.namespace: false",
		},
		{name: "stdin is labeled stdin", source: StdinPath, doc: cm + "---\n- a list\n", want: "document 2 in stdin is not a YAML map"},
		{name: "stdin is labeled stdin on a syntax error", source: StdinPath, doc: "a: [\n", want: "failed to parse document 1 in stdin:"},
		// "kind: List" with "items: null" was a resource without a name.
		{
			name: "List with items null", source: "in.yaml", doc: "apiVersion: v1\nkind: List\nitems: null\n",
			want: `document 1 in in.yaml (List): items is null, not a list of resources: write "items: []" for an empty List`,
		},
		{name: "List with items a map", source: "in.yaml", doc: "apiVersion: v1\nkind: List\nitems: {a: b}\n", want: "items is a map, not a list of resources"},
		// Integers beyond int64 changed silently. The line is the one in
		// the file, not in the document.
		{
			name: "big integer", source: "in.yaml", doc: "# c\n" + cm + "data:\n  x: 1\n---\n" + cm + "spec:\n  n: 123456789012345678901234567890\n",
			want: "document 2 in in.yaml: line 12: the integer 123456789012345678901234567890 would change to 1.2345678901234568e+29, it does not fit in an int64: quote it to keep it as a string",
		},
		{name: "integer beyond int64", source: "in.yaml", doc: cm + "spec: {n: 18446744073709551615}\n", want: "the integer 18446744073709551615 would change to 1.8446744073709552e+19"},
		{name: "negative integer beyond int64", source: "in.yaml", doc: cm + "spec: {n: -9223372036854775809}\n", want: "the integer -9223372036854775809 would change"},
		{name: "hex beyond int64", source: "in.yaml", doc: cm + "spec: {n: 0xFFFFFFFFFFFFFFFF}\n", want: "line 4: the integer 0xFFFFFFFFFFFFFFFF would change to 1.8446744073709552e+19"},
		{name: "octal beyond int64", source: "in.yaml", doc: cm + "spec: {n: 01777777777777777777777}\n", want: "the integer 01777777777777777777777 would change"},
		{name: "binary beyond int64", source: "in.yaml", doc: cm + "spec: {n: 0b" + strings.Repeat("1", 64) + "}\n", want: "the integer 0b1111"},
		// Just beyond int64: the float64 has the same value, but is
		// written as 9223372036854776000.
		{name: "int64 max plus one", source: "in.yaml", doc: cm + "spec: {n: 9223372036854775808}\n", want: "the integer 9223372036854775808 would change to 9223372036854776000"},
		{name: "int64 max plus one with sign", source: "in.yaml", doc: cm + "spec: {n: +9223372036854775808}\n", want: "the integer +9223372036854775808 would change"},
		{name: "hex int64 max plus one", source: "in.yaml", doc: cm + "spec: {n: 0x8000000000000000}\n", want: "the integer 0x8000000000000000 would change"},
		{name: "big integer in a list", source: "in.yaml", doc: cm + "spec: {n: [1, 99999999999999999999]}\n", want: "the integer 99999999999999999999 would change"},
		{name: "CRLF line endings", source: "in.yaml", doc: strings.ReplaceAll("# c\n---\n"+cm+"spec:\n  n: 99999999999999999999\n", "\n", "\r\n"), want: "document 2 in in.yaml: line 7: the integer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := ParseYAML([]byte(tc.doc), tc.source)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got  %v\nwant an error with %q", err, tc.want)
			}
		})
	}
}

func TestParseYAML_Numbers(t *testing.T) {
	t.Parallel()

	// Numbers that survive, and big numbers that are strings.
	doc := `apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: ns}
spec:
  int64: 9223372036854775807
  negative: -9223372036854775808
  float: 0.1
  exponent: 1e3
  # Decimals and exponents are float64 for kubectl too: accepted.
  longDecimal: 3.14159265358979323846
  generated: 0.10000000000000001
  denormal: 4.9e-324
  underflow: 1e-400
  bigExponent: 12345678901234567890e-5
  bigDecimal: 123456789012345678901234567890.5
  int53: 9007199254740993
  short: 1.5e-300
  hex: 0x7FFFFFFFFFFFFFFF
  octal: 0777777777777777777777
  underscores: 1_000_000_000_000_000
  quoted: "123456789012345678901234567890"
  single: '123456789012345678901234567890'
  block: |
    123456789012345678901234567890
  inString: abc123456789012345678901234567890
  e: version-1e400
---
# Not a resource: skipped, its numbers do not matter.
replicas: 123456789012345678901234567890
`

	resources, err := ParseYAML([]byte(doc), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	spec, _ := resources[0].Object["spec"].(map[string]any)
	if spec["quoted"] != "123456789012345678901234567890" || spec["int64"] != int64(9223372036854775807) {
		t.Fatalf("unexpected values: %v", spec)
	}
}

func TestIsList(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		doc  string
		want string // kinds and names of the resources
	}{
		{"apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: b}}\n", "ConfigMap a,ConfigMap b"},
		{"apiVersion: v1\nkind: List\nmetadata: {resourceVersion: \"\"}\nitems: []\n", ""},
		// "v1 List" is a List even with a name, like for kubectl.
		{"apiVersion: v1\nkind: List\nmetadata: {name: x}\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n", "ConfigMap a"},
		// A custom resource whose kind ends with List and that has a
		// field items was expanded as a List.
		{"apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: a, namespace: ns}\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: b}}\n", "AllowList a"},
	} {
		resources, err := ParseYAML([]byte(tc.doc), "in.yaml")

		var got []string
		for _, r := range resources {
			got = append(got, r.Unstructured().GetKind()+" "+r.Unstructured().GetName())
		}

		if err != nil || strings.Join(got, ",") != tc.want {
			t.Errorf("%q: got %v (%v), want %s", tc.doc, got, err, tc.want)
		}
	}
}
