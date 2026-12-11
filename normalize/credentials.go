package normalize

import (
	"regexp"
	"strings"
)

// Credentials outside of Secrets, redacted by --redact-secrets like the
// values of Secrets: some tools store tokens in their own resources or in
// plain text in a Pod spec, so a dump of a cluster would contain them.

// rancherGroup is the API group of the resources of Rancher.
const rancherGroup = "management.cattle.io/"

// redactRancherCredentials redacts the API tokens of Rancher: Token and
// SamlToken (field token, plain text while the Rancher feature
// token-hashing is off), and ClusterRegistrationToken, whose status repeats
// the token in the commands and the manifest URL to register a cluster.
// It reports whether it changed something.
func redactRancherCredentials(obj map[string]any) bool {
	apiVersion, _ := obj["apiVersion"].(string)
	if !strings.HasPrefix(apiVersion, rancherGroup) {
		return false
	}

	kind, _ := obj["kind"].(string)
	switch kind {
	case "Token", "SamlToken":
		if v, ok := obj["token"].(string); ok && v != "" && v != RedactionMarker {
			obj["token"] = RedactionMarker
			return true
		}
	case "ClusterRegistrationToken":
		status, _ := obj["status"].(map[string]any)
		token, _ := status["token"].(string)

		if token == "" || token == RedactionMarker {
			return false
		}

		for key, val := range status {
			if s, ok := val.(string); ok && strings.Contains(s, token) {
				status[key] = strings.ReplaceAll(s, token, RedactionMarker)
			}
		}

		return true
	}

	return false
}

// credentialName matches names of environment variables which hold a
// credential: CATTLE_TOKEN, DB_PASSWORD, API_KEY, AWS_SECRET_ACCESS_KEY.
var credentialName = regexp.MustCompile(`(?i)(token|passw|pwd|secret|api_?key|private_?key|access_?key|credential)`)

// notCredentialName matches names which only refer to a credential or
// configure one: TOKEN_FILE, PASSWORD_PATH, SECRET_NAME, TOKEN_TTL.
var notCredentialName = regexp.MustCompile(`(?i)(_|^)(file|path|dir|name|ref|ttl|url|endpoint|enabled|type|id)$`)

// redactCredentialEnv redacts literal values of environment variables with
// a credential name in containers, init containers and ephemeral
// containers, anywhere in obj (Pods, Pod templates of workloads, CronJobs).
// A reference to another variable ($(VAR)) stays. It reports whether it
// changed something.
func redactCredentialEnv(v any) bool {
	changed := false

	switch typed := v.(type) {
	case map[string]any:
		for key, val := range typed {
			if key == "env" {
				if list, ok := val.([]any); ok && redactEnvList(list) {
					changed = true
				}

				continue
			}

			if redactCredentialEnv(val) {
				changed = true
			}
		}
	case []any:
		for _, val := range typed {
			if redactCredentialEnv(val) {
				changed = true
			}
		}
	}

	return changed
}

func redactEnvList(list []any) bool {
	changed := false

	for _, item := range list {
		env, ok := item.(map[string]any)
		if !ok {
			continue
		}

		name, _ := env["name"].(string)
		value, _ := env["value"].(string)

		if value == "" || value == RedactionMarker || strings.HasPrefix(value, "$(") {
			continue
		}

		if credentialName.MatchString(name) && !notCredentialName.MatchString(name) {
			env["value"] = RedactionMarker
			changed = true
		}
	}

	return changed
}

// credentialPatterns match credentials by their format, in any string:
// a ConfigMap with a config file, the args of a container, an annotation.
// Only formats which are unmistakable: no guessing by entropy.
var credentialPatterns = []*regexp.Regexp{
	// PEM private keys, the whole block.
	regexp.MustCompile(`-----BEGIN ([A-Z0-9]+ )*PRIVATE KEY-----[\s\S]*?-----END ([A-Z0-9]+ )*PRIVATE KEY-----`),
	// JSON Web Tokens (Kubernetes ServiceAccount tokens, OIDC tokens).
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	// GitHub, GitLab, Slack, AWS access key IDs.
	regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	// Rancher API tokens: token-abcde:<secret>.
	regexp.MustCompile(`\btoken-[a-z0-9]{5}:[a-z0-9]{40,}`),
}

// urlPassword matches the password of a URL (scheme://user:password@host).
// A placeholder like ${TOKEN} or $(TOKEN) stays.
var urlPassword = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^/\s@]+)@`)

// redactCredentialStrings replaces credentials found by their format in
// every string of obj. It reports whether it changed something.
func redactCredentialStrings(v any) bool {
	changed := false

	switch typed := v.(type) {
	case map[string]any:
		for key, val := range typed {
			if s, ok := val.(string); ok {
				if r := redactString(s); r != s {
					typed[key] = r
					changed = true
				}

				continue
			}

			if redactCredentialStrings(val) {
				changed = true
			}
		}
	case []any:
		for i, val := range typed {
			if s, ok := val.(string); ok {
				if r := redactString(s); r != s {
					typed[i] = r
					changed = true
				}

				continue
			}

			if redactCredentialStrings(val) {
				changed = true
			}
		}
	}

	return changed
}

func redactString(s string) string {
	for _, rx := range credentialPatterns {
		s = rx.ReplaceAllString(s, RedactionMarker)
	}

	return urlPassword.ReplaceAllStringFunc(s, func(m string) string {
		parts := urlPassword.FindStringSubmatch(m)
		password := parts[2]

		if password == RedactionMarker || strings.HasPrefix(password, "${") || strings.HasPrefix(password, "$(") {
			return m
		}

		return parts[1] + RedactionMarker + "@"
	})
}

// redactCredentials redacts the credentials of obj which are not in a
// Secret: Rancher tokens, literal env values with a credential name, and
// credentials found by their format. If it changed something, it also drops
// the annotations which hold a copy of the object.
func redactCredentials(obj map[string]any) {
	if isCoreV1Secret(obj) {
		return // redactSecretValues
	}

	changed := redactRancherCredentials(obj)

	if redactCredentialEnv(obj) {
		changed = true
	}

	if redactCredentialStrings(obj) {
		changed = true
	}

	if changed {
		redactSecretAnnotations(obj)
	}
}
