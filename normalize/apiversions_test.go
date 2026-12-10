package normalize

import (
	"slices"
	"testing"
)

func TestCRDAPIVersions(t *testing.T) {
	t.Parallel()

	resources, err := ParseYAML([]byte(`
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: servicemonitors.monitoring.coreos.com}
spec:
  group: monitoring.coreos.com
  names: {kind: ServiceMonitor, plural: servicemonitors}
  scope: Namespaced
  versions:
  - {name: v1, served: true, storage: true}
  - {name: v1alpha1, served: false, storage: false}
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: issuers.cert-manager.io}
spec:
  group: cert-manager.io
  names: {kind: Issuer, plural: issuers}
  scope: Namespaced
  versions:
  - {name: v1, served: true, storage: true}
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: clusterissuers.cert-manager.io}
spec:
  group: cert-manager.io
  names: {kind: ClusterIssuer, plural: clusterissuers}
  scope: Cluster
  versions:
  - {name: v1, served: true, storage: true}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: ignored, namespace: demo}
`), "crds.yaml")
	if err != nil {
		t.Fatal(err)
	}

	// The same CRD twice (--crds and the input, say) is listed once.
	resources = append(resources, resources[0])

	want := []string{
		"cert-manager.io/v1",
		"cert-manager.io/v1/ClusterIssuer",
		"cert-manager.io/v1/Issuer",
		"monitoring.coreos.com/v1",
		"monitoring.coreos.com/v1/ServiceMonitor",
	}

	if got := CRDAPIVersions(resources); !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
