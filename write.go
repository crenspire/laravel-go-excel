package excel

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/xuri/excelize/v2"
	"go.laravel.com/storage"
	"go.laravel.com/web"
)

// Write writes export to w as a spreadsheet in format.
func Write(ctx context.Context, w io.Writer, export Export, format Format) error {
	_, err := From(ctx).write(ctx, w, export, format)

	return err
}

// Download answers r with export as a file download named name, whose
// extension (.xlsx, .csv, or .tsv) chooses the format. The export runs
// after the handler returns, reading its rows as it sends them:
//
//	func Export(r *web.Request) *web.Response {
//		return excel.Download(r, excel.FromQuery(model.Query[models.Order]()), "orders.csv")
//	}
//
// As with web.StreamDownload, the status and headers are sent before the
// rows are read, so a failing query ends the download early and is reported
// rather than becoming an error page.
func Download(r *web.Request, export Export, name string) *web.Response {
	format, err := FormatOf(name)
	if err != nil {
		return web.Fail(err)
	}
	x := From(r)

	return web.StreamDownload(name, func(w io.Writer) error {
		_, err := x.write(r, w, export, format)

		return err
	}).WithHeader("Content-Type", format.ContentType())
}

// Store writes export to path on disk, whose extension (.xlsx, .csv, or
// .tsv) chooses the format. A nil disk means the disk that EXCEL_DISK names,
// or the application's default disk. Store builds the file in a temporary
// file first, so a failed export never leaves a partial file on the disk.
func Store(ctx context.Context, export Export, disk *storage.Disk, path string) error {
	_, err := From(ctx).store(ctx, export, disk, path)

	return err
}

