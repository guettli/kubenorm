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
			wantStderr: []string{"Warning: Helm hook pre-install: Job app/migrate from stdin"},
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
			wantStderr: []string{"Job app/migrate from stdin (pre-install)", "--no-hooks"},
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
			wantStderr: []string{"Secret app/db from stdin (rejectKinds in ", "Job app/migrate from stdin (pre-install)"},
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
