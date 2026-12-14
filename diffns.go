package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/guettli/kubenorm/normalize"
)

// namespaceGroup holds the differences of a namespace that exists on one
// side only. The text and stat output show it as one entry instead of one
// per resource.
type namespaceGroup struct {
	name   string
	status fileStatus
	diffs  []resourceDiff
}

// label names the group in the text and stat output.
func (g *namespaceGroup) label() string {
	return "namespace " + g.name + " (" + strconv.Itoa(len(g.diffs)) + " " + plural(len(g.diffs), "resource") + ")"
}

// diffEntry is one entry of the text and stat output: a resource, or the
// resources of a namespace that exists on one side only (group not nil).
type diffEntry struct {
	diff  resourceDiff
	group *namespaceGroup
}

// sortKey orders the entries: a namespace where its resources would be.
func (e diffEntry) sortKey() string {
	if e.group != nil {
		return e.group.name + "/"
	}

	return e.diff.rel
}

// namespaceOf returns the namespace a normalized path belongs to: the
// namespace of a namespaced resource, or the name of a Namespace object.
// Other cluster-scoped resources belong to no namespace.
func namespaceOf(rel string) (string, bool) {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")
	if len(parts) != 3 {
		return "", false
	}

	if parts[0] != normalize.ClusterNamespace {
		return parts[0], true
	}

	if parts[1] != "Namespace" {
		return "", false
	}

	return strings.TrimSuffix(parts[2], ".yaml"), true
}

// namespacesOf returns the namespaces of a side: those of its namespaced
// resources and its Namespace objects. It reads the input before filters
// dropped resources, so that --kind or --skip-owned do not make a namespace
// look missing.
func namespacesOf(resources []normalize.Resource) map[string]struct{} {
	out := map[string]struct{}{}

	for i := range resources {
		ns, ok := namespaceOf(resources[i].RelPath())
		if ok {
			out[ns] = struct{}{}
		}
	}

	return out
}

// groupNamespaces collapses the resources of a namespace that exists on
// one side only (neither its Namespace object nor any resource in it is on
// the other side) into one entry, sorted where the namespace's resources
// would be. Resources with a unified diff (--full) and namespaces with a
// single resource stay as they are.
func groupNamespaces(diffs []resourceDiff, oldNamespaces, newNamespaces map[string]struct{}) []diffEntry {
	groups := map[string]*namespaceGroup{}
	entries := make([]diffEntry, 0, len(diffs))

	for _, d := range diffs {
		ns, ok := namespaceOf(d.rel)
		if !ok || d.unified != "" || !namespaceOnOneSide(ns, d.status, oldNamespaces, newNamespaces) {
			entries = append(entries, diffEntry{diff: d})
			continue
		}

		g, seen := groups[ns]
		if !seen {
			g = &namespaceGroup{name: ns, status: d.status}
			groups[ns] = g
			entries = append(entries, diffEntry{group: g})
		}

		g.diffs = append(g.diffs, d)
	}

	for i, e := range entries {
		if e.group != nil && len(e.group.diffs) == 1 {
			entries[i] = diffEntry{diff: e.group.diffs[0]}
		}
	}

	slices.SortStableFunc(entries, func(a, b diffEntry) int {
		return strings.Compare(a.sortKey(), b.sortKey())
	})

	return entries
}

// groupSides is groupNamespaces for the two sides of kubenorm diff.
func groupSides(diffs []resourceDiff, oldSide, newSide diffSide) []diffEntry {
	return groupNamespaces(diffs, namespacesOf(oldSide.input), namespacesOf(newSide.input))
}

// namespaceOnOneSide tells whether ns is missing on the side a resource
// with the status is missing on.
func namespaceOnOneSide(ns string, status fileStatus, oldNamespaces, newNamespaces map[string]struct{}) bool {
	var other map[string]struct{}

	switch status {
	case statusAdded:
		other = oldNamespaces
	case statusDeleted:
		other = newNamespaces
	case statusModified:
		return false
	}

	_, ok := other[ns]

	return !ok
}

// onlyInNamespaceLine returns the line of a namespace that exists on one
// side only, with the tools that seem to manage its resources.
func onlyInNamespaceLine(g *namespaceGroup, side diffSide) string {
	name := "new"
	if g.status == statusDeleted {
		name = "old"
	}

	var managers []string

	for _, d := range g.diffs {
		for _, m := range side.origins[d.rel].managers {
			if !slices.Contains(managers, m) {
				managers = append(managers, m)
			}
		}
	}

	line := "Only in " + name + ": " + g.label()
	if len(managers) > 0 {
		line += " managed by: " + strings.Join(managers, ", ")
	}

	return line + "\n"
}
