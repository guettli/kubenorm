package normalize

import (
	"path/filepath"
	"strings"
	"testing"
)

const templateCM = `{% for app in values.apps %}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ app.name }}
  namespace: {{ env("NS") }}
data:
  replicas: "{{ app.replicas }}"
  html: "<b>&</b>"
{% include "_extra.tpl" %}
{% endfor %}
`

func TestReadTemplates(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "cm.yaml"), templateCM)
	// Not *.yaml: read only via include.
	writeTestFile(t, filepath.Join(dir, "_extra.tpl"), "  extra: {{ app.name|upper }}\n")
	writeTestFile(t, filepath.Join(dir, "values.yaml"), "apps: [{name: a, replicas: 2}]\n")
	writeTestFile(t, filepath.Join(dir, "values2.yaml"), "apps: [{name: b, replicas: 3}, {name: c, replicas: 1}]\n")

	values, err := ReadTemplateValues([]string{filepath.Join(dir, "values.yaml"), filepath.Join(dir, "values2.yaml")})
	if err != nil {
		t.Fatal(err)
	}

	resources, err := ReadTemplates([]string{filepath.Join(dir, "cm.yaml")}, nil, TemplateContext{Values: values, LookupEnv: lookupVars(map[string]string{"NS": "demo"})})
	if err != nil {
		t.Fatal(err)
	}

	if len(resources) != 2 {
		t.Fatalf("got %d resources", len(resources))
	}

	u := resources[0].Unstructured()
	if u.GetName() != "b" || u.GetNamespace() != "demo" {
		t.Fatalf("got %s/%s", u.GetNamespace(), u.GetName())
	}

	data, _ := resources[0].Object["data"].(map[string]any)
	// No autoescaping; numbers of the values render as integers.
	if data["html"] != "<b>&</b>" || data["replicas"] != "3" || data["extra"] != "B" {
		t.Fatalf("got %v", data)
	}
}

func TestReadTemplates_Errors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "unset.yaml"), "a: 1\nb: {{ env(\"NOPE\") }}\n")
	writeTestFile(t, filepath.Join(dir, "syntax.yaml"), "x: {{ values.a| }}\n")
	writeTestFile(t, filepath.Join(dir, "include.yaml"), "x: {% include \"_bad.tpl\" %}\n")
	writeTestFile(t, filepath.Join(dir, "_bad.tpl"), "\n{{ 1 + }}\n")
	writeTestFile(t, filepath.Join(dir, "broken.yaml"), "a: {{ values.v }}\n")

	_, err := ReadTemplates([]string{dir}, nil, TemplateContext{Values: map[string]any{"v": "x: y"}, LookupEnv: lookupVars(nil)})
	if err == nil {
		t.Fatal("expected an error")
	}

	for _, want := range []string{
		filepath.Join(dir, "unset.yaml") + ":2:", "environment variable NOPE is not set",
		filepath.Join(dir, "syntax.yaml") + ":1:17:",
		filepath.Join(dir, "_bad.tpl") + ":2:",
		"broken.yaml", "after rendering the template",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestReadTemplates_Overlap(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "cm.yaml"), "a: 1\n")

	_, err := ReadTemplates([]string{dir}, []string{filepath.Join(dir, "cm.yaml")}, TemplateContext{})
	if err == nil || !strings.Contains(err.Error(), "read both as an input and as a template") {
		t.Fatalf("got %v", err)
	}
}

func TestReadTemplateValues(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "dup.yaml"), "a: 1\na: 2\n")
	writeTestFile(t, filepath.Join(dir, "list.yaml"), "- a\n")

	for _, f := range []string{"dup.yaml", "list.yaml", "missing.yaml"} {
		_, err := ReadTemplateValues([]string{filepath.Join(dir, f)})
		if err == nil {
			t.Errorf("%s: expected an error", f)
		}
	}
}
