package normalize

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	certificatesv1 "k8s.io/api/certificates/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	eventsv1 "k8s.io/api/events/v1"
	flowcontrolv1 "k8s.io/api/flowcontrol/v1"
	networkingv1 "k8s.io/api/networking/v1"
	nodev1 "k8s.io/api/node/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	resourcev1 "k8s.io/api/resource/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
)

// patchDirective is the key of the strategic merge patch directives, like
// "$patch: delete".
const patchDirective = "$patch"

// builtinTypes knows the Go types of the built-in APIs (GA versions). A
// strategic merge patch needs them: they tell which lists are merged by
// which key (containers by name, ports by containerPort, ...).
var builtinTypes = func() *runtime.Scheme {
	scheme := runtime.NewScheme()

	for _, add := range []func(*runtime.Scheme) error{
		admissionregistrationv1.AddToScheme, appsv1.AddToScheme,
		autoscalingv1.AddToScheme, autoscalingv2.AddToScheme, batchv1.AddToScheme,
		certificatesv1.AddToScheme, coordinationv1.AddToScheme, corev1.AddToScheme,
		discoveryv1.AddToScheme, eventsv1.AddToScheme, flowcontrolv1.AddToScheme,
		networkingv1.AddToScheme, nodev1.AddToScheme, policyv1.AddToScheme,
		rbacv1.AddToScheme, resourcev1.AddToScheme, schedulingv1.AddToScheme,
		storagev1.AddToScheme,
	} {
		err := add(scheme)
		if err != nil {
			panic(err)
		}
	}

	return scheme
}()

// patchTarget selects the resources a patch applies to.
type patchTarget struct {
	gk        schema.GroupKind
	name      string
	namespace string // glob; ClusterNamespace for cluster-scoped kinds
}

// compiledPatch is a patch of Options.Patches, checked and ready to apply.
type compiledPatch struct {
	target patchTarget
	// body is the patch without apiVersion, kind, metadata.name and
	// metadata.namespace: they select the target and are not changed.
	body   map[string]any
	delete bool
	source string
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

	return fmt.Sprintf("%s %q from %s", u.GetKind(), u.GetName(), SourceLabel(p.Source))
}

func compilePatch(p Resource, scope *scopeResolver) (compiledPatch, error) {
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

		namespace = ClusterNamespace
	} else {
		if namespace == "" {
			return compiledPatch{}, errors.New(`metadata.namespace is required, "*" patches the resource in every namespace`)
		}

		_, err := path.Match(namespace, "")
		if err != nil {
			return compiledPatch{}, fmt.Errorf("invalid namespace glob %q: %w", namespace, err)
		}
	}

	body := deepCopy(p.Object).(map[string]any) //nolint:forcetypeassert // deepCopy keeps the type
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
		target: patchTarget{gk: gk, name: name, namespace: namespace},
		body:   body,
		source: p.Source,
	}

	// "$patch: delete" at the top drops the resource.
	if directive, ok := body[patchDirective]; ok {
		if directive != "delete" || len(body) != 1 {
			return compiledPatch{}, errors.New(`at the top level only "$patch: delete" is allowed, alone`)
		}

		c.delete = true
	}

	return c, nil
}

func (t patchTarget) String() string {
	group := t.gk.Group
	if group != "" {
		group = "." + group
	}

	return fmt.Sprintf("%s%s %s/%s", t.gk.Kind, group, t.namespace, t.name)
}

// matches reports whether the patch applies to the resource.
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

	namespace := u.GetNamespace()
	if namespace == "" {
		namespace = ClusterNamespace
	}

	if t.namespace == ClusterNamespace {
		return namespace == ClusterNamespace
	}

	return matchGlob(t.namespace, namespace)
}

// applyOptionPatches compiles Options.Patches and applies them, see
// applyPatches.
func (o *Options) applyOptionPatches(candidates []candidate, scope *scopeResolver) ([]candidate, error) {
	patches, err := compilePatches(o.Patches, scope)
	if err != nil {
		return nil, err
	}

	return applyPatches(candidates, patches)
}

// applyPatches applies the patches to the candidates, in order. A patch
// that matches no resource is an error. Candidates deleted by a patch are
// removed.
func applyPatches(candidates []candidate, patches []compiledPatch) ([]candidate, error) {
	for _, p := range patches {
		matched := false

		for i := range candidates {
			c := &candidates[i]
			if c.resource.Object == nil || !p.target.matches(c.resource.Unstructured()) {
				continue
			}

			matched = true

			if p.delete {
				if c.explanation != nil {
					c.explanation.Path = c.resource.RelPath()
					c.explanation.Dropped = "deleted by patch " + SourceLabel(p.source)
				}

				c.resource.Object = nil

				continue
			}

			err := patchObject(c, p)
			if err != nil {
				return nil, fmt.Errorf("patch from %s for %s: %w", SourceLabel(p.source), describe(c.resource), err)
			}
		}

		if !matched {
			return nil, fmt.Errorf("patch from %s matches no resource: %s", SourceLabel(p.source), p.target)
		}
	}

	kept := candidates[:0]

	for _, c := range candidates {
		if c.resource.Object != nil {
			kept = append(kept, c)
		}
	}

	return kept, nil
}

// patchObject applies p to the object of c in place: a strategic merge
// patch for the built-in kinds, else a JSON merge patch (RFC 7386), in
// which lists are replaced.
func patchObject(c *candidate, p compiledPatch) error {
	obj := c.resource.Object
	u := c.resource.Unstructured()

	var (
		patched map[string]any
		err     error
	)

	typed, newErr := builtinTypes.New(u.GroupVersionKind())
	if newErr == nil {
		// StrategicMergeMapPatch changes and returns parts of the original,
		// so it gets a copy.
		patched, err = strategicpatch.StrategicMergeMapPatch(deepCopy(obj).(map[string]any), deepCopy(p.body).(map[string]any), typed) //nolint:forcetypeassert // deepCopy keeps the type
		if err != nil {
			return fmt.Errorf("strategic merge patch: %w", err)
		}
	} else {
		if containsDirective(p.body) {
			return fmt.Errorf("$patch and other directives need a built-in kind, %s is patched with a JSON merge patch", u.GroupVersionKind())
		}

		patched = mergePatch(deepCopy(obj).(map[string]any), p.body) //nolint:forcetypeassert // deepCopy keeps the type
	}

	c.tracer.step(obj, "patch "+SourceLabel(p.source), func() {
		clear(obj)
		maps.Copy(obj, patched)
	})

	return nil
}

// containsDirective reports whether a map at any depth has a key starting
// with "$" (strategic merge patch directives like $patch or
// $setElementOrder).
func containsDirective(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			if strings.HasPrefix(k, "$") || containsDirective(child) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, containsDirective)
	}

	return false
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
