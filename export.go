package excel

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"reflect"

	"go.laravel.com/model"
)

// Export is anything the package can write as a spreadsheet: one or more
// sheets. A [*Table] is an Export of one sheet, and [Sheets] combines several
// into one workbook.
type Export interface {
	// Sheets returns the export's sheets in the order they appear.
	Sheets() []Sheet
}

// Sheet is one sheet of an export. [*Table] implements it for queries,
// slices, and iterators; implement it yourself for any other source.
type Sheet interface {
	// Layout returns the sheet's title, headings, and column options.
	Layout() Layout
	// Rows yields the sheet's rows, one cell value per column. chunkSize is
	// how many records to read from a database at a time. Yield an error to
	// stop the export.
	Rows(ctx context.Context, chunkSize int) iter.Seq2[[]any, error]
}

// Layout describes a sheet apart from its rows.
type Layout struct {
	// Title names the sheet's tab in an XLSX workbook. Sheets without a
	// title are named Sheet1, Sheet2, and so on. CSV files ignore it.
	Title string
	// Headings are written as the first row, in bold in an XLSX workbook.
	// Leave it empty for a sheet without a heading row.
	Headings []string
	// Columns holds formats and widths by column letter, such as "C".
	// CSV files ignore it.
	Columns map[string]Column
}

// Column holds an XLSX column's options.
type Column struct {
	// Format is an Excel number format code, such as [FormatNumber2] or
	// "#,##0.00 [$€-1]", for the column's cells.
	Format string
	// Width is the column's width in characters. Zero keeps Excel's default.
	Width float64
}

// Common Excel number format codes for [Column.Format].
const (
	FormatGeneral     = "General"
	FormatText        = "@"
	FormatNumber      = "0"
	FormatNumber2     = "0.00"
	FormatThousands   = "#,##0"
	FormatThousands2  = "#,##0.00"
	FormatPercent     = "0%"
	FormatPercent2    = "0.00%"
	FormatDate        = "yyyy-mm-dd"
	FormatDateTime    = "yyyy-mm-dd hh:mm:ss"
	FormatTime        = "hh:mm:ss"
	FormatCurrencyUSD = `"$"#,##0.00`
	FormatCurrencyEUR = `#,##0.00 [$€-1]`
	FormatCurrencyINR = `[$₹-4009] #,##0.00`
)

// Sheets combines sheets into one export, which an XLSX workbook writes as
// one tab per sheet:
//
//	excel.Download(r, excel.Sheets(orders, refunds), "sales.xlsx")
//
// A CSV file holds a single sheet, so writing a CSV of more than one sheet
// returns an error.
func Sheets(sheets ...Sheet) Export {
	return workbook(sheets)
}

type workbook []Sheet

func (w workbook) Sheets() []Sheet {
	return w
}

// Table is a sheet whose rows come from a query, a slice, or an iterator of
// T. Build one with [FromQuery], [FromSlice], or [FromSeq], then set its
// fields or chain its With methods.
//
// Without a Map function, a Table of structs writes each exported field in
// declaration order, under headings taken from the field's excel tag, its
// json tag, or its name, in that order. Tag a field excel:"-" to leave it out.
// A Table of []any or []string writes each slice as a row.
type Table[T any] struct {
	// Title names the sheet's tab in an XLSX workbook.
	Title string
	// Headings are the heading row. When Headings is nil and Map is nil, a
	// Table of structs takes its headings from the struct's fields. Set it to
	// an empty, non-nil slice for no heading row.
	Headings []string
	// Map turns each record into the row's cell values.
	Map func(item T) []any
	// Columns holds column formats and widths by column letter, such as "C".
	Columns map[string]Column
	// ChunkSize overrides EXCEL_CHUNK_SIZE for this table's query.
	ChunkSize int

	source  func(ctx context.Context, chunkSize int) iter.Seq2[T, error]
	ordered bool
}

// FromQuery returns a table of the models that query matches. The export
// reads them in chunks of EXCEL_CHUNK_SIZE ordered by primary key, as
// [model.Builder.LazyByID] does, so it never holds the whole result in memory.
// Call [Table.InQueryOrder] to keep the query's own ORDER BY instead.
func FromQuery[T any](query *model.Builder[T]) *Table[T] {
	t := &Table[T]{}
	t.source = func(ctx context.Context, chunkSize int) iter.Seq2[T, error] {
		if !t.ordered {
			return query.LazyByID(ctx, chunkSize)
		}

		return func(yield func(T, error) bool) {
			for items, err := range query.Chunk(ctx, chunkSize) {
				if err != nil {
					var zero T
					yield(zero, err)
					return
				}
				for _, item := range items {
					if !yield(item, nil) {
						return
					}
				}
			}
		}
	}

	return t
}

