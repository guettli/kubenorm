package normalize

import (
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	// ClusterNamespace is the pseudo namespace used for cluster-scoped
	// resources, both for rule matching and as output directory.
	ClusterNamespace = "_cluster"

	// RedactionMarker replaces Secret values when Options.RedactSecrets is set.
	RedactionMarker = "REDACTED"

	// RenderedByAnnotation names the script or pipeline that rendered a
	// resource, see Options.RenderedBy and the --rendered-by flag of the
	// kubenorm CLI. Unlike
	// app.kubernetes.io/managed-by (the tool that manages the resource in
	// the cluster) it allows any value, for example a path.
	RenderedByAnnotation = "kubenorm.guettli.github.io/rendered-by"

	fieldMetadata         = "metadata"
	fieldAPIVersion       = "apiVersion"
	fieldKind             = "kind"
	fieldType             = "type"
	fieldName             = "name"
	fieldNamespace        = "namespace"
	fieldGenerateName     = "generateName"
	fieldLabels           = "labels"
	fieldAnnotations      = "annotations"
	kindSecret            = "Secret"
	lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"
)

// Options controls filtering and normalization.
type Options struct {
	// Config holds the rules (removeFields, skipResources, excludeNamespaces,
	// quantityFields, ...), see LoadConfig. nil applies no rules. Quantity
	// fields declared by CRDs in the input (and WithCRDs) are canonicalized
	// and their schema defaults removed in any case.
	Config *Config

	// Namespaces restricts output to the namespaces matching one of these
	// globs (empty = all). Resources without namespace (cluster-scoped ones)
	// match ClusterNamespace; Namespace objects match ClusterNamespace and
	// their name. See ParseNamespacesCSV and UnmatchedNamespaces.
	Namespaces []string

	// Kinds restricts output to kinds matching one of these globs (empty = all).
	Kinds []string

	// ExcludeKinds drops kinds matching one of these globs.
	ExcludeKinds []string

	// NameRegex restricts output to resources whose name matches (nil = all).
	NameRegex *regexp.Regexp

	// SkipOwned drops resources with an owner reference, controlling or not
	// (operators like Strimzi set controller: false; manifests written by
	// hand or rendered by a tool cannot have one, it needs the owner's uid),
	// and resources Kubernetes autogenerates (aggregated ClusterRoles, RBAC
	// bootstrap objects, default ServiceAccount, kube-root-ca.crt ConfigMap).
	// Some controllers add an owner reference to user-written objects too
	// (Cluster API ClusterResourceSet and ClusterClass); Explain shows why a
	// resource is dropped.
	SkipOwned bool

	// KeepManagedFields keeps metadata.managedFields, even if a rule removes it.
	KeepManagedFields bool

	// RedactSecrets replaces values of core/v1 Secrets with RedactionMarker
	// and drops the annotations of Secrets that hold a copy of the values:
	// kubectl.kubernetes.io/last-applied-configuration,
	// objectset.rio.cattle.io/applied (Fleet, Rancher) and
	// kapp.k14s.io/original. It also redacts credentials outside of
	// Secrets: the API tokens of Rancher (Token, SamlToken,
	// ClusterRegistrationToken), literal values of environment variables
	// with a credential name (API_TOKEN, DB_PASSWORD), and credentials
	// found by their format in any string (private keys, JWTs, GitHub,
	// GitLab, Slack and AWS keys, passwords in URLs); then it drops the
	// same annotations of that object. It redacts the release of Helm
	// release ConfigMaps (HELM_DRIVER=configmap, Helm 2 Tiller), which
	// contains the rendered Secrets. This does not depend on the config.
	RedactSecrets bool

	// SecretsAsStringData converts base64 Secret data into stringData.
	SecretsAsStringData bool

	// AddNamespaceIfMissing sets metadata.namespace on namespaced resources
	// that have none. Cluster-scoped resources (built-in kinds, CRDs in the
	// input with scope Cluster, clusterScopedResources of the config) are
	// left alone. Applied before filtering.
	AddNamespaceIfMissing string

	// AddNamespaceIfMissingFunc, if set, returns the namespace that the
	// i-th resource r of the slice given to Process, ProcessSkipped or
	// Explain gets instead of AddNamespaceIfMissing, if it is namespaced
	// and has none; "" leaves r to AddNamespaceIfMissing. Use it to put the
	// namespace of a chart on its resources only, when they are processed
	// together with others. It excludes OverwriteNamespace.
	AddNamespaceIfMissingFunc func(i int, r Resource) string

	// OverwriteNamespace sets metadata.namespace on all namespaced resources,
	// replacing an existing value. Applied before filtering.
	OverwriteNamespace string

	// SetLabels sets these labels in metadata.labels of every resource,
	// replacing existing values. Applied after the remove rules, so a rule
	// does not remove them. Pod templates and selectors are not changed.
	SetLabels map[string]string

	// SetAnnotations sets these annotations in metadata.annotations of every
	// resource, like SetLabels.
	SetAnnotations map[string]string

	// RenderedBy sets the annotation RenderedByAnnotation of every resource,
	// like SetAnnotations. It must not contain control characters.
	RenderedBy string

	// Patches are applied in order after the namespace options and before
	// the filters, see ReadPatches. A patch selects its target by the group
	// of apiVersion, kind, metadata.name and metadata.namespace (a glob,
	// "*" for every namespace; required unless the kind is cluster-scoped).
	// Built-in kinds get a strategic merge patch, other kinds a JSON merge
	// patch (RFC 7386). "$patch: delete" alone drops the resource. A patch
	// with a "$jsonPatch" list of operations (RFC 6902) besides the target
	// applies them instead; a failing "test" is an error. A patch that
	// matches no resource is an error.
	Patches []Resource

	// StrictPodSelectors makes a selector of a pod affinity, pod
	// anti-affinity or topology spread constraint that matches no pod of
	// the input in its namespace an error (ErrUnmatchedPodSelector) instead
	// of a warning: the labels are written twice, in the pod template and
	// in the selector, and a typo makes the selector silently match nothing.
	StrictPodSelectors bool

	// StrictUnknownFields makes a field that the type of a resource does
	// not have an error (ErrUnknownField) instead of a warning: the
	// api-server drops it, so a typo has no effect. Known are the fields of
	// the built-in kinds, metadata of every kind, and the fields of custom
	// resources whose CRD is known (in the input or via WithCRDs). Either
	// way the field is removed, like the api-server does; keepFields keeps
	// it, and a field that a removeFields rule removes is no error.
	StrictUnknownFields bool

	// RejectKinds makes Process fail (ErrRejectedKind) if a resource whose
	// kind matches one of these globs is kept after the filters, for
	// example "Secret" for manifests in git. rejectKinds of the config
	// adds more globs.
	RejectKinds []string

	// HelmHooks tells what Process does with Helm hooks (the annotation
	// HelmHookAnnotation). "" uses helmHooks of the config, else
	// HelmHooksKeep.
	HelmHooks HelmHooks

	// RejectedAsWarnings makes Process pass a resource that RejectKinds or
	// HelmHooksFail rejects to Warn, one line each, instead of failing.
	// kubenorm diff uses it: it compares, it writes nothing.
	RejectedAsWarnings bool

	// Warn receives warnings about the input, for example a reference to a
	// namespace that the namespace options cannot move. Nil discards them.
	Warn func(msg string)

	// crds are known in addition to the CRDs in the input, see WithCRDs.
	crds []Resource
}

