package db

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"organizer/internal/util"
)

// Row is a result row as node:sqlite gives it: the columns by name, in the order of the SELECT (kept in the JSON,
// so answers read like Node's). Values are int64 (INTEGER), float64 (REAL), string (TEXT), []byte (BLOB) or nil.
// A nil *Row is "no row" (Node's undefined): its getters give zero values and it is written as null.
// Rows are also used for objects built by the handlers ({...row, extra: 1} is row.Set("extra", 1)).
type Row struct {
	cols []string
	vals []any
}

// NewRow builds a row from alternating keys and values: NewRow("id", 1, "name", "x").
func NewRow(kv ...any) *Row {
	r := &Row{}
	for i := 0; i+1 < len(kv); i += 2 {
		r.Set(kv[i].(string), kv[i+1])
	}
	return r
}

func (r *Row) index(k string) int {
	if r == nil {
		return -1
	}
	for i, c := range r.cols {
		if c == k {
			return i
		}
	}
	return -1
}

// Has: the column is there (even if NULL).
func (r *Row) Has(k string) bool { return r.index(k) >= 0 }

// Get is row[k] (nil when missing or NULL).
func (r *Row) Get(k string) any {
	if i := r.index(k); i >= 0 {
		return r.vals[i]
	}
	return nil
}

// IsNull: missing or NULL.
func (r *Row) IsNull(k string) bool { return r.Get(k) == nil }

// Int is the column as an integer (REAL truncated, TEXT parsed, NULL 0).
func (r *Row) Int(k string) int64 {
	switch v := r.Get(k).(type) {
	case int64:
		return v
	case float64:
		if math.IsNaN(v) {
			return 0
		}
		return int64(v)
	case int:
		return int64(v)
	case bool:
		if v {
			return 1
		}
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

// IntP is the column as *int64: nil for NULL (for nullable foreign keys).
func (r *Row) IntP(k string) *int64 {
	if r.IsNull(k) {
		return nil
	}
	n := r.Int(k)
	return &n
}

// Float is the column as a number.
func (r *Row) Float(k string) float64 { return util.JSNumber(r.Get(k)) }

// Str is the column as text (NULL is ""; numbers written as JavaScript would).
func (r *Row) Str(k string) string {
	switch v := r.Get(k).(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return util.JSString(v)
	}
}

// Truthy is JavaScript truthiness of the value (0, ”, NULL are false).
func (r *Row) Truthy(k string) bool { return util.Truthy(r.Get(k)) }

// Set adds the column or replaces its value (keeping its place), like {...row, k: v}.
func (r *Row) Set(k string, v any) *Row {
	if i := r.index(k); i >= 0 {
		r.vals[i] = v
	} else {
		r.cols = append(r.cols, k)
		r.vals = append(r.vals, v)
	}
	return r
}

// Delete removes a column.
func (r *Row) Delete(k string) *Row {
	if i := r.index(k); i >= 0 {
		r.cols = append(r.cols[:i:i], r.cols[i+1:]...)
		r.vals = append(r.vals[:i:i], r.vals[i+1:]...)
	}
	return r
}

// Keys are the column names in order.
func (r *Row) Keys() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.cols...)
}

// Clone is a copy that can be changed without touching r.
func (r *Row) Clone() *Row {
	if r == nil {
		return nil
	}
	return &Row{cols: append([]string(nil), r.cols...), vals: append([]any(nil), r.vals...)}
}

// Map is the row as a plain map (order lost).
func (r *Row) Map() map[string]any {
	m := map[string]any{}
	if r != nil {
		for i, c := range r.cols {
			m[c] = r.vals[i]
		}
	}
	return m
}

func (r *Row) MarshalJSON() ([]byte, error) {
	if r == nil {
		return []byte("null"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, c := range r.cols {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(util.JSON(c))
		buf.WriteByte(':')
		buf.WriteString(util.JSON(r.vals[i]))
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// UnmarshalJSON reads an object keeping the order of its keys, nested objects too (as *Row): written again with
// util.JSON it gives the same text, as JSON.stringify(JSON.parse(s)) does.
func (r *Row) UnmarshalJSON(data []byte) error {
	v, err := ParseJSON(data)
	if err != nil {
		return err
	}
	o, ok := v.(*Row)
	if !ok {
		return fmt.Errorf("db.Row: not an object")
	}
	*r = *o
	return nil
}

// ParseJSON is JSON.parse keeping the order of the keys: objects become *Row, arrays []any, numbers float64.
func ParseJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	v, err := decodeOrdered(dec)
	if err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("unexpected data after JSON value")
	}
	return v, nil
}

func decodeOrdered(dec *json.Decoder) (any, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch d := t.(type) {
	case json.Delim:
		switch d {
		case '{':
			r := &Row{cols: []string{}, vals: []any{}}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return nil, err
				}
				v, err := decodeOrdered(dec)
				if err != nil {
					return nil, err
				}
				r.Set(k.(string), v)
			}
			_, err = dec.Token()
			return r, err
		case '[':
			a := []any{}
			for dec.More() {
				v, err := decodeOrdered(dec)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
			_, err = dec.Token()
			return a, err
		}
	}
	return t, nil
}

// Ints is rows.map(r => r[k]) for integer columns.
func Ints(rows []*Row, k string) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.Int(k)
	}
	return out
}

// Strs is rows.map(r => r[k]) for text columns.
func Strs(rows []*Row, k string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.Str(k)
	}
	return out
}
