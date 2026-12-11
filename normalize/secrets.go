package normalize

import (
	"encoding/base64"
	"unicode"
	"unicode/utf8"
)

// convertSecretDataToStringData moves values that decode to printable text
// into stringData, so they can be read and edited. All other values (binary
// data, control characters other than newline, tab and carriage return,
// invisible formatting characters such as a zero-width joiner or a BOM) stay
// base64-encoded in data.
//
// stringData is first folded into data (stringData wins, like in the
// api-server), so the result does not depend on how the input split the
// keys: a dump with stringData and the api-server's data normalize to the
// same document.
func convertSecretDataToStringData(obj map[string]any) {
	if !isCoreV1Secret(obj) {
		return
	}

	oldStringData, _ := obj["stringData"].(map[string]any)
	for _, val := range oldStringData {
		if _, ok := val.(string); !ok {
			return // Not a valid Secret: leave it as it is.
		}
	}

	data, _ := obj["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
	}

	for key, val := range oldStringData {
		text, _ := val.(string) // checked above
		data[key] = base64.StdEncoding.EncodeToString([]byte(text))
	}

	stringData := map[string]any{}

	for key, val := range data {
		encoded, ok := val.(string)
		if !ok {
			continue
		}

		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || !isPrintableText(decoded) {
			continue
		}

		stringData[key] = string(decoded)

		delete(data, key)
	}

	if len(data) == 0 {
		delete(obj, "data")
	} else {
		obj["data"] = data
	}

	if len(stringData) == 0 {
		delete(obj, "stringData")
	} else {
		obj["stringData"] = stringData
	}
}

// isPrintableText reports whether b is valid UTF-8 that contains only
// printable characters (including the space), newlines, tabs and carriage
// returns.
func isPrintableText(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}

	for _, r := range string(b) {
		switch {
		case r == '\n', r == '\t', r == '\r':
		case unicode.IsPrint(r):
		default:
			return false
		}
	}

	return true
}

func redactSecretValues(obj map[string]any) {
	if isHelmReleaseConfigMap(obj) {
		if redactHelmRelease(obj) {
			redactSecretAnnotations(obj)
		}

		return
	}

	if !isCoreV1Secret(obj) {
		return
	}

	redactSecretField(obj, "data")
	redactSecretField(obj, "stringData")
	redactSecretAnnotations(obj)
}

// isHelmReleaseConfigMap reports whether obj is a ConfigMap that holds a
// Helm release (HELM_DRIVER=configmap: label owner=helm; Helm 2 Tiller:
// OWNER=TILLER). Its data.release contains the rendered manifests, Secrets
// included (base64 of gzip).
func isHelmReleaseConfigMap(obj map[string]any) bool {
	kind, _ := obj["kind"].(string)
	apiVersion, _ := obj["apiVersion"].(string)

	if kind != kindConfigMap || (apiVersion != "" && apiVersion != "v1") {
		return false
	}

	metadata, _ := obj[fieldMetadata].(map[string]any)
	labels, _ := metadata["labels"].(map[string]any)

	helm3 := labels["owner"] == "helm" && labels["name"] != nil
	helm2 := labels["OWNER"] == "TILLER" && labels["NAME"] != nil

	return helm3 || helm2
}

// redactHelmRelease replaces the release of a Helm release ConfigMap and
// reports whether there was one.
func redactHelmRelease(obj map[string]any) bool {
	found := false

	for _, field := range []string{"data", "binaryData"} {
		entries, _ := obj[field].(map[string]any)
		if _, ok := entries["release"]; ok {
			entries["release"] = RedactionMarker
			found = true
		}
	}

	return found
}

func isCoreV1Secret(obj map[string]any) bool {
	kind, _ := obj["kind"].(string)
	if kind != kindSecret {
		return false
	}

	apiVersion, _ := obj["apiVersion"].(string)

	return apiVersion == "" || apiVersion == "v1"
}

func redactSecretField(obj map[string]any, field string) {
	entries, _ := obj[field].(map[string]any)
	for key := range entries {
		entries[key] = RedactionMarker
	}
}

// secretCopyAnnotations hold a full copy of the object, Secret values
// included, written by apply tools.
var secretCopyAnnotations = []string{
	lastAppliedAnnotation,             // kubectl apply
	"objectset.rio.cattle.io/applied", // Fleet, Rancher (Wrangler apply)
	"kapp.k14s.io/original",           // kapp
}

func redactSecretAnnotations(obj map[string]any) {
	metadata, ok := obj[fieldMetadata].(map[string]any)
	if !ok {
		return
	}

	annotations, ok := metadata["annotations"].(map[string]any)
	if !ok {
		return
	}

	for _, key := range secretCopyAnnotations {
		delete(annotations, key)
	}
}
