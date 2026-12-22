package pups

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
)

// JSON helpers. Values from documents (feeds, host-meta.json, the inbox) are decoded into `any`: objects become
// map[string]any, arrays []any, and numbers json.Number, so that large integers survive. Encoding never escapes
// slashes, non-ASCII characters or HTML characters, like pups-php's JSON_FLAGS.

// jsonDecode parses JSON into `any`, with numbers as json.Number. ok is false for invalid JSON or trailing data.
func jsonDecode(data []byte) (v any, ok bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil, false
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return nil, false
	}
	return v, true
}

// jsonDecodeString is jsonDecode() for a string.
func jsonDecodeString(s string) (any, bool) {
	return jsonDecode([]byte(s))
}

// jsonUnmarshal parses JSON into a typed value. False on errors.
func jsonUnmarshal(data []byte, v any) bool {
	return json.Unmarshal(data, v) == nil
}

func encode(v any, indent bool) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if indent {
		e.SetIndent("", "    ")
	}
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// jsonEncode is json_encode($v, JSON_FLAGS).
func jsonEncode(v any) string {
	return string(encode(v, false))
}

// jsonPretty is json_encode($v, JSON_FLAGS | JSON_PRETTY_PRINT).
func jsonPretty(v any) string {
	return string(encode(v, true))
}

// jsonScriptEncode is JSON for a <script> element: <, > and & escaped (JSON_HEX_TAG | JSON_HEX_AMP).
func jsonScriptEncode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// obj is a JSON object of a document.
type obj = map[string]any

// asObj returns v as an object, or nil.
func asObj(v any) obj {
	o, _ := v.(map[string]any)
	return o
}

// asList returns v as an array, or nil.
func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// asString returns v as a string, and whether it is one.
func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// str returns v as a string, or "".
func str(v any) string {
	s, _ := v.(string)
	return s
}

// asInt returns a JSON integer (json.Number, a Go int type or a float without fraction), and whether v is one.
func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := strconv.ParseInt(string(n), 10, 64)
		return i, err == nil
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), n == float64(int64(n))
	}
	return 0, false
}

// isList is PHP's array_is_list() for a decoded value: a JSON array.
func isList(v any) bool {
	_, ok := v.([]any)
	return ok
}

// Map is a JSON object with values of type V. It also reads `[]`, which pups-php writes for an empty object.
type Map[V any] map[string]V

func (m *Map[V]) UnmarshalJSON(b []byte) error {
	if string(bytes.TrimSpace(b)) == "[]" {
		*m = Map[V]{}
		return nil
	}
	var raw map[string]V
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*m = raw
	return nil
}

func (m Map[V]) MarshalJSON() ([]byte, error) {
	if m == nil {
		return []byte("{}"), nil
	}
	return encodeMap(map[string]V(m))
}

func encodeMap[V any](m map[string]V) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(m); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
