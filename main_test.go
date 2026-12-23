package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

const deploymentYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: demo
  uid: 1234
  resourceVersion: "42"
  creationTimestamp: "2024-01-01T00:00:00Z"
spec:
  progressDeadlineSeconds: 600
  replicas: 2
  template:
    spec:
      containers:
        - name: web
          image: nginx:1.27
          imagePullPolicy: IfNotPresent
status:
  readyReplicas: 2
`

const normalizedDeployment = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: demo
spec:
  replicas: 2
  template:
    spec:
      containers:
      - image: nginx:1.27
        name: web
`

// runCLI runs kubenorm with args and returns the exit code, stdout and
// stderr. A command that discovers .kubenorm.yaml gets
// --no-config-discovery, so a config above the checkout (or the test's
// temporary directory) cannot change the result; runCLIWithDiscovery does
// not add it.
func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()

	return runCLIWithDiscovery(t, stdin, noDiscovery(args)...)
}

// noDiscovery adds --no-config-discovery to the args of a command that
// discovers .kubenorm.yaml.
func noDiscovery(args []string) []string {
	if len(args) == 0 || !slices.Contains([]string{"norm", "diff", "explain"}, args[0]) || slices.Contains(args, "--no-config-discovery") {
		return args
	}

	return slices.Concat(args[:1], []string{"--no-config-discovery"}, args[1:])
}

// runCLIWithDiscovery is runCLI without --no-config-discovery.
func runCLIWithDiscovery(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := run(args, strings.NewReader(stdin), &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

func stripHeader(s string) string {
	_, rest, _ := strings.Cut(s, "\n")
	return rest
}

func TestNorm_StdinToStdout(t *testing.T) {
	t.Parallel()

	code, out, errOut := runCLI(t, deploymentYAML, "norm", "-")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	if !strings.HasPrefix(out, "# https://github.com/guettli/kubenorm version: ") {
		t.Fatalf("missing header:\n%s", out)
	}

	if got := stripHeader(out); got != "---\n"+normalizedDeployment {
		t.Fatalf("got:\n%s\nwant:\n---\n%s", got, normalizedDeployment)
	}
}

func TestNorm_OutDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	in := filepath.Join(dir, "in", "deploy.yaml")
	out := filepath.Join(dir, "out")

	writeFile(t, in, deploymentYAML)

	code, _, errOut := runCLI(t, "", "norm", filepath.Dir(in), "-o", out, "--comment", "generated")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	data, err := os.ReadFile(filepath.Join(out, "demo", "apps_Deployment", "web.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.SplitN(string(data), "\n", 3)
	if lines[1] != "# generated" || lines[2] != normalizedDeployment {
		t.Fatalf("unexpected content:\n%s", data)
	}

	// Out dir exists now: fails by default.
	code, _, errOut = runCLI(t, "", "norm", filepath.Dir(in), "-o", out, "--comment", "generated")
	if code != 2 || !strings.Contains(errOut, "already exists") {
		t.Fatalf("expected exit 2 'already exists', got %d: %s", code, errOut)
	}

	// Identical files: works with --allow-existing-out-dir.
	code, _, errOut = runCLI(t, "", "norm", filepath.Dir(in), "-o", out, "--comment", "generated", "--allow-existing-out-dir")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	// A file with other content: fails with --allow-existing-out-dir, works
	// with --clean-out-dir.
	code, _, errOut = runCLI(t, "", "norm", filepath.Dir(in), "-o", out, "--allow-existing-out-dir")
	if code != 2 || !strings.Contains(errOut, "file exists with different content") {
		t.Fatalf("expected exit 2 'file exists with different content', got %d: %s", code, errOut)
	}

	code, _, errOut = runCLI(t, "", "norm", filepath.Dir(in), "--clean-out-dir", "-o", out)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	// Deprecated name: still works, warns on stderr.
	code, _, errOut = runCLI(t, "", "norm", filepath.Dir(in), "-r", "-o", out)
	if code != 0 || !strings.Contains(errOut, "use --clean-out-dir") {
		t.Fatalf("expected exit 0 with deprecation warning, got %d: %s", code, errOut)
	}
}

func TestNorm_OutDirIsFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	in := filepath.Join(dir, "in", "deploy.yaml")
	out := filepath.Join(dir, "out")

	writeFile(t, in, deploymentYAML)
	writeFile(t, out, "not a dir\n")

	code, _, errOut := runCLI(t, "", "norm", filepath.Dir(in), "-o", out, "--allow-existing-out-dir")
	if code != 2 || !strings.Contains(errOut, "is not a directory") {
		t.Fatalf("expected exit 2 'is not a directory', got %d: %s", code, errOut)
	}
}

func TestNorm_CleanAndAllowExistingExclusive(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	in := filepath.Join(dir, "in", "deploy.yaml")
	writeFile(t, in, deploymentYAML)

	out := filepath.Join(dir, "out")

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-o", out, "--clean-out-dir", "--allow-existing-out-dir"}, "mutually exclusive"},
		{[]string{"--clean-out-dir", "--allow-existing-out-dir"}, "mutually exclusive"},
		{[]string{"--allow-existing-out-dir"}, "needs --out-dir"},
		{[]string{"--clean-out-dir"}, "needs --out-dir"},
		{[]string{"--check", "--allow-existing-out-dir"}, "needs --out-dir"},
	} {
		args := append([]string{"norm", filepath.Dir(in)}, tc.args...)

		code, _, errOut := runCLI(t, "", args...)
		if code != 2 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: expected exit 2 %q, got %d: %s", tc.args, tc.want, code, errOut)
		}
	}
}

func TestNorm_AllowExistingOutDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	in := filepath.Join(dir, "in", "deploy.yaml")
	out := filepath.Join(dir, "out")

	writeFile(t, in, deploymentYAML)

	// Missing dir: the flag is fine.
	code, _, errOut := runCLI(t, "", "norm", filepath.Dir(in), "-o", out, "--allow-existing-out-dir")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	// New resource is added, a stale file is kept.
	stale := filepath.Join(out, "demo", "ConfigMap", "old.yaml")
	writeFile(t, stale, "kind: ConfigMap\n")
	writeFile(t, filepath.Join(dir, "in", "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: new, namespace: demo}\n")

	code, _, errOut = runCLI(t, "", "norm", filepath.Dir(in), "-o", out, "--allow-existing-out-dir")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	for _, f := range []string{stale, filepath.Join(out, "demo", "ConfigMap", "new.yaml")} {
		_, err := os.Stat(f)
		if err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestNorm_RemoveOutDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	in := filepath.Join(dir, "in", "app.yaml")
	out := filepath.Join(dir, "out")

	writeFile(t, in, deploymentYAML)
	// A resource that was deleted from the input since the last run.
	stale := filepath.Join(out, "demo", "ConfigMap", "old.yaml")
	writeFile(t, stale, "kind: ConfigMap\n")

	code, _, errOut := runCLI(t, "", "norm", filepath.Dir(in), "--clean-out-dir", "-o", out)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	_, err := os.Stat(stale)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale file was not removed: %v", err)
	}

	// Anything but *.yaml files: refuse and keep everything.
	other := filepath.Join(out, "notes.txt")
	writeFile(t, other, "keep me\n")

	code, _, errOut = runCLI(t, "", "norm", filepath.Dir(in), "--clean-out-dir", "-o", out)
	if code != 2 || !strings.Contains(errOut, "refusing to remove") {
		t.Fatalf("expected exit 2 'refusing to remove', got %d: %s", code, errOut)
	}

	_, err = os.Stat(other)
	if err != nil {
		t.Fatalf("file was removed: %v", err)
	}
}

func TestNorm_Check(t *testing.T) {
	t.Parallel()

	code, out, errOut := runCLI(t, deploymentYAML, "norm", "-", "--check")
	if code != 1 {
		t.Fatalf("expected exit 1, got %d: %s", code, errOut)
	}

	if !strings.Contains(out, "-  uid:") || !strings.Contains(errOut, "not normalized") {
		t.Fatalf("unexpected output:\nstdout:\n%s\nstderr:\n%s", out, errOut)
	}

	code, out, errOut = runCLI(t, normalizedDeployment, "norm", "-", "--check")
	if code != 0 || out != "" {
		t.Fatalf("expected exit 0 and no output, got %d: %s %s", code, out, errOut)
	}
}