// store writes export to path on disk and returns how many rows it wrote,
// not counting heading rows.
func (x *Excel) store(ctx context.Context, export Export, disk *storage.Disk, path string) (int, error) {
	format, err := FormatOf(path)
	if err != nil {
		return 0, err
	}
	if disk == nil {
		disk = x.disk(ctx, "")
	}

	tmp, err := os.CreateTemp("", "excel-*."+string(format))
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	rows, err := x.write(ctx, tmp, export, format)
	if err != nil {
		return 0, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if err := disk.WriteStream(ctx, path, tmp); err != nil {
		return 0, err
	}

	return rows, nil
}

// write writes export to w in format and returns how many rows it wrote,
// not counting heading rows.
func (x *Excel) write(ctx context.Context, w io.Writer, export Export, format Format) (int, error) {
	sheets := export.Sheets()
	if len(sheets) == 0 {
		return 0, fmt.Errorf("excel: the export has no sheets")
	}
	switch format {
	case XLSX:
		return x.writeXLSX(ctx, w, sheets)
	case CSV, TSV:
		if len(sheets) > 1 {
			return 0, fmt.Errorf("excel: a %s file holds one sheet, but the export has %d: write it as .xlsx", format, len(sheets))
		}
		delimiter := x.delimiter()
		if format == TSV {
			delimiter = '\t'
		}
		return x.writeCSV(ctx, w, sheets[0], delimiter)
	}

	return 0, fmt.Errorf("excel: the format %q is unknown: use excel.XLSX, excel.CSV, or excel.TSV", format)
}

func (x *Excel) writeCSV(ctx context.Context, w io.Writer, sheet Sheet, delimiter rune) (int, error) {
	buffered := bufio.NewWriter(w)
	if x.cfg.BOM {
		if _, err := buffered.WriteString("\uFEFF"); err != nil {
			return 0, err
		}
	}
	out := csv.NewWriter(buffered)
	out.Comma = delimiter

	if headings := sheet.Layout().Headings; len(headings) > 0 {
		if err := out.Write(headings); err != nil {
			return 0, err
		}
	}
	count := 0
	var record []string
	for row, err := range sheet.Rows(ctx, x.chunkSize(0)) {
		if err != nil {
			return count, err
		}
		record = record[:0]
		for _, cell := range row {
			record = append(record, csvValue(cell))
		}
		if err := out.Write(record); err != nil {
			return count, err
		}
		count++
	}
	out.Flush()
	if err := out.Error(); err != nil {
		return count, err
	}

	return count, buffered.Flush()
}

func (x *Excel) writeXLSX(ctx context.Context, w io.Writer, sheets []Sheet) (int, error) {
	book := excelize.NewFile()
	defer book.Close()

	styles := xlsxStyles{book: book, ids: map[string]int{}}
	bold, err := book.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		return 0, err
	}

	count := 0
	used := map[string]bool{}
	for i, sheet := range sheets {
		layout := sheet.Layout()
		name := sheetName(layout.Title, i, used)
		if i == 0 {
			err = book.SetSheetName("Sheet1", name)
		} else {
			_, err = book.NewSheet(name)
		}
		if err != nil {
			return count, err
		}

		stream, err := book.NewStreamWriter(name)
		if err != nil {
			return count, err
		}

		// Column widths must come before the first row.
		formats := map[int]string{}
		for letter, column := range layout.Columns {
			index := columnIndex(letter)
			if index < 0 {
				return count, fmt.Errorf("excel: the sheet %q formats the column %q, which isn't a column letter such as C", name, letter)
			}
			if column.Width > 0 {
				if err := stream.SetColWidth(index+1, index+1, column.Width); err != nil {
					return count, err
				}
			}
			if column.Format != "" {
				formats[index] = column.Format
			}
		}

		line := 1
		if len(layout.Headings) > 0 {
			cells := make([]any, len(layout.Headings))
			for j, heading := range layout.Headings {
				cells[j] = excelize.Cell{StyleID: bold, Value: heading}
			}
			if err := stream.SetRow("A1", cells); err != nil {
				return count, err
			}
			line++
		}

		for row, err := range sheet.Rows(ctx, x.chunkSize(0)) {
			if err != nil {
				return count, err
			}
			cells := make([]any, len(row))
			for j, value := range row {
				value, isTime := xlsxValue(value)
				format := formats[j]
				if format == "" && isTime {
					format = FormatDateTime
				}
				if format == "" {
					cells[j] = value
					continue
				}
				style, err := styles.of(format)
				if err != nil {
					return count, err
				}
				cells[j] = excelize.Cell{StyleID: style, Value: value}
			}
			if err := stream.SetRow(fmt.Sprintf("A%d", line), cells); err != nil {
				return count, err
			}
			line++
			count++
		}
		if err := stream.Flush(); err != nil {
			return count, err
		}
	}

	if _, err := book.WriteTo(w); err != nil {
		return count, err
	}

	return count, nil
}

// xlsxStyles creates one cell style per number format.
type xlsxStyles struct {
	book *excelize.File
	ids  map[string]int
}

func (s xlsxStyles) of(format string) (int, error) {
	if id, ok := s.ids[format]; ok {
		return id, nil
	}
	code := format
	id, err := s.book.NewStyle(&excelize.Style{CustomNumFmt: &code})
	if err != nil {
		return 0, fmt.Errorf("excel: the number format %q: %w", format, err)
	}
	s.ids[format] = id

	return id, nil
}

// sheetName returns a valid, unused tab name for the sheet at index i:
// at most 31 characters, without : \ / ? * [ or ].
func sheetName(title string, i int, used map[string]bool) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`:\/?*[]`, r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(title))
	name = strings.Trim(name, "'")
	if name == "" {
		name = fmt.Sprintf("Sheet%d", i+1)
	}
	if r := []rune(name); len(r) > 31 {
		name = string(r[:31])
	}
	base := name
	for n := 2; used[strings.ToLower(name)]; n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		r := []rune(base)
		if len(r)+len(suffix) > 31 {
			r = r[:31-len(suffix)]
		}
		name = string(r) + suffix
	}
	used[strings.ToLower(name)] = true

	return name
}
