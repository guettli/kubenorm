package normalize

import (
	"encoding/base64"
	"reflect"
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

// credentialWords are last words of names (of environment variables and
// command line flags) which hold a credential: CATTLE_TOKEN, DB_PASSWORD,
// CLIENT_SECRET, --api-token. Names that only configure or refer to a
// credential end in another word: TOKEN_FILE, SECRET_NAME,
// PASSWORD_MIN_LENGTH, TOKEN_AUDIENCE.
var credentialWords = map[string]bool{
	"TOKEN": true, "PASSWORD": true, "PASSWD": true, "PASS": true,
	"SECRET": true, "APIKEY": true, "PASSPHRASE": true,
}

// credentialWordPairs are the last two words of names which hold a
// credential: API_KEY, ACCESS_KEY (AWS_SECRET_ACCESS_KEY), PRIVATE_KEY,
// SECRET_KEY. Not ACCESS_KEY_ID.
var credentialWordPairs = map[string]bool{
	"API_KEY": true, "ACCESS_KEY": true, "PRIVATE_KEY": true, "SECRET_KEY": true,
	"AUTH_KEY": true, "MASTER_KEY": true, "ENCRYPTION_KEY": true, "SIGNING_KEY": true,
}

var (
	nameSeparators = regexp.MustCompile(`[-_.]+`)
	camelCase      = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	acronym        = regexp.MustCompile(`([A-Z]+)([A-Z][a-z])`)
)

// isCredentialName reports whether a name (CATTLE_TOKEN, db-password,
// dbPassword, clientSecret) ends in a word of a credential.
func isCredentialName(name string) bool {
	name = camelCase.ReplaceAllString(strings.Trim(name, "-_."), "${1}_${2}")
	name = acronym.ReplaceAllString(name, "${1}_${2}") // DBPassword

	words := nameSeparators.Split(strings.ToUpper(name), -1)
	if len(words) == 0 {
		return false
	}

	last := words[len(words)-1]
	if credentialWords[last] {
		return true
	}

	return len(words) >= 2 && credentialWordPairs[words[len(words)-2]+"_"+last]
}

// isCredentialValue reports whether a value of a credential name can be a
// credential: not empty, not a reference to another variable ($(VAR),
// ${VAR}), not a path, a boolean or a number.
func isCredentialValue(v string) bool {
	switch {
	case v == "", v == RedactionMarker,
		strings.HasPrefix(v, "$(") || strings.HasPrefix(v, "${"),
		strings.HasPrefix(v, "/"),
		v == "true" || v == "false":
		return false
	}

	return strings.Trim(v, "0123456789") != ""
}

// redactNameValues redacts literal values of {name: ..., value: ...} items
// with a credential name, in any list: env of containers (Pods, Pod
// templates of workloads, CronJobs) and lists like agentEnvVars of Rancher.
// It reports whether it changed something.
func redactNameValues(v any) bool {
	changed := false

	switch typed := v.(type) {
	case map[string]any:
		name, okName := typed["name"].(string)
		value, okValue := typed["value"].(string)

		if okName && okValue && isCredentialName(name) && isCredentialValue(value) {
			typed["value"] = RedactionMarker
			changed = true
		}

		for _, val := range typed {
			if redactNameValues(val) {
				changed = true
			}
		}
	case []any:
		for _, val := range typed {
			if redactNameValues(val) {
				changed = true
			}
		}
	}

	return changed
}

// credentialPatterns match credentials by their format, in any string:
// a ConfigMap with a config file, the args of a container, an annotation.
// Only formats which are unmistakable: no guessing by entropy.
var credentialPatterns = []*regexp.Regexp{
	// PEM and PGP private keys, the whole block.
	regexp.MustCompile(`-----BEGIN ([A-Z0-9]+ )*PRIVATE KEY-----[\s\S]*?-----END ([A-Z0-9]+ )*PRIVATE KEY-----`),
	regexp.MustCompile(`-----BEGIN PGP PRIVATE KEY BLOCK-----[\s\S]*?-----END PGP PRIVATE KEY BLOCK-----`),
	// JSON Web Tokens (Kubernetes ServiceAccount tokens, OIDC tokens).
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	// GitHub, GitLab, Slack tokens and webhooks, AWS access key IDs.
	regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bxox[abeprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`hooks\.slack\.com/services/[A-Za-z0-9/]{20,}`),
	regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`),
	// Rancher API and kubeconfig tokens: token-abcde:<secret>,
	// kubeconfig-user-abcde:<secret>.
	regexp.MustCompile(`\b(token|kubeconfig-u|kubeconfig-user)-[a-z0-9]{4,}:[a-z0-9]{40,}`),
}

// urlPassword matches the password of a URL (scheme, user, password, @, host;
// also with an empty user). The parts stop at
// quotes and commas, so compact JSON is not read as one URL, and at ? and
// #, so a query is not read as a password. A password with an @ is matched
// up to its last @ before the host.
var urlPassword = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@"',?#]*:)([^/\s"',?#]+)@`)

// flagValue matches a command line flag with a credential name and its
// value: --password=..., --api-token=.... The value stops at quotes,
// commas and brackets, so compact JSON is not read as one value.
var flagValue = regexp.MustCompile(`(--?[A-Za-z][A-Za-z0-9_.-]*=)([^\s"',\]}]+)`)

// credentialFlag matches a command line flag without a value, which can
// take its value from the next argument: --password VALUE.
var credentialFlag = regexp.MustCompile(`^--?[A-Za-z][A-Za-z0-9_.-]*$`)

// pemBase64 matches base64-encoded PEM ("-----BEGIN" is "LS0tLS1CRUdJTi"),
// e.g. client-key-data in a kubeconfig, also wrapped over several lines.
// Only private keys are redacted: certificates and CA bundles are public.
// Lines after the first count only if they are whole lines.
var pemBase64 = regexp.MustCompile(`(?m)LS0tLS1CRUdJTi[A-Za-z0-9+/=]+(?:\r?\n[ \t]*[A-Za-z0-9+/=]+\r?$)*`)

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
		if redactFlagArgs(typed) {
			changed = true
		}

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

// redactFlagArgs redacts the value of a flag with a credential name in the
// next item of a list of arguments: ["--password", "VALUE"]. It reports
// whether it changed something.
func redactFlagArgs(list []any) bool {
	changed := false

	for i := 0; i+1 < len(list); i++ {
		flag, ok := list[i].(string)
		if !ok || !credentialFlag.MatchString(flag) || !isCredentialName(flag) {
			continue
		}

		value, ok := list[i+1].(string)
		if !ok || strings.HasPrefix(value, "-") || !isCredentialValue(value) {
			continue
		}

		list[i+1] = RedactionMarker
		changed = true
	}

	return changed
}

// wrapWidths are the usual line widths of wrapped base64: 76 (base64,
// MIME) and 64 (PEM, openssl).
var wrapWidths = map[int]bool{64: true, 76: true}

// pemBase64Rest returns what follows wrapped base64 in m. Wrapped base64
// has lines of the width of the first line and a shorter last line; the
// lines after it are not part of it, even if they consist of base64
// letters. A short line right after the first counts only for the usual
// widths: a key on one line (base64 -w0) takes no line after it.
func pemBase64Rest(m string) string {
	lines := strings.Split(m, "\n")
	width := len(strings.TrimRight(lines[0], "\r"))

	for i := 1; i < len(lines); i++ {
		n := len(strings.TrimSpace(lines[i]))

		switch {
		case n == width:
			continue
		case n < width && (i > 1 || wrapWidths[width] || endsPEM(lines[0], lines[1])):
			i++ // the short last line
		}

		if i >= len(lines) {
			return ""
		}

		return "\n" + strings.Join(lines[i:], "\n")
	}

	return ""
}

// endsPEM reports whether two lines of base64 decode to the end of a PEM
// block: a small key (Ed25519) wrapped at an unusual width into two lines.
func endsPEM(first, second string) bool {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(first) + strings.TrimSpace(second))

	return err == nil && strings.Contains(string(decoded), "-----END")
}

