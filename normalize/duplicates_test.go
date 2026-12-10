package normalize

import (
	"reflect"
	"testing"
)

func TestDuplicates(t *testing.T) {
	t.Parallel()

	parse := func(source, yaml string) []Resource {
		t.Helper()

		r, err := ParseYAML([]byte(yaml), source)
		if err != nil {
			t.Fatal(err)
		}

		return r
	}

	const cm = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: demo}\n"

	resources := parse("a/cm.yaml", cm)
	resources = append(resources, parse("b/cm.yaml", cm)...)
	// The same Deployment in two API versions.
	resources = append(resources, parse("a/web.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: demo}\n")...)
	resources = append(resources, parse("b/web.yaml", "apiVersion: apps/v1beta2\nkind: Deployment\nmetadata: {name: web, namespace: demo}\n")...)
	// Same name, other namespace or kind: no duplicate.
	resources = append(resources, parse("c/other.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: other}\n---\napiVersion: v1\nkind: Secret\nmetadata: {name: c, namespace: demo}\n")...)

	want := []Duplicate{
		{Path: "demo/ConfigMap/c.yaml", Sources: []string{"a/cm.yaml", "b/cm.yaml"}},
		{Path: "demo/apps_Deployment/web.yaml", Sources: []string{"a/web.yaml", "b/web.yaml"}},
	}

	if got := Duplicates(resources); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// Cluster-scoped kinds: the namespace does not count. Names that only
	// differ in characters RelPath replaces are no duplicates.
	cluster := parse("d/cr.yaml", "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: x, namespace: a}\n")
	cluster = append(cluster, parse("e/cr.yaml", "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: x, namespace: b}\n")...)
	cluster = append(cluster, parse("f/cm.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: 'sys:foo', namespace: demo}\n---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: sys_foo, namespace: demo}\n")...)

	wantCluster := []Duplicate{
		{Path: "_cluster/rbac.authorization.k8s.io_ClusterRole/x.yaml", Sources: []string{"d/cr.yaml", "e/cr.yaml"}},
	}

	if got := Duplicates(cluster); !reflect.DeepEqual(got, wantCluster) {
		t.Fatalf("got %+v, want %+v", got, wantCluster)
	}

	if got := Duplicates(resources[:1]); got != nil {
		t.Fatalf("expected no duplicates, got %+v", got)
	}
}

// The scope of a custom resource comes from its CRD in the input.
func TestDuplicates_ClusterScopedCRD(t *testing.T) {
	t.Parallel()

	resources, err := ParseYAML([]byte(`
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: gizmos.example.com}
spec:
  group: example.com
  names: {kind: Gizmo, plural: gizmos}
  scope: Cluster
  versions: [{name: v1, served: true, storage: true}]
---
apiVersion: example.com/v1
kind: Gizmo
metadata: {name: g, namespace: a}
---
apiVersion: example.com/v1
kind: Gizmo
metadata: {name: g}
`), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	got := Duplicates(resources)
	if len(got) != 1 || got[0].Path != "_cluster/example.com_Gizmo/g.yaml" {
		t.Fatalf("got %+v", got)
	}
}
