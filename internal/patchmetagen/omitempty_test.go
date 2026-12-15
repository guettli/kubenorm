package patchmetagen

import (
	"encoding/json"
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
)

// The table agrees with encoding/json: the zero value of every built-in
// type, marshaled, lacks exactly the fields marked as dropped when empty
// (pointers are nil there, so "null" fields are gone too).
func TestOmitEmptyMatchesEncodingJSON(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()

	for _, add := range addToScheme {
		err := add(scheme)
		if err != nil {
			t.Fatal(err)
		}
	}

	checked := map[reflect.Type]bool{}

	for _, typ := range scheme.AllKnownTypes() {
		if typ.Kind() == reflect.Struct && hasObjectMeta(typ) {
			checkOmitEmpty(t, typ, checked)
		}
	}

	if len(checked) < 100 {
		t.Fatalf("checked only %d types", len(checked))
	}
}

// checkOmitEmpty checks the struct type typ and the struct types it refers to.
func checkOmitEmpty(t *testing.T, typ reflect.Type, checked map[reflect.Type]bool) {
	t.Helper()

	if checked[typ] {
		return
	}

	checked[typ] = true

	b, err := json.Marshal(reflect.New(typ).Interface())
	if err != nil {
		t.Fatalf("%s: %v", typ, err)
	}

	var zero map[string]any

	err = json.Unmarshal(b, &zero)
	if err != nil {
		t.Fatalf("%s: %v", typ, err)
	}

	fields := map[string]omitField{}
	addOmitFields(typ, fields, map[string]map[string]omitField{})

	for name, f := range fields {
		_, present := zero[name]
		if present == (f.empty != "") {
			t.Errorf("%s.%s: in zero value JSON %t, table empty %q", typeName(typ), name, present, f.empty)
		}
	}

	for sf := range typ.Fields() {
		ft := derefType(sf.Type)
		for ft.Kind() == reflect.Slice || ft.Kind() == reflect.Map {
			ft = derefType(ft.Elem())
		}

		if ft.Kind() == reflect.Struct && ft.PkgPath() != "" && !hasCustomJSON(ft) {
			checkOmitEmpty(t, ft, checked)
		}
	}
}
