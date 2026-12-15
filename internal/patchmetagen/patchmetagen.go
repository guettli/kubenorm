// Package patchmetagen generates normalize/patchmeta_generated.go: the
// patch strategies and merge keys of the built-in Kubernetes kinds, read
// from the struct tags of k8s.io/api. kubenorm uses the table for strategic
// merge patches, so the binary does not need to link k8s.io/api.
package patchmetagen

import (
	"bytes"
	"fmt"
	"go/format"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"

	admissionv1 "k8s.io/api/admission/v1"
	admissionv1beta1 "k8s.io/api/admission/v1beta1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	admissionregistrationv1alpha1 "k8s.io/api/admissionregistration/v1alpha1"
	admissionregistrationv1beta1 "k8s.io/api/admissionregistration/v1beta1"
	apidiscoveryv2 "k8s.io/api/apidiscovery/v2"
	apidiscoveryv2beta1 "k8s.io/api/apidiscovery/v2beta1"
	apiserverinternalv1alpha1 "k8s.io/api/apiserverinternal/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	appsv1beta1 "k8s.io/api/apps/v1beta1"
	appsv1beta2 "k8s.io/api/apps/v1beta2"
	authenticationv1 "k8s.io/api/authentication/v1"
	authenticationv1alpha1 "k8s.io/api/authentication/v1alpha1"
	authenticationv1beta1 "k8s.io/api/authentication/v1beta1"
	authorizationv1 "k8s.io/api/authorization/v1"
	authorizationv1beta1 "k8s.io/api/authorization/v1beta1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	batchv1 "k8s.io/api/batch/v1"
	batchv1beta1 "k8s.io/api/batch/v1beta1"
	certificatesv1 "k8s.io/api/certificates/v1"
	certificatesv1alpha1 "k8s.io/api/certificates/v1alpha1"
	certificatesv1beta1 "k8s.io/api/certificates/v1beta1"
	coordinationv1 "k8s.io/api/coordination/v1"
	coordinationv1alpha2 "k8s.io/api/coordination/v1alpha2"
	coordinationv1beta1 "k8s.io/api/coordination/v1beta1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	discoveryv1beta1 "k8s.io/api/discovery/v1beta1"
	eventsv1 "k8s.io/api/events/v1"
	eventsv1beta1 "k8s.io/api/events/v1beta1"
	extensionsv1beta1 "k8s.io/api/extensions/v1beta1"
	flowcontrolv1 "k8s.io/api/flowcontrol/v1"
	flowcontrolv1beta1 "k8s.io/api/flowcontrol/v1beta1"
	flowcontrolv1beta2 "k8s.io/api/flowcontrol/v1beta2"
	flowcontrolv1beta3 "k8s.io/api/flowcontrol/v1beta3"
	imagepolicyv1alpha1 "k8s.io/api/imagepolicy/v1alpha1"
	lifecyclev1alpha1 "k8s.io/api/lifecycle/v1alpha1"
	networkingv1 "k8s.io/api/networking/v1"
	networkingv1beta1 "k8s.io/api/networking/v1beta1"
	nodev1 "k8s.io/api/node/v1"
	nodev1alpha1 "k8s.io/api/node/v1alpha1"
	nodev1beta1 "k8s.io/api/node/v1beta1"
	policyv1 "k8s.io/api/policy/v1"
	policyv1beta1 "k8s.io/api/policy/v1beta1"
	rbacv1 "k8s.io/api/rbac/v1"
	rbacv1alpha1 "k8s.io/api/rbac/v1alpha1"
	rbacv1beta1 "k8s.io/api/rbac/v1beta1"
	resourcev1 "k8s.io/api/resource/v1"
	resourcev1alpha3 "k8s.io/api/resource/v1alpha3"
	resourcev1beta1 "k8s.io/api/resource/v1beta1"
	resourcev1beta2 "k8s.io/api/resource/v1beta2"
	schedulingv1 "k8s.io/api/scheduling/v1"
	schedulingv1alpha3 "k8s.io/api/scheduling/v1alpha3"
	schedulingv1beta1 "k8s.io/api/scheduling/v1beta1"
	storagev1 "k8s.io/api/storage/v1"
	storagev1alpha1 "k8s.io/api/storage/v1alpha1"
	storagev1beta1 "k8s.io/api/storage/v1beta1"
	storagemigrationv1 "k8s.io/api/storagemigration/v1"
	storagemigrationv1beta1 "k8s.io/api/storagemigration/v1beta1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
)

