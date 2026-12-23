package normalize

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utiljson "k8s.io/apimachinery/pkg/util/json"
)

// jsonPatchKey is the top-level key of a patch document with JSON patch
// operations (RFC 6902) instead of a merge patch. A key starting with "$"
// can't be a field of a Kubernetes resource: the API conventions allow
// only identifiers, and strategic merge patch reserves "$" for its
// directives.
const jsonPatchKey = "$jsonPatch"

// jsonPatchOp is one operation of a $jsonPatch list, checked.
type jsonPatchOp struct {
	index int
	op    string
	path  string
	from  string
	// value is the value of add, replace and test.
	value any
	// patch is the operation for the library, nil for test.
	patch jsonpatch.Patch
}

func (o jsonPatchOp) String() string {
	return fmt.Sprintf("%s[%d] (%s %s)", jsonPatchKey, o.index, o.op, strconv.Quote(o.path))
}

// The operations and fields of RFC 6902 that are used by name.
const (
	opAdd     = "add"
	opRemove  = "remove"
	opReplace = "replace"
	opMove    = "move"
	opCopy    = "copy"
	opTest    = "test"
	opPath    = "path"
	opFrom    = "from"
	opValue   = "value"
)

// jsonPatchFields lists the fields every operation needs besides "op" and
// "path", see RFC 6902 section 4.
var jsonPatchFields = map[string][]string{
	opAdd:     {opValue},
	opRemove:  nil,
	opReplace: {opValue},
	opMove:    {opFrom},
	opCopy:    {opFrom},
	opTest:    {opValue},
}

// compileJSONPatch checks the $jsonPatch list of body (a patch without its
// target fields) and returns its operations.
func compileJSONPatch(body map[string]any) ([]jsonPatchOp, error) {
	if len(body) != 1 {
		others := slices.Sorted(maps.Keys(body))
		others = slices.DeleteFunc(others, func(k string) bool { return k == jsonPatchKey })

		return nil, fmt.Errorf("a %s patch has only apiVersion, kind, metadata.name, metadata.namespace and %s, but it has %s too: "+
			"move them into a patch of their own", jsonPatchKey, jsonPatchKey, strings.Join(others, ", "))
	}

	list, ok := body[jsonPatchKey].([]any)
	if !ok || len(list) == 0 {
		return nil, fmt.Errorf("%s must be a non-empty list of operations like {op: replace, path: /spec/replicas, value: 2}", jsonPatchKey)
	}

	ops := make([]jsonPatchOp, 0, len(list))

	for i, item := range list {
		op, err := compileJSONPatchOp(item)
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", jsonPatchKey, i, err)
		}

		op.index = i
		ops = append(ops, op)
	}

	return ops, nil
}

func compileJSONPatchOp(item any) (jsonPatchOp, error) {
	m, ok := item.(map[string]any)
	if !ok {
		return jsonPatchOp{}, fmt.Errorf("an operation is a map with op and path, not a %s", yamlTypeName(item))
	}

	kind, _ := m["op"].(string)

	needs, known := jsonPatchFields[kind]
	if !known {
		return jsonPatchOp{}, fmt.Errorf("op %v is unknown, use add, remove, replace, move, copy or test", m["op"])
	}

	err := checkOpFields(m, kind, needs)
	if err != nil {
		return jsonPatchOp{}, err
	}

	err = checkOpPointers(m, kind, needs)
	if err != nil {
		return jsonPatchOp{}, err
	}

	path, _ := m[opPath].(string)
	from, _ := m[opFrom].(string)
	op := jsonPatchOp{op: kind, path: path, from: from, value: m[opValue]}

	if kind == opTest {
		return op, nil
	}

	operation := make(jsonpatch.Operation, len(m))

	for k, v := range m {
		raw, err := json.Marshal(v)
		if err != nil {
			return jsonPatchOp{}, fmt.Errorf("encoding %s: %w", k, err)
		}

		msg := json.RawMessage(raw)
		operation[k] = &msg
	}

	op.patch = jsonpatch.Patch{operation}

	return op, nil
}

