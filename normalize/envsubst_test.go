package normalize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadEnvsubstPaths(t *testing.T) {
	dir := t.TempDir()
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: ns}\ndata: {k: '${KUBENORM_TEST_VAR}', s: '$HOME'}\n"
	bad := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: bad, namespace: ns}\ndata: {k: '${A:-x}'}\n"

	err := os.WriteFile(filepath.Join(dir, "cm.yaml"), []byte(cm), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = ReadEnvsubstPaths([]string{dir})
	if err == nil || !strings.Contains(err.Error(), "cm.yaml:4: variable KUBENORM_TEST_VAR is not set") {
		t.Fatalf("expected unset error, got %v", err)
	}

	t.Setenv("KUBENORM_TEST_VAR", "v")

	resources, err := ReadEnvsubstPaths([]string{dir})
	if err != nil {
		t.Fatal(err)
	}

	data, _ := resources[0].Object["data"].(map[string]any)
	if data["k"] != "v" || data["s"] != "$HOME" {
		t.Fatalf("got %v", data)
	}

	// Errors of all files are reported, each with file and line.
	err = os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte(bad), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join(dir, "unset.yaml"), []byte(strings.ReplaceAll(cm, "KUBENORM_TEST_VAR", "KUBENORM_TEST_UNSET")), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	_, err = ReadEnvsubstPaths([]string{dir})
	if err == nil || !strings.Contains(err.Error(), `bad.yaml:4: invalid placeholder "${A:-x}"`) ||
		!strings.Contains(err.Error(), "unset.yaml:4: variable KUBENORM_TEST_UNSET is not set") {
		t.Fatalf("expected both errors, got %v", err)
	}
}