func TestNorm_CheckAddNamespaceIfMissing(t *testing.T) {
	t.Parallel()

	in := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\ndata:\n  k: v\n"

	code, out, errOut := runCLI(t, in, "norm", "-", "--check", "-n", "demo", "--add-namespace-if-missing", "demo")
	if code != 1 {
		t.Fatalf("expected exit 1, got %d: %s", code, errOut)
	}

	if strings.Contains(out, devNull) || !strings.Contains(out, "+  namespace: demo") || strings.Count(out, "\n+") != 2 {
		t.Fatalf("expected a one-line diff:\n%s", out)
	}
}

func TestNorm_CheckSetLabel(t *testing.T) {
	t.Parallel()

	in := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: demo\n"

	code, out, errOut := runCLI(t, in, "norm", "-", "--check", "--set-label", "team=x")
	if code != 1 || !strings.Contains(out, "+    team: x") {
		t.Fatalf("expected exit 1 with the label as diff, got %d:\n%s%s", code, out, errOut)
	}

	code, normalized, errOut := runCLI(t, in, "norm", "-", "--set-label", "team=x")
	if code != 0 {
		t.Fatalf("got %d: %s", code, errOut)
	}

	for _, args := range [][]string{{"--set-label", "team=x"}, nil} {
		code, out, errOut = runCLI(t, normalized, append([]string{"norm", "-", "--check"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: expected exit 0, got %d:\n%s%s", args, code, out, errOut)
		}
	}
}

func TestNorm_CheckFailsOnDroppedResource(t *testing.T) {
	t.Parallel()

	pod := "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  namespace: demo\n"

	code, out, errOut := runCLI(t, pod, "norm", "-", "--check")
	if code != 1 || !strings.Contains(out, "-kind: Pod") {
		t.Fatalf("expected exit 1 with the Pod as deleted, got %d: %s %s", code, out, errOut)
	}

	// Outside the scope filters: not checked.
	code, _, errOut = runCLI(t, pod, "norm", "-", "--check", "--kind", "ConfigMap")
	if code != 0 {
		t.Fatalf("expected exit 0, got %d: %s", code, errOut)
	}
}

func TestNorm_CheckAndOutDirExclusive(t *testing.T) {
	t.Parallel()

	code, _, errOut := runCLI(t, "", "norm", "-", "--check", "-o", t.TempDir())
	if code != 2 || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("got %d: %s", code, errOut)
	}
}

func TestNorm_SecretsNotRedactedByDefault(t *testing.T) {
	t.Parallel()

	//nolint:gosec // test fixture, not a credential
	secret := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\n  namespace: ns\ndata:\n  pw: c2VjcmV0\n"

	_, out, _ := runCLI(t, secret, "norm", "-")
	if !strings.Contains(out, "pw: c2VjcmV0") {
		t.Fatalf("expected secret value to be kept:\n%s", out)
	}

	_, out, _ = runCLI(t, secret, "norm", "-", "--redact-secrets")
	if strings.Contains(out, "c2VjcmV0") {
		t.Fatalf("expected secret value to be redacted:\n%s", out)
	}

	// explain does not print the values it redacts.
	annotated := strings.Replace(secret, "  namespace: ns\n", "  namespace: ns\n  annotations:\n    kapp.k14s.io/original: '{\"data\":{\"pw\":\"c2VjcmV0\"}}'\n", 1)

	_, out, _ = runCLI(t, annotated, "explain", "-", "--redact-secrets")
	if strings.Contains(out, "c2VjcmV0") || !strings.Contains(out, "kapp.k14s.io/original") {
		t.Fatalf("expected explain to hide the redacted values:\n%s", out)
	}

	// Items of a typed list without kind (raw API output) are redacted too.
	rawList := "apiVersion: v1\nkind: SecretList\nitems:\n- metadata:\n    name: s\n    namespace: ns\n  data:\n    pw: c2VjcmV0\n"

	_, out, _ = runCLI(t, rawList, "norm", "-", "--redact-secrets")
	if strings.Contains(out, "c2VjcmV0") || !strings.Contains(out, "kind: Secret\n") {
		t.Fatalf("expected the list item to be a redacted Secret:\n%s", out)
	}

	_, out, _ = runCLI(t, secret, "norm", "-", "--secrets-as-stringdata")
	if !strings.Contains(out, "pw: secret") {
		t.Fatalf("expected stringData:\n%s", out)
	}
}

func TestNorm_AddNamespaceIfMissing(t *testing.T) {
	t.Parallel()

	in := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: r\n"

	code, out, errOut := runCLI(t, in, "norm", "-", "--add-namespace-if-missing", "liqo")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	if strings.Count(out, "namespace: liqo") != 1 {
		t.Fatalf("expected only the ConfigMap to get a namespace:\n%s", out)
	}

	code, _, errOut = runCLI(t, in, "norm", "-", "--add-namespace-if-missing", "a", "--overwrite-namespace", "b")
	if code != 2 || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("got %d: %s", code, errOut)
	}
}

