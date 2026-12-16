// Package builtinfields holds the table of the fields of the built-in
// Kubernetes kinds, and which of them the api-server drops when they are
// empty, generated from k8s.io/api by internal/patchmetagen. It is a package of its own, so
// the many field names of the table don't count for the goconst linter of
// package normalize.
package builtinfields

// Field is a field of a struct type in Types.
type Field struct {
	Type string // the struct type of the value or its items; "" for others
	List bool   // the value is a list of Type
	Map  bool   // the value is a map of Type
	// Empty is the JSON type of the empty value the api-server drops, one
	// of the Empty* constants; "" for a field that is never dropped. null
	// is dropped for all of them.
	Empty string
}

// The JSON types of Field.Empty.
const (
	EmptyString = "string" // ""
	EmptyBool   = "bool"   // false
	EmptyNumber = "number" // 0
	EmptyObject = "object" // {}
	EmptyArray  = "array"  // []
	EmptyNull   = "null"   // a pointer field: only null
)
