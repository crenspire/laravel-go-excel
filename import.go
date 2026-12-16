package excel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
)

// Result reports what an import did.
type Result struct {
	// Imported is how many rows were handed to your code and committed.
	Imported int
	// Failures lists the invalid rows, which weren't imported, in order.
	Failures []Failure
}

// Failed reports whether any row was invalid.
func (r *Result) Failed() bool {
	return len(r.Failures) > 0
}

// Err returns a [*FailuresError] listing the invalid rows, or nil when
// every row was valid.
func (r *Result) Err() error {
	if !r.Failed() {
		return nil
	}

	return &FailuresError{Failures: r.Failures}
}

// Failure is a column of a row that failed validation.
type Failure struct {
	// Row is the row's number in the sheet, as a spreadsheet shows it.
	Row int
	// Column is the failing column or field, such as "email".
	Column string
	// Messages describe why the column is invalid.
	Messages []string
	// Values are all of the row's cells, by heading.
	Values map[string]string
}

// FailuresError reports the invalid rows of an import. web.Fail answers it
// with 422 Unprocessable Entity; to send the failures back to a form, pass
// ValidationErrors to web.InvalidErrors.
type FailuresError struct {
	Failures []Failure
}

// Error summarizes the failures.
func (e *FailuresError) Error() string {
	rows := map[int]bool{}
	for _, f := range e.Failures {
		rows[f.Row] = true
	}
	first := e.Failures[0]

	return fmt.Sprintf("excel: %d rows are invalid; row %d: %s", len(rows), first.Row, strings.Join(first.Messages, " "))
}

// StatusCode returns 422 Unprocessable Entity.
func (e *FailuresError) StatusCode() int {
	return http.StatusUnprocessableEntity
}

// ValidationErrors returns the failures keyed rows.<row>.<column>, such as
// rows.7.email, with each message prefixed by its row number.
func (e *FailuresError) ValidationErrors() validation.Errors {
	var errs validation.Errors
	for _, f := range e.Failures {
		for _, message := range f.Messages {
			errs.Add(fmt.Sprintf("rows.%d.%s", f.Row, f.Column), fmt.Sprintf("Row %d: %s", f.Row, message))
		}
	}

	return errs
}