func TestDiff(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	a := filepath.Join(dir, "a.yaml")
	b := filepath.Join(dir, "b")

	writeFile(t, a, deploymentYAML)
	// Same resource, other file name, other key order, server fields: equal.
	writeFile(t, filepath.Join(b, "x", "whatever.yml"), normalizedDeployment)

	code, out, errOut := runCLI(t, "", "diff", a, b)
	if code != 0 || out != "" {
		t.Fatalf("expected no diff, got %d:\n%s%s", code, out, errOut)
	}

	changed := strings.Replace(deploymentYAML, "replicas: 2", "replicas: 3", 1)

	code, out, _ = runCLI(t, changed, "diff", b, "-")
	if code != 1 {
		t.Fatalf("expected exit 1, got %d", code)
	}

	for _, want := range []string{"+++ stdin/demo/apps_Deployment/web.yaml", "-  replicas: 2", "+  replicas: 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	code, _, errOut = runCLI(t, "", "diff", "-", "-")
	if code != 2 || !strings.Contains(errOut, "stdin") {
		t.Fatalf("got %d: %s", code, errOut)
	}
}

func TestDiff_OneSideOnly(t *testing.T) {
	t.Parallel()

	b := t.TempDir()
	writeFile(t, filepath.Join(b, "web.yaml"), normalizedDeployment)

	changed := strings.Replace(deploymentYAML, "replicas: 2", "replicas: 3", 1)

	extra := changed + "---\n" + strings.Replace(normalizedDeployment, "name: web", "name: api", 1)

	code, out, _ := runCLI(t, extra, "diff", b, "-")
	if code != 1 || !strings.Contains(out, "Only in new: stdin (demo/apps_Deployment/api.yaml)\n") || strings.Contains(out, "/dev/null") {
		t.Fatalf("expected an `Only in new:` line, got %d:\n%s", code, out)
	}

	code, out, _ = runCLI(t, extra, "diff", "--full", b, "-")
	if code != 1 || !strings.Contains(out, "+++ b/demo/apps_Deployment/api.yaml") || !strings.Contains(out, "--- /dev/null") {
		t.Fatalf("expected the full content with --full, got %d:\n%s", code, out)
	}

	code, out, _ = runCLI(t, changed, "diff", "-", b)
	if code != 1 || !strings.Contains(out, "+  replicas: 2") {
		t.Fatalf("expected a diff, got %d:\n%s", code, out)
	}

	code, out, _ = runCLI(t, extra, "diff", "-", b)
	if code != 1 || !strings.Contains(out, "Only in old: stdin (demo/apps_Deployment/api.yaml)\n") {
		t.Fatalf("expected an `Only in old:` line, got %d:\n%s", code, out)
	}

	// A file in a directory is named by its real path, not by the input
	// argument plus the normalized path.
	dumped := filepath.Join(b, "demo", "cm.yaml")
	writeFile(t, dumped, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: demo\n  managedFields:\n    - manager: kubectl-edit\n      operation: Update\n")

	code, out, _ = runCLI(t, changed, "diff", filepath.Join(b, "demo"), "-")
	// diff names files with "/" on every OS, like in its patch headers.
	if want := "Only in old: " + filepath.ToSlash(dumped) + " managed by: manager kubectl-edit\n"; code != 1 || !strings.Contains(out, want) {
		t.Fatalf("expected %q, got %d:\n%s", want, code, out)
	}
}

func TestShowCommonConfig(t *testing.T) {
	t.Parallel()

	code, out, _ := runCLI(t, "", "show-common-config")
	if code != 0 || !strings.Contains(out, "removeFields:") {
		t.Fatalf("got %d:\n%s", code, out)
	}
}

func TestNorm_SOPS(t *testing.T) {
	t.Parallel()

	in := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\n  namespace: ns\ndata:\n  pw: ENC[x]\nsops:\n  mac: ENC[y]\n---\n" + normalizedDeployment

	code, out, errOut := runCLI(t, in, "norm", "-")
	if code != 0 || strings.Contains(out, "kind: Secret") || !strings.Contains(out, "kind: Deployment") {
		t.Fatalf("expected the secret to be skipped, got %d:\n%s%s", code, out, errOut)
	}

	if !strings.Contains(errOut, "Skipped SOPS-encrypted ns/Secret/s.yaml") {
		t.Fatalf("expected a note on stderr, got: %s", errOut)
	}
}

func TestNorm_SeveralInputs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	a := filepath.Join(dir, "a.yaml")
	b := filepath.Join(dir, "sub", "b.yaml")

	writeFile(t, a, deploymentYAML)
	writeFile(t, b, strings.Replace(normalizedDeployment, "name: web", "name: api", 1))

	code, out, errOut := runCLI(t, "", "norm", a, filepath.Dir(b))
	if code != 0 || !strings.Contains(out, "name: web") || !strings.Contains(out, "name: api") {
		t.Fatalf("got %d:\n%s%s", code, out, errOut)
	}

	// Stdin can be combined with files and directories. "-" given twice is
	// read once (parsing it twice would fail with a duplicate resource).
	stdinDeployment := strings.Replace(normalizedDeployment, "name: web", "name: from-stdin", 1)

	code, out, errOut = runCLI(t, stdinDeployment, "norm", a, "-", filepath.Dir(b), "-")
	if code != 0 || !strings.Contains(out, "name: from-stdin") ||
		!strings.Contains(out, "name: web") || !strings.Contains(out, "name: api") {
		t.Fatalf("got %d:\n%s%s", code, out, errOut)
	}

	// --check reports stdin and the files separately: stdin is not
	// normalized, b.yaml is.
	code, out, errOut = runCLI(t, deploymentYAML, "norm", "--check", "-", b)
	if code != 1 || !strings.Contains(errOut, "not normalized: stdin") || strings.Contains(errOut, b) {
		t.Fatalf("expected only stdin to be reported, got %d:\n%s%s", code, out, errOut)
	}

	code, _, _ = runCLI(t, "", "norm", "--check", a, b)
	if code != 1 {
		t.Fatalf("expected --check to fail for a.yaml, got %d", code)
	}
}

func TestNorm_SameResourceOnStdinAndInFile(t *testing.T) {
	t.Parallel()

	a := filepath.Join(t.TempDir(), "a.yaml")
	writeFile(t, a, deploymentYAML)

	// The same resource on stdin and in a file, identical after
	// normalization: written once.
	code, out, errOut := runCLI(t, deploymentYAML, "norm", "-", a)
	if code != 0 || strings.Count(out, "kind: Deployment") != 1 {
		t.Fatalf("expected identical duplicate to be written once, got %d:\n%s%s", code, out, errOut)
	}

	// The same resource with other content: the error names stdin.
	code, _, errOut = runCLI(t, strings.Replace(deploymentYAML, "replicas: 2", "replicas: 3", 1), "norm", "-", a)
	if code != 2 || !strings.Contains(errOut, "(stdin and "+a+")") {
		t.Fatalf("expected duplicate error naming stdin, got %d: %s", code, errOut)
	}
}

// A file that holds the same document twice passes --check: the check
// compares resources, not the layout of the file, and the copy is identical.
func TestNorm_CheckIdenticalCopyInOneFile(t *testing.T) {
	t.Parallel()

	a := filepath.Join(t.TempDir(), "a.yaml")
	writeFile(t, a, normalizedDeployment+"---\n"+normalizedDeployment)

	code, out, errOut := runCLI(t, "", "norm", "--check", a)
	if code != 0 {
		t.Fatalf("expected --check to pass, got %d:\n%s%s", code, out, errOut)
	}
}

func TestNorm_CheckSameResourceInTwoTrees(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "cluster-a", "web.yaml"), normalizedDeployment)
	writeFile(t, filepath.Join(dir, "cluster-b", "web.yaml"), strings.Replace(normalizedDeployment, "replicas: 2", "replicas: 5", 1))

	code, out, errOut := runCLI(t, "", "norm", "--check", dir)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d:\n%s%s", code, out, errOut)
	}
}

func TestExplain(t *testing.T) {
	t.Parallel()

	in := deploymentYAML + "---\napiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  namespace: demo\n"

	code, out, errOut := runCLI(t, in, "explain", "-", "--skip-name-glob", "nothing")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	for _, want := range []string{
		"demo/apps_Deployment/web.yaml (from stdin)\n",
		"  - metadata.uid: 1234  [removeFields[server-metadata] in common config: metadata.uid]\n",
		"  - status: {\"readyReplicas\":2}  [removeFields[server-metadata] in common config: status]\n",
		"  - spec.progressDeadlineSeconds: 600  [removeFields[",
		"demo/Pod/p.yaml (from stdin)\n  dropped: skipResources[",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestNorm_OverlappingInputs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "web.yaml")
	writeFile(t, file, normalizedDeployment)

	code, out, errOut := runCLI(t, "", "norm", dir, file)
	if code != 0 || strings.Count(out, "kind: Deployment") != 1 {
		t.Fatalf("expected the file once, got %d:\n%s%s", code, out, errOut)
	}
}

func TestFormatValue_KeepsRunes(t *testing.T) {
	t.Parallel()

	got := formatValue(strings.Repeat("ä", 40), 10)
	if !utf8.ValidString(got) || got != `"`+strings.Repeat("ä", 9)+"..." {
		t.Fatalf("formatValue = %q", got)
	}
}

func TestNorm_CRDs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "crds", "widget.yaml"), `apiVersion: apiextensions.k8s.io/v1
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
`)

	in := "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: ns}\nspec: {size: 2048Mi}\n"

	code, out, errOut := runCLI(t, in, "norm", "-", "--crds", filepath.Join(dir, "crds"))
	if code != 0 || !strings.Contains(out, "size: 2Gi") || strings.Contains(out, "CustomResourceDefinition") {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}

	code, _, errOut = runCLI(t, in, "norm", "-", "--crds", "-")
	if code != 2 || !strings.Contains(errOut, "--crds") {
		t.Fatalf("got %d: %s", code, errOut)
	}
}

func TestNorm_SetLabelsAndAnnotations(t *testing.T) {
	t.Parallel()

	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: demo\n  labels:\n    team: old\n    argocd.argoproj.io/instance: shop\n"

	code, out, errOut := runCLI(t, cm, "norm", "-",
		"--set-label", "team=platform", "--set-label", "argocd.argoproj.io/instance=kept",
		"--set-annotation", "example.com/note=a=b, c")
	if code != 0 {
		t.Fatalf("got %d: %s", code, errOut)
	}

	want := `apiVersion: v1
kind: ConfigMap
metadata:
  annotations:
    example.com/note: a=b, c
  labels:
    argocd.argoproj.io/instance: kept
    team: platform
  name: cm
  namespace: demo
`
	if !strings.HasSuffix(out, want) {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}

	code, out, _ = runCLI(t, cm, "explain", "-", "--set-label", "team=platform")
	if code != 0 || !strings.Contains(out, "--set-label team=platform") {
		t.Fatalf("explain misses the set label, got %d:\n%s", code, out)
	}

	for _, args := range [][]string{
		{"--set-label", "team"},
		{"--set-label", "=x"},
		{"--set-label", "team=a b"},
		{"--set-label", "bad key=x"},
		{"--set-annotation", "bad key=x"},
	} {
		code, _, errOut = runCLI(t, cm, append([]string{"norm", "-"}, args...)...)
		if code != 2 || errOut == "" {
			t.Errorf("%v: expected exit 2 with an error, got %d: %s", args, code, errOut)
		}
	}
}

