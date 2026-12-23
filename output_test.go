package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const versionLine = "# " + versionHeaderPrefix

// norm fails on an empty result, unless --allow-empty: an empty tree with
// --clean-out-dir and Flux prune deletes everything.
func TestNorm_Empty(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		stdin string
		args  []string // "OUT" is the output directory
		// setup prepares OUT, which does not exist yet.
		setup   func(t *testing.T, dir string)
		code    int
		errText string
		stdout  string // checked if code is 0, without the version header
	}{
		{name: "no input", args: []string{"norm", "-"}, code: 2, errText: "nothing written: the input has no resources; check the input and the filters, or use --allow-empty if the result may be empty.\n"},
		{name: "comments only", stdin: "# nothing\n---\n", args: []string{"norm", "-"}, code: 2, errText: "the input has no resources"},
		{name: "all filtered", stdin: deploymentYAML, args: []string{"norm", "-", "--kind", "Secret"}, code: 2, errText: "none of the 1 resources of the input is left after the filters; check"},
		{name: "new out-dir", args: []string{"norm", "-", "-o", "OUT"}, code: 2, errText: "(with --clean-out-dir and Flux prune, an empty tree deletes everything it deployed); check"},
		{name: "clean out-dir", args: []string{"norm", "-", "-o", "OUT", "--clean-out-dir"}, setup: dirWithFile("ns/ConfigMap/a.yaml"), code: 2, errText: "--allow-empty"},
		{name: "allow existing out-dir", args: []string{"norm", "-", "-o", "OUT", "--allow-existing-out-dir"}, setup: dirWithFile("ns/ConfigMap/a.yaml"), code: 2, errText: "--allow-empty"},
		{name: "kustomization", args: []string{"norm", "-", "-o", "OUT", "--clean-out-dir", "--kustomization"}, setup: dirWithFile("ns/ConfigMap/a.yaml"), code: 2, errText: "--allow-empty"},
		{name: "allow empty stdout", args: []string{"norm", "-", "--allow-empty"}},
		{name: "allow empty out-dir", args: []string{"norm", "-", "-o", "OUT", "--clean-out-dir", "--allow-empty"}, setup: dirWithFile("ns/ConfigMap/a.yaml")},
		// --check, diff and explain write no manifests.
		{name: "check", args: []string{"norm", "--check", "-"}},
		{name: "diff", args: []string{"diff", "-", "EMPTY"}},
		{name: "explain", args: []string{"explain", "-"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parent := t.TempDir()
			out := filepath.Join(parent, "out")

			if tc.setup != nil {
				tc.setup(t, out)
			}

			empty := filepath.Join(parent, "empty")
			mkdirOut(t, empty)

			before := listTree(t, parent)

			args := make([]string, len(tc.args))
			for i, a := range tc.args {
				args[i] = strings.NewReplacer("OUT", out, "EMPTY", empty).Replace(a)
			}

			code, stdout, errOut := runCLI(t, tc.stdin, args...)
			if code != tc.code || !strings.Contains(errOut, tc.errText) {
				t.Fatalf("exit %d, want %d with %q; stderr: %s", code, tc.code, tc.errText, errOut)
			}

			if code != 0 {
				if stdout != "" {
					t.Fatalf("stdout must be empty, got:\n%s", stdout)
				}

				// Nothing written, an existing out-dir is untouched.
				assertTree(t, parent, before)

				return
			}

			if tc.name == "allow empty out-dir" {
				assertTree(t, out, map[string]string{})
			}
		})
	}
}

// With --out-dir, --version-header decides where the version is written.
func TestNorm_VersionHeaderOutDir(t *testing.T) {
	t.Parallel()

	version := versionLine + getBuildVersion() + "\n"
	resource := "demo/apps_Deployment/web.yaml"

	for _, tc := range []struct {
		header string
		want   map[string]string
	}{
		{"", map[string]string{resource: version + "# generated\n" + normalizedDeployment}},
		{"per-file", map[string]string{resource: version + "# generated\n" + normalizedDeployment}},
		{"once", map[string]string{
			resource:    "# generated\n" + normalizedDeployment,
			versionFile: version + "# " + versionFileNote + "\n",
		}},
		{"none", map[string]string{resource: "# generated\n" + normalizedDeployment}},
	} {
		t.Run(tc.header, func(t *testing.T) {
			t.Parallel()

			out := filepath.Join(t.TempDir(), "out")
			args := []string{"norm", "-", "-o", out, "--comment", "generated"}

			if tc.header != "" {
				args = append(args, "--version-header", tc.header)
			}

			code, _, errOut := runCLI(t, deploymentYAML, args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, errOut)
			}

			assertTree(t, out, tc.want)
		})
	}
}

// On stdout the version is written once at the top with per-file and once.
func TestNorm_VersionHeaderStdout(t *testing.T) {
	t.Parallel()

	version := versionLine + getBuildVersion() + "\n"

	for _, tc := range []struct {
		header string
		want   string
	}{
		{"per-file", version + "# generated\n---\n" + normalizedDeployment},
		{"once", version + "# generated\n---\n" + normalizedDeployment},
		{"none", "# generated\n---\n" + normalizedDeployment},
	} {
		code, out, errOut := runCLI(t, deploymentYAML, "norm", "-", "--comment", "generated", "--version-header", tc.header)
		if code != 0 || out != tc.want {
			t.Fatalf("%s: exit %d, stderr: %s\ngot:\n%s\nwant:\n%s", tc.header, code, errOut, out, tc.want)
		}
	}
}

