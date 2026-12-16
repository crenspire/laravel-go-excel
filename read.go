package excel

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"

	"github.com/xuri/excelize/v2"
	"go.laravel.com/validation"
)

// Options configure how an import reads and handles rows. The zero value
// reads the first sheet, takes headings from row 1, and hands rows to your
// code in chunks of EXCEL_CHUNK_SIZE, each in its own transaction.
type Options struct {
	// Format is the file's format. When empty, a file that starts like a ZIP
	// archive is read as XLSX and any other file as CSV.
	Format Format
	// Sheet names the XLSX sheet to read. The first sheet is read unless set.
	Sheet string
	// HeadingRow is the row number that holds the headings; rows above it
	// are skipped. Zero means row 1. Set it to -1 for a file without
	// headings, whose cells are then keyed by column letter (a, b, c, ...).
	HeadingRow int
	// KeepHeadings keys each row's values by its headings exactly as the
	// file writes them, rather than in snake_case ("Order Number" becomes
	// "order_number" unless set). Struct fields match either way.
	KeepHeadings bool
	// RawValues reads XLSX cells without applying their number formats, so
	// dates read as Excel serial numbers. Formatted values are read unless set.
	RawValues bool
	// ChunkSize is how many valid rows are handed to your code at once.
	// EXCEL_CHUNK_SIZE is used unless set.
	ChunkSize int
	// Validate checks each row before it is decoded, alongside the Rules
	// method of the row type, if it has one. Return the failing columns, or
	// an error to stop the import.
	Validate func(ctx context.Context, row Row) (validation.Errors, error)
	// StopOnFailure stops reading at the first invalid row. Valid rows read
	// before it are still imported unless AllOrNothing is set.
	StopOnFailure bool
	// AllOrNothing runs the whole import in one transaction and rolls it
	// back when any row is invalid, so either every row is imported or none.
	AllOrNothing bool
	// NoTransaction hands rows to your code without wrapping each chunk in a
	// database transaction, for imports that don't write to the database.
	NoTransaction bool
}

// Row is one row of an imported sheet.
type Row struct {
	// Number is the row's number in the sheet, as a spreadsheet shows it,
	// counting the heading row and any rows above it.
	Number int
	// Values maps each heading to the row's cell, with spaces trimmed.
	Values map[string]string
}

// Get returns the cell under heading, which may be written as the file
// writes it or in snake_case.
func (r Row) Get(heading string) string {
	if v, ok := r.Values[heading]; ok {
		return v
	}

	return r.Values[normalize(heading)]
}

// Rows yields each data row of src with its headings, skipping empty rows.
// Rows reads the file as it goes, so it handles files of any length:
//
//	for row, err := range excel.Rows(ctx, excel.FromFile("contacts.csv"), excel.Options{}) {
//		if err != nil {
//			return err
//		}
//		fmt.Println(row.Number, row.Get("email"))
//	}
func Rows(ctx context.Context, src Source, opts Options) iter.Seq2[Row, error] {
	return func(yield func(Row, error) bool) {
		if src.open == nil {
			yield(Row{}, errors.New("excel: the import has no source: build one with FromUpload, FromDisk, FromFile, or FromReader"))
			return
		}
		file, err := src.open(ctx)
		if err != nil {
			yield(Row{}, err)
			return
		}
		defer file.Close()

		cells, closeCells, err := openCells(ctx, file, opts)
		if err != nil {
			yield(Row{}, err)
			return
		}
		defer closeCells()

		headingRow := opts.HeadingRow
		if headingRow == 0 {
			headingRow = 1
		}
		var keys []string
		for line, err := range cells {
			if err != nil {
				yield(Row{}, &Error{Message: fmt.Sprintf("Row %d of the file can't be read.", line.number), Err: err})
				return
			}
			if err := ctx.Err(); err != nil {
				yield(Row{}, err)
				return
			}
			if headingRow > 0 && keys == nil {
				if line.number < headingRow || blank(line.cells) {
					continue
				}
				keys = headingKeys(line.cells, opts.KeepHeadings)
				continue
			}
			if blank(line.cells) {
				continue
			}
			values := make(map[string]string, max(len(keys), len(line.cells)))
			for i, cell := range line.cells {
				key := ""
				if i < len(keys) {
					key = keys[i]
				}
				if key == "" {
					key = strings.ToLower(columnLetter(i))
				}
				values[key] = strings.TrimSpace(cell)
			}
			for _, key := range keys[min(len(line.cells), len(keys)):] {
				values[key] = ""
			}
			if !yield(Row{Number: line.number, Values: values}, nil) {
				return
			}
		}
		if headingRow > 0 && keys == nil {
			yield(Row{}, &Error{Message: fmt.Sprintf("The file has no heading row: row %d is missing.", headingRow)})
		}
	}
}

