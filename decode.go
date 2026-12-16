package excel

import (
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/validation"
)

// decoder fills an R from a row.
type decoder[R any] struct {
	decode func(row Row, into *R) validation.Errors
}

// decoderFor returns the decoder of R: a struct, a map[string]string, or
// a [Row].
func decoderFor[R any]() (decoder[R], error) {
	typ := reflect.TypeFor[R]()
	switch typ {
	case reflect.TypeFor[Row]():
		return decoder[R]{decode: func(row Row, into *R) validation.Errors {
			*any(into).(*Row) = row
			return nil
		}}, nil
	case reflect.TypeFor[map[string]string]():
		return decoder[R]{decode: func(row Row, into *R) validation.Errors {
			*any(into).(*map[string]string) = row.Values
			return nil
		}}, nil
	}

	fields, err := fieldsOf(typ)
	if err != nil || typ.Kind() != reflect.Struct {
		return decoder[R]{}, fmt.Errorf("excel: rows can be imported into a struct, map[string]string, or excel.Row, not %s", typ)
	}

	return decoder[R]{decode: func(row Row, into *R) validation.Errors {
		var failed validation.Errors
		v := reflect.ValueOf(into).Elem()
		for _, f := range fields {
			cell, ok := lookup(row, f)
			if !ok {
				continue
			}
			target := fieldByIndex(v, f.index)
			if message := set(target, cell); message != "" {
				failed.Add(f.key, fmt.Sprintf(message, strings.ReplaceAll(f.key, "_", " ")))
			}
		}
		return failed
	}}, nil
}

// lookup returns the row's cell for f, matching its heading as written or
// in snake_case.
func lookup(row Row, f field) (string, bool) {
	if cell, ok := row.Values[f.heading]; ok {
		return cell, true
	}
	if cell, ok := row.Values[f.key]; ok {
		return cell, true
	}
	for heading, cell := range row.Values {
		if normalize(heading) == f.key {
			return cell, true
		}
	}

	return "", false
}

// fieldByIndex returns the field of v at index, allocating nil embedded
// struct pointers on the way.
func fieldByIndex(v reflect.Value, index []int) reflect.Value {
	for i, n := range index {
		if i > 0 && v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		v = v.Field(n)
	}

	return v
}

var timeLayouts = []string{
	time.RFC3339Nano,
	time.DateTime,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04",
	time.DateOnly,
	"2006/01/02",
	"02-01-2006",
	"02/01/2006",
}

// set parses cell into v and returns an empty string, or a message format
// with one %s for the column's name.
func set(v reflect.Value, cell string) string {
	if v.Kind() == reflect.Pointer {
		if cell == "" {
			v.SetZero()
			return ""
		}
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		return set(v.Elem(), cell)
	}

	if v.Type() == reflect.TypeFor[time.Time]() {
		if cell == "" {
			v.SetZero()
			return ""
		}
		t, ok := parseTime(cell)
		if !ok {
			return "The %s column must be a date."
		}
		v.Set(reflect.ValueOf(t))
		return ""
	}
	if u, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok && v.Kind() != reflect.String {
		if cell == "" {
			v.SetZero()
			return ""
		}
		if err := u.UnmarshalText([]byte(cell)); err != nil {
			return "The %s column isn't valid."
		}
		return ""
	}

	switch v.Kind() {
	case reflect.String:
		v.SetString(cell)
	case reflect.Bool:
		switch strings.ToLower(cell) {
		case "", "0", "false", "no", "n", "off":
			v.SetBool(false)
		case "1", "true", "yes", "y", "on":
			v.SetBool(true)
		default:
			return "The %s column must be true or false."
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if cell == "" {
			v.SetInt(0)
			return ""
		}
		n, err := strconv.ParseInt(cell, 10, v.Type().Bits())
		if err != nil {
			// Spreadsheets often store whole numbers as 3.0.
			f, ferr := strconv.ParseFloat(cell, 64)
			if ferr != nil || f != float64(int64(f)) || v.OverflowInt(int64(f)) {
				return "The %s column must be a whole number."
			}
			n = int64(f)
		}
		v.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if cell == "" {
			v.SetUint(0)
			return ""
		}
		n, err := strconv.ParseUint(cell, 10, v.Type().Bits())
		if err != nil {
			return "The %s column must be a whole number of at least 0."
		}
		v.SetUint(n)
	case reflect.Float32, reflect.Float64:
		if cell == "" {
			v.SetFloat(0)
			return ""
		}
		if strings.Contains(cell, ".") {
			cell = strings.ReplaceAll(cell, ",", "") // 1,234.50 as Excel formats it
		}
		f, err := strconv.ParseFloat(cell, v.Type().Bits())
		if err != nil {
			return "The %s column must be a number."
		}
		v.SetFloat(f)
	default:
		return "The %s column can't be read into this field."
	}

	return ""
}

// parseTime reads a date in one of the common layouts, or as an Excel
// serial number.
func parseTime(cell string) (time.Time, bool) {
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, cell); err == nil {
			return t, true
		}
	}
	if s, err := strconv.ParseFloat(cell, 64); err == nil && s > 0 && s < 2958466 {
		return fromSerial(s), true
	}

	return time.Time{}, false
}
