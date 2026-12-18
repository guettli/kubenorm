package normalize

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	yamlv2 "go.yaml.in/yaml/v2"
)

// marshalYAML is sigs.k8s.io/yaml.Marshal (the kubectl printer) with a
// deterministic key order.
//
// sigs.k8s.io/yaml converts JSON to YAML with yaml.v2, which sorts map keys
// with a "natural" order that is not transitive for keys like "0A00", "56"
// and "000170x711". sort.Sort then depends on Go's random map order and the
// output changes from run to run. Here the keys are sorted stably with the
// same comparison, starting from the byte order of encoding/json. Where
// yaml.v2 is deterministic, the result is identical.
//
// JSON objects and arrays without a line break, like
// kubectl.kubernetes.io/last-applied-configuration, are written on one line
// in single quotes. yaml.v2 would fold them at spaces after about 80
// columns, so one small change would reflow every following line.
func marshalYAML(obj any) ([]byte, error) {
	data, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("marshaling JSON: %w", err)
	}

	var doc yamlv2.MapSlice

	err = yamlv2.Unmarshal(data, &doc)
	if err != nil {
		return nil, fmt.Errorf("converting JSON to YAML: %w", err)
	}

	sortMapSlices(doc)

	lines := oneLineStrings{}

	err = lines.replace(doc)
	if err != nil {
		return nil, err
	}

	out, err := yamlv2.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("marshaling YAML: %w", err)
	}

	return lines.restore(out), nil
}

// oneLineStrings replaces the values that must stay on one line with
// placeholders, which yaml.v2 writes as plain scalars, and puts the values
// back as single-quoted scalars after marshaling.
type oneLineStrings struct {
	prefix string
	quoted [][]byte
}

func (o *oneLineStrings) replace(v any) error {
	switch typed := v.(type) {
	case yamlv2.MapSlice:
		for i := range typed {
			value, err := o.value(typed[i].Value)
			if err != nil {
				return err
			}

			typed[i].Value = value
		}
	case []any:
		for i := range typed {
			value, err := o.value(typed[i])
			if err != nil {
				return err
			}

			typed[i] = value
		}
	}

	return nil
}

func (o *oneLineStrings) value(v any) (any, error) {
	s, ok := v.(string)
	if !ok {
		return v, o.replace(v)
	}

	quoted, ok := singleQuotedOneLine(s)
	if !ok {
		return v, nil
	}

	if o.prefix == "" {
		nonce := make([]byte, 8)

		_, err := rand.Read(nonce)
		if err != nil {
			return nil, fmt.Errorf("creating placeholder: %w", err)
		}

		o.prefix = "kubenormoneline" + hex.EncodeToString(nonce) + "x"
	}

	o.quoted = append(o.quoted, quoted)

	return o.prefix + strconv.Itoa(len(o.quoted)-1) + "x", nil
}

func (o *oneLineStrings) restore(out []byte) []byte {
	for i, quoted := range o.quoted {
		out = bytes.Replace(out, []byte(o.prefix+strconv.Itoa(i)+"x"), quoted, 1)
	}

	return out
}

// singleQuotedOneLine returns s as a single-quoted YAML scalar if s is a
// JSON object or array without a line break that yaml.v2 could fold (it
// contains a space). The scalar is used only if it reads back as s.
func singleQuotedOneLine(s string) ([]byte, bool) {
	if !strings.Contains(s, " ") || strings.ContainsAny(s, "\r\n") || !isJSONObjectOrArray(s) {
		return nil, false
	}

	quoted := []byte("'" + strings.ReplaceAll(s, "'", "''") + "'")

	var back string

	err := yamlv2.Unmarshal(quoted, &back)
	if err != nil || back != s {
		return nil, false
	}

	return quoted, true
}

func sortMapSlices(v any) {
	switch typed := v.(type) {
	case yamlv2.MapSlice:
		sort.SliceStable(typed, func(i, j int) bool {
			a, _ := typed[i].Key.(string) // JSON keys are strings
			b, _ := typed[j].Key.(string)

			return yamlKeyLess([]rune(a), []rune(b))
		})

		for _, item := range typed {
			sortMapSlices(item.Value)
		}
	case []any:
		for _, item := range typed {
			sortMapSlices(item)
		}
	}
}

// yamlKeyLess is the string comparison of yaml.v2 (keyList.Less in
// sorter.go, Apache License 2.0): runs of digits compare as numbers,
// letters sort before other characters.
//
//nolint:gocognit,cyclop // Kept like the upstream code, so it can be compared with it.
func yamlKeyLess(ar, br []rune) bool {
	for i := 0; i < len(ar) && i < len(br); i++ {
		if ar[i] == br[i] {
			continue
		}

		al := unicode.IsLetter(ar[i])
		bl := unicode.IsLetter(br[i])

		if al && bl {
			return ar[i] < br[i]
		}

		if al || bl {
			return bl
		}

		var an, bn int64

		if ar[i] == '0' || br[i] == '0' {
			for j := i - 1; j >= 0 && unicode.IsDigit(ar[j]); j-- {
				if ar[j] != '0' {
					an = 1
					bn = 1

					break
				}
			}
		}

		ai := i
		for ; ai < len(ar) && unicode.IsDigit(ar[ai]); ai++ {
			an = an*10 + int64(ar[ai]-'0')
		}

		bi := i
		for ; bi < len(br) && unicode.IsDigit(br[bi]); bi++ {
			bn = bn*10 + int64(br[bi]-'0')
		}

		if an != bn {
			return an < bn
		}

		if ai != bi {
			return ai < bi
		}

		return ar[i] < br[i]
	}

	return len(ar) < len(br)
}
