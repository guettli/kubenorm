package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const hookInput = `apiVersion: batch/v1
kind: Job
metadata:
  name: migrate
  namespace: app
  annotations: {helm.sh/hook: pre-install}
spec:
  template:
    spec:
      restartPolicy: Never
      containers: [{name: m, image: busybox}]
---
apiVersion: v1
kind: Secret
metadata: {name: db, namespace: app}
stringData: {pw: x}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: cm, namespace: app}
`

func TestNorm_HelmHooksAndRejectKinds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		config     string
		wantCode   int
		wantStderr []string
		// wantFiles are written below -o; nil: -o must not exist.
		wantFiles []string
	}{
		{
			name:       "default warns",
			wantStderr: []string{"Warning: Helm hook pre-install: app/batch_Job/migrate.yaml\nWarning: Flux and kubectl apply Helm hooks like normal resources;"},
			wantFiles:  []string{"app/batch_Job/migrate.yaml", "app/Secret/db.yaml", "app/ConfigMap/cm.yaml"},
		},
		{
			name:      "keep",
			args:      []string{"--helm-hooks", "keep"},
			wantFiles: []string{"app/batch_Job/migrate.yaml", "app/Secret/db.yaml", "app/ConfigMap/cm.yaml"},
		},
		{
			name:      "drop",
			args:      []string{"--helm-hooks=drop"},
			wantFiles: []string{"app/Secret/db.yaml", "app/ConfigMap/cm.yaml"},
		},
		{
			name:       "fail writes nothing",
			args:       []string{"--helm-hooks=fail"},
			wantCode:   exitError,
			wantStderr: []string{"Job app/migrate from stdin (--helm-hooks=fail: Helm hook pre-install)", "--no-hooks", "check what the hooks do"},
		},
		{
			name:       "reject kinds writes nothing",
			args:       []string{"--reject-kinds", "ConfigMap", "--reject-kinds", "Sec*"},
			wantCode:   exitError,
			wantStderr: []string{"Secret app/db from stdin (--reject-kinds Sec*)", "ConfigMap app/cm from stdin (--reject-kinds ConfigMap)", "--exclude-kinds"},
		},
		{
			name:      "reject kinds after the filters",
			args:      []string{"--reject-kinds", "Secret", "--exclude-kinds", "Secret", "--helm-hooks=keep"},
			wantFiles: []string{"app/batch_Job/migrate.yaml", "app/ConfigMap/cm.yaml"},
		},
		{
			name:       "config",
			config:     "rejectKinds: [Secret]\nhelmHooks: fail\n",
			wantCode:   exitError,
			wantStderr: []string{"Secret app/db from stdin (rejectKinds in ", "Job app/migrate from stdin (helmHooks: fail in ", "SOPS"},
		},
		{
			name:      "flag overrides helmHooks of the config",
			config:    "helmHooks: fail\n",
			args:      []string{"--helm-hooks=drop"},
			wantFiles: []string{"app/Secret/db.yaml", "app/ConfigMap/cm.yaml"},
		},
		{
			name:       "invalid mode",
			args:       []string{"--helm-hooks=maybe"},
			wantCode:   exitError,
			wantStderr: []string{`--helm-hooks: invalid helm hooks mode "maybe"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			out := filepath.Join(dir, "out")
			args := append([]string{"norm", "-", "-o", out}, tt.args...)

			if tt.config != "" {
				config := filepath.Join(dir, "config.yaml")
				writeFile(t, config, tt.config)
				args = append(args, "--config", config)
			}

			code, _, errOut := runCLI(t, hookInput, args...)
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d: %s", code, tt.wantCode, errOut)
			}

			checkStderr(t, errOut, tt.wantStderr)
			checkOutFiles(t, out, tt.wantFiles)
		})
	}
}

// checkStderr checks that stderr contains every want, and is empty if
// want is.
func checkStderr(t *testing.T, stderr string, want []string) {
	t.Helper()

	for _, w := range want {
		if !strings.Contains(stderr, w) {
			t.Errorf("stderr does not contain %q:\n%s", w, stderr)
		}
	}

	if len(want) == 0 && stderr != "" {
		t.Errorf("unexpected stderr:\n%s", stderr)
	}
}

// checkOutFiles checks the files below out (slash paths); nil want: out
// must not exist.
func checkOutFiles(t *testing.T, out string, want []string) {
	t.Helper()

	if want == nil {
		_, err := os.Stat(out)
		if !os.IsNotExist(err) {
			t.Fatalf("%s must not be written: %v", out, err)
		}

		return
	}

	var got []string

	err := filepath.WalkDir(out, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(out, path)
			got = append(got, filepath.ToSlash(rel))
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(got)

	if want = slices.Sorted(slices.Values(want)); !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
}

// TestNormCheck_HelmHooks: --helm-hooks=drop is a filter flag like --kind,
// so --check ignores what it drops; helmHooks: drop of the config is a rule,
// so --check reports the file that norm would not write.
func TestNormCheck_HelmHooks(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "out")

	code, _, errOut := runCLI(t, hookInput, "norm", "-", "-o", out, "--helm-hooks=keep")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}

	code, _, errOut = runCLI(t, "", "norm", "--check", out, "--helm-hooks=drop")
	if code != 0 {
		t.Fatalf("--check --helm-hooks=drop: exit %d: %s", code, errOut)
	}

	config := filepath.Join(dir, "config.yaml")
	writeFile(t, config, "helmHooks: drop\n")

	code, _, errOut = runCLI(t, "", "norm", "--check", out, "--config", config)
	if code != exitDifferences {
		t.Fatalf("--check with helmHooks: drop in the config: exit %d, want 1: %s", code, errOut)
	}

	code, _, errOut = runCLI(t, "", "norm", "--check", out, "--helm-hooks=fail")
	if code != exitError || !strings.Contains(errOut, "Job app/migrate from "+filepath.Join(out, "app", "batch_Job", "migrate.yaml")) {
		t.Fatalf("--check --helm-hooks=fail: exit %d, want 2: %s", code, errOut)
	}
}

func TestExplainAndDiff_HelmHooks(t *testing.T) {
	t.Parallel()

	code, out, errOut := runCLI(t, hookInput, "explain", "-", "--helm-hooks=fail", "--reject-kinds", "Secret")
	if code != 0 {
		t.Fatalf("explain: exit %d: %s", code, errOut)
	}

	for _, want := range []string{
		"rejected, norm fails: --helm-hooks=fail: Helm hook pre-install",
		"rejected, norm fails: --reject-kinds Secret",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("explain output does not contain %q:\n%s", want, out)
		}
	}

	code, _, errOut = runCLI(t, hookInput, "explain", "-")
	if code != 0 || errOut != "" {
		t.Fatalf("explain keeps hooks silently by default: exit %d:\n%s", code, errOut)
	}

	code, out, errOut = runCLI(t, hookInput, "explain", "-", "--helm-hooks=drop")
	if code != 0 || !strings.Contains(out, "dropped: --helm-hooks=drop: Helm hook pre-install") {
		t.Fatalf("explain --helm-hooks=drop: exit %d:\n%s%s", code, out, errOut)
	}

	dir := t.TempDir()
	old := filepath.Join(dir, "old.yaml")
	writeFile(t, old, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: app}\n")

	code, _, errOut = runCLI(t, hookInput, "diff", old, "-", "--helm-hooks=drop", "--exclude-kinds", "Secret")
	if code != 0 {
		t.Fatalf("diff: exit %d: %s", code, errOut)
	}

	if !strings.Contains(errOut, "--helm-hooks=drop: Helm hook") {
		t.Errorf("skip summary does not count the hook:\n%s", errOut)
	}
}

func TestNorm_RejectKindsSecretHint(t *testing.T) {
	t.Parallel()

	code, _, errOut := runCLI(t, hookInput, "norm", "-", "--reject-kinds", "ConfigMap", "--helm-hooks=keep")
	if code != exitError || strings.Contains(errOut, "SOPS") {
		t.Fatalf("the Secret hint must only follow a rejected Secret: exit %d:\n%s", code, errOut)
	}
}

func TestNorm_HelmHooksFailPatchDelete(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	patch := filepath.Join(dir, "patches", "drop-migrate.yaml")
	writeFile(t, patch, "apiVersion: batch/v1\nkind: Job\nmetadata: {name: migrate, namespace: app}\n$patch: delete\n")

	code, _, errOut := runCLI(t, hookInput, "norm", "-", "--patches", filepath.Dir(patch), "--helm-hooks=fail")
	if code != 0 {
		t.Fatalf("a hook deleted by a patch must pass --helm-hooks=fail: exit %d: %s", code, errOut)
	}
}

// TestNorm_HelmHooksConfigBeatsDiscovered is not parallel: t.Chdir.
func TestNorm_HelmHooksConfigBeatsDiscovered(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "HEAD"), "")
	writeFile(t, filepath.Join(dir, discoveredConfigName), "helmHooks: fail\n")
	config := filepath.Join(dir, "keep.yaml")
	writeFile(t, config, "helmHooks: keep\n")
	t.Chdir(dir)

	code, _, errOut := runCLIWithDiscovery(t, hookInput, "norm", "-")
	if code != exitError {
		t.Fatalf("discovered helmHooks: fail: exit %d, want 2: %s", code, errOut)
	}

	code, _, errOut = runCLIWithDiscovery(t, hookInput, "norm", "-", "-c", config)
	if code != 0 || errOut != "" {
		t.Fatalf("-c helmHooks: keep must beat the discovered config: exit %d: %s", code, errOut)
	}
}

// TestDiff_NeverFailsForRejected: diff writes nothing, so rejected kinds
// and failing Helm hooks are warnings, once per resource even if both
// sides have it, and the default for hooks is keep.
func TestDiff_NeverFailsForRejected(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	old := filepath.Join(dir, "old.yaml")
	writeFile(t, old, hookInput)

	code, _, errOut := runCLI(t, hookInput, "diff", old, "-")
	if code != 0 || errOut != "" {
		t.Fatalf("diff without flags: exit %d, want 0 and no warning:\n%s", code, errOut)
	}

	config := filepath.Join(dir, "config.yaml")
	writeFile(t, config, "rejectKinds: [Secret]\nhelmHooks: fail\n")

	code, _, errOut = runCLI(t, hookInput, "diff", old, "-", "-c", config)
	if code != 0 {
		t.Fatalf("diff with rejectKinds in the config: exit %d, want 0:\n%s", code, errOut)
	}

	for _, want := range []string{"Warning: rejected: app/Secret/db.yaml (rejectKinds in ", "Warning: rejected: app/batch_Job/migrate.yaml (helmHooks: fail in "} {
		if strings.Count(errOut, want) != 1 {
			t.Errorf("want %q once:\n%s", want, errOut)
		}
	}

	code, _, errOut = runCLI(t, hookInput, "diff", old, "-", "--helm-hooks=warn")
	if code != 0 || strings.Count(errOut, "Warning: Helm hook pre-install: app/batch_Job/migrate.yaml\n") != 1 || strings.Count(errOut, "Warning: Flux") != 1 {
		t.Fatalf("diff --helm-hooks=warn: exit %d, want one warning per hook and one hint:\n%s", code, errOut)
	}

	writeFile(t, config, "helmHooks: drop\n")

	code, _, errOut = runCLI(t, hookInput, "diff", old, "-", "-c", config)
	if code != 0 || !strings.Contains(errOut, "helmHooks: drop in "+config+": Helm hook") {
		t.Fatalf("skip summary must name the config: exit %d:\n%s", code, errOut)
	}
}
