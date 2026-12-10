package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDuplicates(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	unitA := filepath.Join(dir, "a", "demo", "apps_Deployment", "web.yaml")
	unitB := filepath.Join(dir, "b", "demo", "apps_Deployment", "web.yaml")

	writeFile(t, unitA, deploymentYAML)
	writeFile(t, unitB, deploymentYAML)
	// Not a resource: kustomize files next to the rendered tree are ignored.
	writeFile(t, filepath.Join(dir, "kustomization.yaml"), "resources:\n- a\n- b\n")

	code, out, errOut := runCLI(t, "", "duplicates", dir)
	if code != 1 {
		t.Fatalf("expected exit 1, got %d: %s", code, errOut)
	}

	want := "demo/apps_Deployment/web.yaml\n  " + unitA + "\n  " + unitB + "\n"
	if out != want || !strings.Contains(errOut, "duplicates: 1") {
		t.Fatalf("stdout:\n%s\nwant:\n%s\nstderr:\n%s", out, want, errOut)
	}

	code, out, errOut = runCLI(t, "", "duplicates", filepath.Join(dir, "a"))
	if code != 0 || out != "" {
		t.Fatalf("expected exit 0 and no output, got %d: %s %s", code, out, errOut)
	}
}

func TestDuplicates_Stdin(t *testing.T) {
	t.Parallel()

	code, out, _ := runCLI(t, normalizedDeployment+"---\n"+normalizedDeployment, "duplicates", "-")
	if code != 1 || out != "demo/apps_Deployment/web.yaml\n"+strings.Repeat("  stdin\n", 2) {
		t.Fatalf("exit %d, stdout:\n%s", code, out)
	}
}