var addToScheme = []func(*runtime.Scheme) error{
	admissionregistrationv1.AddToScheme,
	admissionregistrationv1alpha1.AddToScheme,
	admissionregistrationv1beta1.AddToScheme,
	admissionv1.AddToScheme,
	admissionv1beta1.AddToScheme,
	apidiscoveryv2.AddToScheme,
	apidiscoveryv2beta1.AddToScheme,
	apiserverinternalv1alpha1.AddToScheme,
	appsv1.AddToScheme,
	appsv1beta1.AddToScheme,
	appsv1beta2.AddToScheme,
	authenticationv1.AddToScheme,
	authenticationv1alpha1.AddToScheme,
	authenticationv1beta1.AddToScheme,
	authorizationv1.AddToScheme,
	authorizationv1beta1.AddToScheme,
	autoscalingv1.AddToScheme,
	autoscalingv2.AddToScheme,
	batchv1.AddToScheme,
	batchv1beta1.AddToScheme,
	certificatesv1.AddToScheme,
	certificatesv1alpha1.AddToScheme,
	certificatesv1beta1.AddToScheme,
	coordinationv1.AddToScheme,
	coordinationv1alpha2.AddToScheme,
	coordinationv1beta1.AddToScheme,
	corev1.AddToScheme,
	discoveryv1.AddToScheme,
	discoveryv1beta1.AddToScheme,
	eventsv1.AddToScheme,
	eventsv1beta1.AddToScheme,
	extensionsv1beta1.AddToScheme,
	flowcontrolv1.AddToScheme,
	flowcontrolv1beta1.AddToScheme,
	flowcontrolv1beta2.AddToScheme,
	flowcontrolv1beta3.AddToScheme,
	imagepolicyv1alpha1.AddToScheme,
	lifecyclev1alpha1.AddToScheme,
	networkingv1.AddToScheme,
	networkingv1beta1.AddToScheme,
	nodev1.AddToScheme,
	nodev1alpha1.AddToScheme,
	nodev1beta1.AddToScheme,
	policyv1.AddToScheme,
	policyv1beta1.AddToScheme,
	rbacv1.AddToScheme,
	rbacv1alpha1.AddToScheme,
	rbacv1beta1.AddToScheme,
	resourcev1.AddToScheme,
	resourcev1alpha3.AddToScheme,
	resourcev1beta1.AddToScheme,
	resourcev1beta2.AddToScheme,
	schedulingv1.AddToScheme,
	schedulingv1alpha3.AddToScheme,
	schedulingv1beta1.AddToScheme,
	storagemigrationv1.AddToScheme,
	storagemigrationv1beta1.AddToScheme,
	storagev1.AddToScheme,
	storagev1alpha1.AddToScheme,
	storagev1beta1.AddToScheme,
}

// field is a field of a struct type, as it is written to the table.
type field struct {
	typ        string // the struct type of the value or its items; "" for others
	list       bool
	mapOf      bool
	strategies string
	mergeKey   string
}

var objectMetaType = reflect.TypeFor[metav1.ObjectMeta]()

// Generate returns the source of normalize/patchmeta_generated.go.
func Generate() ([]byte, error) {
	scheme := runtime.NewScheme()

	for _, add := range addToScheme {
		err := add(scheme)
		if err != nil {
			return nil, fmt.Errorf("registering types: %w", err)
		}
	}

	kinds := kindTypes(scheme)

	types := map[string]map[string]field{}
	for _, t := range kinds {
		collect(t, types)
	}

	prune(types)

	groups := map[string]bool{}
	for gk := range kinds {
		groups[gk.Group] = true
	}

	return render(kinds, types, groups)
}

// kindTypes maps every group and kind with metadata to the Go type of its
// preferred version (GA before beta before alpha, newer first).
func kindTypes(scheme *runtime.Scheme) map[schema.GroupKind]reflect.Type {
	versions := map[schema.GroupKind]string{}
	kinds := map[schema.GroupKind]reflect.Type{}

	for gvk, t := range scheme.AllKnownTypes() {
		if t.Kind() != reflect.Struct || !hasObjectMeta(t) {
			continue
		}

		gk := gvk.GroupKind()
		if v, ok := versions[gk]; ok && version.CompareKubeAwareVersionStrings(v, gvk.Version) >= 0 {
			continue
		}

		versions[gk] = gvk.Version
		kinds[gk] = t
	}

	return kinds
}

func hasObjectMeta(t reflect.Type) bool {
	f, ok := t.FieldByName("ObjectMeta")

	return ok && f.Type == objectMetaType
}

func typeName(t reflect.Type) string {
	return strings.TrimPrefix(t.PkgPath(), "k8s.io/") + "." + t.Name()
}

// collect adds the fields of the struct type t and of the struct types it
// refers to.
func collect(t reflect.Type, types map[string]map[string]field) string {
	name := typeName(t)
	if _, done := types[name]; done {
		return name
	}

	fields := map[string]field{}
	types[name] = fields

	addFields(t, fields, types)

	return name
}

