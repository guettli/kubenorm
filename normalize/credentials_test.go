package normalize

import (
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func redactYAML(t *testing.T, in string) string {
	t.Helper()

	var obj map[string]any

	err := yaml.Unmarshal([]byte(in), &obj)
	if err != nil {
		t.Fatal(err)
	}

	err = (&Options{RedactSecrets: true}).Normalize(obj)
	if err != nil {
		t.Fatal(err)
	}

	out, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}

	return string(out)
}

func TestRedactCredentialsOutsideSecrets(t *testing.T) {
	t.Parallel()

	// Fixtures, not credentials; split so that secret scanners do not
	// report this file.
	const (
		rancherSecret = "abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnop"
		jwt           = "eyJ" + "hbGciOiJSUzI1NiJ9.eyJ" + "zdWIiOiJzeXN0ZW0ifQ.c2lnbmF0dXJlLXNpZ25hdHVyZQ"
		ghToken       = "gh" + "p_0123456789abcdefghijklmnopqrstuvwxyz"
		privateKey    = "-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEfixture\n-----END RSA PRIVATE KEY-----"
		password      = "fixture-url-" + "pass"
	)

	cases := []struct {
		name  string
		in    string
		leaks []string
		keeps []string
	}{
		{
			name: "Rancher Token",
			in: `apiVersion: management.cattle.io/v3
kind: Token
metadata: {name: token-abcde}
token: ` + rancherSecret + `
userId: u-abc
ttl: 0`,
			leaks: []string{rancherSecret},
			keeps: []string{"userId: u-abc", "token: " + RedactionMarker},
		},
		{
			name: "Rancher SamlToken",
			in: `apiVersion: management.cattle.io/v3
kind: SamlToken
metadata: {name: s, namespace: cattle-global-data}
token: ` + rancherSecret,
			leaks: []string{rancherSecret},
		},
		{
			name: "Rancher ClusterRegistrationToken repeats the token in its status",
			in: `apiVersion: management.cattle.io/v3
kind: ClusterRegistrationToken
metadata: {name: default-token, namespace: c-abc}
status:
  token: ` + rancherSecret + `
  command: kubectl apply -f https://rancher.example.com/v3/import/` + rancherSecret + `_c-abc.yaml
  manifestUrl: https://rancher.example.com/v3/import/` + rancherSecret + `_c-abc.yaml`,
			leaks: []string{rancherSecret},
			keeps: []string{"https://rancher.example.com/v3/import/" + RedactionMarker + "_c-abc.yaml"},
		},
		{
			name: "env literal with a credential name in a CronJob, and the copy annotation",
			in: `apiVersion: batch/v1
kind: CronJob
metadata:
  name: cleanup
  namespace: fleet-local
  annotations:
    objectset.rio.cattle.io/applied: H4sIfixture
    example.com/keep: "yes"
spec:
  schedule: "0 * * * *"
  jobTemplate:
    spec:
      template:
        spec:
          containers:
          - name: c
            image: example.com/c:v1
            env:
            - {name: CATTLE_TOKEN, value: fixture-env-token-value}
            - {name: DB_PASSWORD, value: fixture-env-password}
            - {name: TOKEN_FILE, value: /var/run/token}
            - {name: SECRET_NAME, value: my-secret}
            - {name: API_TOKEN, value: $(OTHER)}
            - {name: LOG_LEVEL, value: debug}`,
			leaks: []string{"fixture-env-token-value", "fixture-env-password", "H4sIfixture"},
			keeps: []string{"/var/run/token", "my-secret", "$(OTHER)", "debug", "example.com/keep"},
		},
		{
			name: "credentials by format in a ConfigMap",
			in: `apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: default}
data:
  config.yaml: |
    jwt: ` + jwt + `
    github: ` + ghToken + `
    remote: https://user:` + password + `@git.example.com/repo
    templated: https://x-access-token:${GITHUB_TOKEN}@github.com/o/r
    key: |
      ` + strings.ReplaceAll(privateKey, "\n", "\n      ") + `
    plain: hello`,
			leaks: []string{jwt, ghToken, "fixture-url-pass", "MIIEfixture"},
			keeps: []string{"plain: hello", "${GITHUB_TOKEN}", "https://user:" + RedactionMarker + "@git.example.com/repo"},
		},
		{
			name: "nothing to redact keeps the copy annotations to the config",
			in: `apiVersion: v1
kind: ConfigMap
metadata:
  name: c
  namespace: default
  annotations: {example.com/keep: "yes"}
data: {a: b}`,
			keeps: []string{"example.com/keep", "a: b"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			out := redactYAML(t, tc.in)
			for _, s := range tc.leaks {
				if strings.Contains(out, s) {
					t.Errorf("%q leaked:\n%s", s, out)
				}
			}

			for _, s := range tc.keeps {
				if !strings.Contains(out, s) {
					t.Errorf("%q missing:\n%s", s, out)
				}
			}
		})
	}
}

func TestRedactCredentialsOnlyWithFlag(t *testing.T) {
	t.Parallel()

	in := map[string]any{
		"apiVersion": "management.cattle.io/v3", "kind": "Token",
		"metadata": map[string]any{"name": "t"}, "token": "fixture-kept",
	}

	err := (&Options{}).Normalize(in)
	if err != nil {
		t.Fatal(err)
	}

	if in["token"] != "fixture-kept" {
		t.Fatalf("redacted without --redact-secrets: %v", in)
	}
}
