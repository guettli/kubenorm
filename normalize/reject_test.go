package normalize

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const rejectInput = `
apiVersion: batch/v1
kind: Job
metadata:
  name: migrate
  namespace: app
  annotations: {helm.sh/hook: "pre-install, pre-upgrade"}
spec:
  template:
    spec:
      restartPolicy: Never
      containers: [{name: m, image: busybox}]
---
apiVersion: v1
kind: Pod
metadata:
  name: test
  namespace: app
  annotations: {helm.sh/hook: test}
spec:
  containers: [{name: t, image: busybox}]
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

func keptNames(resources []Resource) []string {
	names := make([]string, 0, len(resources))
	for i := range resources {
		names = append(names, resources[i].Unstructured().GetName())
	}

	return names
}

func TestProcess_HelmHooksAndRejectKinds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		opts      Options
		config    string
		wantErr   error
		wantInErr []string
		wantKept  []string
		wantWarns []string
	}{
		{
			name:     "zero value keeps hooks silently",
			wantKept: []string{"migrate", "test", "db", "cm"},
		},
		{
			name:      "warn",
			opts:      Options{HelmHooks: HelmHooksWarn},
			wantKept:  []string{"migrate", "test", "db", "cm"},
			wantWarns: []string{"Helm hook pre-install,pre-upgrade: app/batch_Job/migrate.yaml", "Helm hook test: app/Pod/test.yaml", "Flux and kubectl apply Helm hooks"},
		},
		{
			name:      "fail lists every hook",
			opts:      Options{HelmHooks: HelmHooksFail},
			wantErr:   ErrHelmHook,
			wantInErr: []string{"Job app/migrate from in.yaml (--helm-hooks=fail: Helm hook pre-install,pre-upgrade)", "Pod app/test from in.yaml (--helm-hooks=fail: Helm hook test)"},
		},
		{
			name:     "fail ignores hooks a filter drops",
			opts:     Options{HelmHooks: HelmHooksFail, ExcludeKinds: []string{"Job", "Pod"}},
			wantKept: []string{"db", "cm"},
		},
		{
			name:     "drop",
			opts:     Options{HelmHooks: HelmHooksDrop},
			wantKept: []string{"db", "cm"},
		},
		{
			name:      "reject kinds",
			opts:      Options{RejectKinds: []string{"Sec*"}},
			wantErr:   ErrRejectedKind,
			wantInErr: []string{"Secret app/db from in.yaml (--reject-kinds Sec*)"},
		},
		{
			name:     "reject kinds after the filters",
			opts:     Options{RejectKinds: []string{"Secret"}, ExcludeKinds: []string{"Secret"}},
			wantKept: []string{"migrate", "test", "cm"},
		},
		{
			name:     "reject kinds of a dropped hook",
			opts:     Options{RejectKinds: []string{"Job", "Pod"}, HelmHooks: HelmHooksDrop},
			wantKept: []string{"db", "cm"},
		},
		{
			name:      "config",
			config:    "rejectKinds: [Secret]\nhelmHooks: fail\n",
			wantErr:   ErrRejectedKind,
			wantInErr: []string{"Secret app/db from in.yaml (rejectKinds in my.yaml: Secret)", "Job app/migrate from in.yaml (helmHooks: fail in my.yaml: Helm hook pre-install,pre-upgrade)"},
		},
		{
			name:      "a rejected Secret adds ErrRejectedSecret",
			opts:      Options{RejectKinds: []string{"Secret"}},
			wantErr:   ErrRejectedSecret,
			wantInErr: []string{"SOPS"},
		},
		{
			name:      "removeFields cannot hide a hook",
			opts:      Options{HelmHooks: HelmHooksFail},
			config:    "removeFields:\n- fields: [metadata.annotations.helm\\.sh/hook]\n",
			wantErr:   ErrHelmHook,
			wantInErr: []string{"Job app/migrate"},
		},
		{
			name:      "rejected as warnings",
			opts:      Options{HelmHooks: HelmHooksFail, RejectKinds: []string{"ConfigMap"}, RejectedAsWarnings: true},
			wantKept:  []string{"migrate", "test", "db", "cm"},
			wantWarns: []string{"rejected: app/batch_Job/migrate.yaml (--helm-hooks=fail: Helm hook pre-install,pre-upgrade)", "rejected: app/Pod/test.yaml", "rejected: app/ConfigMap/cm.yaml (--reject-kinds ConfigMap)"},
		},
		{
			name:     "option overrides helmHooks of the config",
			opts:     Options{HelmHooks: HelmHooksDrop},
			config:   "helmHooks: fail\n",
			wantKept: []string{"db", "cm"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			resources, err := ParseYAML([]byte(rejectInput), "in.yaml")
			if err != nil {
				t.Fatal(err)
			}

			opts := tt.opts
			if tt.config != "" {
				opts.Config, err = ParseConfig("my.yaml", []byte(tt.config))
				if err != nil {
					t.Fatal(err)
				}
			}

			var warns []string

			opts.Warn = func(msg string) { warns = append(warns, msg) }

			kept, err := opts.Process(resources)
			checkProcessResult(t, kept, err, warns, tt.wantErr, tt.wantInErr, tt.wantKept, tt.wantWarns)
		})
	}
}

// checkProcessResult checks the result of Process: the error and the
// texts in it, or the names of the kept resources and the warnings (by
// prefix).
func checkProcessResult(t *testing.T, kept []Resource, err error, warns []string, wantErr error, wantInErr, wantKept, wantWarns []string) {
	t.Helper()

	if wantErr != nil {
		if !errors.Is(err, wantErr) {
			t.Fatalf("got error %v, want %v", err, wantErr)
		}

		for _, want := range wantInErr {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error does not contain %q:\n%v", want, err)
			}
		}

		return
	}

	if err != nil {
		t.Fatal(err)
	}

	if got := keptNames(kept); !slices.Equal(got, wantKept) {
		t.Errorf("kept %v, want %v", got, wantKept)
	}

	if len(warns) != len(wantWarns) {
		t.Fatalf("got warnings %q, want %d", warns, len(wantWarns))
	}

	for i, want := range wantWarns {
		if !strings.HasPrefix(warns[i], want) {
			t.Errorf("warning %d: got %q, want prefix %q", i, warns[i], want)
		}
	}
}

func TestExplain_RejectedAndDroppedHooks(t *testing.T) {
	t.Parallel()

	resources, err := ParseYAML([]byte(rejectInput), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	opts := Options{HelmHooks: HelmHooksFail, RejectKinds: []string{"Secret"}}

	explanations, err := opts.Explain(resources)
	if err != nil {
		t.Fatalf("Explain must not fail for rejected resources: %v", err)
	}

	got := map[string]string{}
	for _, e := range explanations {
		got[e.Path] = e.Rejected
	}

	//nolint:gosec // reasons, not credentials
	want := map[string]string{
		"app/batch_Job/migrate.yaml": "--helm-hooks=fail: Helm hook pre-install,pre-upgrade",
		"app/Pod/test.yaml":          "--helm-hooks=fail: Helm hook test",
		"app/Secret/db.yaml":         "--reject-kinds Secret",
		"app/ConfigMap/cm.yaml":      "",
	}
	for path, reason := range want {
		if got[path] != reason {
			t.Errorf("%s: Rejected %q, want %q", path, got[path], reason)
		}
	}

	opts = Options{HelmHooks: HelmHooksDrop}

	explanations, err = opts.Explain(resources)
	if err != nil {
		t.Fatal(err)
	}

	if explanations[0].Dropped != "--helm-hooks=drop: Helm hook pre-install,pre-upgrade" {
		t.Errorf("Dropped %q", explanations[0].Dropped)
	}
}

func TestHelmHooksAndRejectKinds_Invalid(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name    string
		config  string
		opts    Options
		wantErr string
	}{
		{name: "config mode", config: "helmHooks: maybe\n", wantErr: `invalid helmHooks in my.yaml: invalid helm hooks mode "maybe"`},
		{name: "config glob", config: "rejectKinds: ['[']\n", wantErr: `invalid rejectKinds[1] in my.yaml`},
		{name: "config empty glob", config: "rejectKinds: ['']\n", wantErr: `invalid rejectKinds[1] in my.yaml`},
		{name: "option mode", opts: Options{HelmHooks: "maybe"}, wantErr: `invalid helm hooks mode "maybe"`},
		{name: "option glob", opts: Options{RejectKinds: []string{"["}}, wantErr: `invalid reject kind glob "["`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var err error
			if tt.config != "" {
				_, err = ParseConfig("my.yaml", []byte(tt.config))
			} else {
				_, err = tt.opts.Process(nil)
			}

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestConfigHelmHooks_LastConfigWins(t *testing.T) {
	t.Parallel()

	cfg := &Config{}

	for _, data := range []string{"helmHooks: fail\nrejectKinds: [Secret]\n", "rejectKinds: [ConfigMap]\n", "helmHooks: drop\n"} {
		c, err := ParseConfig("c.yaml", []byte(data))
		if err != nil {
			t.Fatal(err)
		}

		cfg.merge(c)
	}

	if cfg.HelmHooks() != HelmHooksDrop {
		t.Errorf("HelmHooks %q, want drop", cfg.HelmHooks())
	}

	if len(cfg.rejectKinds) != 2 {
		t.Errorf("rejectKinds %v, want Secret and ConfigMap", cfg.rejectKinds)
	}

	if (*Config)(nil).HelmHooks() != "" {
		t.Error("nil config must have no mode")
	}
}

func TestHelmHooksDrop_OriginOfTheConfig(t *testing.T) {
	t.Parallel()

	resources, err := ParseYAML([]byte(rejectInput), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := ParseConfig("my.yaml", []byte("helmHooks: drop\n"))
	if err != nil {
		t.Fatal(err)
	}

	opts := Options{Config: cfg}

	_, skipped, err := opts.ProcessSkipped(resources)
	if err != nil {
		t.Fatal(err)
	}

	if len(skipped) != 2 || skipped[0].Reason != "helmHooks: drop in my.yaml: Helm hook" {
		t.Fatalf("skipped %v, want 2 by helmHooks: drop in my.yaml", skipped)
	}
}

func TestHelmHooksFail_RejectsSettingTheAnnotation(t *testing.T) {
	t.Parallel()

	opts := Options{HelmHooks: HelmHooksFail, SetAnnotations: map[string]string{HelmHookAnnotation: "test"}}

	_, err := opts.Process(nil)
	if err == nil || !strings.Contains(err.Error(), "--helm-hooks=fail") {
		t.Fatalf("got %v, want an error about --helm-hooks=fail", err)
	}

	cfg, err := ParseConfig("my.yaml", []byte("helmHooks: fail\nsetMetadata:\n- kind: Job\n  annotations: {helm.sh/hook: test}\n"))
	if err != nil {
		t.Fatal(err)
	}

	opts = Options{Config: cfg}

	_, err = opts.Process(nil)
	if err == nil || !strings.Contains(err.Error(), "setMetadata[1] in my.yaml sets the annotation helm.sh/hook") {
		t.Fatalf("got %v, want an error about setMetadata", err)
	}

	opts.HelmHooks = HelmHooksKeep

	_, err = opts.Process(nil)
	if err != nil {
		t.Fatalf("keep: %v", err)
	}
}