// Import reads src into rows of type R, validates each, and calls handle
// with chunks of valid rows, each chunk in its own database transaction:
//
//	result, err := excel.Import(r, excel.FromUpload(form.File), excel.Options{},
//		func(ctx context.Context, rows []ImportedContact) error {
//			return model.InsertMany(ctx, toContacts(rows))
//		})
//
// R is a struct, whose fields take the cells under the headings that their
// excel tag, json tag, or name give (matched case- and punctuation-
// insensitively), a map[string]string of each row's cells, or a [Row].
// A row is invalid when Options.Validate rejects it, when a cell doesn't
// parse into its field's type, or when R has a Rules method and
// validation.Validate fails. Invalid rows are skipped and reported in the
// Result.
//
// The returned error is a problem that stopped the import, such as an
// unreadable file, a failed query, or an error from handle. Rows in chunks
// handled before it stay imported unless Options.AllOrNothing is set. With
// AllOrNothing, invalid rows also roll the import back, and the error is a
// [*FailuresError].
func Import[R any](ctx context.Context, src Source, opts Options, handle func(ctx context.Context, rows []R) error) (*Result, error) {
	dec, err := decoderFor[R]()
	if err != nil {
		return nil, err
	}
	x := From(ctx)
	size := x.chunkSize(opts.ChunkSize)
	result := &Result{}

	run := func(ctx context.Context) error {
		batch := make([]R, 0, size)
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			rows := batch
			batch = make([]R, 0, size)
			var err error
			if opts.NoTransaction {
				err = handle(ctx, rows)
			} else {
				err = db.Transaction(ctx, func(ctx context.Context) error { return handle(ctx, rows) })
			}
			if err != nil {
				return err
			}
			result.Imported += len(rows)
			return nil
		}

		for row, err := range Rows(ctx, src, opts) {
			if err != nil {
				return err
			}
			value, failed, err := check(ctx, dec, opts, row)
			if err != nil {
				return err
			}
			if len(failed) > 0 {
				for column, messages := range failed.All() {
					result.Failures = append(result.Failures, Failure{
						Row: row.Number, Column: column, Messages: messages, Values: row.Values,
					})
				}
				if opts.StopOnFailure {
					break
				}
				continue
			}
			batch = append(batch, value)
			if len(batch) >= size {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		if err := flush(); err != nil {
			return err
		}
		if opts.AllOrNothing && result.Failed() {
			return result.Err()
		}
		return nil
	}

	if !opts.AllOrNothing {
		return result, run(ctx)
	}
	err = db.Transaction(ctx, run)
	if err != nil {
		result.Imported = 0
	}

	return result, err
}

// check decodes and validates row.
func check[R any](ctx context.Context, dec decoder[R], opts Options, row Row) (R, validation.Errors, error) {
	var value R
	var failed validation.Errors
	if opts.Validate != nil {
		rejected, err := opts.Validate(ctx, row)
		if err != nil {
			return value, nil, err
		}
		failed = append(failed, rejected...)
	}

	unparsed := dec.decode(row, &value)
	for column, messages := range unparsed.All() {
		for _, message := range messages {
			failed.Add(column, message)
		}
	}
	if len(unparsed) > 0 {
		return value, failed, nil
	}

	if _, ok := any(&value).(interface{ Rules() validation.Rules }); ok {
		invalid, err := validation.Validate(ctx, &value)
		if err != nil {
			return value, nil, err
		}
		for column, messages := range invalid.All() {
			for _, message := range messages {
				if !slices.Contains(failed.Messages(column), message) {
					failed.Add(column, message)
				}
			}
		}
	}

	return value, failed, nil
}

// ToModels imports the rows of src as models of type M and inserts them in
// chunks with model.InsertMany, which skips model hooks and events:
//
//	result, err := excel.ToModels[models.Contact](r, excel.FromUpload(form.File), excel.Options{})
//
// Each row fills M's fields as [Import] describes, and M's Rules method, if
// it has one, validates it. To convert rows of another type into models
// yourself, call Import and model.InsertMany in its handle function.
func ToModels[M any](ctx context.Context, src Source, opts Options) (*Result, error) {
	return Import(ctx, src, opts, func(ctx context.Context, rows []M) error {
		return model.InsertMany(ctx, rows)
	})
}

// ToTable imports the rows of src into table with db.Table(table).Insert,
// in chunks inside transactions. values turns each row into the row to
// insert; a nil values inserts each row's cells under its snake_case
// headings as column names, so only use nil for files whose headings you
// trust to be the table's columns.
func ToTable(ctx context.Context, src Source, opts Options, table string, values func(row Row) db.Values) (*Result, error) {
	if values == nil {
		values = func(row Row) db.Values {
			inserted := make(db.Values, len(row.Values))
			for column, cell := range row.Values {
				inserted[column] = cell
			}
			return inserted
		}
	}

	return Import(ctx, src, opts, func(ctx context.Context, rows []Row) error {
		all := make([]db.Values, 0, len(rows))
		columns := 1
		for _, row := range rows {
			v := values(row)
			columns = max(columns, len(v))
			all = append(all, v)
		}
		// Stay under every database's limit of bound parameters.
		for chunk := range slices.Chunk(all, max(1, maxBindings/columns)) {
			if err := db.Table(table).Insert(ctx, chunk...); err != nil {
				return err
			}
		}
		return nil
	})
}

// maxBindings is the most values ToTable binds in one INSERT statement.
const maxBindings = 30_000

// Summary describes the failures of r as lines such as "Row 7: email: The
// email field must be a valid email address.", for logs and console output.
func (r *Result) Summary() []string {
	var lines []string
	for _, f := range r.Failures {
		lines = append(lines, "Row "+strconv.Itoa(f.Row)+": "+f.Column+": "+strings.Join(f.Messages, " "))
	}

	return lines
}

// IsFailures reports whether err is a [*FailuresError], and returns it.
func IsFailures(err error) (*FailuresError, bool) {
	var failures *FailuresError
	ok := errors.As(err, &failures)

	return failures, ok
}
