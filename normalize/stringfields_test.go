package normalize

import (
	"strings"
	"testing"
)

func TestParseYAMLRejectsNonStringFields(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ doc, want string }{
		{
			"apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: n}\n",
			"document 1 in in.yaml (Secret s): metadata.namespace: false is a boolean, not a string: quote it (YAML 1.1",
		},
		{
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: no}\n",
			"document 1 in in.yaml (ConfigMap): metadata.name: false is a boolean",
		},
		{"apiVersion: v1\nkind: Pod\nmetadata: {generateName: off}\n", "metadata.generateName: false is a boolean"},
		{"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, labels: {enabled: on}}\n", "metadata.labels.enabled: true is a boolean"},
		{
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, annotations: {mode: 0755}}\n",
			"metadata.annotations.mode: 493 is a number, not a string: quote it",
		},
		{"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, annotations: {a: {b: c}}}\n", "metadata.annotations.a: map[b:c] is a map, not a string"},
		{"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, labels: [a]}\n", "metadata.labels: [a] is a list, not a map"},
		{"apiVersion: 1\nkind: ConfigMap\nmetadata: {name: c}\n", "apiVersion: 1 is a number"},
		{"apiVersion: v1\nkind: n\nmetadata: {name: c}\n", "document 1 in in.yaml (c): kind: false is a boolean"},
		// The second document; an item of a List has the number of the List.
		{
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: ok}\n---\napiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: c, namespace: off}}\n",
			"document 2 in in.yaml (ConfigMap c): metadata.namespace: false",
		},
		// An invalid kind of a typed list item is reported, not replaced.
		{"apiVersion: v1\nkind: SecretList\nitems:\n- {kind: n, metadata: {name: s}}\n", "kind: false is a boolean"},
	} {
		_, err := ParseYAML([]byte(tc.doc), "in.yaml")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q:\ngot  %v\nwant an error with %q", tc.doc, err, tc.want)
		}
	}

	_, err := ParseYAML([]byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: n}\n"), StdinPath)
	if err == nil || !strings.HasPrefix(err.Error(), "document 1 in stdin (ConfigMap c): ") {
		t.Errorf("stdin: got %v", err)
	}

	// Quoted values, null, missing fields and values-like files without
	// kind and apiVersion are fine.
	for _, doc := range []string{
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: \"no\", namespace: \"n\", labels: {enabled: \"on\"}}\n",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: null, annotations: {}, labels: ~}\n",
		"metadata: {labels: {enabled: true}}\n",
		"metadata: {labels: {a: b c}}\n",
	} {
		_, err := ParseYAML([]byte(doc), "in.yaml")
		if err != nil {
			t.Errorf("%q: unexpected error %v", doc, err)
		}
	}

	// SOPS-encrypted documents are not checked: they are not normalized.
	sops := "apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: n}\nsops: {mac: x}\n"

	resources, err := ParseYAML([]byte(sops), "in.yaml")
	if err != nil || len(resources) != 1 || !resources[0].SOPSEncrypted {
		t.Fatalf("expected the SOPS document, got %v, %v", resources, err)
	}
}