// WithCRDs returns a copy of o that also knows these
// CustomResourceDefinitions, for example the CRDs of a cluster. Other
// resources are ignored. Like CRDs in the input of Process, their quantity
// fields are canonicalized and fields that hold their schema defaults are
// removed (also by Normalize), and their scope is used by the namespace
// options.
func (o *Options) WithCRDs(resources []Resource) *Options {
	with := *o.withCRDRules(resources)
	with.crds = slices.Clone(o.crds)

	for _, r := range resources {
		if isCRD(r.Unstructured()) {
			with.crds = append(with.crds, r)
		}
	}

	return &with
}

// objectIdentity identifies a resource for rule matching. Cluster-scoped resources
// have Namespace == ClusterNamespace.
type objectIdentity struct {
	Group     string
	Kind      string
	Namespace string
	Name      string
}

// identityOf returns the identity of item.
func identityOf(item *unstructured.Unstructured, isNamespaced bool) objectIdentity {
	namespace := item.GetNamespace()
	if !isNamespaced {
		namespace = ClusterNamespace
	}

	return objectIdentity{
		Group:     getGroup(item.GetAPIVersion()),
		Kind:      item.GetKind(),
		Namespace: namespace,
		Name:      item.GetName(),
	}
}

// Normalize modifies obj in place: removes managed fields, handles Secrets,
// canonicalizes quantityFields, removes what the api-server drops (empty
// fields of built-in kinds and CRDs; in custom resources whose CRD is known
// via WithCRDs, fields unknown to the schema), applies the removeFields and
// setMetadata rules, sets SetLabels, SetAnnotations and RenderedBy, removes
// the trailing whitespace of JSON annotation values and prunes empty
// labels/annotations.
//
// Unlike Process, it handles a single object and skips everything that needs
// the other resources or decides about keeping one: no namespace options
// (AddNamespaceIfMissing, AddNamespaceIfMissingFunc,
// OverwriteNamespace), no filters (skip rules,
// excludeNamespaces, Namespaces, Kinds, ExcludeKinds, NameRegex, SkipOwned; see Include)
// and no rules from CRDs in the input (quantities, defaults, schema
// pruning; use WithCRDs).
// Use Process for files and streams of resources; use Include and Normalize
// for objects streamed one by one, for example from an api-server.
func (o *Options) Normalize(obj map[string]any) error {
	err := o.validate()
	if err != nil {
		return err
	}

	unknown, err := o.normalize(obj, nil)
	if err != nil {
		return err
	}

	return o.reportUnknownFields(unknown)
}