func redactString(s string) string {
	if len(s) < 8 {
		return s
	}

	for _, rx := range credentialPatterns {
		s = rx.ReplaceAllString(s, RedactionMarker)
	}

	s = pemBase64.ReplaceAllStringFunc(s, func(m string) string {
		// The first line tells the type: its first 57 bytes hold the BEGIN
		// line. The match may run into a following word of base64
		// letters, so it is not decoded as a whole.
		first, _, _ := strings.Cut(m, "\n")
		first = strings.TrimRight(first, "\r=")
		first = first[:len(first)-len(first)%4]

		decoded, _ := base64.StdEncoding.DecodeString(first)
		if !strings.Contains(string(decoded), "PRIVATE KEY") {
			return m
		}

		return RedactionMarker + pemBase64Rest(m)
	})

	s = flagValue.ReplaceAllStringFunc(s, func(m string) string {
		parts := flagValue.FindStringSubmatch(m)
		if !isCredentialName(strings.TrimSuffix(parts[1], "=")) || !isCredentialValue(parts[2]) {
			return m
		}

		return parts[1] + RedactionMarker
	})

	return urlPassword.ReplaceAllStringFunc(s, func(m string) string {
		parts := urlPassword.FindStringSubmatch(m)

		password := parts[2]
		if password == RedactionMarker || strings.HasPrefix(password, "${") || strings.HasPrefix(password, "$(") ||
			strings.Trim(password, "0123456789") == "" { // a port: http://host:8080@...
			return m
		}

		return parts[1] + RedactionMarker + "@"
	})
}

// redactCredentials redacts the credentials of obj which are not in a
// Secret: Rancher tokens, literal values with a credential name, and
// credentials found by their format. If it changed something, it also drops
// the annotations which hold a copy of the object.
func redactCredentials(obj map[string]any) {
	if isCoreV1Secret(obj) {
		return // redactSecretValues
	}

	changed := redactRancherCredentials(obj)

	if redactNameValues(obj) {
		changed = true
	}

	if redactCredentialStrings(obj) {
		changed = true
	}

	if changed {
		redactSecretAnnotations(obj)
	}
}

// Redact applies the redaction of --redact-secrets to obj, without the
// other steps of normalization: values of Secrets and credentials outside
// of Secrets. It reports whether it changed something. norm --check uses
// it for the input side of its diff, so the diff never shows a value that
// the normalized side hides.
func Redact(obj map[string]any) bool {
	before := deepCopy(obj)

	redactSecretValues(obj)
	redactCredentials(obj)

	return !reflect.DeepEqual(before, any(obj))
}
