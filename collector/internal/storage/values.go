package storage

import (
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

var errProtocol = errors.New("invalid Turso response")

// Hrana encodes signed integers as decimal strings; decoding as JSON numbers
// would round byte counters above 2^53. BLOBs use unpadded standard base64.
type value struct {
	Type   string  `json:"type"`
	Value  any     `json:"value,omitempty"`
	Base64 *string `json:"base64,omitempty"`
}

func encode(v driver.Value) (value, error) {
	switch x := v.(type) {
	case nil:
		return value{Type: "null"}, nil
	case int64:
		return value{Type: "integer", Value: strconv.FormatInt(x, 10)}, nil
	case bool:
		if x {
			return encode(int64(1))
		}
		return encode(int64(0))
	case string:
		if utf8.ValidString(x) {
			return value{Type: "text", Value: x}, nil
		}
	case float64:
		return value{Type: "float", Value: x}, nil
	case []byte:
		b := base64.RawStdEncoding.EncodeToString(x)
		return value{Type: "blob", Base64: &b}, nil
	}
	return value{}, errors.New("unsupported Turso parameter")
}
func (v value) decode() (driver.Value, error) {
	switch v.Type {
	case "null":
		return nil, nil
	case "text":
		if s, ok := v.Value.(string); ok {
			return s, nil
		}
	case "integer":
		if s, ok := v.Value.(string); ok {
			if i, err := strconv.ParseInt(s, 10, 64); err == nil {
				return i, nil
			}
		}
	case "float":
		if f, ok := v.Value.(float64); ok {
			return f, nil
		}
	case "blob":
		if v.Base64 != nil {
			if b, err := base64.RawStdEncoding.DecodeString(*v.Base64); err == nil {
				return b, nil
			}
		}
	}
	return nil, errProtocol
}

type result struct {
	Cols     []struct{ Name string } `json:"cols"`
	Rows     [][]value               `json:"rows"`
	Affected int64                   `json:"affected_row_count"`
}

func (r *result) Columns() []string {
	names := make([]string, len(r.Cols))
	for i, c := range r.Cols {
		names[i] = c.Name
	}
	return names
}
func (r *result) Close() error { r.Rows = nil; return nil }
func (r *result) Next(dst []driver.Value) error {
	if len(r.Rows) == 0 {
		return io.EOF
	}
	row := r.Rows[0]
	r.Rows = r.Rows[1:]
	if len(row) != len(dst) {
		return errProtocol
	}
	for i, v := range row {
		x, err := v.decode()
		if err != nil {
			return err
		}
		dst[i] = x
	}
	return nil
}
