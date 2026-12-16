package excel

import (
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"
)

// field is an exported struct field that maps to a spreadsheet column.
type field struct {
	index   []int
	heading string // as the tag or field name declares it
	key     string // heading as normalized for matching
}

// fieldsOf returns typ's columns: its exported fields (including those of
// embedded structs) in declaration order, named by their excel tag, json tag,
// or name. typ may be a pointer to a struct.
func fieldsOf(typ reflect.Type) ([]field, error) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct || typ == reflect.TypeFor[time.Time]() {
		return nil, fmt.Errorf("%s isn't a struct", typ)
	}

	var fields []field
	for _, f := range reflect.VisibleFields(typ) {
		if !f.IsExported() {
			continue
		}
		if f.Anonymous && indirect(f.Type).Kind() == reflect.Struct && f.Tag.Get("excel") == "" {
			continue // its own fields are listed after it
		}
		if _, isRelation := f.Tag.Lookup("model"); isRelation {
			continue
		}
		heading, ok := headingOf(f)
		if !ok {
			continue
		}
		fields = append(fields, field{index: f.Index, heading: heading, key: normalize(heading)})
	}

	return fields, nil
}

// headingOf returns the heading of f from its excel tag, its json tag, or its
// name, and false when a tag leaves f out.
func headingOf(f reflect.StructField) (string, bool) {
	if tag, ok := f.Tag.Lookup("excel"); ok {
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			return "", false
		}
		if name != "" {
			return name, true
		}
	}
	if tag, ok := f.Tag.Lookup("json"); ok {
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			return "", false
		}
		if name != "" {
			return name, true
		}
	}

	return f.Name, true
}

func indirect(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

// normalize turns a heading into a snake_case key: "Order Number",
// "order-number", and "OrderNumber" all become "order_number".
func normalize(heading string) string {
	var b strings.Builder
	runes := []rune(strings.TrimSpace(strings.TrimPrefix(heading, "\uFEFF")))
	pendingSep := false
	for i, r := range runes {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			upper := unicode.IsUpper(r)
			if upper && i > 0 && b.Len() > 0 && !pendingSep {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					pendingSep = true
				}
			}
			if pendingSep && b.Len() > 0 {
				b.WriteByte('_')
			}
			pendingSep = false
			b.WriteRune(unicode.ToLower(r))
		default:
			pendingSep = true
		}
	}

	return b.String()
}

// columnLetter returns the spreadsheet letter of the zero-based column i:
// A, B, ..., Z, AA, AB, and so on.
func columnLetter(i int) string {
	var letters []byte
	for i++; i > 0; i = (i - 1) / 26 {
		letters = append([]byte{byte('A' + (i-1)%26)}, letters...)
	}

	return string(letters)
}

// columnIndex returns the zero-based index of a column letter such as "C",
// or -1 when letter isn't one.
func columnIndex(letter string) int {
	letter = strings.ToUpper(strings.TrimSpace(letter))
	if letter == "" || len(letter) > 3 {
		return -1
	}
	n := 0
	for _, r := range letter {
		if r < 'A' || r > 'Z' {
			return -1
		}
		n = n*26 + int(r-'A'+1)
	}

	return n - 1
}
