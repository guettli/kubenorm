package normalize

//go:generate go run ../internal/patchmetagen/cmd

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
)

// patchDirective is the key of the strategic merge patch directives, like
// "$patch: delete".
const patchDirective = "$patch"

// patchMetaField is a field of patchMetaTypes: the type of its value (or
// of its items, or of the values of a map), and its patch strategy and
// merge key, as in the struct tags of k8s.io/api.
type patchMetaField struct {
	typ        string
	list       bool
	mapOf      bool
	strategies string
	mergeKey   string
}

// tableMeta implements strategicpatch.LookupPatchMeta with the generated
// table: a field that is not in it has no patch strategy, so its maps are
// merged and its lists replaced.
type tableMeta struct {
	typ string
	// mapOf: typ is the type of the values of a map, any key leads to it.
	mapOf bool
}

var _ strategicpatch.LookupPatchMeta = tableMeta{}

//nolint:ireturn // the interface of strategicpatch
func (m tableMeta) LookupPatchMetadataForStruct(key string) (strategicpatch.LookupPatchMeta, strategicpatch.PatchMeta, error) {
	sub, meta := m.lookup(key)

	return sub, meta, nil
}

//nolint:ireturn // the interface of strategicpatch
func (m tableMeta) LookupPatchMetadataForSlice(key string) (strategicpatch.LookupPatchMeta, strategicpatch.PatchMeta, error) {
	sub, meta := m.lookup(key)

	return sub, meta, nil
}

func (m tableMeta) Name() string {
	return m.typ
}

func (m tableMeta) lookup(key string) (tableMeta, strategicpatch.PatchMeta) {
	var meta strategicpatch.PatchMeta

	if m.mapOf {
		return tableMeta{typ: m.typ}, meta
	}

	f, ok := patchMetaTypes[m.typ][key]
	if !ok {
		return tableMeta{}, meta
	}

	if f.strategies != "" {
		meta.SetPatchStrategies(strings.Split(f.strategies, ","))
	}

	meta.SetPatchMergeKey(f.mergeKey)

	return tableMeta{typ: f.typ, mapOf: f.mapOf}, meta
}

// patchTarget selects the resources a patch applies to.
type patchTarget struct {
	gk        schema.GroupKind
	name      string
	namespace string // glob; "" for cluster-scoped kinds
}

func (t patchTarget) String() string {
	group := t.gk.Group
	if group != "" {
		group = "." + group
	}

	if t.namespace == "" {
		return fmt.Sprintf("%s%s %s", t.gk.Kind, group, t.name)
	}

	return fmt.Sprintf("%s%s %s/%s", t.gk.Kind, group, t.namespace, t.name)
}

// matches reports whether the patch applies to the resource. The namespace
// of a cluster-scoped kind is ignored: some charts set one, and the
// api-server ignores it too. "*" also matches a namespaced resource without
// namespace.
func (t patchTarget) matches(u interface {
	GetAPIVersion() string
	GetKind() string
	GetName() string
	GetNamespace() string
},
) bool {
	if u.GetKind() != t.gk.Kind || getGroup(u.GetAPIVersion()) != t.gk.Group || u.GetName() != t.name {
		return false
	}

	if t.namespace == "" {
		return true
	}

	namespace := u.GetNamespace()
	if namespace == "" {
		namespace = ClusterNamespace
	}

	return matchGlob(t.namespace, namespace)
}

// compiledPatch is a patch of Options.Patches, checked and ready to apply.
type compiledPatch struct {
	target patchTarget
	// body is the patch without apiVersion, kind, metadata.name and
	// metadata.namespace: they select the target and are not changed.
	body   map[string]any
	delete bool
	// ops are the operations of a $jsonPatch patch, body is nil then.
	ops      []jsonPatchOp
	source   string
	document int
}

// from names the patch for an error: its file and document.
func (p compiledPatch) from() string {
	return patchFrom(p.source, p.document)
}

func patchFrom(source string, document int) string {
	if document == 0 {
		return SourceLabel(source)
	}

	return fmt.Sprintf("%s document %d", SourceLabel(source), document)
}

// compilePatches checks the patches and returns them in their order.
func compilePatches(patches []Resource, scope *scopeResolver) ([]compiledPatch, error) {
	compiled := make([]compiledPatch, 0, len(patches))

	for _, p := range patches {
		c, err := compilePatch(p, scope)
		if err != nil {
			return nil, fmt.Errorf("patch %s: %w", describePatch(p), err)
		}

		compiled = append(compiled, c)
	}

	return compiled, nil
}