// checkOpFields checks that the operation m has exactly op, path and the
// fields it needs.
func checkOpFields(m map[string]any, kind string, needs []string) error {
	allowed := append([]string{"op", opPath}, needs...)
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("op %s has no field %q, it has %s", kind, k, strings.Join(allowed, ", "))
		}
	}

	for _, k := range allowed {
		if _, ok := m[k]; !ok {
			return fmt.Errorf("op %s needs %s", kind, k)
		}
	}

	return nil
}

// checkOpPointers checks path and from of the operation m.
func checkOpPointers(m map[string]any, kind string, needs []string) error {
	pointers := []string{opPath}
	if slices.Contains(needs, opFrom) {
		pointers = append(pointers, opFrom)
	}

	for _, k := range pointers {
		p, ok := m[k].(string)
		if !ok || (p != "" && !strings.HasPrefix(p, "/")) {
			return fmt.Errorf("%s %v is not a JSON pointer (RFC 6901) like /spec/containers/0/image", k, m[k])
		}
	}

	from, _ := m[opFrom].(string)
	path, _ := m[opPath].(string)

	// RFC 6902 4.4: a location can't be moved into one of its children.
	if kind == opMove && strings.HasPrefix(path, from+"/") {
		return fmt.Errorf("op move can't move %s into its own child %s", from, path)
	}

	return nil
}

// applyJSONPatch applies the operations to a copy of obj, one by one, and
// returns the result.
func applyJSONPatch(obj map[string]any, ops []jsonPatchOp) (map[string]any, error) {
	result := deepCopyMap(obj)
	identity := patchIdentity(result)

	for _, op := range ops {
		patched, err := applyJSONPatchOp(result, op)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}

		if got := patchIdentity(patched); got != identity {
			return nil, fmt.Errorf("%s: changes %q to %q: apiVersion (its group), kind, metadata.name and metadata.namespace select the target "+
				"and can't be changed by a patch", op, identity, got)
		}

		result = patched
	}

	// Checked like the input: a value of a merge patch is checked when it
	// is parsed, an op value only here.
	err := checkStringFields(result)
	if err == nil {
		err = checkLabelSyntax(result)
	}

	if err != nil {
		return nil, fmt.Errorf("the patched resource: %w", err)
	}

	return result, nil
}

// applyJSONPatchOp applies op to obj and returns the result. test is
// evaluated here, the other operations by the library.
func applyJSONPatchOp(obj map[string]any, op jsonPatchOp) (map[string]any, error) {
	err := checkPointer(obj, op.path, op.op == opAdd || op.op == opMove || op.op == opCopy)
	if err == nil && op.from != "" {
		err = checkPointer(obj, op.from, false)
	}

	if err != nil {
		return nil, err
	}

	if op.op == opTest {
		got, found := lookupPointer(obj, op.path)

		switch {
		case !found:
			return nil, fmt.Errorf("test failed: %s does not exist, want %s", op.path, shortJSON(op.value))
		case !jsonEqual(got, op.value):
			return nil, fmt.Errorf("test failed: %s is %s, want %s", op.path, shortJSON(got), shortJSON(op.value))
		}

		return obj, nil
	}

	// The library adds a missing field on replace, RFC 6902 says error.
	if op.op == opReplace {
		if _, found := lookupPointer(obj, op.path); !found {
			return nil, fmt.Errorf("%s does not exist: use op add to create it", op.path)
		}
	}

	doc, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("encoding the resource: %w", err)
	}

	doc, err = op.patch.Apply(doc)
	if err != nil {
		return nil, err //nolint:wrapcheck // wrapped with the op by the caller
	}

	var result any

	// utiljson keeps integers as int64, like the parser.
	err = utiljson.Unmarshal(doc, &result)
	if err != nil {
		return nil, fmt.Errorf("decoding the patched resource: %w", err)
	}

	m, ok := result.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the result is a %s, not a map", yamlTypeName(result))
	}

	return m, nil
}