func TestNorm_OutputFlagErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		args    []string
		errText string
	}{
		{[]string{"norm", "-", "--version-header", "first"}, `--version-header "first": want per-file, once or none`},
		{[]string{"norm", "-", "--kustomization"}, "--kustomization needs --out-dir"},
		{[]string{"norm", "--check", "-", "--kustomization"}, "--kustomization needs --out-dir"},
	} {
		code, _, errOut := runCLI(t, deploymentYAML, tc.args...)
		if code != 2 || !strings.Contains(errOut, tc.errText) {
			t.Errorf("%v: exit %d, want 2 with %q; stderr: %s", tc.args, code, tc.errText, errOut)
		}
	}
}

// The version file and the kustomization are no resources when kubenorm
// reads the tree back: norm, --check, diff and duplicates see the
// resources only.
func TestNorm_OwnFilesReadBack(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	other := filepath.Join(dir, "other")

	input := deploymentYAML + "---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: demo}\n"

	code, _, errOut := runCLI(t, input, "norm", "-", "-o", out, "--version-header=once", "--kustomization", "-v")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	for _, f := range []string{versionFile, kustomizationFile, "demo/ConfigMap/c.yaml", "demo/apps_Deployment/web.yaml"} {
		if !strings.Contains(errOut, "Written: "+out+"/"+f+"\n") {
			t.Errorf("-v does not list %s: %s", f, errOut)
		}
	}

	assertFile(t, filepath.Join(out, kustomizationFile), wantKustomization("demo/ConfigMap/c.yaml", "demo/apps_Deployment/web.yaml"))

	// The same resources with a version header in every file.
	code, _, errOut = runCLI(t, input, "norm", "-", "-o", other)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	code, stdout, errOut := runCLI(t, "", "norm", out, "--version-header=none")
	if code != 0 || strings.Count(stdout, "---\n") != 2 || errOut != "" {
		t.Fatalf("norm: exit %d, stderr: %s\n%s", code, errOut, stdout)
	}

	for _, args := range [][]string{
		{"norm", "--check", out},
		{"diff", out, other},
		{"duplicates", out},
	} {
		code, stdout, errOut = runCLI(t, "", args...)
		if code != 0 || errOut != "" {
			t.Errorf("%v: exit %d, stderr: %s\n%s", args, code, errOut, stdout)
		}
	}

	// --allow-existing-out-dir: the version file of another version and
	// the kustomization of an earlier run are fine; --clean-out-dir
	// replaces both, or removes them.
	writeFile(t, filepath.Join(out, versionFile), versionLine+"v0.0.1\n# "+versionFileNote+"\n")

	code, _, errOut = runCLI(t, input, "norm", "-", "-o", out, "--version-header=once", "--kustomization", "--allow-existing-out-dir")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	code, _, errOut = runCLI(t, input, "norm", "-", "-o", out, "--kind", "ConfigMap", "--clean-out-dir")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	tree := listTree(t, out)
	if len(tree) != 1 || tree["demo/ConfigMap/c.yaml"] == "" {
		t.Fatalf("--clean-out-dir left: %v", tree)
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if string(data) != want {
		t.Fatalf("%s: got:\n%s\nwant:\n%s", path, data, want)
	}
}

// --allow-existing-out-dir --kustomization into a missing directory writes
// the kustomization too, as -v says.
func TestNorm_KustomizationAllowExistingNewDir(t *testing.T) {
	t.Parallel()

	out := filepath.Join(t.TempDir(), "new")

	code, _, errOut := runCLI(t, deploymentYAML, "norm", "-", "-o", out, "--allow-existing-out-dir", "--kustomization", "-v")
	if code != 0 || !strings.Contains(errOut, "Written: "+out+"/"+kustomizationFile+"\n") {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	assertFile(t, filepath.Join(out, kustomizationFile), wantKustomization("demo/apps_Deployment/web.yaml"))
}

// A namespace with the name of a file that norm writes is an error that
// names the resource, not a failed mkdir.
func TestNorm_NamespaceIsOwnFile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		ns, flag string
	}{
		{kustomizationFile, "--kustomization"},
		{versionFile, "--version-header=once"},
	} {
		out := filepath.Join(t.TempDir(), "out")
		input := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: " + tc.ns + "}\n"

		code, _, errOut := runCLI(t, input, "norm", "-", "-o", out, tc.flag)

		want := "ConfigMap " + tc.ns + "/c from stdin: its namespace \"" + tc.ns + "\" is the name of a file that norm writes into --out-dir"
		if code != 2 || !strings.Contains(errOut, want) {
			t.Errorf("%s: exit %d, want 2 with %q; stderr: %s", tc.flag, code, want, errOut)
		}
	}
}