func TestNorm_RenderedBy(t *testing.T) {
	t.Parallel()

	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: demo\n"

	code, out, errOut := runCLI(t, cm, "norm", "-", "--rendered-by", "foo/render.sh")
	if code != 0 || !strings.Contains(out, "  annotations:\n    kubenorm.guettli.github.io/rendered-by: foo/render.sh\n") {
		t.Fatalf("got %d:\n%s%s", code, out, errOut)
	}

	rendered := out

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--rendered-by", "a", "--set-annotation", "kubenorm.guettli.github.io/rendered-by=b"}, "mutually exclusive"},
		{[]string{"--rendered-by", " "}, "empty value"},
		{[]string{"--rendered-by", "a\nb"}, "control characters"},
	} {
		code, _, errOut = runCLI(t, cm, append([]string{"norm", "-"}, tc.args...)...)
		if code != 2 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%q: expected exit 2 with %q, got %d: %s", tc.args, tc.want, code, errOut)
		}
	}

	code, out, _ = runCLI(t, cm, "norm", "-", "--rendered-by", "  foo/render.sh ")
	if code != 0 || out != rendered {
		t.Errorf("value not trimmed, got %d:\n%s", code, out)
	}

	code, out, _ = runCLI(t, cm, "explain", "-", "--rendered-by", "foo/render.sh")
	if code != 0 || !strings.Contains(out, "[--rendered-by kubenorm.guettli.github.io/rendered-by=foo/render.sh]") {
		t.Errorf("explain misses the --rendered-by reason, got %d:\n%s", code, out)
	}

	code, _, _ = runCLI(t, rendered, "norm", "-", "--check", "--rendered-by", "other.sh")
	if code != 1 {
		t.Errorf("expected --check to fail on another value, got %d", code)
	}

	out = rendered

	code, out, _ = runCLI(t, out, "diff", t.TempDir(), "-")
	if code != 1 || !strings.Contains(out, "managed by: rendered by foo/render.sh") {
		t.Fatalf("diff misses rendered by, got %d:\n%s", code, out)
	}
}

func TestDiff_SetLabelOnBothSides(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	old := filepath.Join(dir, "old.yaml")
	writeFile(t, old, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: demo\n  labels:\n    team: old\n")

	code, out, errOut := runCLI(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: demo\n", "diff", old, "-", "--set-label", "team=x")
	if code != 0 || out != "" {
		t.Fatalf("expected no diff, got %d:\n%s%s", code, out, errOut)
	}
}

func TestDiff_HeadersNameRealFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  namespace: ns1\ndata:\n  k: \"1\"\n"
	oldFile := filepath.Join(dir, "a", "ns1", "x.yaml")
	newFile := filepath.Join(dir, "b", "ns1", "renamed.yaml")

	writeFile(t, oldFile, cm)
	writeFile(t, newFile, strings.Replace(cm, `"1"`, `"2"`, 1))

	// The arguments are namespace directories: before, the header was
	// a/ns1/ns1/ConfigMap/x.yaml.
	code, out, errOut := runCLI(t, "", "diff", filepath.Join(dir, "a", "ns1"), filepath.Join(dir, "b", "ns1"))
	if code != 1 || !strings.HasPrefix(out, "--- "+filepath.ToSlash(oldFile)+"\n+++ "+filepath.ToSlash(newFile)+"\n") {
		t.Fatalf("got %d:\n%s%s", code, out, errOut)
	}

	// stdin: the normalized path below it.
	code, out, errOut = runCLI(t, cm+"---\n"+strings.Replace(cm, "name: x", "name: other", 1), "diff", "-", filepath.Join(dir, "b", "ns1"))
	if code != 1 || !strings.Contains(out, "\n--- stdin/ns1/ConfigMap/x.yaml\n+++ "+filepath.ToSlash(newFile)+"\n") {
		t.Fatalf("got %d: stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestDiff_HeadersSeveralResourcesAndFull(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  namespace: ns1\ndata:\n  k: \"1\"\n"
	other := strings.Replace(cm, "name: x", "name: other", 1)

	writeFile(t, filepath.Join(dir, "old", "all.yaml"), cm+"---\n"+other)
	writeFile(t, filepath.Join(dir, "new", "all.yaml"), strings.Replace(cm, `"1"`, `"2"`, 1))

	oldDir, newDir := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	slash := filepath.ToSlash

	code, out, errOut := runCLI(t, "", "diff", oldDir, newDir)
	if want := "--- " + slash(oldDir) + "/all.yaml/ns1/ConfigMap/x.yaml\n+++ " + slash(newDir) + "/all.yaml\n"; code != 1 || !strings.Contains(out, want) {
		t.Fatalf("want %q, got %d:\n%s%s", want, code, out, errOut)
	}

	// --full: a/ and b/ plus the normalized path, /dev/null for the missing
	// side.
	code, out, _ = runCLI(t, "", "diff", "--full", oldDir, newDir)
	for _, want := range []string{
		"--- a/ns1/ConfigMap/x.yaml\n+++ b/ns1/ConfigMap/x.yaml\n",
		"--- a/ns1/ConfigMap/other.yaml\n+++ /dev/null\n",
	} {
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("want %q, got %d:\n%s", want, code, out)
		}
	}
}

func TestDiff_OutputJSONNoDifferences(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.yaml"), deploymentYAML)

	code, out, errOut := runCLI(t, "", "diff", "--output", "json", filepath.Join(dir, "a.yaml"), filepath.Join(dir, "a.yaml"))
	if code != 0 || out != "{\n  \"version\": 1,\n  \"resources\": []\n}\n" {
		t.Fatalf("got %d:\n%s%s", code, out, errOut)
	}

	code, _, errOut = runCLI(t, "", "diff", "--output", "yaml", dir, dir)
	if code != 2 || !strings.Contains(errOut, "want text, stat or json") {
		t.Fatalf("got %d: %s", code, errOut)
	}

	code, out, errOut = runCLI(t, "", "diff", "--output", "stat", dir, dir)
	if code != 0 || out != "" {
		t.Fatalf("no differences: got %d: %q %s", code, out, errOut)
	}

	code, _, errOut = runCLI(t, "", "diff", "--output", "stat", "--full", dir, dir)
	if code != 2 || !strings.Contains(errOut, "exclude each other") {
		t.Fatalf("got %d: %s", code, errOut)
	}
}

func TestDiff_OwnerHintsFromConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	config := filepath.Join(dir, "kubenorm.yaml")
	writeFile(t, config, "ownerHints:\n  - label: example.com/team\n    text: team {value}\n")

	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: demo\n  labels:\n    example.com/team: web\n"

	code, out, errOut := runCLI(t, cm, "diff", "-c", config, t.TempDir(), "-")
	if want := "Only in new: stdin (demo/ConfigMap/c.yaml) managed by: team web\n"; code != 1 || out != want {
		t.Fatalf("want %q, got %d:\n%s%s", want, code, out, errOut)
	}

	// An annotation hint on the old side.
	writeFile(t, config, "ownerHints:\n  - annotation: example.com/tool\n")

	old := filepath.Join(dir, "old.yaml")
	writeFile(t, old, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: demo\n  annotations:\n    example.com/tool: pulumi\n")

	code, out, errOut = runCLI(t, "", "diff", "-c", config, old, t.TempDir())
	if want := "Only in old: " + filepath.ToSlash(old) + " managed by: example.com/tool pulumi\n"; code != 1 || out != want {
		t.Fatalf("want %q, got %d:\n%s%s", want, code, out, errOut)
	}
}

// TestDiff_FullAppliesToOutDir checks that the patch of diff --full turns a
// tree of norm -o into the other one, header comments included. Not
// parallel: t.Chdir.
func TestDiff_FullAppliesToOutDir(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not found")
	}

	t.Chdir(t.TempDir())

	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s\n  namespace: ns\ndata:\n  k: %q\n"
	oldInput := fmt.Sprintf(cm, "changed", "1") + "---\n" + fmt.Sprintf(cm, "gone", "1") + "---\n" + fmt.Sprintf(cm, "same", "1")
	newInput := fmt.Sprintf(cm, "changed", "2") + "---\n" + fmt.Sprintf(cm, "added", "1") + "---\n" + fmt.Sprintf(cm, "same", "1")

	if code, _, errOut := runCLI(t, oldInput, "norm", "-", "-o", "main/old"); code != 0 {
		t.Fatal(errOut)
	}

	if code, _, errOut := runCLI(t, newInput, "norm", "-", "-o", "new", "--comment", "rendered by render.sh"); code != 0 {
		t.Fatal(errOut)
	}

	code, patch, errOut := runCLI(t, "", "diff", "--full", "main/old", "new")
	if code != 1 {
		t.Fatalf("want differences, got %d: %s", code, errOut)
	}

	writeFile(t, "p.diff", patch)

	// A repository of its own: git apply resolves --directory against the
	// top of the repository.
	for _, args := range [][]string{{"init", "-q"}, {"apply", "--directory=main/old", "p.diff"}} {
		// core.autocrlf=true, the default of Git for Windows, would write
		// the patched files with CRLF.
		cmd := exec.CommandContext(t.Context(), git, append([]string{"-c", "core.autocrlf=false"}, args...)...)
		// Without the GIT_* variables of a hook (GIT_DIR, GIT_INDEX_FILE):
		// in a commit hook git init would re-initialize the repository of
		// kubenorm itself, as bare in a worktree.
		cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })

		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s\n%s", args, err, out, patch)
		}
	}

	read := func(dir, rel string) string {
		data, _ := os.ReadFile(filepath.Join(dir, rel))
		return string(data)
	}

	for _, rel := range []string{"ns/ConfigMap/changed.yaml", "ns/ConfigMap/added.yaml"} {
		if got, want := read("main/old", rel), read("new", rel); got != want {
			t.Errorf("%s: got:\n%q\nwant:\n%q", rel, got, want)
		}
	}

	// The unchanged resource keeps the header of the old tree.
	if got := read("main/old", "ns/ConfigMap/same.yaml"); strings.Contains(got, "render.sh") || !strings.HasPrefix(got, "# ") {
		t.Errorf("same.yaml: %s", got)
	}

	_, err = os.Stat(filepath.Join("main/old", "ns/ConfigMap/gone.yaml"))
	if !os.IsNotExist(err) {
		t.Errorf("gone.yaml not deleted: %v", err)
	}
}