func addFields(t reflect.Type, fields map[string]field, types map[string]map[string]field) {
	for sf := range t.Fields() {
		if !sf.IsExported() {
			continue
		}

		tag := sf.Tag.Get("json")

		jsonName, _, _ := strings.Cut(tag, ",")
		if jsonName == "-" {
			continue
		}

		ft := derefType(sf.Type)

		if jsonName == "" && (sf.Anonymous || strings.Contains(tag, ",inline")) {
			if ft.Kind() == reflect.Struct {
				addFields(ft, fields, types)
			}

			continue
		}

		fields[jsonName] = fieldOf(sf, ft, types)
	}
}

// fieldOf returns the table entry of the struct field sf of type ft.
func fieldOf(sf reflect.StructField, ft reflect.Type, types map[string]map[string]field) field {
	f := field{
		strategies: sf.Tag.Get("patchStrategy"),
		mergeKey:   sf.Tag.Get("patchMergeKey"),
	}

	if kind := ft.Kind(); kind == reflect.Slice || kind == reflect.Array {
		f.list = true
		ft = derefType(ft.Elem())
	} else if kind == reflect.Map {
		f.mapOf = true
		ft = derefType(ft.Elem())
	}

	if ft.Kind() == reflect.Struct && ft.NumField() > 0 && ft.PkgPath() != "" {
		f.typ = collect(ft, types)
	}

	return f
}

func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

// prune removes the fields that lead to no patch strategy: a lookup of an
// unknown field yields no strategy, which is the same.
func prune(types map[string]map[string]field) {
	relevant := map[string]bool{}

	for changed := true; changed; {
		changed = false

		for name, fields := range types {
			if relevant[name] {
				continue
			}

			for _, f := range fields {
				if f.strategies != "" || f.mergeKey != "" || relevant[f.typ] {
					relevant[name] = true
					changed = true

					break
				}
			}
		}
	}

	for name, fields := range types {
		if !relevant[name] {
			delete(types, name)

			continue
		}

		for key, f := range fields {
			if f.strategies == "" && f.mergeKey == "" && !relevant[f.typ] {
				delete(fields, key)
			} else if !relevant[f.typ] {
				f.typ = ""
				fields[key] = f
			}
		}
	}
}

func render(kinds map[schema.GroupKind]reflect.Type, types map[string]map[string]field, groups map[string]bool) ([]byte, error) {
	var b bytes.Buffer

	b.WriteString("// Code generated by internal/patchmetagen; DO NOT EDIT.\n\n")
	b.WriteString("package normalize\n\n")
	b.WriteString("import \"k8s.io/apimachinery/pkg/runtime/schema\"\n\n")

	b.WriteString("// patchMetaKinds maps the built-in kinds to the type of their preferred version.\n")
	b.WriteString("var patchMetaKinds = map[schema.GroupKind]string{\n")

	gks := make([]schema.GroupKind, 0, len(kinds))
	for gk := range kinds {
		gks = append(gks, gk)
	}

	sort.Slice(gks, func(i, j int) bool { return gks[i].String() < gks[j].String() })

	for _, gk := range gks {
		name := typeName(kinds[gk])
		if _, ok := types[name]; !ok {
			name = ""
		}

		fmt.Fprintf(&b, "\t{Group: %q, Kind: %q}: %q,\n", gk.Group, gk.Kind, name)
	}

	b.WriteString("}\n\n")

	b.WriteString("// patchMetaGroups are the API groups of the built-in kinds.\n")
	b.WriteString("var patchMetaGroups = map[string]bool{\n")

	for _, g := range slices.Sorted(maps.Keys(groups)) {
		fmt.Fprintf(&b, "\t%q: true,\n", g)
	}

	b.WriteString("}\n\n")

	b.WriteString("// patchMetaTypes holds, per type, the fields that have a patch strategy\n// or lead to one.\n")
	b.WriteString("var patchMetaTypes = map[string]map[string]patchMetaField{\n")

	for _, name := range slices.Sorted(maps.Keys(types)) {
		fmt.Fprintf(&b, "\t%q: {\n", name)

		fields := types[name]
		for _, key := range slices.Sorted(maps.Keys(fields)) {
			f := fields[key]
			fmt.Fprintf(&b, "\t\t%q: {typ: %q, list: %t, mapOf: %t, strategies: %q, mergeKey: %q},\n",
				key, f.typ, f.list, f.mapOf, f.strategies, f.mergeKey)
		}

		b.WriteString("\t},\n")
	}

	b.WriteString("}\n")

	out, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("formatting: %w", err)
	}

	return out, nil
}