// normalize is Normalize; t records every step for Explain (nil: no
// tracing). It returns the messages about the removed unknown fields, see
// StrictUnknownFields.
func (o *Options) normalize(obj map[string]any, t *tracer) ([]string, error) {
	metadata, ok := obj[fieldMetadata].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("metadata not found in object")
	}

	if !o.KeepManagedFields {
		t.step(obj, "managedFields are removed (--keep-managed-fields keeps them)", func() {
			delete(metadata, "managedFields")
		})
	}

	if o.RedactSecrets {
		t.stepRedacted(obj, "--redact-secrets", func() {
			redactSecretValues(obj)
			redactCredentials(obj)
		})
	}

	if o.SecretsAsStringData {
		t.step(obj, "--secrets-as-stringdata", func() { convertSecretDataToStringData(obj) })
	}

	o.applyQuantityRules(obj, t)
	unknown := o.pruneLikeAPIServer(obj, t)
	o.applyRemoveRules(obj, t)

	o.applySetMetadataRules(obj, metadata, t)
	setMetadataMap(obj, metadata, "labels", "--set-label", o.SetLabels, t)
	setMetadataMap(obj, metadata, "annotations", "--set-annotation", o.SetAnnotations, t)

	if o.RenderedBy != "" {
		setMetadataMap(obj, metadata, "annotations", "--rendered-by", map[string]string{RenderedByAnnotation: o.RenderedBy}, t)
	}

	t.step(obj, "trailing whitespace of JSON annotation values is removed (one line instead of a block scalar)", func() {
		trimJSONAnnotations(obj)
	})

	t.step(obj, "empty labels/annotations are removed", func() { pruneEmptyMetadataMaps(obj) })

	return unknown, nil
}

// pruneLikeAPIServer removes what the api-server drops when it stores and
// reads back an object: the empty fields of built-in kinds and CRDs, and
// the unknown fields of built-in kinds, of metadata and of custom resources
// whose CRD is known. keepFields protects fields like it does from
// removeFields. It returns the messages about the unknown fields, see
// unknownFieldMessages.
func (o *Options) pruneLikeAPIServer(obj map[string]any, t *tracer) []string {
	var kept []keptValue
	if o.Config != nil {
		kept = o.Config.keptValues(obj, identityFromObject(obj))
	}

	var unknown unknownFields

	prune := func(reason string, fn func(map[string]any)) {
		t.step(obj, reason, func() {
			fn(obj)
			restoreKept(obj, kept)
		})
	}

	prune("unknown and empty fields of built-in kinds and of metadata are removed, like the api-server does (selector: {}, ...)", func(obj map[string]any) {
		pruneBuiltinFields(obj, &unknown)
	})

	if isCRD(&unstructured.Unstructured{Object: obj}) {
		prune("empty fields of the CRD are removed and null schemas become {}, like the api-server does (properties: {}, description: \"\", ...)", pruneEmptyCRDFields)
	}

	crdSchema := o.crdSchemaOf(obj)
	if crdSchema != nil {
		prune("fields unknown to the CRD schema and null in non-nullable fields are removed, like the api-server does", func(obj map[string]any) {
			pruneResource(obj, crdSchema, &unknown)
		})
	}

	return o.unknownFieldMessages(obj, unknown)
}

// removeField is a field of a removeFields rule.
type removeField struct {
	origin string
	field  removeFieldPath
}

