package normalize

import (
	"cmp"
	"slices"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Duplicate is a resource that is defined more than once.
type Duplicate struct {
	// Path is the output path of the resource, see RelPath.
	Path string
	// Sources are the inputs that define it, in input order. A source
	// appears twice if one file defines the resource twice.
	Sources []string
}

// identity is what the api-server uses to tell two resources apart.
type identity struct {
	gk        schema.GroupKind
	namespace string
	name      string
}

// Duplicates returns the resources that are defined more than once, sorted
// by path. Use it on trees that are rendered separately, for example one
// directory per component, and applied together: two components that
// render the same resource would fight over it in the cluster. Render
// rejects such duplicates within one call, Duplicates finds all of them
// across directories.
//
// A resource is identified by group, kind, namespace and name. The
// apiVersion does not count, so the same resource in two versions (v1beta1
// and v1) is a duplicate, too. The namespace of a cluster-scoped resource
// (built-in kinds, CRDs in resources with scope Cluster) does not count
// either. Resources without a name are ignored.
func Duplicates(resources []Resource) []Duplicate {
	scope := (&Options{}).scopeResolver(resources)
	sources := map[identity][]string{}
	paths := map[identity]string{}

	for _, r := range resources {
		u := r.Unstructured()
		if u.GetName() == "" {
			continue
		}

		gk := u.GroupVersionKind().GroupKind()
		namespaced := !scope.isClusterScoped(gk)

		id := identity{gk: gk, name: u.GetName()}
		if namespaced {
			id.namespace = u.GetNamespace()
		}

		sources[id] = append(sources[id], r.Source)
		paths[id] = RelPath(u, namespaced && u.GetNamespace() != "")
	}

	var dups []Duplicate

	for id, s := range sources {
		if len(s) > 1 {
			dups = append(dups, Duplicate{Path: paths[id], Sources: s})
		}
	}

	slices.SortFunc(dups, func(a, b Duplicate) int {
		if c := cmp.Compare(a.Path, b.Path); c != 0 {
			return c
		}

		return slices.Compare(a.Sources, b.Sources)
	})

	return dups
}
