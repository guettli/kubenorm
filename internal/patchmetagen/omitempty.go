package patchmetagen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/guettli/kubenorm/internal/builtinfields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// omitField is a field of a struct type in the omitempty table.
type omitField struct {
	typ   string // the struct type of the value or its items; "" for others
	list  bool
	mapOf bool
	empty string // the empty value the api-server drops, see builtinfields.Field
}

// GenerateOmitEmpty returns the source of
// internal/builtinfields/builtinfields_generated.go:
// per version and kind of the built-in APIs, the fields the api-server
// drops when they are empty. It stores built-in objects as protobuf, so an
// empty map or list reads back as nil, and encodes them as JSON: a field
// tagged omitempty (or omitzero) that is no pointer and no struct is gone
// if it is "", false, 0, {} or []. Pointer fields keep their empty value.
func GenerateOmitEmpty() ([]byte, error) {
	scheme := runtime.NewScheme()

	for _, add := range addToScheme {
		err := add(scheme)
		if err != nil {
			return nil, fmt.Errorf("registering types: %w", err)
		}
	}

	kinds := map[schema.GroupVersionKind]reflect.Type{}

	for gvk, t := range scheme.AllKnownTypes() {
		if t.Kind() == reflect.Struct && hasObjectMeta(t) {
			kinds[gvk] = t
		}
	}

	types := map[string]map[string]omitField{}
	for _, t := range kinds {
		collectOmit(t, types)
	}

	pruneOmit(types)

	return renderOmit(kinds, types)
}

func collectOmit(t reflect.Type, types map[string]map[string]omitField) string {
	name := typeName(t)
	if _, done := types[name]; done {
		return name
	}

	fields := map[string]omitField{}
	types[name] = fields

	addOmitFields(t, fields, types)

	return name
}

func addOmitFields(t reflect.Type, fields map[string]omitField, types map[string]map[string]omitField) {
	for sf := range t.Fields() {
		if !sf.IsExported() {
			continue
		}

		tag := sf.Tag.Get("json")

		jsonName, opts, _ := strings.Cut(tag, ",")
		if jsonName == "-" {
			continue
		}

		ft := derefType(sf.Type)

		if jsonName == "" && (sf.Anonymous || strings.Contains(tag, ",inline")) {
			if ft.Kind() == reflect.Struct {
				addOmitFields(ft, fields, types)
			}

			continue
		}

		fields[jsonName] = omitFieldOf(sf.Type, ft, opts, types)
	}
}

func hasTagOption(opts, option string) bool {
	return slices.Contains(strings.Split(opts, ","), option)
}

// omitFieldOf returns the table entry of a struct field of type declared
// (ft dereferenced).
func omitFieldOf(declared, ft reflect.Type, opts string, types map[string]map[string]omitField) omitField {
	f := omitField{}

	if hasTagOption(opts, "omitempty") || hasTagOption(opts, "omitzero") {
		f.empty = emptyJSON(declared)
	}

	if f.empty == "" && hasTagOption(opts, "omitzero") && declared.Kind() == reflect.Struct {
		f.empty = zeroStructJSON(declared)
	}

	if kind := ft.Kind(); kind == reflect.Slice || kind == reflect.Array {
		f.list = true
		ft = derefType(ft.Elem())
	}

	if !f.list && ft.Kind() == reflect.Map {
		f.mapOf = true
		ft = derefType(ft.Elem())
	}

	if ft.Kind() == reflect.Struct && ft.NumField() > 0 && ft.PkgPath() != "" && !hasCustomJSON(ft) {
		f.typ = collectOmit(ft, types)
	}

	return f
}

// scalarEmptyJSON maps the scalar kinds to the JSON type of their empty
// value.
var scalarEmptyJSON = map[reflect.Kind]string{
	reflect.String: builtinfields.EmptyString,
	reflect.Bool:   builtinfields.EmptyBool,
	reflect.Int:    builtinfields.EmptyNumber, reflect.Int8: builtinfields.EmptyNumber,
	reflect.Int16: builtinfields.EmptyNumber, reflect.Int32: builtinfields.EmptyNumber,
	reflect.Int64: builtinfields.EmptyNumber, reflect.Uint: builtinfields.EmptyNumber,
	reflect.Uint8: builtinfields.EmptyNumber, reflect.Uint16: builtinfields.EmptyNumber,
	reflect.Uint32: builtinfields.EmptyNumber, reflect.Uint64: builtinfields.EmptyNumber,
	reflect.Float32: builtinfields.EmptyNumber, reflect.Float64: builtinfields.EmptyNumber,
	reflect.Map:     builtinfields.EmptyObject,
	reflect.Pointer: builtinfields.EmptyNull,
}

