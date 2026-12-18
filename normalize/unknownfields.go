package normalize

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrUnknownField is returned by Process and Normalize with
// StrictUnknownFields for a field that the type of the resource does not
// have: the api-server drops it, so it has no effect.
var ErrUnknownField = errors.New("unknown fields, the api-server drops them")

// unknownFieldMessages returns a message per unknown field that is gone
// from obj: not kept by keepFields, not removed by a removeFields rule
// anyway (a known typo of a chart one cannot change), and not empty (null,
// {} or [] has no effect; a Go client writes creationTimestamp: null into
// the pod template of a custom resource), and not empty after the
// removeFields rules ({a: null} becomes {}, which the next run would
// drop). Without StrictUnknownFields, these fields are put back: the api-server may be newer than kubenorm or
// the CRD and know them, and removing them would hide a real difference.
func (o *Options) unknownFieldMessages(obj map[string]any, unknown unknownFields) []string {
	if len(unknown) == 0 {
		return nil
	}

	removedByRules := o.removedByRules(obj, unknown)

	var msgs []string

	for i, u := range unknown {
		if removedByRules[i] || isEmpty(u.value) || hasPath(obj, u.path) {
			continue
		}

		msgs = append(msgs, "unknown field "+formatPath(u.path))

		if !o.StrictUnknownFields {
			restorePath(obj, u.path, u.value)
		}
	}

	return msgs
}

// removedByRules reports, per unknown field, whether the removeFields
// rules remove it or leave it empty: the rules are applied to a copy of obj
// with the unknown fields put back.
func (o *Options) removedByRules(obj map[string]any, unknown unknownFields) []bool {
	removed := make([]bool, len(unknown))

	fields := o.removeFieldsOf(obj)
	if len(fields) == 0 {
		return removed
	}

	withUnknown, _ := deepCopy(obj).(map[string]any)
	for _, u := range unknown {
		restorePath(withUnknown, u.path, deepCopy(u.value))
	}

	for _, f := range fields {
		deleteField(withUnknown, f.field)
	}

	for i, u := range unknown {
		value, ok := valueAt(withUnknown, u.path)
		removed[i] = !ok || isEmpty(value)
	}

	return removed
}

// hasPath reports whether obj has a value at path (map keys and list
// indexes).
func hasPath(obj any, path []any) bool {
	_, ok := valueAt(obj, path)

	return ok
}

// valueAt returns the value at path in obj.
func valueAt(obj any, path []any) (any, bool) {
	current := obj

	for _, elem := range path {
		switch key := elem.(type) {
		case string:
			m, ok := current.(map[string]any)
			if !ok {
				return nil, false
			}

			current, ok = m[key]
			if !ok {
				return nil, false
			}
		case int:
			l, ok := current.([]any)
			if !ok || key >= len(l) {
				return nil, false
			}

			current = l[key]
		}
	}

	return current, true
}

// formatPath formats path like spec.containers[0].name; a key with a dot
// is quoted: metadata["a.b"].
func formatPath(path []any) string {
	var b strings.Builder

	for _, elem := range path {
		switch key := elem.(type) {
		case int:
			b.WriteString("[" + strconv.Itoa(key) + "]")
		case string:
			if strings.ContainsAny(key, ".[]\"") {
				b.WriteString("[" + strconv.Quote(key) + "]")

				continue
			}

			if b.Len() > 0 {
				b.WriteString(".")
			}

			b.WriteString(key)
		}
	}

	return b.String()
}

// reportUnknownFields is an ErrUnknownField error with StrictUnknownFields,
// else it warns: msgs are already prefixed with the resource.
func (o *Options) reportUnknownFields(msgs []string) error {
	if len(msgs) == 0 {
		return nil
	}

	if o.StrictUnknownFields {
		return fmt.Errorf("%w:\n  %s", ErrUnknownField, strings.Join(msgs, "\n  "))
	}

	for _, msg := range msgs {
		o.warnf("%s, kept: the api-server drops it, unless it is newer than kubenorm or the CRD", msg)
	}

	return nil
}
