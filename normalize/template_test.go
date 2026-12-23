package normalize

import (
	"os"
	"path/filepath"
	"runtime"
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
	writeTestFile(t, filepath.Join(dir, "cm.yaml.j2"), templateCM)
	// Not *.yaml: read only via include. Not escaped in an include either.
	writeTestFile(t, filepath.Join(dir, "_extra.tpl"), "  extra: {{ app.name|upper }}\n  esc: \"{{ values.esc }}\"\n")
	writeTestFile(t, filepath.Join(dir, "values.yaml"), "apps: [{name: a, replicas: 2}]\nesc: '<&>'\n")
	writeTestFile(t, filepath.Join(dir, "values2.yaml"), "apps: [{name: b, replicas: 3}, {name: c, replicas: 1}]\n")

	values, err := ReadTemplateValues([]string{filepath.Join(dir, "values.yaml"), filepath.Join(dir, "values2.yaml")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	resources, err := ReadTemplates([]string{filepath.Join(dir, "cm.yaml.j2")}, nil, TemplateContext{Values: values, LookupEnv: lookupVars(map[string]string{"NS": "demo"})})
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
	if data["html"] != "<b>&</b>" || data["esc"] != "<&>" || data["replicas"] != "3" || data["extra"] != "B" {
		t.Fatalf("got %v", data)
	}
}

// renderString renders one template file with values (YAML) and returns
// the output.
func renderString(t *testing.T, files map[string]string, valuesYAML string) (string, error) {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o750)
		if err != nil {
			t.Fatal(err)
		}

		writeTestFile(t, filepath.Join(dir, name), content)
	}

	writeTestFile(t, filepath.Join(dir, "values"), valuesYAML)

	values, err := ReadTemplateValues([]string{filepath.Join(dir, "values")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(dir, "tpl")

	out, err := renderTemplateFile(filepath.Join(root, "main.yaml.j2"), root, TemplateContext{Values: values})
	if err != nil {
		return "", err
	}

	return string(out), nil
}

func TestRenderTemplate_Values(t *testing.T) {
	t.Parallel()

	got, err := renderString(t, map[string]string{
		"tpl/main.yaml.j2": "{{ values.i }} {{ values.i + 1 }} {{ values.f }} {{ values.g }} {{ values.d }} {{ values.b }} {{ values.l }} {{ values.m }} {{ values.s }}\n" +
			"{% if values.b %}yes{% endif %} {% if values.f > 0.5 %}big{% endif %} {% for x in values.l %}[{{ x }}]{% endfor %}\n",
	}, "i: 2\nf: 1.0\ng: 0.1\nd: 2024-01-01\nb: true\nl: [a, 1]\nm: {k: v}\ns: 'x'\n")
	if err != nil {
		t.Fatal(err)
	}

	want := `2 3 1.0 0.1 2024-01-01 true ["a",1] {"k":"v"} x
yes big [a][1]
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderTemplate_WhitespaceControl(t *testing.T) {
	t.Parallel()

	got, err := renderString(t, map[string]string{
		"tpl/main.yaml.j2": "conf: |\n  a=1\n  {%- if true %}\n  b=2\n  {%- endif %}\n  c=3\n",
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	if want := "conf: |\n  a=1\n  b=2\n  c=3\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRenderTemplate_ExtendsImportNested(t *testing.T) {
	t.Parallel()

	got, err := renderString(t, map[string]string{
		"tpl/main.yaml.j2":       "{% extends \"base/base.tpl\" %}{% block body %}b: {% import \"base/macros.tpl\" q %}{{ q(\"x\") }}{% endblock %}",
		"tpl/base/base.tpl":      "a: 1\n{% block body %}{% endblock %}\n{% include \"inner.tpl\" %}",
		"tpl/base/inner.tpl":     "c: 3\n",
		"tpl/base/macros.tpl":    "{% macro q(s) export %}'{{ s }}'{% endmacro %}",
		"tpl/base/unused.ignore": "",
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	if want := "a: 1\nb: 'x'\nc: 3\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRenderTemplate_Rejects(t *testing.T) {
	t.Parallel()

	type rejectCase struct {
		files map[string]string
		want  []string
	}

	cases := map[string]rejectCase{
		"outside root": {
			files: map[string]string{"tpl/main.yaml.j2": "{% include \"../secret\" %}", "secret": "x"},
			want:  []string{"main.yaml.j2:1:", "is outside of the template directory"},
		},
		"absolute": {
			files: map[string]string{"tpl/main.yaml.j2": "{% include \"/etc/hostname\" %}"},
			want:  []string{"main.yaml.j2:1:", "is outside of the template directory"},
		},
		"ssi": {
			files: map[string]string{"tpl/main.yaml.j2": "{% ssi \"/etc/hostname\" %}"},
			want:  []string{"main.yaml.j2:1:", "ssi"},
		},
		"missing include": {
			files: map[string]string{"tpl/main.yaml.j2": "a: 1\n{% include \"nope.tpl\" %}"},
			want:  []string{"tpl/main.yaml.j2:2:", "unable to resolve template"},
		},
		"error two includes deep": {
			files: map[string]string{
				"tpl/main.yaml.j2":  "{% include \"sub/outer.tpl\" %}",
				"tpl/sub/outer.tpl": "x\n{% include \"inner.tpl\" %}",
				"tpl/sub/inner.tpl": "\n\n{{ 1 + }}",
			},
			want: []string{"tpl/sub/inner.tpl:3:"},
		},
	}

	if runtime.GOOS == "windows" {
		cases["rooted with backslash"] = rejectCase{
			files: map[string]string{"tpl/main.yaml.j2": "{% include \"\\\\Windows\\\\win.ini\" %}"},
			want:  []string{"main.yaml.j2:1:", "is outside of the template directory"},
		}
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := renderString(t, tc.files, "")
			if err == nil {
				t.Fatal("expected an error")
			}

			for _, w := range tc.want {
				// The error names template files by OS path.
				w = filepath.FromSlash(w)
				if !strings.Contains(err.Error(), w) {
					t.Errorf("missing %q in: %v", w, err)
				}
			}
		})
	}
}

func TestReadTemplates_Errors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "unset.yaml.j2"), "a: 1\nb: {{ env(\"NOPE\") }}\n")
	writeTestFile(t, filepath.Join(dir, "syntax.yaml.j2"), "x: {{ values.a| }}\n")
	writeTestFile(t, filepath.Join(dir, "include.yaml.j2"), "x: {% include \"_bad.tpl\" %}\n")
	writeTestFile(t, filepath.Join(dir, "_bad.tpl"), "\n{{ 1 + }}\n")
	writeTestFile(t, filepath.Join(dir, "broken.yaml.j2"), "a: {{ values.v }}\n")

	_, err := ReadTemplates([]string{dir}, nil, TemplateContext{Values: map[string]any{"v": "x: y"}, LookupEnv: lookupVars(nil)})
	if err == nil {
		t.Fatal("expected an error")
	}

	for _, want := range []string{
		filepath.Join(dir, "unset.yaml.j2") + ":2:", "environment variable NOPE is not set",
		filepath.Join(dir, "syntax.yaml.j2") + ":1:17:",
		filepath.Join(dir, "_bad.tpl") + ":2:",
		"broken.yaml.j2", "after rendering the template",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestReadTemplates_Overlap(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "cm.yaml.j2"), "a: 1\n")

	// A template as an input, given directly or in a directory: forgetting
	// --template must not drop its resources silently.
	for _, input := range []string{filepath.Join(dir, "cm.yaml.j2"), dir} {
		_, err := ReadTemplates([]string{dir}, []string{input}, TemplateContext{})
		if err == nil || !strings.Contains(err.Error(), "cm.yaml.j2 is a template, read it with --template-dir") {
			t.Fatalf("%s: got %v", input, err)
		}

		_, err = ReadPaths([]string{input}, nil)
		if err == nil || !strings.Contains(err.Error(), "is a template") {
			t.Fatalf("%s: got %v", input, err)
		}
	}

	_, err := ReadTemplates([]string{StdinPath}, nil, TemplateContext{})
	if err == nil || !strings.Contains(err.Error(), "stdin") {
		t.Fatalf("got %v", err)
	}
}

func TestReadTemplates_Names(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "a.yml.j2"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a, namespace: ns}\n")
	writeTestFile(t, filepath.Join(dir, "_partial.j2"), "{{ nope(\"not rendered on its own\") }}")
	writeTestFile(t, filepath.Join(dir, "notes.txt"), "ignored")

	resources, err := ReadTemplates([]string{dir}, nil, TemplateContext{})
	if err != nil || len(resources) != 1 {
		t.Fatalf("got %d resources, %v", len(resources), err)
	}

	// A file given directly needs the suffix too.
	_, err = ReadTemplates([]string{filepath.Join(dir, "notes.txt")}, nil, TemplateContext{})
	if err == nil || !strings.Contains(err.Error(), "the name must end with .yaml.j2 or .yml.j2") {
		t.Fatalf("got %v", err)
	}

	// A plain manifest in a template directory would be dropped silently.
	err = os.MkdirAll(filepath.Join(dir, "sub"), 0o750)
	if err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(dir, "sub", "plain.yaml"), "a: 1\n")

	_, err = ReadTemplates([]string{dir}, nil, TemplateContext{})
	if err == nil || !strings.Contains(err.Error(), "plain.yaml: not a template") {
		t.Fatalf("got %v", err)
	}
}

func TestReadTemplateValues(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "dup.yaml"), "a: 1\na: 2\n")
	writeTestFile(t, filepath.Join(dir, "list.yaml"), "- a\n")
	writeTestFile(t, filepath.Join(dir, "multi.yaml"), "a: 1\n---\nb: 2\n")
	writeTestFile(t, filepath.Join(dir, "empty.yaml"), "")
	writeTestFile(t, filepath.Join(dir, "null.yaml"), "~\n")

	for _, f := range []string{"dup.yaml", "list.yaml", "multi.yaml", "missing.yaml"} {
		_, err := ReadTemplateValues([]string{filepath.Join(dir, f)}, nil)
		if err == nil {
			t.Errorf("%s: expected an error", f)
		}
	}

	for _, f := range []string{"empty.yaml", "null.yaml"} {
		v, err := ReadTemplateValues([]string{filepath.Join(dir, f)}, nil)
		if err != nil || len(v) != 0 {
			t.Errorf("%s: got %v, %v", f, v, err)
		}
	}

	_, err := ReadTemplateValues([]string{filepath.Join(dir, "empty.yaml")}, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "as template values") {
		t.Errorf("expected an overlap error, got %v", err)
	}
}

func TestReadTemplates_Layout(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	err := os.MkdirAll(filepath.Join(dir, "sub"), 0o750)
	if err != nil {
		t.Fatal(err)
	}

	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: NAME, namespace: ns}\n"
	writeTestFile(t, filepath.Join(dir, "sub", "inc.yaml.j2"), strings.Replace(cm, "NAME", "inc", 1)+"{% include \"../_p.j2\" %}")
	writeTestFile(t, filepath.Join(dir, "_p.j2"), "data: {a: b}\n")
	writeTestFile(t, filepath.Join(dir, "UPPER.YAML.J2"), strings.Replace(cm, "NAME", "upper", 1))
	// Read in another way: allowed next to the templates.
	writeTestFile(t, filepath.Join(dir, "values.yaml"), "a: 1\n")

	other := []string{filepath.Join(dir, "values.yaml")}

	// The wider root counts, in both orders.
	for _, paths := range [][]string{
		{filepath.Join(dir, "sub", "inc.yaml.j2"), dir},
		{dir, filepath.Join(dir, "sub", "inc.yaml.j2")},
	} {
		resources, err := ReadTemplates(paths, other, TemplateContext{})
		if err != nil || len(resources) != 2 {
			t.Fatalf("%v: got %d resources, %v", paths, len(resources), err)
		}
	}

	_, err = ReadTemplates([]string{dir}, nil, TemplateContext{})
	if err == nil || !strings.Contains(err.Error(), "values.yaml: not a template") {
		t.Fatalf("got %v", err)
	}

	empty := t.TempDir()

	_, err = ReadTemplates([]string{empty}, nil, TemplateContext{})
	if err == nil || !strings.Contains(err.Error(), "contains no templates") {
		t.Fatalf("got %v", err)
	}
}
