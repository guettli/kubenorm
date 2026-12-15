package normalize

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// groupResource is the group of dynamic resource allocation, whose opaque
// parameters are free-form.
const groupResource = "resource.k8s.io"

// groupAutoscaling is the group of the HPA, whose metric selectors hold
// labels of the metrics backend.
const groupAutoscaling = "autoscaling"

// checkLabelSyntax reports label keys and values that the api-server
// rejects, like app: flex-gateway-"x". metadata.labels is checked in every
// kind. In the built-in kinds also the labels of templates, the label
// selectors (matchLabels, the selector of a Service) and nodeSelector are
// checked: a typo there is valid YAML, and the selector would match nothing.
// Custom resources may contain free-form maps with these names, and the
// opaque parameters of resource.k8s.io too, so they are not searched.
// Neither are the parts the api-server does not validate: the selectors of
// HPA metrics (labels of the metrics backend) and the metadata of a
// CronJob's jobTemplate and of a StatefulSet's volumeClaimTemplates. Keys
// starting with $ are directives of strategic merge patches.
func checkLabelSyntax(obj map[string]any) error {
	// Like checkStringFields: values-like files are not checked.
	if obj[fieldKind] == nil && obj[fieldAPIVersion] == nil {
		return nil
	}

	metadata, _ := obj[fieldMetadata].(map[string]any)

	err := checkLabelMap(metadata[fieldLabels], fieldMetadata+"."+fieldLabels)
	if err != nil {
		return err
	}

	return checkBuiltinLabels(obj)
}

// checkBuiltinLabels checks the label maps below metadata of a built-in
// kind, see checkLabelSyntax.
func checkBuiltinLabels(obj map[string]any) error {
	apiVersion, _ := obj[fieldAPIVersion].(string)
	kind, _ := obj[fieldKind].(string)

	group := getGroup(apiVersion)
	if apiVersion == "" || kind == "" || !patchMetaGroups[group] || group == groupResource || group == groupAutoscaling {
		return nil
	}

	if group == "" && (kind == "Service" || kind == kindReplicationController) {
		spec, _ := obj["spec"].(map[string]any)

		err := checkLabelMap(spec["selector"], "spec.selector")
		if err != nil {
			return err
		}
	}

	for _, k := range slices.Sorted(maps.Keys(obj)) {
		if k == fieldMetadata {
			continue
		}

		err := findLabelMaps(obj[k], k, k)
		if err != nil {
			return err
		}
	}

	return nil
}

// findLabelMaps checks the label maps below v. v is at path, key is its
// key in the parent map.
func findLabelMaps(v any, key, path string) error {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			child := joinPath(path, k)

			// Not validated by the api-server.
			if k == fieldMetadata && (key == "jobTemplate" || key == "volumeClaimTemplates") {
				continue
			}

			if k == "matchLabels" || k == "nodeSelector" || (k == fieldLabels && key == fieldMetadata) {
				err := checkLabelMap(v[k], child)
				if err != nil {
					return err
				}

				continue
			}

			err := findLabelMaps(v[k], k, child)
			if err != nil {
				return err
			}
		}
	case []any:
		for i, item := range v {
			err := findLabelMaps(item, key, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// checkLabelMap checks the keys and values of a map of labels at path.
// Values must be strings: unquoted y, n, on, off are booleans in YAML 1.1.
func checkLabelMap(v any, path string) error {
	labels, ok := v.(map[string]any)
	if !ok {
		return nil
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if strings.HasPrefix(k, "$") {
			continue
		}

		if errs := validation.IsQualifiedName(k); len(errs) > 0 {
			return fmt.Errorf("%s: invalid label key %q: %s", path, k, strings.Join(errs, "; "))
		}

		value, ok := labels[k].(string)
		if !ok {
			err := checkString(labels, k, joinPath(path, k))
			if err != nil {
				return err
			}

			continue
		}

		if errs := validation.IsValidLabelValue(value); len(errs) > 0 {
			hint := ""
			if strings.ContainsAny(value, `"'`) {
				hint = " (the quotes are part of the value)"
			}

			return fmt.Errorf("%s: invalid label value %q%s: %s", joinPath(path, k), value, hint, strings.Join(errs, "; "))
		}
	}

	return nil
}