// InQueryOrder makes a table from [FromQuery] read its rows in the query's
// own ORDER BY (then by primary key), paging with LIMIT and OFFSET as
// [model.Builder.Chunk] does. Offset paging slows down on large tables, so
// prefer the default primary key order when the order doesn't matter. It has
// no effect on other tables.
func (t *Table[T]) InQueryOrder() *Table[T] {
	t.ordered = true

	return t
}

// FromSlice returns a table of items.
func FromSlice[T any](items []T) *Table[T] {
	return &Table[T]{source: func(context.Context, int) iter.Seq2[T, error] {
		return func(yield func(T, error) bool) {
			for _, item := range items {
				if !yield(item, nil) {
					return
				}
			}
		}
	}}
}

// FromSeq returns a table of the items seq yields, such as a query's Cursor
// or a function of your own that reads an API page by page. The export stops
// at the first error seq yields.
func FromSeq[T any](seq iter.Seq2[T, error]) *Table[T] {
	return &Table[T]{source: func(context.Context, int) iter.Seq2[T, error] {
		return seq
	}}
}

// WithTitle sets the sheet's tab name and returns t.
func (t *Table[T]) WithTitle(title string) *Table[T] {
	t.Title = title

	return t
}

// WithHeadings sets the heading row and returns t.
func (t *Table[T]) WithHeadings(headings ...string) *Table[T] {
	if headings == nil {
		headings = []string{}
	}
	t.Headings = headings

	return t
}

// WithMap sets the function that turns each record into a row and returns t.
func (t *Table[T]) WithMap(m func(item T) []any) *Table[T] {
	t.Map = m

	return t
}

// WithFormat sets the Excel number format of the column with the given
// letter, such as "C", and returns t.
func (t *Table[T]) WithFormat(column, format string) *Table[T] {
	c := t.column(column)
	c.Format = format
	t.Columns[column] = c

	return t
}

// WithWidth sets the width in characters of the column with the given
// letter, such as "C", and returns t.
func (t *Table[T]) WithWidth(column string, width float64) *Table[T] {
	c := t.column(column)
	c.Width = width
	t.Columns[column] = c

	return t
}

func (t *Table[T]) column(letter string) Column {
	if t.Columns == nil {
		t.Columns = map[string]Column{}
	}

	return t.Columns[letter]
}

// Sheets returns t as the export's only sheet.
func (t *Table[T]) Sheets() []Sheet {
	return []Sheet{t}
}

// Layout returns the table's title, headings, and columns.
func (t *Table[T]) Layout() Layout {
	headings := t.Headings
	if headings == nil && t.Map == nil {
		if fields, err := fieldsOf(reflect.TypeFor[T]()); err == nil {
			for _, f := range fields {
				headings = append(headings, f.heading)
			}
		}
	}

	return Layout{Title: t.Title, Headings: headings, Columns: maps.Clone(t.Columns)}
}

// Rows yields one row per record.
func (t *Table[T]) Rows(ctx context.Context, chunkSize int) iter.Seq2[[]any, error] {
	return func(yield func([]any, error) bool) {
		if t.source == nil {
			yield(nil, fmt.Errorf("excel: the Table[%s] has no rows: build it with FromQuery, FromSlice, or FromSeq", reflect.TypeFor[T]()))
			return
		}
		row, err := t.mapper()
		if err != nil {
			yield(nil, err)
			return
		}
		if t.ChunkSize > 0 {
			chunkSize = t.ChunkSize
		}
		for item, err := range t.source(ctx, chunkSize) {
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(row(item), nil) {
				return
			}
		}
	}
}

// mapper returns the function that turns a T into a row.
func (t *Table[T]) mapper() (func(T) []any, error) {
	if t.Map != nil {
		return t.Map, nil
	}
	typ := reflect.TypeFor[T]()
	switch {
	case typ == reflect.TypeFor[[]any]():
		return func(item T) []any { return any(item).([]any) }, nil
	case typ == reflect.TypeFor[[]string]():
		return func(item T) []any {
			cells := any(item).([]string)
			row := make([]any, len(cells))
			for i, cell := range cells {
				row[i] = cell
			}
			return row
		}, nil
	}
	fields, err := fieldsOf(typ)
	if err != nil {
		return nil, fmt.Errorf("excel: give the Table[%s] a Map function: %w", typ, err)
	}

	return func(item T) []any {
		v := reflect.ValueOf(&item).Elem()
		for v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return make([]any, len(fields))
			}
			v = v.Elem()
		}
		row := make([]any, len(fields))
		for i, f := range fields {
			if field, err := v.FieldByIndexErr(f.index); err == nil {
				row[i] = field.Interface()
			}
		}
		return row
	}, nil
}