func TestNorm_KeepField(t *testing.T) {
	t.Parallel()

	code, out, errOut := runCLI(t, deploymentYAML, "norm", "-", "--keep-field", "metadata.uid", "--keep-field", "...imagePullPolicy")
	if code != 0 || !strings.Contains(out, "  uid: 1234\n") || !strings.Contains(out, "imagePullPolicy: IfNotPresent") ||
		strings.Contains(out, "resourceVersion") {
		t.Fatalf("got %d:\n%s%s", code, out, errOut)
	}

	// Escaped dots, and diff keeps the field on both sides.
	dir := t.TempDir()
	applied := strings.Replace(deploymentYAML, "  uid: 1234\n", "  annotations:\n    kubectl.kubernetes.io/last-applied-configuration: x\n", 1)
	writeFile(t, filepath.Join(dir, "a.yaml"), applied)
	writeFile(t, filepath.Join(dir, "b.yaml"), strings.Replace(applied, ": x\n", ": z\n", 1))

	code, out, errOut = runCLI(t, "", "diff", "--keep-field", `metadata.annotations.kubectl\.kubernetes\.io/last-applied-configuration`,
		filepath.Join(dir, "a.yaml"), filepath.Join(dir, "b.yaml"))
	if code != 1 || !strings.Contains(out, "-    kubectl.kubernetes.io/last-applied-configuration: x\n") {
		t.Fatalf("got %d:\n%s%s", code, out, errOut)
	}

	code, _, errOut = runCLI(t, deploymentYAML, "norm", "-", "--keep-field", "metadata.[*")
	if code != 2 || !strings.Contains(errOut, `invalid keep-field "metadata.[*"`) {
		t.Fatalf("got %d: %s", code, errOut)
	}
}

func TestDiffNamespaces(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	oldFile := filepath.Join(dir, "old.yaml")
	newFile := filepath.Join(dir, "new.yaml")
	configMaps := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %[1]s\n  namespace: a\n---\n" +
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %[1]s\n  namespace: b\n---\n"
	role := "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: %s\n"
	writeFile(t, oldFile, fmt.Sprintf(configMaps, "c")+fmt.Sprintf(role, "r"))
	writeFile(t, newFile, fmt.Sprintf(configMaps, "d")+fmt.Sprintf(role, "r2"))

	skipped := "Skipped resources  old  new\n" +
		"  --namespaces: namespace not selected\n" +
		"    ConfigMap        1    1\n"

	code, out, errOut := runCLI(t, "", "diff", "--output", "stat", "-n", "a,_cluster", oldFile, newFile)
	if code != 1 || errOut != skipped || !strings.Contains(out, "_cluster/rbac.authorization.k8s.io_ClusterRole/r2.yaml") ||
		!strings.Contains(out, "a/ConfigMap/d.yaml") || strings.Contains(out, "b/ConfigMap") {
		t.Fatalf("expected namespace a and cluster-scoped resources only, got %d:\n%s\n%s", code, out, errOut)
	}

	code, out, _ = runCLI(t, "", "diff", "--output", "stat", "-n", "b", oldFile, newFile)
	if code != 1 || strings.Contains(out, "_cluster/") || strings.Contains(out, "a/ConfigMap") {
		t.Fatalf("expected namespace b only, got %d:\n%s", code, out)
	}

	code, _, errOut = runCLI(t, "", "diff", "-n", "typo,a*", oldFile, newFile)

	want := "Warning: --namespaces: \"typo\" matches no resource of the input\n" +
		"Skipped resources                          old  new\n" +
		"  --namespaces: namespace not selected\n" +
		"    ConfigMap                                1    1\n" +
		"  --namespaces: resource without namespace, _cluster not selected\n" +
		"    ClusterRole.rbac.authorization.k8s.io    1    1\n"
	if code != 1 || errOut != want {
		t.Fatalf("expected %q, got %d: %q", want, code, errOut)
	}

	// --kind empties the result, but namespace a is in the input: no warning.
	code, _, errOut = runCLI(t, "", "diff", "-n", "a", "--kind", "Secret", oldFile, newFile)
	if code != 0 || strings.Contains(errOut, "Warning") {
		t.Fatalf("expected no differences and no warning, got %d: %q", code, errOut)
	}

	code, _, errOut = runCLI(t, "", "diff", "-n", "Typo", oldFile, newFile)
	if code != 2 || !strings.Contains(errOut, `invalid namespace "Typo"`) {
		t.Fatalf("expected a usage error, got %d: %q", code, errOut)
	}
}

func TestNormNamespacesWarning(t *testing.T) {
	t.Parallel()

	in := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: a\n"
	want := "Warning: --namespaces: \"typo\" matches no resource of the input\n"

	code, out, errOut := runCLI(t, in, "norm", "-n", "a,typo", "-")
	if code != 0 || !strings.Contains(out, "name: c") || errOut != want {
		t.Fatalf("norm: expected the ConfigMap and %q, got %d:\n%s\n%q", want, code, out, errOut)
	}

	code, _, errOut = runCLI(t, in, "norm", "--check", "-n", "a,typo", "-")
	if code != 0 || errOut != want {
		t.Fatalf("norm --check: expected %q, got %d: %q", want, code, errOut)
	}

	// A Pod in podonly is selected, then dropped by the common config:
	// --check reports it, so do not claim podonly matches nothing.
	pod := "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n  namespace: podonly\n"

	code, _, errOut = runCLI(t, pod, "norm", "--check", "-n", "podonly", "-")
	if code != 1 || strings.Contains(errOut, "Warning") {
		t.Fatalf("norm --check: expected exit 1 without warning, got %d: %q", code, errOut)
	}
}

func TestDiffSkipOwnedNonController(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dump := filepath.Join(dir, "dump.yaml")
	empty := filepath.Join(dir, "empty.yaml")

	writeFile(t, dump, `apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  labels:
    app.kubernetes.io/managed-by: strimzi-cluster-operator
  name: entity-user-operator-role
  namespace: kafka
  ownerReferences:
  - apiVersion: kafka.strimzi.io/v1
    blockOwnerDeletion: true
    controller: false
    kind: Kafka
    name: sup
    uid: ac0f0724-1f52-449e-824f-4fef77446dce
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: entity-operator
`)
	writeFile(t, empty, "")

	code, out, _ := runCLI(t, "", "diff", dump, empty)
	if want := "Only in old: " + filepath.ToSlash(dump) + " managed by: managed-by strimzi-cluster-operator, owner Kafka/sup\n"; code != 1 || out != want {
		t.Fatalf("expected %q, got %d:\n%s", want, code, out)
	}

	code, out, errOut := runCLI(t, "", "diff", "--skip-owned", dump, empty)
	if code != 0 || out != "" {
		t.Fatalf("expected --skip-owned to drop the owned RoleBinding, got %d:\n%s", code, out)
	}

	// Skipped on the old side only.
	want := "Skipped resources                          old  new\n" +
		"  --skip-owned: has ownerReference\n" +
		"    RoleBinding.rbac.authorization.k8s.io    1    0\n"
	if errOut != want {
		t.Fatalf("expected the skip summary %q, got %q", want, errOut)
	}

	// Swapped: skipped on the new side; JSON has the counts, stdout only JSON.
	code, out, errOut = runCLI(t, "", "diff", "--skip-owned", "--output", "json", empty, dump)
	if code != 0 || !strings.Contains(errOut, "RoleBinding.rbac.authorization.k8s.io    0    1\n") ||
		!strings.Contains(out, `"skipped": [
    {
      "reason": "--skip-owned: has ownerReference",
      "kind": "RoleBinding.rbac.authorization.k8s.io",
      "old": 0,
      "new": 1
    }
  ]`) {
		t.Fatalf("expected the skipped counts of the new side, got %d:\n%s\n%s", code, out, errOut)
	}

	// --no-skip-summary hides the summary on stderr; JSON keeps "skipped".
	code, out, errOut = runCLI(t, "", "diff", "--skip-owned", "--no-skip-summary", "--output", "json", empty, dump)
	if code != 0 || errOut != "" || !strings.Contains(out, `"skipped"`) {
		t.Fatalf("expected no summary but the JSON counts, got %d:\n%s\n%s", code, out, errOut)
	}

	// Nothing skipped: no summary, no "skipped" in JSON.
	code, out, errOut = runCLI(t, "", "diff", "--output", "json", empty, dump)
	if code != 1 || errOut != "" || strings.Contains(out, `"skipped"`) {
		t.Fatalf("expected no skipped counts, got %d:\n%s\n%s", code, out, errOut)
	}
}