// zeroStructJSON returns the JSON type of the zero value of the struct t,
// which omitzero drops: "null" for metav1.Time, "object" for {}.
func zeroStructJSON(t reflect.Type) string {
	b, err := json.Marshal(reflect.New(t).Elem().Interface())
	if err != nil {
		return ""
	}

	switch string(b) {
	case "null":
		return builtinfields.EmptyNull
	case "{}":
		return builtinfields.EmptyObject
	}

	return ""
}

// emptyJSON returns the JSON type of the empty value that omitempty drops
// for a field of type t (see builtinfields.Field), "" for a struct. A
// []byte is a base64 string.
func emptyJSON(t reflect.Type) string {
	if t.Kind() == reflect.Pointer {
		return builtinfields.EmptyNull
	}

	if hasCustomJSON(t) {
		return ""
	}

	if t.Kind() != reflect.Slice {
		return scalarEmptyJSON[t.Kind()]
	}

	if t.Elem().Kind() == reflect.Uint8 {
		return builtinfields.EmptyString
	}

	return builtinfields.EmptyArray
}

var jsonMarshaler = reflect.TypeFor[interface{ MarshalJSON() ([]byte, error) }]()

// hasCustomJSON reports whether t encodes itself (Quantity, Time,
// IntOrString, RawExtension, ...): its JSON form does not follow its fields.
func hasCustomJSON(t reflect.Type) bool {
	return t.Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(jsonMarshaler)
}

// pruneOmit removes the fields that lead to no omitted field.
func pruneOmit(types map[string]map[string]omitField) {
	relevant := map[string]bool{}

	for changed := true; changed; {
		changed = false

		for name, fields := range types {
			if relevant[name] {
				continue
			}

			for _, f := range fields {
				if f.empty != "" || relevant[f.typ] {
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
			if !relevant[f.typ] {
				f.typ = ""
			}

			if f.empty == "" && f.typ == "" {
				delete(fields, key)

				continue
			}

			fields[key] = f
		}
	}
}

func renderOmit(kinds map[schema.GroupVersionKind]reflect.Type, types map[string]map[string]omitField) ([]byte, error) {
	var b bytes.Buffer

	b.WriteString("// Code generated by internal/patchmetagen; DO NOT EDIT.\n\n")
	b.WriteString("package builtinfields\n\n")
	b.WriteString("import \"k8s.io/apimachinery/pkg/runtime/schema\"\n\n")

	b.WriteString("// Kinds maps the versions and kinds of the built-in APIs to their type.\n")
	b.WriteString("var Kinds = map[schema.GroupVersionKind]string{\n")

	gvks := slices.SortedFunc(maps.Keys(kinds), func(a, b schema.GroupVersionKind) int {
		return strings.Compare(a.String(), b.String())
	})

	for _, gvk := range gvks {
		name := typeName(kinds[gvk])
		if _, ok := types[name]; !ok {
			continue
		}

		fmt.Fprintf(&b, "\t{Group: %q, Version: %q, Kind: %q}: %q,\n", gvk.Group, gvk.Version, gvk.Kind, name)
	}

	b.WriteString("}\n\n")

	b.WriteString("// Types holds, per type, the fields the api-server drops when they are\n// empty (Empty) or that lead to such fields (Type).\n")
	b.WriteString("var Types = map[string]map[string]Field{\n")

	for _, name := range slices.Sorted(maps.Keys(types)) {
		fmt.Fprintf(&b, "\t%q: {\n", name)

		fields := types[name]
		for _, key := range slices.Sorted(maps.Keys(fields)) {
			f := fields[key]
			fmt.Fprintf(&b, "\t\t%q: {Type: %q, List: %t, Map: %t, Empty: %q},\n", key, f.typ, f.list, f.mapOf, f.empty)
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
