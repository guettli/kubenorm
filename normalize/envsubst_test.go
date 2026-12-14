package normalize

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lookupVars(m map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := m[name]

		return v, ok
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

const envsubstCM = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: NAME, namespace: ns}\ndata: {k: '${VAR}', s: '$HOME'}\n"

func TestReadPathsEnvsubst(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "cm.yaml"), strings.Replace(envsubstCM, "NAME", "cm", 1))

	stdin := strings.NewReader("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: from-stdin, namespace: ns}\n")

	resources, err := ReadPathsEnvsubst([]string{StdinPath}, []string{dir}, lookupVars(map[string]string{"VAR": "v"}), stdin)
	if err != nil {
		t.Fatal(err)
	}

	if len(resources) != 2 || resources[0].Unstructured().GetName() != "from-stdin" {
		t.Fatalf("got %d resources", len(resources))
	}

	data, _ := resources[1].Object["data"].(map[string]any)
	if data["k"] != "v" || data["s"] != "$HOME" {
		t.Fatalf("got %v", data)
	}
}

func TestReadPathsEnvsubst_ErrorsOfAllFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "unset.yaml"), strings.Replace(envsubstCM, "NAME", "unset", 1))
	writeTestFile(t, filepath.Join(dir, "bad.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: bad, namespace: ns}\ndata: {k: '${A:-x}'}\n")

	// Stdin must not be read: an error comes before.
	_, err := ReadPathsEnvsubst([]string{StdinPath}, []string{dir}, lookupVars(nil), panickingReader{})
	if err == nil || !strings.Contains(err.Error(), `bad.yaml:4: invalid placeholder "${A:-x}"`) ||
		!strings.Contains(err.Error(), "unset.yaml:4: variable VAR is not set") {
		t.Fatalf("expected both errors, got %v", err)
	}

	if strings.Contains(err.Error(), ":4: line 4") {
		t.Fatalf("line number twice: %v", err)
	}
}

func TestReadPathsEnvsubst_BrokenYAMLAfterSubstitution(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "cm.yaml"), "a: ${VAR}\n")

	_, err := ReadPathsEnvsubst(nil, []string{dir}, lookupVars(map[string]string{"VAR": "b: c"}), nil)
	if err == nil || !strings.Contains(err.Error(), "(after envsubst)") {
		t.Fatalf("got %v", err)
	}
}

func TestReadPathsEnvsubst_Overlap(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sub := filepath.Join(dir, "subst")

	err := os.Mkdir(sub, 0o755)
	if err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(sub, "cm.yaml"), strings.Replace(envsubstCM, "NAME", "cm", 1))

	_, err = ReadPathsEnvsubst([]string{dir}, []string{sub}, lookupVars(map[string]string{"VAR": "v"}), nil)
	if err == nil || !strings.Contains(err.Error(), "is read both as an input and via envsubst") {
		t.Fatalf("got %v", err)
	}
}

type panickingReader struct{}

func (panickingReader) Read([]byte) (int, error) {
	panic("stdin must not be read")
}