// The split render of docs/rmp.md: the CRDs go into their own directory,
// every other component excludes them and reads them with --crds.
func TestNorm_ExcludeKinds(t *testing.T) {
	t.Parallel()

	in := widgetCRDYAML + "---\napiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w\n  namespace: demo\n"

	code, out, errOut := runCLI(t, in, "norm", "-", "--exclude-kinds", "CustomResource*")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	if strings.Contains(out, "CustomResourceDefinition") || !strings.Contains(out, "\nkind: Widget\n") {
		t.Fatalf("unexpected output:\n%s", out)
	}

	code, out, errOut = runCLI(t, in, "norm", "-", "--kind", "CustomResourceDefinition")
	if code != 0 || strings.Contains(out, "\nkind: Widget\n") || !strings.Contains(out, "CustomResourceDefinition") {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
}

// An excluded CRD still tells the scope of its custom resources.
func TestNorm_ExcludeKindsKeepsCRDScope(t *testing.T) {
	t.Parallel()

	crd := strings.Replace(widgetCRDYAML, "scope: Namespaced", "scope: Cluster", 1)
	in := crd + "---\napiVersion: example.com/v1\nkind: Widget\nmetadata:\n  name: w\n"

	code, out, errOut := runCLI(t, in, "norm", "-", "--exclude-kinds", "CustomResourceDefinition", "--add-namespace-if-missing", "demo")
	if code != 0 || strings.Contains(out, "namespace: demo") || !strings.Contains(out, "\nkind: Widget\n") {
		t.Fatalf("exit %d: %s\n%s", code, errOut, out)
	}
}

func TestCheckRedactSecretsHidesValues(t *testing.T) {
	t.Parallel()

	const value = "fixture-check-rancher-token"

	in := `apiVersion: management.cattle.io/v3
kind: Token
metadata:
  name: token-abcde
token: ` + value + `
userId: u-abc
`

	code, out, errOut := runCLI(t, in, "norm", "-", "--check", "--redact-secrets")
	if code != 1 {
		t.Fatalf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}

	if strings.Contains(out+errOut, value) {
		t.Fatalf("the value leaked:\nstdout:\n%s\nstderr:\n%s", out, errOut)
	}

	if !strings.Contains(errOut, "--redact-secrets hides") {
		t.Fatalf("no note about hidden values:\n%s", errOut)
	}
}

func TestNorm_Envsubst(t *testing.T) {
	dir := t.TempDir()
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: ns}\ndata: {k: '${KUBENORM_CLI_VAR}'}\n"
	writeFile(t, filepath.Join(dir, "subst", "cm.yaml"), cm)
	out := filepath.Join(dir, "out")

	// Unset: an error naming file and line, and nothing is written.
	code, _, errOut := runCLI(t, "", "norm", "--envsubst-dir", filepath.Join(dir, "subst"), "-o", out)
	if code != 2 || !strings.Contains(errOut, "cm.yaml:4: variable KUBENORM_CLI_VAR is not set") {
		t.Fatalf("expected unset error, got %d: %s", code, errOut)
	}

	_, err := os.Stat(out)
	if !os.IsNotExist(err) {
		t.Fatalf("out dir was created: %v", err)
	}

	t.Setenv("KUBENORM_CLI_VAR", "value")

	code, stdout, errOut := runCLI(t, deploymentYAML, "norm", "-", "--envsubst-dir", filepath.Join(dir, "subst"))
	if code != 0 || !strings.Contains(stdout, "k: value") || !strings.Contains(stdout, "kind: Deployment") {
		t.Fatalf("got %d:\n%s%s", code, stdout, errOut)
	}

	code, _, errOut = runCLI(t, "", "norm", "--check", "--envsubst-dir", filepath.Join(dir, "subst"))
	if code != 2 || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("expected --check to be rejected, got %d: %s", code, errOut)
	}
}

