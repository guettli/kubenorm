package normalize

import (
	"strings"
	"testing"
)

func TestParseYAMLRejectsNonStringFields(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ doc, want string }{
		{"apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: n}\n", "Secret/s: metadata.namespace: false is a boolean"},
		{"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: no}\n", "metadata.name: false is a boolean"},
		{"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, labels: {enabled: on}}\n", "metadata.labels.enabled: true is a boolean"},
		{"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, annotations: {mode: 0755}}\n", "metadata.annotations.mode: 493 is a number"},
		{"apiVersion: v1\nkind: 1\nmetadata: {name: c}\n", "kind: 1 is a number"},
	} {
		_, err := ParseYAML([]byte(tc.doc), "in.yaml")
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "in.yaml: ") {
			t.Errorf("%q: got %v, want an error with %q", tc.doc, err, tc.want)
		}
	}

	// Quoted values, null and missing fields are fine.
	for _, doc := range []string{
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: \"no\", namespace: \"n\", labels: {enabled: \"on\"}}\n",
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: null, annotations: {}}\n",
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
