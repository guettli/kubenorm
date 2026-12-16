package normalize

import (
	"encoding/base64"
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
		certificate   = "-----BEGIN " + "CERTIFICATE-----\nMIIfixturecert\n-----END CERTIFICATE-----"
		pgpKey        = "-----BEGIN PGP " + "PRIVATE KEY BLOCK-----\nPGPfixture\n-----END PGP PRIVATE KEY BLOCK-----"
		slackHook     = "hooks.slack.com/" + "services/T00000000/B00000000/fixturefixturefixture"
	)

	rancherKubeconfig := "kubeconfig-user-" + "abcde:" + rancherSecret
	longPrivateKey := "-----BEGIN " + "PRIVATE KEY-----\n" + strings.Repeat("long-fixture-body-", 20) + "\n-----END PRIVATE KEY-----"
	smallPrivateKey := "-----BEGIN " + "PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIfixturefixturefixturefixture\n-----END PRIVATE KEY-----"
	wrappedSmall := strings.Split(wrap(base64.StdEncoding.EncodeToString([]byte(smallPrivateKey)), 100, "\n"), "\n")
	wrapped76 := strings.Split(wrap(base64.StdEncoding.EncodeToString([]byte(longPrivateKey)), 76, "\n"), "\n")
	wrapped60 := strings.Split(wrap(base64.StdEncoding.EncodeToString([]byte(longPrivateKey)), 60, "\n"), "\n")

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
            - {name: LOG_LEVEL, value: debug}
            - {name: PWD, value: /app}
            - {name: GOOGLE_APPLICATION_CREDENTIALS, value: /var/secrets/gcp.json}
            - {name: TOKEN_AUDIENCE, value: fixture-audience}
            - {name: PASSWORD_MIN_LENGTH, value: "12"}
            - {name: ENABLE_TOKEN_AUTH, value: "true"}
            - {name: SECRET_NAMESPACE, value: fixture-namespace}
            - {name: AWS_SECRET_ACCESS_KEY, value: fixture-aws-secret}
            - {name: AWS_ACCESS_KEY_ID, value: fixture-key-id}
            - {name: GITHUB_TOKEN, value: "${FROM_ENV}"}`,
			leaks: []string{"fixture-env-token-value", "fixture-env-password", "H4sIfixture", "fixture-aws-secret"},
			keeps: []string{
				"/var/run/token", "my-secret", "$(OTHER)", "debug", "example.com/keep", "/app",
				"/var/secrets/gcp.json", "fixture-audience", `"12"`, `"true"`, "fixture-namespace",
				"fixture-key-id", "${FROM_ENV}",
			},
		},
		{
			name: "name/value lists outside of env, and flags in args",
			in: `apiVersion: provisioning.cattle.io/v1
kind: Cluster
metadata: {name: c, namespace: fleet-default}
spec:
  agentEnvVars:
  - {name: HTTP_PROXY_PASSWORD, value: fixture-agent-pass}
  - {name: HTTP_PROXY, value: http://proxy:3128}
  args:
  - --password=fixture-flag-pass
  - --api-token=fixture-flag-token
  - --dynamic-serving-ca-secret-name=fixture-secret-name
  - --oidc-client-secret-file=/etc/oidc/secret`,
			leaks: []string{"fixture-agent-pass", "fixture-flag-pass", "fixture-flag-token"},
			keeps: []string{"http://proxy:3128", "fixture-secret-name", "/etc/oidc/secret"},
		},
		{
			name: "URLs: empty user, compact JSON, ports",
			in: `apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: default}
data:
  redis: redis://:fixture-redis-pass@redis:6379/0
  json: '{"url":"http://svc:8080","contact":"ops@example.com"}'
  at: https://user:fixture-at@pass@host/x`,
			leaks: []string{"fixture-redis-pass", "fixture-at"},
			keeps: []string{`{"url":"http://svc:8080","contact":"ops@example.com"}`, "@redis:6379/0"},
		},
		{
			name: "flags in compact JSON, a query with an @, camelCase names, flag and value as two args",
			in: `apiVersion: example.com/v1
kind: Config
metadata: {name: c, namespace: default}
data:
  json: '{"args":["--db-password=fixture-json-pass","--log-level=info"]}'
  dsn: postgres://u:fixture-dsn-pass@db:5432?x=a@b
  camel: --clientSecret=fixture-camel-secret
spec:
  env:
  - {name: dbPassword, value: fixture-camel-pass}
  args: ["--password", "fixture-separate-pass", "--verbose", "--token", "--next", "--secret-name", "fixture-name"]`,
			leaks: []string{"fixture-json-pass", "fixture-dsn-pass", "fixture-camel-secret", "fixture-camel-pass", "fixture-separate-pass"},
			keeps: []string{`"--log-level=info"]}`, "@db:5432?x=a@b", "--next", "fixture-name"},
		},
		{
			name: "base64 private key wrapped over lines",
			in: `apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: default}
data:
  key: |
    ` + wrap(base64.StdEncoding.EncodeToString([]byte(longPrivateKey)), 76, "\n    ") + `
    plain-after`,
			leaks: []string{wrapped76[1], wrapped76[len(wrapped76)-1]},
			keeps: []string{"plain-after"},
		},
		{
			name: "small base64 private key in two lines at an unusual width",
			in: `apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: default}
data:
  key: |
    ` + wrap(base64.StdEncoding.EncodeToString([]byte(smallPrivateKey)), 100, "\n    ") + `
    plain-after`,
			leaks: []string{wrappedSmall[1]},
			keeps: []string{"plain-after"},
		},
		{
			name: "base64 private key wrapped at an unusual width",
			in: `apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: default}
data:
  key: |
    ` + wrap(base64.StdEncoding.EncodeToString([]byte(longPrivateKey)), 60, "\n    ") + `
    plain-after`,
			leaks: []string{wrapped60[1], wrapped60[len(wrapped60)-2], wrapped60[len(wrapped60)-1]},
			keeps: []string{"plain-after"},
		},
		{
			name: "base64 private key on one line keeps the next line; acronym names",
			in: `apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: default}
data:
  config: |
    client-key-data: ` + base64.StdEncoding.EncodeToString([]byte(longPrivateKey)) + `
    token-file: /x
    plain
spec:
  env:
  - {name: DBPassword, value: fixture-acronym-pass}`,
			leaks: []string{wrapped76[1], "fixture-acronym-pass"},
			keeps: []string{"client-key-data: " + RedactionMarker + "\n", "token-file: /x", "plain"},
		},
		{
			name: "base64 private key, but not a base64 certificate; PGP; Rancher kubeconfig token; Slack webhook",
			in: `apiVersion: v1
kind: ConfigMap
metadata: {name: kubeconfig, namespace: default}
data:
  config: |
    client-key-data: ` + base64.StdEncoding.EncodeToString([]byte(privateKey)) + `
    certificate-authority-data: ` + base64.StdEncoding.EncodeToString([]byte(certificate)) + `
    pgp: |
      ` + strings.ReplaceAll(pgpKey, "\n", "\n      ") + `
    rancher: ` + rancherKubeconfig + `
    slack: https://` + slackHook,
			leaks: []string{base64.StdEncoding.EncodeToString([]byte(privateKey)), "PGPfixture", rancherSecret, "T00000000/B00000000"},
			keeps: []string{base64.StdEncoding.EncodeToString([]byte(certificate))},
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

func wrap(s string, width int, sep string) string {
	var parts []string
	for len(s) > width {
		parts = append(parts, s[:width])
		s = s[width:]
	}

	return strings.Join(append(parts, s), sep)
}