// removeFieldsOf returns the fields of the removeFields rules that match
// obj, in order.
func (o *Options) removeFieldsOf(obj map[string]any) []removeField {
	if o.Config == nil || len(o.Config.removeRules) == 0 {
		return nil
	}

	identity := identityFromObject(obj)
	apiVersion, _ := obj[fieldAPIVersion].(string)

	var fields []removeField

	for _, rule := range o.Config.removeRules {
		if !rule.matches(identity) || rule.Version != "" && !strings.HasSuffix(apiVersion, "/"+rule.Version) {
			continue
		}

		for _, field := range rule.Fields {
			if o.KeepManagedFields && isManagedFieldsPath(field.segments) {
				continue
			}

			fields = append(fields, removeField{origin: rule.Origin, field: field})
		}
	}

	return fields
}

func (o *Options) applyRemoveRules(obj map[string]any, t *tracer) {
	fields := o.removeFieldsOf(obj)
	if len(fields) == 0 {
		return
	}

	kept := o.Config.keptValues(obj, identityFromObject(obj))

	for _, f := range fields {
		t.step(obj, f.origin+": "+f.field.raw, func() {
			deleteField(obj, f.field)
			restoreKept(obj, kept)
		})
	}
}

func identityFromObject(obj map[string]any) objectIdentity {
	u := &unstructured.Unstructured{Object: obj}

	return identityOf(u, u.GetNamespace() != "")
}

// setMetadataMap sets the values in metadata.<field> (labels or
// annotations), creating the map if needed.
func setMetadataMap(obj, metadata map[string]any, field, reason string, values map[string]string, t *tracer) {
	for _, k := range slices.Sorted(maps.Keys(values)) {
		t.step(obj, reason+" "+k+"="+values[k], func() {
			m, ok := metadata[field].(map[string]any)
			if !ok {
				m = map[string]any{}
				metadata[field] = m
			}

			m[k] = values[k]
		})
	}
}

func pruneEmptyMetadataMaps(obj map[string]any) {
	metadata, ok := obj[fieldMetadata].(map[string]any)
	if !ok {
		return
	}

	pruneEmptyMetadataMap(metadata, "annotations")
	pruneEmptyMetadataMap(metadata, "labels")
}

func pruneEmptyMetadataMap(metadata map[string]any, field string) {
	if typed, ok := metadata[field].(map[string]any); ok && len(typed) == 0 {
		delete(metadata, field)
	}
}

// RelPath returns the stable relative output path of a resource:
// NAMESPACE/KIND/NAME.yaml for the core group, NAMESPACE/GROUP_KIND/NAME.yaml
// otherwise. Cluster-scoped resources use ClusterNamespace. The path is
// slash-separated on every OS, like the keys of Rendered; use
// filepath.FromSlash to access the file.
func RelPath(item *unstructured.Unstructured, isNamespaced bool) string {
	ns := item.GetNamespace()
	if !isNamespaced {
		ns = ClusterNamespace
	}

	gvk := item.GroupVersionKind()

	kindDir := gvk.Kind
	if gvk.Group != "" {
		kindDir = gvk.Group + "_" + gvk.Kind
	}

	return path.Join(sanitizePath(ns), sanitizePath(kindDir), sanitizePath(item.GetName())+".yaml")
}

var sanitizePathRegex = regexp.MustCompile(`[\\/:*?"'<>|!@#$%^&()+={}\[\];,]`)

// sanitizePath makes one path element of untrusted input safe: no
// separators, and never "." or ".." (a namespace ".." would leave the
// output directory).
func sanitizePath(path string) string {
	if path == "." || path == ".." {
		return strings.Repeat("_", len(path))
	}

	return sanitizePathRegex.ReplaceAllString(path, "_")
}

// Encode writes obj as YAML exactly like `kubectl get -o yaml`
// (sigs.k8s.io/yaml: keys sorted, 2-space indent, list items not indented),
// but with a deterministic key order, see marshalYAML.
// Each header line is written first as a "# " comment.
func Encode(w io.Writer, obj map[string]any, headerLines ...string) error {
	for _, line := range headerLines {
		_, err := fmt.Fprintf(w, "# %s\n", line)
		if err != nil {
			return fmt.Errorf("writing header: %w", err)
		}
	}

	data, err := marshalYAML(obj)
	if err != nil {
		return fmt.Errorf("encoding YAML: %w", err)
	}

	_, err = w.Write(data)
	if err != nil {
		return fmt.Errorf("writing YAML: %w", err)
	}

	return nil
}

func (o *Options) warnf(format string, args ...any) {
	if o.Warn != nil {
		o.Warn(fmt.Sprintf(format, args...))
	}
}