func describePatch(p Resource) string {
	u := p.Unstructured()

	return fmt.Sprintf("%s %q from %s", u.GetKind(), u.GetName(), patchFrom(p.Source, p.document))
}

func compilePatch(p Resource, scope *scopeResolver) (compiledPatch, error) {
	if p.SOPSEncrypted {
		return compiledPatch{}, errors.New("SOPS-encrypted patches are not supported")
	}

	u := p.Unstructured()

	apiVersion, kind, name := u.GetAPIVersion(), u.GetKind(), u.GetName()
	if apiVersion == "" || kind == "" || name == "" {
		return compiledPatch{}, errors.New("apiVersion, kind and metadata.name are required")
	}

	gk := schema.GroupKind{Group: getGroup(apiVersion), Kind: kind}
	namespace := u.GetNamespace()

	if scope.isClusterScoped(gk) {
		if namespace != "" {
			return compiledPatch{}, fmt.Errorf("%s is cluster-scoped, remove metadata.namespace", kind)
		}
	} else {
		if namespace == "" {
			return compiledPatch{}, fmt.Errorf(`metadata.namespace is required, "*" patches the resource in every namespace `+
				"(if %s is cluster-scoped: put its CRD into the input, use --crds, or list it in clusterScopedResources of the config)", kind)
		}

		_, err := path.Match(namespace, "")
		if err != nil {
			return compiledPatch{}, fmt.Errorf("invalid namespace glob %q: %w", namespace, err)
		}
	}

	body := deepCopyMap(p.Object)
	delete(body, "apiVersion")
	delete(body, "kind")

	if metadata, ok := body[fieldMetadata].(map[string]any); ok {
		delete(metadata, "name")
		delete(metadata, "namespace")

		if len(metadata) == 0 {
			delete(body, fieldMetadata)
		}
	}

	c := compiledPatch{
		target:   patchTarget{gk: gk, name: name, namespace: namespace},
		source:   p.Source,
		document: p.document,
	}

	return c.withBody(body)
}

// withBody returns p with what it does: the operations of a $jsonPatch,
// "$patch: delete" or a merge patch.
func (p compiledPatch) withBody(body map[string]any) (compiledPatch, error) {
	if _, ok := body[jsonPatchKey]; ok {
		ops, err := compileJSONPatch(body)
		if err != nil {
			return compiledPatch{}, err
		}

		p.ops = ops

		return p, nil
	}

	p.body = body

	if where := findKey(body, "", func(k string) bool { return k == jsonPatchKey }); where != "" {
		return compiledPatch{}, fmt.Errorf("%s is only allowed at the top level, next to the target, not at %s", jsonPatchKey, where)
	}

	// "$patch: delete" at the top drops the resource.
	if directive, ok := body[patchDirective]; ok {
		if directive != "delete" || len(body) != 1 {
			return compiledPatch{}, errors.New(`at the top level only "$patch: delete" is allowed, alone`)
		}

		p.delete = true
	}

	return p, nil
}

// applyOptionPatches compiles Options.Patches and applies them, see
// applyPatches.
func (o *Options) applyOptionPatches(candidates []candidate, sops []Skipped, scope *scopeResolver) ([]candidate, []Skipped, error) {
	patches, err := compilePatches(o.Patches, scope)
	if err != nil {
		return nil, nil, err
	}

	return applyPatches(candidates, sops, patches)
}

// applyPatches applies the patches to the candidates, in order. A patch
// that matches no resource is an error; sops are the SOPS-encrypted
// resources, for a better message. Candidates deleted by a patch are
// returned as skipped.
func applyPatches(candidates []candidate, sops []Skipped, patches []compiledPatch) ([]candidate, []Skipped, error) {
	var deleted []Skipped

	for _, p := range patches {
		matched := false

		for i := range candidates {
			c := &candidates[i]
			if c.resource.Object == nil || !p.target.matches(c.resource.Unstructured()) {
				continue
			}

			matched = true

			if p.delete {
				deleted = append(deleted, deleteByPatch(c, p))

				continue
			}

			err := patchObject(c, p)
			if err != nil {
				return nil, nil, fmt.Errorf("patch from %s for %s: %w", p.from(), describe(c.resource), err)
			}
		}

		if !matched {
			return nil, nil, noMatchError(p, sops)
		}
	}

	kept := candidates[:0]

	for _, c := range candidates {
		if c.resource.Object != nil {
			kept = append(kept, c)
		}
	}

	return kept, deleted, nil
}

