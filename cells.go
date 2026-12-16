package excel

import (
	"encoding"
	"fmt"
	"reflect"
	"strconv"
	"time"
)

// excelEpoch is day zero of Excel's 1900 date system, as counted from
// 1900-03-01 onwards (Excel's 1900 leap-year bug makes earlier dates off by
// one, so the package doesn't write dates before then exactly).
var excelEpoch = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

// serial returns t's wall-clock date and time as an Excel serial number.
func serial(t time.Time) float64 {
	wall := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)

	return float64(wall.Sub(excelEpoch)) / float64(24*time.Hour)
}

// fromSerial returns the time that the Excel serial number s stands for.
func fromSerial(s float64) time.Time {
	return excelEpoch.Add(time.Duration(s * float64(24*time.Hour))).Round(time.Millisecond)
}

// dateTimer is a calendar date, such as go.laravel.com/date.Date.
type dateTimer interface {
	In(loc *time.Location) time.Time
}

// floater is an exact number, such as go.laravel.com/numeric.Decimal.
type floater interface {
	Float64() float64
}

// xlsxValue returns v as one of nil, string, bool, int64, uint64, or
// float64 for an XLSX cell, and whether v was a time (returned as an Excel
// serial number, which needs a date format).
func xlsxValue(v any) (any, bool) {
	switch v := v.(type) {
	case nil:
		return nil, false
	case string:
		return v, false
	case []byte:
		return string(v), false
	case bool:
		return v, false
	case int:
		return int64(v), false
	case int8:
		return int64(v), false
	case int16:
		return int64(v), false
	case int32:
		return int64(v), false
	case int64:
		return v, false
	case uint:
		return uint64(v), false
	case uint8:
		return uint64(v), false
	case uint16:
		return uint64(v), false
	case uint32:
		return uint64(v), false
	case uint64:
		return v, false
	case float32:
		return float64(v), false
	case float64:
		return v, false
	case time.Time:
		if v.IsZero() {
			return nil, false
		}
		return serial(v), true
	case time.Duration:
		return v.String(), false
	case dateTimer:
		t := v.In(time.UTC)
		if t.IsZero() {
			return nil, false
		}
		return serial(t), true
	case floater:
		return v.Float64(), false
	}

	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, false
		}
		return xlsxValue(rv.Elem().Interface())
	}
	if s, ok := text(v); ok {
		return s, false
	}
	switch rv.Kind() {
	case reflect.String:
		return rv.String(), false
	case reflect.Bool:
		return rv.Bool(), false
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), false
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint(), false
	case reflect.Float32, reflect.Float64:
		return rv.Float(), false
	}

	return fmt.Sprint(v), false
}

// csvValue returns v as a CSV field. Times are written as
// 2006-01-02 15:04:05 in their own location.
func csvValue(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	case time.Time:
		if v.IsZero() {
			return ""
		}
		return v.Format(time.DateTime)
	case time.Duration:
		return v.String()
	}

	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ""
		}
		return csvValue(rv.Elem().Interface())
	}
	if s, ok := text(v); ok {
		return s
	}
	switch rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return strconv.FormatBool(rv.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(rv.Float(), 'f', -1, 64)
	}

	return fmt.Sprint(v)
}

// text returns v's text form when it has one of its own, such as a decimal,
// a date, or a UUID.
func text(v any) (string, bool) {
	switch v := v.(type) {
	case encoding.TextMarshaler:
		b, err := v.MarshalText()
		if err == nil {
			return string(b), true
		}
	case fmt.Stringer:
		return v.String(), true
	}

	return "", false
}
