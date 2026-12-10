package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const widgetCRDYAML = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names:
    kind: Widget
    plural: widgets
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
  - name: v1beta1
    served: true
    storage: false
`

func TestAPIVersions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "crds", "widget.yaml"), widgetCRDYAML)
	writeFile(t, filepath.Join(dir, "crds", "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n")

	code, out, errOut := runCLI(t, "", "api-versions", filepath.Join(dir, "crds"))
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	want := "example.com/v1,example.com/v1/Widget,example.com/v1beta1,example.com/v1beta1/Widget\n"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}

	code, out, errOut = runCLI(t, widgetCRDYAML, "api-versions", "-", "--separator", " ")
	if code != 0 || out != strings.ReplaceAll(want, ",", " ") {
		t.Fatalf("exit %d, got %q: %s", code, out, errOut)
	}
}

func TestAPIVersions_NoCRDs(t *testing.T) {
	t.Parallel()

	code, out, errOut := runCLI(t, deploymentYAML, "api-versions", "-")
	if code != 0 || out != "" || !strings.Contains(errOut, "no served versions") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
