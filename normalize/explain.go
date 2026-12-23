package normalize

import (
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
)

// Change is one modification made while normalizing a resource.
type Change struct {
	// Path is the field, e.g. spec.template.spec.containers[0].image.
	Path string
	// Old and New are nil if the field was added or removed. Old is
	// "(hidden)" for values removed by --redact-secrets.
	Old, New any
	// Reason names the rule or option that made the change.
	Reason string
}

// Explanation tells what normalization does with one resource.
type Explanation struct {
	Source string
	// Path is the output path, see RelPath.
	Path string
	// Dropped is the reason why the resource is not part of the output, or
	// "" if it is kept.
	Dropped string
	// Rejected is the reason why Process fails for the resource
	// (RejectKinds, HelmHooksFail), or "". Explain does not fail for it.
	Rejected string
	Changes  []Change
}

// Explain processes the resources like Process and reports, per resource,
// every change and the rule that made it. Unlike Process it does not fail
// for rejected kinds and Helm hooks, see Explanation.Rejected.
func (o *Options) Explain(resources []Resource) ([]Explanation, error) {
	_, _, explanations, err := o.process(resources, true)

	return explanations, err
}

// tracer records changes made by steps. A nil tracer only runs the steps.
type tracer struct {
	changes []Change
}

func (t *tracer) step(obj map[string]any, reason string, fn func()) {
	if t == nil {
		fn()
		return
	}

	before := deepCopy(obj)

	fn()

	var changes []Change

	diffValues(before, obj, "", reason, &changes)
	t.changes = append(t.changes, changes...)
}

// hiddenValue replaces old values that Explain must not print.
const hiddenValue = "(hidden)"

// stepRedacted is step for changes that hide data: the old values are not
// recorded, so Explain does not print what was hidden.
func (t *tracer) stepRedacted(obj map[string]any, reason string, fn func()) {
	if t == nil {
		fn()
		return
	}

	start := len(t.changes)
	t.step(obj, reason, fn)

	for i := start; i < len(t.changes); i++ {
		if t.changes[i].Old != nil {
			t.changes[i].Old = hiddenValue
		}
	}
}

// deepCopy copies the maps and lists of a decoded YAML or JSON value.
func deepCopy(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return deepCopyMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, val := range typed {
			out[i] = deepCopy(val)
		}

		return out
	default:
		return v
	}
}

func diffValues(before, after any, path, reason string, out *[]Change) {
	beforeMap, okBefore := before.(map[string]any)
	afterMap, okAfter := after.(map[string]any)

	if okBefore && okAfter {
		keys := make([]string, 0, len(beforeMap)+len(afterMap))
		for k := range beforeMap {
			keys = append(keys, k)
		}

		for k := range afterMap {
			if _, ok := beforeMap[k]; !ok {
				keys = append(keys, k)
			}
		}

		sort.Strings(keys)

		for _, k := range keys {
			b, inBefore := beforeMap[k]
			a, inAfter := afterMap[k]
			childPath := joinPath(path, k)

			switch {
			case !inAfter:
				*out = append(*out, Change{Path: childPath, Old: b, Reason: reason})
			case !inBefore:
				*out = append(*out, Change{Path: childPath, New: a, Reason: reason})
			default:
				diffValues(b, a, childPath, reason, out)
			}
		}

		return
	}

	beforeList, okBefore := before.([]any)
	afterList, okAfter := after.([]any)

	if okBefore && okAfter {
		diffLists(beforeList, afterList, path, reason, out)

		return
	}

	if !reflect.DeepEqual(before, after) {
		*out = append(*out, Change{Path: path, Old: before, New: after, Reason: reason})
	}
}

// diffLists compares two lists item by item. Lists of maps with unique
// names (containers, env, ports, ...) are paired by name, so adding or
// removing one item shows as one change. Other lists of the same length
// are compared by position; else the list is one change.
func diffLists(before, after []any, path, reason string, out *[]Change) {
	beforeNames, okBefore := itemNames(before)
	afterNames, okAfter := itemNames(after)

	if okBefore && okAfter {
		// Pairing by name hides a new order: report it once.
		oldOrder, newOrder := sharedOrder(before, afterNames), sharedOrder(after, beforeNames)
		if !slices.Equal(oldOrder, newOrder) {
			*out = append(*out, Change{Path: path + " (order)", Old: oldOrder, New: newOrder, Reason: reason})
		}

		for i, item := range before {
			if _, kept := afterNames[nameOf(item)]; !kept {
				*out = append(*out, Change{Path: fmt.Sprintf("%s[%d]", path, i), Old: item, Reason: reason})
			}
		}

		for i, item := range after {
			itemPath := fmt.Sprintf("%s[%d]", path, i)

			j, existed := beforeNames[nameOf(item)]
			if !existed {
				*out = append(*out, Change{Path: itemPath, New: item, Reason: reason})

				continue
			}

			diffValues(before[j], item, itemPath, reason, out)
		}

		return
	}

	if len(before) == len(after) {
		for i := range before {
			diffValues(before[i], after[i], fmt.Sprintf("%s[%d]", path, i), reason, out)
		}

		return
	}

	*out = append(*out, Change{Path: path, Old: before, New: after, Reason: reason})
}

// sharedOrder returns the names of the items of list that are also in
// other, in the order of list.
func sharedOrder(list []any, other map[string]int) []any {
	var names []any

	for _, item := range list {
		if _, ok := other[nameOf(item)]; ok {
			names = append(names, nameOf(item))
		}
	}

	return names
}

// itemNames maps the name of every item to its index, if every item is a
// map with a unique string "name".
func itemNames(list []any) (map[string]int, bool) {
	names := make(map[string]int, len(list))

	for i, item := range list {
		name := nameOf(item)
		if name == "" {
			return nil, false
		}

		if _, dup := names[name]; dup {
			return nil, false
		}

		names[name] = i
	}

	return names, true
}

func nameOf(item any) string {
	m, ok := item.(map[string]any)
	if !ok {
		return ""
	}

	name, _ := m["name"].(string)

	return name
}

func joinPath(path, key string) string {
	if strings.ContainsAny(key, "./[] ") {
		key = fmt.Sprintf("[%q]", key)
		return path + key
	}

	if path == "" {
		return key
	}

	return path + "." + key
}

// deepCopyMap is deepCopy for a map. A nil map gives an empty one.
func deepCopyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, val := range m {
		out[k] = deepCopy(val)
	}

	return out
}
