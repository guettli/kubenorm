package normalize

import (
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestRedactSecretsDropsCopyAnnotations(t *testing.T) {
	t.Parallel()

	const value = "fixture-redact-copy-annotations"

	for _, noConfig := range []bool{true, false} {
		obj := map[string]any{
			"apiVersion": "v1",
			"kind":       kindSecret,
			"metadata": map[string]any{
				"name":      "s",
				"namespace": "default",
				"annotations": map[string]any{
					"kubectl.kubernetes.io/last-applied-configuration": `{"data":{"p":"` + value + `"}}`,
					"objectset.rio.cattle.io/applied":                  "H4sI-" + value,
					"kapp.k14s.io/original":                            `{"stringData":{"p":"` + value + `"}}`,
					"example.com/keep":                                 "yes",
				},
			},
			"stringData": map[string]any{"p": value},
		}

		opts := &Options{RedactSecrets: true}

		if !noConfig {
			cfg, err := LoadConfig(true, "")
			if err != nil {
				t.Fatal(err)
			}

			opts.Config = cfg
		}

		err := opts.Normalize(obj)
		if err != nil {
			t.Fatal(err)
		}

		out, err := yaml.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}

		if strings.Contains(string(out), value) {
			t.Fatalf("noConfig=%v: secret value leaked:\n%s", noConfig, out)
		}

		if !strings.Contains(string(out), "example.com/keep") {
			t.Fatalf("noConfig=%v: unrelated annotation removed:\n%s", noConfig, out)
		}
	}
}
