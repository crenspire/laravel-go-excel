package excel

import (
	"bufio"
	"bytes"
	"fmt"
	"net/http"
	"path"
	"strings"
)

// Format is a spreadsheet file format.
type Format string

// The formats the package reads and writes.
const (
	// XLSX is an Office Open XML workbook, as Microsoft Excel saves.
	XLSX Format = "xlsx"
	// CSV is comma-separated values, or values separated by the configured
	// EXCEL_CSV_DELIMITER.
	CSV Format = "csv"
	// TSV is tab-separated values.
	TSV Format = "tsv"
)

// FormatOf returns the format that name's extension selects: .xlsx for
// [XLSX], .csv or .txt for [CSV], and .tsv for [TSV]. Any other extension
// returns an error.
func FormatOf(name string) (Format, error) {
	switch strings.ToLower(path.Ext(name)) {
	case ".xlsx":
		return XLSX, nil
	case ".csv", ".txt":
		return CSV, nil
	case ".tsv":
		return TSV, nil
	}

	return "", fmt.Errorf("excel: %q doesn't end in .xlsx, .csv, or .tsv, so its format is unknown", name)
}

// ContentType returns the MIME type of files in format f.
func (f Format) ContentType() string {
	switch f {
	case XLSX:
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case TSV:
		return "text/tab-separated-values; charset=utf-8"
	default:
		return "text/csv; charset=utf-8"
	}
}

// valid reports whether f is one of the package's formats.
func (f Format) valid() bool {
	return f == XLSX || f == CSV || f == TSV
}

// zipMagic starts every ZIP archive, and so every XLSX workbook.
var zipMagic = []byte("PK\x03\x04")

// sniff returns XLSX when r starts like a ZIP archive, and CSV otherwise,
// without consuming any of r.
func sniff(r *bufio.Reader) Format {
	head, _ := r.Peek(len(zipMagic))
	if bytes.Equal(head, zipMagic) {
		return XLSX
	}

	return CSV
}

// Error is a problem with a spreadsheet that the user who sent it can fix,
// such as a file that isn't a spreadsheet. Its StatusCode makes web.Fail
// answer with 422 Unprocessable Entity rather than 500.
type Error struct {
	// Message describes the problem for the user.
	Message string
	// Err is the underlying error, if any.
	Err error
}

// Error returns the message.
func (e *Error) Error() string {
	return e.Message
}

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error {
	return e.Err
}

// StatusCode returns 422 Unprocessable Entity.
func (e *Error) StatusCode() int {
	return http.StatusUnprocessableEntity
}

// ErrNoFile is returned when an import's source is a nil upload, because the
// user didn't choose a file.
var ErrNoFile = &Error{Message: "Choose a spreadsheet file to import."}
