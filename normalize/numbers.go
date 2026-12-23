package normalize

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"
)

// numberError is a plain integer of a document that changes in decoding.
type numberError struct {
	line            int // in the document, 1-based
	number, decoded string
}

func (e *numberError) Error() string {
	return fmt.Sprintf("line %d: the integer %s would change to %s, it does not fit in an int64: quote it to keep it as a string",
		e.line, e.number, e.decoded)
}

// checkNumbers fails with a *numberError if a plain (unquoted) integer of
// the YAML document doc changes in decoding. Like kubectl, kubenorm decodes
// an integer as int64, and one that does not fit as float64: for example
// 123456789012345678901234567890 would become 1.2345678901234568e+29.
// Decimals and exponents are float64 by nature, also for kubectl and the
// api-server, so they are not checked: 0.10000000000000001 is 0.1.
func checkNumbers(doc []byte) error {
	if !mayHaveBigInteger(doc) {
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
		decoded, changed := changedInteger(n.Value)
		if changed {
			return &numberError{line: n.Line, number: n.Value, decoded: decoded}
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

// changedInteger decodes the plain scalar value like ParseYAML does. If it
// is an integer (decimal, 0x, 0o, 0b or a leading 0 for octal, with
// optional _) beyond int64, which changes in decoding, it returns the
// decoded number and true.
func changedInteger(value string) (string, bool) {
	if !mayHaveBigInteger([]byte(value)) {
		return "", false
	}

	// Base 0 knows 0x, 0o, 0b, a leading 0 for octal (YAML 1.1) and _.
	want, ok := new(big.Int).SetString(value, 0)
	if !ok {
		return "", false // not an integer
	}

	// The YAML 1.1 rules of the decoder decide what is a number.
	jsonValue, err := yaml.YAMLToJSON([]byte(value))
	if err != nil {
		return "", false
	}

	number := json.Number(bytes.TrimSpace(jsonValue))

	f, err := number.Float64()
	if err != nil {
		return "", false // a string, not a number
	}

	if want.IsInt64() {
		return "", false
	}

	// Beyond int64, the decoder makes it a float64, which is written in
	// another form (9223372036854775808 as 9223372036854776000), even if
	// the value happens to be the same. Show it as the encoder writes it.
	written, err := marshalYAML(map[string]any{"x": f})
	if err != nil {
		return number.String(), true
	}

	return strings.TrimSpace(strings.TrimPrefix(string(written), "x:")), true
}

// mayHaveBigInteger is a fast check whether data may contain an integer
// that does not fit in an int64: 16 or more digits in a row (underscores
// between them do not count), or 0x followed by 16 or more hex digits.
func mayHaveBigInteger(data []byte) bool {
	digits := 0

	for i, c := range data {
		switch {
		case c >= '0' && c <= '9':
			digits++
			if digits >= 16 {
				return true
			}
		case c == '_':
		case (c == 'x' || c == 'X') && digits == 1 && data[i-1] == '0' && longHex(data[i+1:]):
			return true
		default:
			digits = 0
		}
	}

	return false
}

// longHex reports whether data starts with 16 or more hex digits, not
// counting underscores.
func longHex(data []byte) bool {
	n := 0

	for _, c := range data {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			n++
		case c == '_':
		default:
			return n >= 16
		}
	}

	return n >= 16
}

// docStartLine returns the line in data (1-based) where the n-th document
// (1-based, counted like splitDocuments) starts. It is only used for an
// error message, so it reads data again instead of slowing down the
// common case.
func docStartLine(data []byte, n int) int {
	// The reader returns lines with "\n"; line numbers stay the same.
	normalized := bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	reader := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(normalized)))
	cursor := 0

	for i := 1; i <= n; i++ {
		doc, err := reader.Read()
		if err != nil {
			return 1
		}

		pos := bytes.Index(normalized[cursor:], bytes.TrimSuffix(doc, []byte("\n")))
		if pos < 0 {
			return 1
		}

		if i == n {
			return bytes.Count(normalized[:cursor+pos], []byte("\n")) + 1
		}

		cursor += pos + len(bytes.TrimSuffix(doc, []byte("\n")))
	}

	return 1
}
