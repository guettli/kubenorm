package normalize

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

// checkNumbers fails if a plain (unquoted) number of the YAML document doc
// can't be represented exactly. Like kubectl, kubenorm decodes an integer
// as int64 and every other number as float64: an integer beyond int64 or a
// decimal with more than about 16 digits would silently change, for
// example 123456789012345678901234567890 to 1.2345678901234568e+29.
func checkNumbers(doc []byte) error {
	if !mayLosePrecision(doc) {
		return nil
	}

	var root yamlv3.Node

	err := yamlv3.Unmarshal(doc, &root)
	if err != nil {
		// The document was decoded before; if this parser disagrees, the
		// check is skipped.
		return nil //nolint:nilerr // see above
	}

	return checkNodeNumbers(&root)
}

func checkNodeNumbers(n *yamlv3.Node) error {
	if n.Kind == yamlv3.ScalarNode && n.Style == 0 {
		decoded, changed := changedNumber(n.Value)
		if changed {
			return fmt.Errorf("line %d: the number %s would change to %s, a float64 can't hold it exactly: quote it to keep it as a string", n.Line, n.Value, decoded)
		}
	}

	for _, c := range n.Content {
		err := checkNodeNumbers(c)
		if err != nil {
			return err
		}
	}

	return nil
}

// changedNumber decodes the plain scalar value like ParseYAML does. If it
// is a number that changes in decoding, it returns the decoded number and
// true.
func changedNumber(value string) (string, bool) {
	if !mayLosePrecision([]byte(value)) {
		return "", false
	}

	// The YAML 1.1 rules of the decoder decide what is a number.
	jsonValue, err := yaml.YAMLToJSON([]byte(value))
	if err != nil {
		return "", false
	}

	number := json.Number(bytes.TrimSpace(jsonValue))

	decoded, ok := decodedNumber(number)
	if !ok {
		return "", false
	}

	want, ok := exactValue(value)
	if !ok {
		return "", false
	}

	got, _ := new(big.Rat).SetString(decoded)

	return decoded, got.Cmp(want) != 0
}

// decodedNumber returns number the way kubenorm writes it after decoding
// it as int64 or else as float64, and false if it is not a number.
func decodedNumber(number json.Number) (string, bool) {
	i, err := number.Int64()
	if err == nil {
		return strconv.FormatInt(i, 10), true
	}

	f, err := number.Float64()
	if err == nil {
		return strconv.FormatFloat(f, 'g', -1, 64), true
	}

	return "", false
}

// exactValue returns the value of the YAML number literal value.
func exactValue(value string) (*big.Rat, bool) {
	// Base 0 knows 0x, 0o, 0b, a leading 0 for octal (YAML 1.1) and _.
	if i, ok := new(big.Int).SetString(value, 0); ok {
		return new(big.Rat).SetInt(i), true
	}

	return new(big.Rat).SetString(strings.ReplaceAll(value, "_", ""))
}

// mayLosePrecision is a fast check whether data contains a number that
// may not survive float64: 16 or more digits in a row (dots and
// underscores between them do not count), or an exponent of 3 or more
// digits.
func mayLosePrecision(data []byte) bool {
	digits := 0

	for i, c := range data {
		switch {
		case c >= '0' && c <= '9':
			digits++
			if digits >= 16 {
				return true
			}
		case c == '.' || c == '_':
		case (c == 'e' || c == 'E') && digits > 0 && longExponent(data[i+1:]):
			return true
		default:
			digits = 0
		}
	}

	return false
}

// longExponent reports whether data starts with an exponent of 3 or more
// digits, with an optional sign.
func longExponent(data []byte) bool {
	if len(data) > 0 && (data[0] == '+' || data[0] == '-') {
		data = data[1:]
	}

	return len(data) >= 3 && isDigit(data[0]) && isDigit(data[1]) && isDigit(data[2])
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}
