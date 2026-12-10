package normalize

import (
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// CRDAPIVersions returns the API versions that the CustomResourceDefinitions
// in resources serve, in the two forms Helm checks with
// .Capabilities.APIVersions.Has: "group/version" and "group/version/Kind".
// Pass the result to "helm template --api-versions", so a chart sees the
// CRDs of the cluster without asking an api-server. Versions with
// "served: false" are left out, and so are CRDs of apiextensions.k8s.io/v1beta1
// (removed in Kubernetes 1.22) that have spec.version instead of
// spec.versions. Other resources are ignored. The result is
// sorted and free of duplicates.
func CRDAPIVersions(resources []Resource) []string {
	var versions []string

	for _, r := range resources {
		u := r.Unstructured()
		if !isCRD(u) {
			continue
		}

		group, _, _ := unstructured.NestedString(u.Object, "spec", "group")
		kind, _, _ := unstructured.NestedString(u.Object, "spec", "names", "kind")
		list, _, _ := unstructured.NestedSlice(u.Object, "spec", "versions")

		if group == "" || kind == "" {
			continue
		}

		for _, item := range list {
			v, ok := item.(map[string]any)
			if !ok {
				continue
			}

			name, _ := v["name"].(string)
			served, _ := v["served"].(bool)

			if name == "" || !served {
				continue
			}

			gv := group + "/" + name
			versions = append(versions, gv, gv+"/"+kind)
		}
	}

	slices.Sort(versions)

	return slices.Compact(versions)
}
