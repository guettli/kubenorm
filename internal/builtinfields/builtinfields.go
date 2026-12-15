// Package builtinfields holds the table of the fields of the built-in
// Kubernetes kinds that the api-server drops when they are empty, generated
// from k8s.io/api by internal/patchmetagen. It is a package of its own, so
// the many field names of the table don't count for the goconst linter of
// package normalize.
package builtinfields

// Field is a field of a struct type in Types.
type Field struct {
	Type string // the struct type of the value or its items; "" for others
	List bool   // the value is a list of Type
	Map  bool   // the value is a map of Type
	Omit bool   // the api-server drops the field when it is empty
}