// headingKeys returns the keys of the heading cells. A blank heading is
// keyed by its column letter, and a repeated one gets a _2, _3 suffix.
func headingKeys(record []string, keep bool) []string {
	keys := make([]string, len(record))
	seen := map[string]int{}
	for i, heading := range record {
		key := strings.TrimSpace(strings.TrimPrefix(heading, "\uFEFF"))
		if !keep {
			key = normalize(key)
		}
		if key == "" {
			key = strings.ToLower(columnLetter(i))
		}
		seen[key]++
		if n := seen[key]; n > 1 {
			key = fmt.Sprintf("%s_%d", key, n)
		}
		keys[i] = key
	}

	return keys
}

func blank(record []string) bool {
	for _, cell := range record {
		if strings.TrimSpace(cell) != "" {
			return false
		}
	}

	return true
}

// openCells returns the records of file in the format opts names or file's
// bytes suggest, and a function that releases them.
func openCells(ctx context.Context, file io.Reader, opts Options) (iter.Seq2[line, error], func(), error) {
	buffered := bufio.NewReader(file)
	format := opts.Format
	if format == "" {
		format = sniff(buffered)
	}
	if !format.valid() {
		return nil, nil, fmt.Errorf("excel: the format %q is unknown: use excel.XLSX, excel.CSV, or excel.TSV", format)
	}
	if format == XLSX {
		return xlsxCells(buffered, opts)
	}

	reader := csv.NewReader(buffered)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.Comma = From(ctx).delimiter()
	if format == TSV {
		reader.Comma = '\t'
	}

	// encoding/csv skips blank lines, so number rows by the lines they start
	// on, less the extra lines that earlier quoted fields spanned, as a
	// spreadsheet would show them.
	return func(yield func(line, error) bool) {
		number, lastLine := 0, 0
		for {
			record, err := reader.Read()
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				yield(line{number: number + 1}, err)
				return
			}
			start, _ := reader.FieldPos(0)
			number += max(1, start-lastLine)
			end, _ := reader.FieldPos(len(record) - 1)
			lastLine = end + strings.Count(record[len(record)-1], "\n")
			if !yield(line{number: number, cells: record}, nil) {
				return
			}
		}
	}, func() {}, nil
}

// line is a row of cells and its number in the sheet.
type line struct {
	number int
	cells  []string
}

func xlsxCells(r io.Reader, opts Options) (iter.Seq2[line, error], func(), error) {
	book, err := excelize.OpenReader(r)
	if err != nil {
		return nil, nil, &Error{Message: "The file isn't a readable XLSX workbook.", Err: err}
	}
	sheet := opts.Sheet
	if sheet == "" {
		if names := book.GetSheetList(); len(names) > 0 {
			sheet = names[0]
		}
	}
	rows, err := book.Rows(sheet)
	if err != nil {
		book.Close()
		return nil, nil, &Error{Message: fmt.Sprintf("The workbook has no sheet named %q.", sheet), Err: err}
	}
	release := func() {
		rows.Close()
		book.Close()
	}

	return func(yield func(line, error) bool) {
		number := 0
		for rows.Next() {
			number++
			var record []string
			var err error
			if opts.RawValues {
				record, err = rows.Columns(excelize.Options{RawCellValue: true})
			} else {
				record, err = rows.Columns()
			}
			if !yield(line{number: number, cells: record}, err) || err != nil {
				return
			}
		}
		if err := rows.Error(); err != nil {
			yield(line{number: number + 1}, err)
		}
	}, release, nil
}