func TestNorm_Template(t *testing.T) {
	dir := t.TempDir()
	tpl := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: ns}\ndata:\n{% for k in values.keys %}  {{ k }}: {{ env(\"KUBENORM_CLI_TPL\") }}\n{% endfor %}"
	writeFile(t, filepath.Join(dir, "tpl", "cm.yaml.j2"), tpl)
	writeFile(t, filepath.Join(dir, "values.yaml"), "keys: [a, b]\n")
	out := filepath.Join(dir, "out")

	// Unset: an error naming file and line, and nothing is written.
	code, _, errOut := runCLI(t, "", "norm", "--template-dir", filepath.Join(dir, "tpl"), "--template-values", filepath.Join(dir, "values.yaml"), "-o", out)
	if code != 2 || !strings.Contains(errOut, "cm.yaml.j2:5:") || !strings.Contains(errOut, "KUBENORM_CLI_TPL is not set") {
		t.Fatalf("expected unset error, got %d: %s", code, errOut)
	}

	_, err := os.Stat(out)
	if !os.IsNotExist(err) {
		t.Fatalf("out dir was created: %v", err)
	}

	t.Setenv("KUBENORM_CLI_TPL", "value")

	code, stdout, errOut := runCLI(t, deploymentYAML, "norm", "-", "--template-dir", filepath.Join(dir, "tpl"), "--template-values", filepath.Join(dir, "values.yaml"))
	if code != 0 || !strings.Contains(stdout, "a: value\n  b: value") || !strings.Contains(stdout, "kind: Deployment") {
		t.Fatalf("got %d:\n%s%s", code, stdout, errOut)
	}

	code, _, errOut = runCLI(t, "", "norm", "--check", "--template-dir", filepath.Join(dir, "tpl"))
	if code != 2 || !strings.Contains(errOut, "mutually exclusive") {
		t.Fatalf("expected --check to be rejected, got %d: %s", code, errOut)
	}

	code, _, errOut = runCLI(t, deploymentYAML, "norm", "-", "--template-values", filepath.Join(dir, "values.yaml"))
	if code != 2 || !strings.Contains(errOut, "--template-values needs --template-dir") {
		t.Fatalf("expected --template-values alone to be rejected, got %d: %s", code, errOut)
	}
}

func TestNorm_DirFlags(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "static-input", "deploy.yaml"), deploymentYAML)
	writeFile(t, filepath.Join(dir, "envsubst-input", "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: env, namespace: ns}\ndata: {k: '${KUBENORM_CLI_DIR}'}\n")
	writeFile(t, filepath.Join(dir, "template-input", "cm.yaml.j2"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: tpl, namespace: ns}\n")
	t.Setenv("KUBENORM_CLI_DIR", "v")

	code, stdout, errOut := runCLI(t, "", "norm",
		"--static-dir", filepath.Join(dir, "static-input"),
		"--envsubst-dir", filepath.Join(dir, "envsubst-input"),
		"--template-dir", filepath.Join(dir, "template-input"))
	if code != 0 || !strings.Contains(stdout, "kind: Deployment") || !strings.Contains(stdout, "name: env") || !strings.Contains(stdout, "name: tpl") || errOut != "" {
		t.Fatalf("got %d:\n%s%s", code, stdout, errOut)
	}

	// Directories only.
	for _, flag := range []string{"--static-dir", "--envsubst-dir", "--template-dir"} {
		code, _, errOut = runCLI(t, "", "norm", flag, filepath.Join(dir, "static-input", "deploy.yaml"))
		if code != 2 || !strings.Contains(errOut, flag+" ") || !strings.Contains(errOut, "not a directory") {
			t.Fatalf("%s: got %d: %s", flag, code, errOut)
		}
	}

	testNormDirFlagsMore(t, dir)
}

// testNormDirFlagsMore is TestNorm_DirFlags, continued (cyclop).
func testNormDirFlagsMore(t *testing.T, dir string) {
	t.Helper()

	// A symlink to a directory is read like the directory.
	link := filepath.Join(dir, "link")

	err := os.Symlink(filepath.Join(dir, "static-input"), link)
	if err != nil {
		t.Fatal(err)
	}

	code, stdout, errOut := runCLI(t, "", "norm", "--static-dir", link)
	if code != 0 || !strings.Contains(stdout, "kind: Deployment") {
		t.Fatalf("symlink: got %d:\n%s%s", code, stdout, errOut)
	}

	code, _, errOut = runCLI(t, "", "norm", "--check", "--static-dir", filepath.Join(dir, "static-input"))
	if code != 1 || !strings.Contains(errOut, "deploy.yaml") {
		t.Fatalf("--check --static-dir: got %d: %s", code, errOut)
	}

	// A deprecated flag given twice warns once.
	_, _, errOut = runCLI(t, "", "norm", "--envsubst", filepath.Join(dir, "envsubst-input"), "--envsubst", filepath.Join(dir, "static-input"))
	if n := strings.Count(errOut, "Flag --envsubst has been deprecated"); n != 1 {
		t.Fatalf("warned %d times:\n%s", n, errOut)
	}

	// The deprecated names still work, with files too, and warn.
	code, stdout, errOut = runCLI(t, "", "norm",
		"--envsubst", filepath.Join(dir, "envsubst-input", "cm.yaml"),
		"--template", filepath.Join(dir, "template-input"))
	if code != 0 || !strings.Contains(stdout, "name: env") || !strings.Contains(stdout, "name: tpl") ||
		!strings.Contains(errOut, "Flag --envsubst has been deprecated, it will be removed, use --envsubst-dir") ||
		!strings.Contains(errOut, "Flag --template has been deprecated, it will be removed, use --template-dir") ||
		strings.Contains(stdout, "deprecated") {
		t.Fatalf("got %d:\n%s%s", code, stdout, errOut)
	}
}

func TestHelpLinksToDocs(t *testing.T) {
	t.Parallel()

	// Every command has a page, except these.
	for _, c := range buildRootCmd(nil, nil, nil).Commands() {
		_, ok := docPages[c.Name()]
		if !ok && !c.Hidden && c.Name() != "version" {
			t.Errorf("command %s has no entry in docPages", c.Name())
		}
	}

	for name, page := range docPages {
		args := []string{"-h"}
		if name != toolName {
			args = []string{name, "-h"}
		}

		code, stdout, _ := runCLI(t, "", args...)
		if code != 0 || !strings.Contains(stdout, "Documentation: "+docsURL+page+"\n") {
			t.Errorf("%v: no link to %s%s:\n%s", args, docsURL, page, stdout)
		}

		checkDocPage(t, page)
	}
}

// checkDocPage fails if the page (like "rmp.html#some-heading") is not in
// docs/, or has no heading for the anchor.
func checkDocPage(t *testing.T, page string) {
	t.Helper()

	file, anchor, _ := strings.Cut(page, "#")
	if file == "" {
		file = "index.html"
	}

	data, err := os.ReadFile(filepath.Join("docs", strings.TrimSuffix(file, ".html")+".md"))
	if err != nil {
		t.Error(err)

		return
	}

	if anchor == "" {
		return
	}

	for line := range strings.SplitSeq(string(data), "\n") {
		heading, ok := strings.CutPrefix(strings.TrimLeft(line, "#"), " ")
		if ok && strings.HasPrefix(line, "#") && headingID(heading) == anchor {
			return
		}
	}

	t.Errorf("%s: no heading for #%s", file, anchor)
}

// headingID returns the id kramdown (GitHub Pages) gives a heading: lower
// case, only letters, digits, spaces and dashes, spaces become dashes.
func headingID(heading string) string {
	var b strings.Builder

	for _, r := range strings.ToLower(heading) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}

	return b.String()
}

func TestNormPatches(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	patches := filepath.Join(dir, "patches")
	writeFile(t, filepath.Join(patches, "10-replicas.yaml"),
		"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: demo}\nspec: {replicas: 3}\n")

	stdin := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: demo}\nspec: {replicas: 1}\n"

	code, stdout, stderr := runCLI(t, stdin, "norm", "-", "--patches", patches)
	if code != 0 || !strings.Contains(stdout, "replicas: 3") {
		t.Fatalf("code %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	code, stdout, _ = runCLI(t, stdin, "explain", "-", "--patches", patches)
	if code != 0 || !strings.Contains(stdout, "~ spec.replicas: 1 -> 3  [patch "+filepath.Join(patches, "10-replicas.yaml")+"]") {
		t.Fatalf("code %d, explain:\n%s", code, stdout)
	}

	code, _, stderr = runCLI(t, "", "norm", "--check", "--patches", patches, dir)
	if code != exitError || !strings.Contains(stderr, "--check and --patches are mutually exclusive") {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}

	// A patch that matches nothing stops norm before anything is written.
	out := filepath.Join(dir, "out")

	code, _, stderr = runCLI(t, strings.Replace(stdin, "name: web", "name: api", 2), "norm", "-", "--patches", patches, "-o", out)
	if code != exitError || !strings.Contains(stderr, "matches no resource: Deployment.apps demo/web") {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}

	_, err := os.Stat(out)
	if !os.IsNotExist(err) {
		t.Fatalf("out dir written: %v", err)
	}
}

func TestNormUnmatchedPodSelectors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	stdin := `apiVersion: apps/v1
kind: Deployment
metadata: {name: gw, namespace: demo}
spec:
  selector: {matchLabels: {app: gw-intern}}
  template:
    metadata: {labels: {app: gw-intern}}
    spec:
      containers: [{name: c, image: i}]
      affinity:
        podAntiAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
          - {topologyKey: kubernetes.io/hostname, labelSelector: {matchLabels: {app: gw-intrn}}}
`

	// An error, nothing is written.
	code, _, stderr := runCLI(t, stdin, "norm", "-", "-o", out)
	if code != exitError || !strings.Contains(stderr, "Error: pod selectors that match no pod of the input:\n  Deployment demo/gw from stdin: spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector (app=gw-intrn) matches no pod") ||
		!strings.Contains(stderr, "use --allow-unmatched-pod-selectors") {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}

	_, err := os.Stat(out)
	if !os.IsNotExist(err) {
		t.Fatalf("out dir written: %v", err)
	}

	// A warning with --allow-unmatched-pod-selectors.
	code, stdout, stderr := runCLI(t, stdin, "norm", "-", "--allow-unmatched-pod-selectors")
	if code != 0 || !strings.Contains(stdout, "app: gw-intrn") ||
		!strings.Contains(stderr, "Warning: Deployment demo/gw from stdin: spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector (app=gw-intrn) matches no pod") {
		t.Fatalf("code %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	// explain shows the explanation, with a warning.
	code, stdout, stderr = runCLI(t, stdin, "explain", "-")
	if code != 0 || !strings.Contains(stdout, "Deployment") || !strings.Contains(stderr, "Warning: Deployment demo/gw from stdin") {
		t.Fatalf("code %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	// Without the typo.
	code, _, stderr = runCLI(t, strings.Replace(stdin, "gw-intrn", "gw-intern", 1), "norm", "-")
	if code != 0 || stderr != "" {
		t.Fatalf("code %d, stderr:\n%s", code, stderr)
	}
}

// Without "-" norm would ignore a piped stdin: the output would silently
// miss the piped resources. That is an error.
func TestNormFailsOnUnreadStdin(t *testing.T) {
	static := t.TempDir()
	writeFile(t, filepath.Join(static, "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: static\n  namespace: demo\n")

	piped := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: piped\n  namespace: demo\n"

	nonEmpty := filepath.Join(t.TempDir(), "in.yaml")
	writeFile(t, nonEmpty, piped)

	empty := filepath.Join(t.TempDir(), "empty")
	writeFile(t, empty, "")

	const errUnread = `"-" is not given`

	for _, tc := range []struct {
		name     string
		stdin    func(t *testing.T) *os.File
		args     []string
		wantCode int
		want     []string // in stdout, or in stderr if wantCode != 0
	}{
		{"pipe without -", pipeStdin(piped), []string{"--static-dir", static}, 2, []string{errUnread}},
		{"pipe with --check without -", pipeStdin(piped), []string{"--check", "--static-dir", static}, 2, []string{errUnread}},
		{"pipe with -", pipeStdin(piped), []string{"-", "--static-dir", static}, 0, []string{"name: piped", "name: static"}},
		{"non-empty file without -", openStdin(nonEmpty), []string{"--static-dir", static}, 2, []string{errUnread}},
		{"empty file without -", openStdin(empty), []string{"--static-dir", static}, 0, []string{"name: static"}},
		{"/dev/null without -", openStdin(os.DevNull), []string{"--static-dir", static}, 0, []string{"name: static"}},
		{"empty pipe without -", pipeStdin(""), []string{"--static-dir", static}, 0, []string{"name: static"}},
		{"empty pipe with --check without -", pipeStdin(""), []string{"--check", "--static-dir", static}, 0, nil},
		{"consumed file without -", consumedStdin(nonEmpty), []string{"--static-dir", static}, 0, []string{"name: static"}},
		{"--template - keeps its own error", pipeStdin(piped), []string{"--template", "-"}, 2, []string{"templates can't be read from stdin"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(noDiscovery(append([]string{"norm"}, tc.args...)), tc.stdin(t), &stdout, &stderr)

			got := stdout.String()
			if tc.wantCode != 0 {
				got = stderr.String()
			}

			if code != tc.wantCode || !containsAll(got, tc.want) {
				t.Fatalf("expected %d with %q, got %d:\nstdout:\n%s\nstderr:\n%s", tc.wantCode, tc.want, code, stdout.String(), stderr.String())
			}
		})
	}
}

// Every command that reads inputs fails on unread stdin, not only norm.
func TestUnreadStdinEveryCommand(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: static\n  namespace: demo\n")

	piped := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: piped\n  namespace: demo\n"

	for _, args := range [][]string{
		{"norm", dir},
		{"norm", "--check", dir},
		{"explain", dir},
		{"explain", "--static-dir", dir},
		{"diff", dir, dir},
		{"duplicates", dir},
		{"api-versions", dir},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			code := run(noDiscovery(args), pipeStdin(piped)(t), &stdout, &stderr)
			if code != 2 || !strings.Contains(stderr.String(), `"-" is not given`) || !strings.Contains(stderr.String(), "| kubenorm "+args[0]+" - DIR") {
				t.Fatalf("got %d:\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
			}

			// With "-" stdin is read: no error.
			stdout.Reset()
			stderr.Reset()

			withStdin := append(slices.Clone(args), "-")
			if args[0] == "diff" {
				withStdin = []string{"diff", dir, "-"}
			}

			code = run(noDiscovery(withStdin), pipeStdin(piped)(t), &stdout, &stderr)
			if code == 2 {
				t.Fatalf("%v: got %d:\n%s", withStdin, code, stderr.String())
			}
		})
	}
}

// The commands that normalize note skipped SOPS-encrypted documents; the
// others do not skip them, so they do not note them either.
func TestSOPSNote(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "secret.yaml"), "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\n  namespace: ns\ndata:\n  pw: ENC[x]\nsops:\n  mac: ENC[y]\n")

	for _, tc := range []struct {
		args []string
		note bool
	}{
		{[]string{"norm", "--allow-empty", dir}, true},
		{[]string{"norm", "--check", dir}, true},
		{[]string{"explain", dir}, true},
		{[]string{"diff", dir, t.TempDir()}, true},
		{[]string{"duplicates", dir}, false},
		{[]string{"api-versions", dir}, false},
	} {
		code, _, errOut := runCLI(t, "", tc.args...)
		if code == 2 || strings.Contains(errOut, "Skipped SOPS-encrypted ns/Secret/s.yaml") != tc.note {
			t.Errorf("%v: got %d, want note %v: %s", tc.args, code, tc.note, errOut)
		}
	}
}

// explain reads the directory flags like norm.
func TestExplain_DirFlags(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "static-input", "deploy.yaml"), deploymentYAML)
	writeFile(t, filepath.Join(dir, "envsubst-input", "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: env, namespace: ns}\ndata: {k: '${KUBENORM_EXPLAIN_DIR}'}\n")
	writeFile(t, filepath.Join(dir, "template-input", "cm.yaml.j2"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: tpl, namespace: ns}\ndata: {k: '{{ values.k }}'}\n")
	writeFile(t, filepath.Join(dir, "values.yaml"), "k: from-values\n")
	t.Setenv("KUBENORM_EXPLAIN_DIR", "v")

	code, stdout, errOut := runCLI(t, "", "explain",
		"--static-dir", filepath.Join(dir, "static-input"),
		"--envsubst-dir", filepath.Join(dir, "envsubst-input"),
		"--template-dir", filepath.Join(dir, "template-input"),
		"--template-values", filepath.Join(dir, "values.yaml"))
	if code != 0 || !containsAll(stdout, []string{"demo/apps_Deployment/web.yaml", "ns/ConfigMap/env.yaml", "ns/ConfigMap/tpl.yaml", "- status:"}) {
		t.Fatalf("got %d:\n%s%s", code, stdout, errOut)
	}

	code, _, errOut = runCLI(t, "", "explain")
	if code != 2 || !strings.Contains(errOut, "requires at least 1 arg") {
		t.Fatalf("explain without inputs: got %d: %s", code, errOut)
	}

	code, _, errOut = runCLI(t, "", "explain", "--envsubst-dir", filepath.Join(dir, "static-input", "deploy.yaml"))
	if code != 2 || !strings.Contains(errOut, "not a directory") {
		t.Fatalf("explain --envsubst-dir FILE: got %d: %s", code, errOut)
	}

	// The deprecated forms are norm only.
	code, _, errOut = runCLI(t, "", "explain", "--envsubst", filepath.Join(dir, "envsubst-input"))
	if code != 2 || !strings.Contains(errOut, "unknown flag: --envsubst") {
		t.Fatalf("explain --envsubst: got %d: %s", code, errOut)
	}
}

func containsAll(s string, subs []string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}

	return true
}

// pipeStdin returns a pipe that yields content.
func pipeStdin(content string) func(t *testing.T) *os.File {
	return func(t *testing.T) *os.File {
		t.Helper()

		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}

		// Far below the pipe buffer: the write does not block.
		_, err = w.WriteString(content)
		if err != nil {
			t.Fatal(err)
		}

		err = w.Close()
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = r.Close() })

		return r
	}
}

