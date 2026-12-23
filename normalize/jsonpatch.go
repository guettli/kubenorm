package normalize

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	jsonpatch "gopkg.in/evanphx/json-patch.v4"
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
	patch jsonpatch.Patch
}

func (o jsonPatchOp) String() string {
	return fmt.Sprintf("%s[%d] (%s %s)", jsonPatchKey, o.index, o.op, strconv.Quote(o.path))
}

// The operations and fields of RFC 6902 that are used by name.
const (
	opReplace = "replace"
	opMove    = "move"
	opTest    = "test"
	opPath    = "path"
	opFrom    = "from"
	opValue   = "value"
)

// jsonPatchFields lists the fields every operation needs besides "op" and
// "path", see RFC 6902 section 4.
var jsonPatchFields = map[string][]string{
	"add":     {opValue},
	"remove":  nil,
	opReplace: {opValue},
	opMove:    {opFrom},
	"copy":    {opFrom},
	opTest:    {opValue},
}

// targetPointers are the fields that select the target of a patch: an
// operation must not change them, like a merge patch can't.
var targetPointers = []string{"", "/apiVersion", "/kind", "/metadata", "/metadata/name", "/metadata/namespace"}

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

	operation := make(jsonpatch.Operation, len(m))

	for k, v := range m {
		raw, err := json.Marshal(v)
		if err != nil {
			return jsonPatchOp{}, fmt.Errorf("encoding %s: %w", k, err)
		}

		msg := json.RawMessage(raw)
		operation[k] = &msg
	}

	path, _ := m[opPath].(string)

	return jsonPatchOp{op: kind, path: path, patch: jsonpatch.Patch{operation}}, nil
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

		// move removes "from", the others change "path"; test changes nothing.
		changes := kind != opTest && (k == opPath || kind == opMove)
		if changes && slices.Contains(targetPointers, p) {
			return fmt.Errorf("op %s must not change %q: apiVersion, kind, metadata.name and metadata.namespace select the target", kind, p)
		}
	}

	return nil
}

// applyJSONPatch applies the operations to a copy of obj, one by one, and
// returns the result.
func applyJSONPatch(obj map[string]any, ops []jsonPatchOp) (map[string]any, error) {
	doc, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("encoding the resource: %w", err)
	}

	for _, op := range ops {
		err := checkStrict(doc, op)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}

		patched, err := op.patch.Apply(doc)
		if err != nil {
			if op.op == opTest {
				return nil, fmt.Errorf("%s: test failed: %s", op, testFailure(doc, op))
			}

			return nil, fmt.Errorf("%s: %w", op, err)
		}

		doc = patched
	}

	var result map[string]any

	// utiljson keeps integers as int64, like the parser.
	err = utiljson.Unmarshal(doc, &result)
	if err != nil {
		return nil, fmt.Errorf("decoding the patched resource: %w", err)
	}

	// Checked like the input: a value of a merge patch is checked when it
	// is parsed, an op value only here.
	err = checkStringFields(result)
	if err == nil {
		err = checkLabelSyntax(result)
	}

	if err != nil {
		return nil, fmt.Errorf("the patched resource: %w", err)
	}

	return result, nil
}

// checkStrict reports what RFC 6902 makes an error but the library (like
// kubectl patch) accepts: replace of a field that does not exist (it adds
// it), and negative list indexes (from the end).
func checkStrict(doc []byte, op jsonPatchOp) error {
	var obj any

	err := json.Unmarshal(doc, &obj)
	if err != nil {
		return fmt.Errorf("decoding the resource: %w", err)
	}

	pointers := []string{op.path}
	if from := op.patch[0][opFrom]; from != nil {
		var p string

		_ = json.Unmarshal(*from, &p)
		pointers = append(pointers, p)
	}

	for _, p := range pointers {
		if negativeIndex(obj, p) {
			return fmt.Errorf("%s has a negative list index: count from 0, or use - to append (add only)", p)
		}
	}

	if op.op == opReplace {
		if _, found := lookupPointer(obj, op.path); !found {
			return fmt.Errorf("%s does not exist: use op add to create it", op.path)
		}
	}

	return nil
}

// negativeIndex reports whether path has a negative index into a list of v.
func negativeIndex(v any, path string) bool {
	if path == "" {
		return false
	}

	for _, token := range splitPointer(path) {
		switch typed := v.(type) {
		case map[string]any:
			v = typed[token]
		case []any:
			if strings.HasPrefix(token, "-") && token != "-" {
				return true
			}

			i, err := strconv.Atoi(token)
			if err != nil || i >= len(typed) {
				return false
			}

			v = typed[i]
		default:
			return false
		}
	}

	return false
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

// testFailure describes the value of a failed test op.
func testFailure(doc []byte, op jsonPatchOp) string {
	var want any

	value := op.patch[0][opValue]
	if value != nil {
		_ = json.Unmarshal(*value, &want)
	}

	var obj any

	_ = json.Unmarshal(doc, &obj)

	got, found := lookupPointer(obj, op.path)
	if !found {
		return fmt.Sprintf("%s does not exist, want %s", op.path, shortJSON(want))
	}

	return fmt.Sprintf("%s is %s, want %s", op.path, shortJSON(got), shortJSON(want))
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
			i, err := strconv.Atoi(token)
			if err != nil || strings.HasPrefix(token, "-") || i >= len(typed) {
				return nil, false
			}

			v = typed[i]
		default:
			return nil, false
		}
	}

	return v, true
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