// deleteByPatch removes the resource of c (Object nil) and returns it as
// skipped.
func deleteByPatch(c *candidate, p compiledPatch) Skipped {
	skipped := Skipped{Resource: Resource{Object: c.resource.Object, Source: c.resource.Source}, Reason: "deleted by patch"}

	if c.explanation != nil {
		c.explanation.Path = c.resource.RelPath()
		c.explanation.Dropped = "deleted by patch " + SourceLabel(p.source)
		c.explanation.Changes = c.tracer.changes
	}

	c.resource.Object = nil

	return skipped
}

func noMatchError(p compiledPatch, sops []Skipped) error {
	for _, s := range sops {
		if p.target.matches(s.Resource.Unstructured()) {
			return fmt.Errorf("patch from %s: its target %s is SOPS-encrypted and skipped", p.from(), p.target)
		}
	}

	return fmt.Errorf("patch from %s matches no resource: %s", p.from(), p.target)
}

// patchObject applies p to the object of c in place: the operations of a
// $jsonPatch patch (RFC 6902), a strategic merge patch for the built-in
// kinds (with the patch strategies of their preferred version, see
// patchMetaKinds), else a JSON merge patch (RFC 7386), in which lists are
// replaced.
func patchObject(c *candidate, p compiledPatch) error {
	obj := c.resource.Object
	gk := c.resource.Unstructured().GroupVersionKind().GroupKind()

	var patched map[string]any

	typ, builtin := patchMetaKinds[gk]

	switch {
	case p.ops != nil:
		result, err := applyJSONPatch(obj, p.ops)
		if err != nil {
			return err
		}

		patched = result
	case builtin:
		// StrategicMergeMapPatch changes and returns parts of the original,
		// so it gets a copy.
		original := deepCopyMap(obj)
		body := deepCopyMap(p.body)

		result, err := strategicpatch.StrategicMergeMapPatchUsingLookupPatchMeta(original, body, tableMeta{typ: typ})
		if err != nil {
			return fmt.Errorf("strategic merge patch: %w", err)
		}

		// A directive below a field that the resource does not have is
		// copied into the result instead of being applied.
		if where := findDirective(map[string]any(result), ""); where != "" {
			return fmt.Errorf("the directive at %s has no effect, because the resource does not have this field: set the field without the directive", where)
		}

		patched = map[string]any(result)
	case patchMetaGroups[gk.Group]:
		return fmt.Errorf("no patch strategies known for the built-in %s", gk)
	default:
		if where := findDirective(p.body, ""); where != "" {
			return fmt.Errorf("the directive at %s needs a built-in kind, %s is patched with a JSON merge patch", where, gk)
		}

		patched = mergePatch(deepCopyMap(obj), p.body)
	}

	c.tracer.step(obj, "patch "+SourceLabel(p.source), func() {
		clear(obj)
		maps.Copy(obj, patched)
	})

	return nil
}

// isDirective reports whether key is a strategic merge patch directive.
func isDirective(key string) bool {
	return key == patchDirective || key == jsonPatchKey || key == "$retainKeys" ||
		strings.HasPrefix(key, "$setElementOrder/") || strings.HasPrefix(key, "$deleteFromPrimitiveList/")
}

// findDirective returns the path of the first directive in v, or "".
func findDirective(v any, at string) string {
	return findKey(v, at, isDirective)
}

// findKey returns the path of the first key in v for which match is true,
// or "".
func findKey(v any, at string, match func(string) bool) string {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if match(k) {
				return joinPath(at, k)
			}

			if where := findKey(v[k], joinPath(at, k), match); where != "" {
				return where
			}
		}
	case []any:
		for i, child := range v {
			if where := findKey(child, fmt.Sprintf("%s[%d]", at, i), match); where != "" {
				return where
			}
		}
	}

	return ""
}

// mergePatch applies a JSON merge patch (RFC 7386) to target and returns
// it: maps are merged, null removes a key, everything else replaces.
func mergePatch(target, patch map[string]any) map[string]any {
	for k, pv := range patch {
		if pv == nil {
			delete(target, k)
			continue
		}

		pm, ok := pv.(map[string]any)
		if !ok {
			target[k] = deepCopy(pv)
			continue
		}

		tm, ok := target[k].(map[string]any)
		if !ok {
			tm = map[string]any{}
		}

		target[k] = mergePatch(tm, pm)
	}

	return target
}