// openStdin returns the file path, opened for reading.
func openStdin(path string) func(t *testing.T) *os.File {
	return func(t *testing.T) *os.File {
		t.Helper()

		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = f.Close() })

		return f
	}
}

// consumedStdin returns the file path, opened for reading and read to the end.
func consumedStdin(path string) func(t *testing.T) *os.File {
	return func(t *testing.T) *os.File {
		t.Helper()

		f := openStdin(path)(t)

		_, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}

		return f
	}
}

// fullWriter fails every write, like stdout redirected to /dev/full.
type fullWriter struct{}

func (fullWriter) Write([]byte) (int, error) {
	return 0, errors.New("no space left on device")
}

// A failed write to stdout must not exit 0 (or 1 for duplicates).
func TestStdoutWriteErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		stdin string
		args  []string
	}{
		{"", []string{"version"}},
		{"", []string{"show-common-config"}},
		{widgetCRDYAML, []string{"api-versions", "-"}},
		{normalizedDeployment + "---\n" + normalizedDeployment, []string{"duplicates", "-"}},
		{"", []string{"norm", "--no-config-discovery", "--allow-empty", "-"}},
		{deploymentYAML, []string{"norm", "--no-config-discovery", "-"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Parallel()

			var stderr bytes.Buffer

			code := run(tc.args, strings.NewReader(tc.stdin), fullWriter{}, &stderr)
			if code != exitError || !strings.Contains(stderr.String(), "no space left on device") {
				t.Fatalf("exit %d, want %d; stderr: %s", code, exitError, stderr.String())
			}
		})
	}
}

// A temporary directory left by a killed "norm --clean-out-dir" next to the
// out-dir is not read back as input, and the user is told to delete it.
func TestNorm_SkipsTemporaryOutDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "in", "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a, namespace: ns}\n")
	writeFile(t, filepath.Join(dir, "in", ".zz.kubenorm-1", "new", "cm.yaml"), "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: b, namespace: ns}\n")

	code, out, errOut := runCLI(t, "", "norm", filepath.Join(dir, "in"))
	if code != 0 || strings.Contains(out, "name: b") || !strings.Contains(out, "name: a") {
		t.Fatalf("exit %d, stdout:\n%s\nstderr: %s", code, out, errOut)
	}

	want := "Warning: skipped " + filepath.Join(dir, "in", ".zz.kubenorm-1") + `: a temporary directory of an interrupted "kubenorm norm --clean-out-dir", delete it` + "\n"
	if errOut != want {
		t.Fatalf("stderr: got %q, want %q", errOut, want)
	}
}
