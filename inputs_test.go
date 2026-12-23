package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	noNamespaceDeploy = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: chart-deploy\n"
	noNamespaceCM     = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: other-cm\n"
)

// --input-namespace sets the namespace of one input; it wins over
// --add-namespace-if-missing, which applies to the other inputs.
func TestNorm_InputNamespace(t *testing.T) {
	dir := t.TempDir()
	chart := filepath.Join(dir, "chart.yaml")
	writeFile(t, chart, noNamespaceDeploy)

	other := filepath.Join(dir, "other")
	writeFile(t, filepath.Join(other, "cm.yaml"), noNamespaceCM)
	writeFile(t, filepath.Join(other, "sub", "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: sub-cm\n")
	envsubst := filepath.Join(dir, "envsubst")
	writeFile(t, filepath.Join(envsubst, "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: env-cm\n")
	templates := filepath.Join(dir, "templates")
	writeFile(t, filepath.Join(templates, "cm.yaml.j2"), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: tpl-cm\n")

	for _, tc := range []struct {
		name     string
		stdin    string
		args     []string
		wantCode int
		want     []string
	}{
		{
			name: "file and default",
			args: []string{chart, "--static-dir", other, "--input-namespace", chart + "=chart-ns", "--add-namespace-if-missing", "all"},
			want: []string{"chart-ns/apps_Deployment/chart-deploy.yaml", "all/ConfigMap/other-cm.yaml", "all/ConfigMap/sub-cm.yaml"},
		},
		{
			name: "without default the others keep no namespace",
			args: []string{chart, other, "--input-namespace", chart + "=chart-ns"},
			want: []string{"chart-ns/apps_Deployment/chart-deploy.yaml", "_cluster/ConfigMap/other-cm.yaml"},
		},
		{
			name:  "stdin",
			stdin: noNamespaceDeploy,
			args:  []string{"-", other, "--input-namespace", "-=chart-ns", "--add-namespace-if-missing", "all"},
			want:  []string{"chart-ns/apps_Deployment/chart-deploy.yaml", "all/ConfigMap/other-cm.yaml"},
		},
		{
			name: "directory flag with trailing slash",
			args: []string{chart, "--static-dir", other + "/", "--input-namespace", other + "=dir-ns"},
			want: []string{"_cluster/apps_Deployment/chart-deploy.yaml", "dir-ns/ConfigMap/other-cm.yaml", "dir-ns/ConfigMap/sub-cm.yaml"},
		},
		{
			name:     "a file of two inputs with different namespaces",
			args:     []string{other, filepath.Join(other, "sub"), "--input-namespace", other + "=outer", "--input-namespace", filepath.Join(other, "sub") + "=inner"},
			wantCode: 2,
			want:     []string{filepath.Join(other, "sub", "cm.yaml") + " is read via " + other + " and via " + filepath.Join(other, "sub") + ", with different --input-namespace"},
		},
		{
			name: "a file of two inputs with the same namespace",
			args: []string{other, filepath.Join(other, "sub"), "--input-namespace", other + "=same", "--input-namespace", filepath.Join(other, "sub") + "=same"},
			want: []string{"same/ConfigMap/other-cm.yaml", "same/ConfigMap/sub-cm.yaml"},
		},
		{
			name:     "a normalized directory",
			args:     []string{"--normalized-dir", other, "--input-namespace", other + "=x"},
			wantCode: 2,
			want:     []string{"is a --normalized-dir"},
		},
		{
			name: "envsubst and template directories",
			args: []string{"--envsubst-dir", envsubst, "--template-dir", templates, "--input-namespace", envsubst + "=env-ns", "--input-namespace", templates + "=tpl-ns"},
			want: []string{"env-ns/ConfigMap/env-cm.yaml", "tpl-ns/ConfigMap/tpl-cm.yaml"},
		},
		{
			name: "explicit namespaces stay",
			args: []string{"--static-dir", other, "--input-namespace", other + "=dir-ns", "--namespaces", "dir-ns"},
			want: []string{"dir-ns/ConfigMap/other-cm.yaml"},
		},
		{
			name:     "not an input",
			args:     []string{chart, "--input-namespace", other + "=x"},
			wantCode: 2,
			want:     []string{other + " is not an input"},
		},
		{
			name:     "absolute and relative differ",
			args:     []string{chart, "--input-namespace", "chart.yaml=x"},
			wantCode: 2,
			want:     []string{"chart.yaml is not an input"},
		},
		{
			name:     "given twice",
			args:     []string{chart, "--input-namespace", chart + "=a", "--input-namespace", chart + "=b"},
			wantCode: 2,
			want:     []string{"is given twice"},
		},
		{
			name:     "no equals sign",
			args:     []string{chart, "--input-namespace", chart},
			wantCode: 2,
			want:     []string{"want PATH=NAMESPACE"},
		},
		{
			name:     "invalid namespace",
			args:     []string{chart, "--input-namespace", chart + "=Bad_NS"},
			wantCode: 2,
			want:     []string{`invalid namespace "Bad_NS"`},
		},
		{
			name:     "overwrite-namespace",
			args:     []string{chart, "--input-namespace", chart + "=a", "--overwrite-namespace", "b"},
			wantCode: 2,
			want:     []string{"--input-namespace and --overwrite-namespace are mutually exclusive"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")

			code, stdout, errOut := runCLI(t, tc.stdin, append([]string{"norm", "-o", out}, tc.args...)...)
			if code != tc.wantCode {
				t.Fatalf("exit %d, want %d:\n%s%s", code, tc.wantCode, stdout, errOut)
			}

			for _, want := range tc.want {
				if tc.wantCode != 0 {
					if !strings.Contains(errOut, want) {
						t.Errorf("stderr does not contain %q:\n%s", want, errOut)
					}

					continue
				}

				_, err := os.Stat(filepath.Join(out, want))
				if err != nil {
					t.Errorf("%s: %v\n%s", want, err, errOut)
				}
			}

			if strings.Contains(errOut, "matches no resource") {
				t.Errorf("unexpected warning:\n%s", errOut)
			}
		})
	}
}

// norm --check and explain apply --input-namespace too.
func TestInputNamespace_CheckAndExplain(t *testing.T) {
	dir := t.TempDir()
	chart := filepath.Join(dir, "chart.yaml")
	writeFile(t, chart, noNamespaceDeploy)

	code, stdout, errOut := runCLI(t, "", "norm", "--check", chart, "--input-namespace", chart+"=chart-ns")
	if code != 1 || !strings.Contains(stdout, "+  namespace: chart-ns") {
		t.Fatalf("check: exit %d:\n%s%s", code, stdout, errOut)
	}

	code, stdout, errOut = runCLI(t, "", "explain", chart, "--input-namespace", chart+"=chart-ns")
	if code != 0 || !strings.Contains(stdout, `+ metadata.namespace: "chart-ns"  [--input-namespace]`) {
		t.Fatalf("explain: exit %d:\n%s%s", code, stdout, errOut)
	}
}

// --normalized-dir is read like --static-dir, but fails, and writes
// nothing, if a resource in it is not normalized with the flags, config
// and CRDs of the call.
func TestNorm_NormalizedDir(t *testing.T) {
	dir, normalized, notNormalized, crdFlags := normalizedDirs(t)

	noNamespace := filepath.Join(dir, "no-namespace")
	writeFile(t, filepath.Join(noNamespace, "cm.yaml"), noNamespaceCM)

	for _, tc := range []struct {
		name      string
		stdin     string
		args      []string
		wantCode  int
		wantErr   []string
		wantFiles []string
	}{
		{
			name:      "normalized, with other inputs",
			stdin:     noNamespaceDeploy,
			args:      append([]string{"-", "--input-namespace", "-=chart-ns", "--normalized-dir", normalized}, crdFlags...),
			wantFiles: []string{"ns/example.com_Widget/w.yaml", "chart-ns/apps_Deployment/chart-deploy.yaml"},
		},
		{
			name:      "CRD from another input of the same call",
			args:      []string{filepath.Join(dir, "crds"), "--normalized-dir", normalized, "--exclude-kinds", "CustomResourceDefinition"},
			wantFiles: []string{"ns/example.com_Widget/w.yaml"},
		},
		{
			name:     "not normalized",
			stdin:    noNamespaceDeploy,
			args:     append([]string{"-", "--normalized-dir", notNormalized}, crdFlags...),
			wantCode: 2,
			wantErr:  []string{"-  size: 2048Mi", "+  size: 2Gi", "--normalized-dir: not normalized", filepath.Join(notNormalized, "widget.yaml")},
		},
		{
			name:     "not normalized, CRD from another input",
			args:     []string{filepath.Join(dir, "crds"), "--normalized-dir", notNormalized},
			wantCode: 2,
			wantErr:  []string{"+  size: 2Gi", "--normalized-dir: not normalized"},
		},
		{
			name:     "the namespace flags apply",
			args:     []string{"--normalized-dir", noNamespace, "--add-namespace-if-missing", "x"},
			wantCode: 2,
			wantErr:  []string{"+  namespace: x", "--normalized-dir: not normalized"},
		},
		{
			name:     "not a directory",
			args:     []string{"--normalized-dir", filepath.Join(normalized, "widget.yaml")},
			wantCode: 2,
			wantErr:  []string{"--normalized-dir " + filepath.Join(normalized, "widget.yaml") + ": not a directory"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")

			code, stdout, errOut := runCLI(t, tc.stdin, append([]string{"norm", "-o", out}, tc.args...)...)
			if code != tc.wantCode || !containsAll(errOut, tc.wantErr) || stdout != "" {
				t.Fatalf("exit %d, want %d with %q:\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, tc.wantErr, stdout, errOut)
			}

			if tc.wantCode != 0 {
				if strings.Contains(errOut, "ok.yaml") {
					t.Errorf("a normalized file is reported:\n%s", errOut)
				}

				_, err := os.Stat(out)
				if !os.IsNotExist(err) {
					t.Errorf("out dir written: %v", err)
				}
			}

			for _, f := range tc.wantFiles {
				_, err := os.Stat(filepath.Join(out, f))
				if err != nil {
					t.Errorf("%s: %v", f, err)
				}
			}
		})
	}
}

// normalizedDirs returns a directory with a CRD in crds/, a normalized
// directory, a directory with a resource that is not normalized with that
// CRD, and the --crds flag.
func normalizedDirs(t *testing.T) (string, string, string, []string) {
	t.Helper()

	dir := t.TempDir()
	crd := `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: widgets.example.com}
spec:
  group: example.com
  scope: Namespaced
  names: {kind: Widget}
  versions:
  - name: v1
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              size: {anyOf: [{type: integer}, {type: string}], x-kubernetes-int-or-string: true, pattern: "^(\\+|-)?(([0-9]+(\\.[0-9]*)?)|(\\.[0-9]+))(([KMGTPE]i)|[numkMGTPE]|([eE](\\+|-)?(([0-9]+(\\.[0-9]*)?)|(\\.[0-9]+))))?$"}
`
	writeFile(t, filepath.Join(dir, "crds", "widget.yaml"), crd)

	normalized := filepath.Join(dir, "normalized")
	writeFile(t, filepath.Join(normalized, "widget.yaml"), "# hand-written\napiVersion: example.com/v1\nkind: Widget\nmetadata:\n  namespace: ns\n  name: w\nspec:\n  size: 2Gi\n")

	notNormalized := filepath.Join(dir, "not-normalized")
	writeFile(t, filepath.Join(notNormalized, "widget.yaml"), "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: ns}\nspec: {size: 2048Mi}\n")
	writeFile(t, filepath.Join(notNormalized, "ok.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: ok, namespace: ns}\n")

	return dir, normalized, notNormalized, []string{"--crds", filepath.Join(dir, "crds")}
}

// --normalized-dir in stdout mode, with --check and in explain.
func TestNormalizedDir_OtherModes(t *testing.T) {
	_, _, notNormalized, crdFlags := normalizedDirs(t)

	// Without -o the diff goes to stderr too: stdout is the output.
	code, stdout, errOut := runCLI(t, "", append([]string{"norm", "--normalized-dir", notNormalized}, crdFlags...)...)
	if code != 2 || stdout != "" || !strings.Contains(errOut, "+  size: 2Gi") {
		t.Fatalf("stdout mode: exit %d:\nstdout:\n%s\nstderr:\n%s", code, stdout, errOut)
	}

	// With --check it is an input like the others: the diff goes to stdout.
	code, stdout, errOut = runCLI(t, "", append([]string{"norm", "--check", "--normalized-dir", notNormalized}, crdFlags...)...)
	if code != 1 || !strings.Contains(stdout, "+  size: 2Gi") {
		t.Fatalf("--check: exit %d:\nstdout:\n%s\nstderr:\n%s", code, stdout, errOut)
	}

	// explain reads it like --static-dir.
	code, stdout, errOut = runCLI(t, "", append([]string{"explain", "--normalized-dir", notNormalized}, crdFlags...)...)
	if code != 0 || !strings.Contains(stdout, `~ spec.size: "2048Mi" -> "2Gi"`) {
		t.Fatalf("explain: exit %d:\nstdout:\n%s\nstderr:\n%s", code, stdout, errOut)
	}
}

// Without inputs, stdin is read if it is a regular file with unread
// content. A pipe is never read without "-", not even with content, and
// neither are an empty or consumed file, /dev/null and a reader that is not
// a file (as in the tests; a terminal is a character device, no file).
func TestImplicitStdin(t *testing.T) {
	dir := t.TempDir()
	nonEmpty := filepath.Join(dir, "in.yaml")
	writeFile(t, nonEmpty, noNamespaceCM)

	empty := filepath.Join(dir, "empty.yaml")
	writeFile(t, empty, "")

	crd := "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: widgets.example.com}\nspec:\n  group: example.com\n  scope: Namespaced\n  names: {kind: Widget}\n  versions:\n  - {name: v1, served: true}\n"

	dupFile := filepath.Join(dir, "dup.yaml")
	writeFile(t, dupFile, noNamespaceCM+"---\n"+noNamespaceCM)

	crdFile := filepath.Join(dir, "crd.yaml")
	writeFile(t, crdFile, crd)

	const errNoInput = "requires at least 1 arg"

	for _, tc := range []struct {
		name     string
		stdin    func(t *testing.T) *os.File
		args     []string
		wantCode int
		want     string
	}{
		{"norm file", openStdin(nonEmpty), []string{"norm"}, 0, "name: other-cm"},
		{"norm file with input-namespace", openStdin(nonEmpty), []string{"norm", "--input-namespace", "-=ns"}, 0, "namespace: ns"},
		{"norm --check file", openStdin(nonEmpty), []string{"norm", "--check", "--add-namespace-if-missing", "ns"}, 1, "+  namespace: ns"},
		{"explain file", openStdin(nonEmpty), []string{"explain"}, 0, "ConfigMap/other-cm.yaml (from stdin)"},
		{"duplicates file", openStdin(dupFile), []string{"duplicates"}, 1, "ConfigMap/other-cm.yaml"},
		{"api-versions file", openStdin(crdFile), []string{"api-versions"}, 0, "example.com/v1"},
		// The empty-output check applies to a file on stdin like to "-".
		{"norm file, all filtered", openStdin(nonEmpty), []string{"norm", "--kind", "Secret"}, 2, "nothing written"},
		{"norm file, all filtered, --allow-empty", openStdin(nonEmpty), []string{"norm", "--kind", "Secret", "--allow-empty"}, 0, "kubenorm"},
		{"norm file with input-namespace, all filtered", openStdin(nonEmpty), []string{"norm", "--input-namespace", "-=ns", "--kind", "Secret"}, 2, "nothing written"},
		{"norm pipe", pipeStdin(noNamespaceCM), []string{"norm"}, 2, errNoInput},
		{"explain pipe", pipeStdin(noNamespaceCM), []string{"explain"}, 2, errNoInput},
		{"duplicates pipe", pipeStdin(noNamespaceCM), []string{"duplicates"}, 2, errNoInput},
		{"api-versions pipe", pipeStdin(crd), []string{"api-versions"}, 2, errNoInput},
		{"norm empty pipe", pipeStdin(""), []string{"norm"}, 2, errNoInput},
		{"norm empty file", openStdin(empty), []string{"norm"}, 2, errNoInput},
		{"norm /dev/null", openStdin(os.DevNull), []string{"norm"}, 2, errNoInput},
		{"norm consumed file", consumedStdin(nonEmpty), []string{"norm"}, 2, errNoInput},
		// With another input stdin is not read implicitly.
		{"norm pipe and a directory", pipeStdin(noNamespaceCM), []string{"norm", "--static-dir", dir}, 2, `"-" is not given`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(noDiscovery(tc.args), tc.stdin(t), &stdout, &stderr)
			if code != tc.wantCode || !strings.Contains(stdout.String()+stderr.String(), tc.want) {
				t.Fatalf("exit %d, want %d with %q:\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, tc.want, stdout.String(), stderr.String())
			}
		})
	}

	// A reader that is not a file is no input.
	code, _, errOut := runCLI(t, noNamespaceCM, "norm")
	if code != 2 || !strings.Contains(errOut, errNoInput) || !strings.Contains(errOut, "or a directory flag") {
		t.Fatalf("got %d: %s", code, errOut)
	}

	code, _, errOut = runCLI(t, "", "duplicates")
	if code != 2 || !strings.Contains(errOut, errNoInput) || strings.Contains(errOut, "directory flag") {
		t.Fatalf("duplicates: got %d: %s", code, errOut)
	}
}

// The origin of a resource is recorded when it is read, so an input that
// reaches a file by another path (a symlink, or relative and absolute)
// keeps its attributes: a --normalized-dir is checked, and an
// --input-namespace applies, also if another input reads the same files.
func TestInputs_AliasedPaths(t *testing.T) {
	dir, _, notNormalized, crdFlags := normalizedDirs(t)
	t.Chdir(dir)

	link := filepath.Join(dir, "link")

	err := os.Symlink(notNormalized, link)
	if err != nil {
		skipOrFail(t, "symlinks not supported:", err)
	}

	chart := filepath.Join(dir, "chart")
	writeFile(t, filepath.Join(chart, "deploy.yaml"), noNamespaceDeploy)

	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		want     string
	}{
		{"normalized-dir via a symlink, read as static first", []string{"--static-dir", notNormalized, "--normalized-dir", link}, 2, "--normalized-dir: not normalized"},
		{"normalized-dir via a symlink, read as static after", []string{"--static-dir", link, "--normalized-dir", notNormalized}, 2, "--normalized-dir: not normalized"},
		{"normalized-dir relative, static absolute", []string{"--static-dir", notNormalized, "--normalized-dir", "not-normalized"}, 2, "--normalized-dir: not normalized"},
		{"input-namespace on the relative path", []string{chart, "chart", "--input-namespace", "chart=ns"}, 2, "with different --input-namespace"},
		{"input-namespace on both paths", []string{chart, "chart", "--input-namespace", "chart=ns", "--input-namespace", chart + "=ns"}, 0, "namespace: ns"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, errOut := runCLI(t, "", append(append([]string{"norm"}, tc.args...), crdFlags...)...)
			if code != tc.wantCode || !strings.Contains(stdout+errOut, tc.want) {
				t.Fatalf("exit %d, want %d with %q:\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, tc.want, stdout, errOut)
			}
		})
	}
}

// --normalized-dir with --patches and --redact-secrets: a matching patch
// must already be applied, and a Secret value that --redact-secrets hides
// is not normalized.
func TestNormalizedDir_PatchesAndRedact(t *testing.T) {
	dir := t.TempDir()

	patched := filepath.Join(dir, "patched")
	writeFile(t, filepath.Join(patched, "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: ns}\ndata: {k: patched}\n")

	unpatched := filepath.Join(dir, "unpatched")
	writeFile(t, filepath.Join(unpatched, "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: ns}\ndata: {k: old}\n")

	patches := filepath.Join(dir, "patches")
	writeFile(t, filepath.Join(patches, "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: ns}\ndata: {k: patched}\n")

	secret := filepath.Join(dir, "secret")
	writeFile(t, filepath.Join(secret, "s.yaml"), "apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: ns}\nstringData: {password: hunter2}\n")

	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		want     []string
	}{
		{"patch already applied", []string{"--normalized-dir", patched, "--patches", patches}, 0, nil},
		{"patch not applied", []string{"--normalized-dir", unpatched, "--patches", patches}, 2, []string{"-  k: old", "+  k: patched", "--normalized-dir: not normalized"}},
		{"redacted secret", []string{"--normalized-dir", secret, "--redact-secrets"}, 2, []string{"values which --redact-secrets hides", "--normalized-dir: not normalized"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out")

			code, stdout, errOut := runCLI(t, "", append([]string{"norm", "-o", out}, tc.args...)...)
			if code != tc.wantCode || !containsAll(errOut, tc.want) {
				t.Fatalf("exit %d, want %d with %q:\nstdout:\n%s\nstderr:\n%s", code, tc.wantCode, tc.want, stdout, errOut)
			}

			if strings.Contains(errOut, "hunter2") {
				t.Errorf("the secret value is shown:\n%s", errOut)
			}
		})
	}
}

// failingReader fails the test if it is read.
type failingReader struct{ t *testing.T }

func (r failingReader) Read([]byte) (int, error) {
	r.t.Error("stdin is read")

	return 0, io.EOF
}

// --input-namespace with --overwrite-namespace fails before stdin is read,
// in norm and in explain.
func TestInputNamespace_OverwriteBeforeStdin(t *testing.T) {
	t.Parallel()

	for _, cmd := range []string{"norm", "explain"} {
		var stdout, stderr bytes.Buffer

		code := run(noDiscovery([]string{cmd, "-", "--input-namespace", "-=a", "--overwrite-namespace", "b"}), failingReader{t}, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "--input-namespace and --overwrite-namespace are mutually exclusive") {
			t.Errorf("%s: got %d: %s", cmd, code, stderr.String())
		}
	}
}