// patchIdentity returns what selects the target of a patch.
func patchIdentity(obj map[string]any) string {
	u := unstructured.Unstructured{Object: obj}

	gk := schema.GroupKind{Group: getGroup(u.GetAPIVersion()), Kind: u.GetKind()}

	return patchTarget{gk: gk, name: u.GetName(), namespace: u.GetNamespace()}.String()
}

// listIndex is an index into a list in a JSON pointer, RFC 6901 section 4.
var listIndex = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

// checkPointer reports what RFC 6901 makes an error but the library (like
// kubectl patch) accepts in a pointer into obj: negative list indexes,
// leading zeros, and "-" (after the last item) where an item must exist.
// A path that does not exist is left to the caller.
func checkPointer(obj any, path string, appendOK bool) error {
	if path == "" {
		return nil
	}

	tokens := splitPointer(path)

	for i, token := range tokens {
		list, ok := obj.([]any)
		if !ok {
			m, isMap := obj.(map[string]any)
			if !isMap {
				return nil
			}

			obj = m[token]

			continue
		}

		switch {
		case token == "-":
			if !appendOK || i != len(tokens)-1 {
				return fmt.Errorf(`%s: "-" (after the last item) is only for the path of add, move and copy, not for an existing item`, path)
			}

			return nil
		case strings.HasPrefix(token, "-"):
			return fmt.Errorf("%s has a negative list index: count from 0, or use - to append (add only)", path)
		case !listIndex.MatchString(token):
			return fmt.Errorf("%s: %q is not a list index (0, 1, ..., no leading zeros)", path, token)
		}

		index, _ := strconv.Atoi(token)
		if index >= len(list) {
			return nil
		}

		obj = list[index]
	}

	return nil
}

// splitPointer returns the unescaped tokens of a JSON pointer (RFC 6901)
// that is not "".
func splitPointer(path string) []string {
	tokens := strings.Split(path[1:], "/")
	for i, token := range tokens {
		tokens[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
	}

	return tokens
}

// lookupPointer returns the value at the JSON pointer path (RFC 6901).
func lookupPointer(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}

	for _, token := range splitPointer(path) {
		switch typed := v.(type) {
		case map[string]any:
			child, ok := typed[token]
			if !ok {
				return nil, false
			}

			v = child
		case []any:
			if !listIndex.MatchString(token) {
				return nil, false
			}

			i, err := strconv.Atoi(token)
			if err != nil || i >= len(typed) {
				return nil, false
			}

			v = typed[i]
		default:
			return nil, false
		}
	}

	return v, true
}

// jsonEqual compares two decoded JSON values like RFC 6902 section 4.6:
// numbers by their value (1 equals 1.0), maps without order.
func jsonEqual(a, b any) bool {
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}

		for k, av := range a {
			bv, ok := b[k]
			if !ok || !jsonEqual(av, bv) {
				return false
			}
		}

		return true
	case []any:
		b, ok := b.([]any)

		return ok && slices.EqualFunc(a, b, jsonEqual)
	case int64, float64:
		return numberEqual(a, b)
	default:
		return a == b
	}
}

// numberEqual compares int64 and float64 by value.
func numberEqual(a, b any) bool {
	switch a := a.(type) {
	case int64:
		switch b := b.(type) {
		case int64:
			return a == b
		case float64:
			return float64(a) == b && int64(b) == a
		}
	case float64:
		switch b := b.(type) {
		case float64:
			return a == b
		case int64:
			return numberEqual(b, a)
		}
	}

	return false
}

// shortJSON encodes v for an error message, cut after 200 bytes.
func shortJSON(v any) string {
	const maxLen = 200

	out, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	if len(out) > maxLen {
		return string(out[:maxLen]) + "..."
	}

	return string(out)
}
