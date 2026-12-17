# Excel for Laravel Go

<!-- crenspire:header -->
[![Go Reference](https://pkg.go.dev/badge/github.com/crenspire/laravel-go-excel.svg)](https://pkg.go.dev/github.com/crenspire/laravel-go-excel) ![Laravel Go 0.4](https://img.shields.io/badge/Laravel%20Go-0.4-ff2d20) ![Go 1.27+](https://img.shields.io/badge/go-1.27%2B-00add8) [![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Also available for Laravel Rust: [crenspire/laravel-rust-excel](https://github.com/crenspire/laravel-rust-excel).

<!-- crenspire:docs -->
**Documentation:** [crenspire.github.io/laravel-go-excel](https://crenspire.github.io/laravel-go-excel/)

- [Introduction](#introduction)
- [Installation](#installation)
- [Configuration](#configuration)
- [Exports](#exports)
    - [Building an export](#building-an-export)
    - [Headings, mapping, and column formats](#headings-mapping-and-column-formats)
    - [Downloads](#downloads)
    - [Storing exports on a disk](#storing-exports-on-a-disk)
    - [Several sheets](#several-sheets)
    - [Queued exports](#queued-exports)
- [Imports](#imports)
    - [Reading rows](#reading-rows)
    - [Importing into structs](#importing-into-structs)
    - [Validation and failures](#validation-and-failures)
    - [Importing models](#importing-models)
    - [Importing into a table](#importing-into-a-table)
    - [The excel:import command](#the-excelimport-command)
- [Testing](#testing)
- [Roadmap](#roadmap)

<a name="introduction"></a>
## Introduction

`excel` exports and imports XLSX and CSV spreadsheets in a [Laravel Go](https://go.laravel.com) application, in the spirit of [Laravel Excel](https://laravel-excel.com). Exports stream from your queries in chunks, so they never hold the whole table in memory, and imports validate each row and insert the valid ones in chunks inside database transactions.

> [!WARNING]
> This package targets Laravel Go 0.x, which is in beta. It may break with framework releases until Laravel Go reaches 1.0.

<a name="installation"></a>
## Installation

Add the module to your application:

```shell
go get github.com/crenspire/laravel-go-excel
```

The package writes XLSX files with [excelize](https://github.com/xuri/excelize). Running `go mod tidy` resolves it along with the package.

Then list the package in `bootstrap/app.go`:

```go
import "github.com/crenspire/laravel-go-excel"

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{excel.New()},
		// ...
	}
}
```

<a name="configuration"></a>
## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `EXCEL_CHUNK_SIZE` | `1000` | Records an export reads from the database at a time, and imported rows handed to your code per transaction. |
| `EXCEL_DISK` | `FILESYSTEM_DISK` | The disk that `Store`, queued exports, `FromDisk`, and `excel:import --disk` use when you don't pass one. |
| `EXCEL_CSV_DELIMITER` | `,` | The field separator of the CSV files the package writes and reads. |
| `EXCEL_CSV_BOM` | `false` | Starts each CSV export with a UTF-8 byte order mark, so Microsoft Excel shows accented characters correctly. |

To change a setting in code, pass a function to `excel.New`. The application refuses to start if a setting is invalid, such as a chunk size below 1 or an `EXCEL_DISK` that `config.Filesystems.Disks` doesn't define:

```go
excel.New(func(cfg *excel.Config) {
	cfg.ChunkSize = 500
})
```

<a name="exports"></a>
## Exports

<a name="building-an-export"></a>
### Building an export

An export is a `*excel.Table` of rows. Build one from a model query, a slice, or an iterator:

```go
orders := excel.FromQuery(model.Query[models.Order]().WhereEq("status", "paid"))

users := excel.FromSlice(users)

events := excel.FromSeq(model.Query[models.Event]().Cursor(ctx))
```

`FromQuery` reads the models `EXCEL_CHUNK_SIZE` at a time in primary key order, as `LazyByID` does. To keep the query's own `OrderBy`, call `InQueryOrder`, which pages with `LIMIT` and `OFFSET` instead:

```go
excel.FromQuery(model.Query[models.Order]().OrderByDesc("total")).InQueryOrder()
```

Without a `Map` function, a table of structs writes every exported field in declaration order, under a heading taken from the field's `excel` tag, its `json` tag, or its name. Tag a field `excel:"-"` to leave it out:

```go
type Order struct {
	ID        int64     `json:"id"`
	Number    string    `json:"number" excel:"Order Number"`
	Total     float64   `json:"total"`
	CreatedAt time.Time `json:"created_at" excel:"-"`
}
```

<a name="headings-mapping-and-column-formats"></a>
### Headings, mapping, and column formats

Chain `WithHeadings` and `WithMap` to choose the columns yourself, and `WithFormat` and `WithWidth` to set an XLSX column's [number format](https://support.microsoft.com/en-us/office/number-format-codes-5026bbd6-04bc-48cd-bf33-80f18b4eae68) and width by its letter:

```go
export := excel.FromQuery(model.Query[models.Order]()).
	WithTitle("Paid orders").
	WithHeadings("Number", "Customer", "Placed", "Total").
	WithMap(func(o models.Order) []any {
		return []any{o.Number, o.Customer.Name, o.CreatedAt, o.Total}
	}).
	WithFormat("C", excel.FormatDate).
	WithFormat("D", excel.FormatCurrencyINR).
	WithWidth("B", 30)
```

Cells may hold strings, numbers, booleans, `time.Time`, `date.Date`, `numeric.Decimal`, pointers to any of those (a nil pointer is an empty cell), and any type with a `String` or `MarshalText` method. Times without a column format are written with `excel.FormatDateTime`. CSV files ignore titles, formats, and widths, and write times as `2006-01-02 15:04:05`.

Call `WithHeadings()` with no headings for a sheet without a heading row. You may also set the `Title`, `Headings`, `Map`, `Columns`, and `ChunkSize` fields directly, or implement `excel.Sheet` yourself for a source of your own.

<a name="downloads"></a>
### Downloads

Return `excel.Download` from a handler. The file name's extension (`.xlsx`, `.csv`, or `.tsv`) chooses the format:

```go
func Export(r *web.Request) *web.Response {
	orders := excel.FromQuery(model.Query[models.Order]())

	return excel.Download(r, orders, "orders.xlsx")
}
```

The download is a `web.StreamDownload`: the export runs after your handler returns, so check what you need (such as whether the user may export the orders) before returning it. Because the headers have been sent by the time the rows are read, a query that fails part way ends the download early and is reported, rather than becoming an error page.

To write an export somewhere else, pass any `io.Writer` to `excel.Write`:

```go
err := excel.Write(ctx, w, orders, excel.CSV)
```

<a name="storing-exports-on-a-disk"></a>
### Storing exports on a disk

`excel.Store` writes an export to a [storage disk](https://go.laravel.com/docs/filesystem). Pass `nil` for the disk that `EXCEL_DISK` names, or your default disk:

```go
err := excel.Store(ctx, orders, storage.Use("s3"), "exports/orders.xlsx")
```

`Store` builds the file in a temporary file and then streams it to the disk, so a failed export never leaves a partial file behind.

<a name="several-sheets"></a>
### Several sheets

`excel.Sheets` combines tables into one workbook, with a tab for each. A CSV file holds a single sheet, so write several sheets as `.xlsx`:

```go
return excel.Download(r, excel.Sheets(orders.WithTitle("Orders"), refunds.WithTitle("Refunds")), "sales.xlsx")
```

<a name="queued-exports"></a>
### Queued exports

Large exports belong on the queue. A queued job carries data rather than functions, so register each export the queue may build under a name, as a function of the job's parameters:

```go
excel.New(func(cfg *excel.Config) {
	cfg.Exports = map[string]excel.ExportFunc{
		"orders": func(ctx context.Context, params map[string]string) (excel.Export, error) {
			query := model.Query[models.Order]().WhereEq("status", params["status"])

			return excel.FromQuery(query), nil
		},
	}
})
```

Then queue an `excel.StoreExport` job with `excel.Queue`, which checks that the export exists and that the path has a known extension before dispatching:

```go
_, err := excel.Queue(r, excel.StoreExport{
	Export: "orders",
	Params: map[string]string{"status": "paid", "user_id": strconv.FormatInt(user.ID, 10)},
	Path:   "exports/paid-orders.xlsx",
})
```

To pick a connection, queue, or delay, call `job.Check(ctx)` and dispatch the job yourself, such as with `queue.OnQueue("exports").Dispatch(r, job)`.

Once the file is stored, the job dispatches `excel.ExportStored`, with the export's name, parameters, disk, path, and row count. Listen for it to tell the user their file is ready:

```go
func NotifyExportReady(ctx context.Context, e excel.ExportStored) error {
	link, err := storage.Use(e.Disk).TemporaryURL(ctx, e.Path, 24*time.Hour)
	if err != nil {
		return err
	}

	// Email the link to the user in e.Params["user_id"]...

	return nil
}
```

If the job fails for good, it dispatches `excel.ExportFailed` with the error's message.

<a name="imports"></a>
## Imports

An import reads a `Source`:

| Source | Reads |
| --- | --- |
| `excel.FromUpload(upload)` | A `*web.Upload` from a form. A nil upload fails with `excel.ErrNoFile`, a `422`. |
| `excel.FromDisk(disk, path)` | A file on a storage disk, or on `EXCEL_DISK` when `disk` is nil |
| `excel.FromFile(path)` | A local file, such as one a console command receives |
| `excel.FromReader(r)` | Any `io.Reader` |

The package reads a file that starts like a ZIP archive as XLSX, and any other file as CSV, so it doesn't trust the uploaded file's name. Set `Options.Format` to choose the format yourself.

<a name="reading-rows"></a>
### Reading rows

`excel.Rows` yields each row with its number, as a spreadsheet shows it, and its cells keyed by the heading row's headings in snake_case (`Order Number` becomes `order_number`). Empty rows are skipped and cells are trimmed:

```go
for row, err := range excel.Rows(ctx, excel.FromFile("contacts.csv"), excel.Options{}) {
	if err != nil {
		return err
	}

	fmt.Println(row.Number, row.Get("email"), row.Values["full_name"])
}
```

`Options` changes how files are read:

| Option | Effect |
| --- | --- |
| `Format` | `excel.XLSX`, `excel.CSV`, or `excel.TSV`, instead of detecting it |
| `Sheet` | The XLSX sheet to read, instead of the first |
| `HeadingRow` | The row that holds the headings (rows above it are skipped), or `-1` for none, which keys cells by column letter (`a`, `b`, ...) |
| `KeepHeadings` | Keys cells by their headings as written, instead of in snake_case |
| `RawValues` | Reads XLSX cells without their number formats, so dates read as Excel serial numbers |

<a name="importing-into-structs"></a>
### Importing into structs

`excel.Import` reads rows into a struct, a `map[string]string`, or an `excel.Row`, and calls your function with chunks of valid rows. Each chunk runs in its own database transaction, so pass the `ctx` you receive to your queries:

```go
type ImportedContact struct {
	Name  string `json:"name" excel:"Full Name"`
	Email string `json:"email"`
	Age   int    `json:"age"`
}

result, err := excel.Import(r, excel.FromUpload(form.File), excel.Options{},
	func(ctx context.Context, rows []ImportedContact) error {
		contacts := make([]models.Contact, len(rows))
		for i, row := range rows {
			contacts[i] = models.Contact{Name: row.Name, Email: row.Email, Age: row.Age}
		}

		return model.InsertMany(ctx, contacts)
	})
```

Each field takes the cell under the heading that its `excel` tag, `json` tag, or name gives, matched regardless of case and punctuation. Fields may be strings, booleans (`true`, `yes`, `1`, ...), integers, floats, `time.Time` (common date layouts or Excel serial numbers), pointers to those (an empty cell is nil), and types with an `UnmarshalText` method such as `date.Date` and `numeric.Decimal`.

The returned error stops the import: an unreadable file, a failed query, or an error from your function. Chunks your function handled before it stay imported, unless you set `AllOrNothing`.

<a name="validation-and-failures"></a>
### Validation and failures

If your row type has a `Rules` method, each row is checked with `validation.Validate`, as a [form would be](https://go.laravel.com/docs/validation#validating-data-without-a-request), and `Unique` and `Exists` rules query the database:

```go
func (c *ImportedContact) Rules() validation.Rules {
	return validation.For(c,
		rule.Field(&c.Name, rule.Required, rule.Max(255)),
		rule.Field(&c.Email, rule.Required, rule.Email, model.Unique[models.Contact]()),
		rule.Field(&c.Age, rule.Min(18)),
	)
}
```

For checks of your own, or rows read into maps, set `Options.Validate`, which receives the raw row:

```go
opts := excel.Options{Validate: func(ctx context.Context, row excel.Row) (validation.Errors, error) {
	var failed validation.Errors
	if row.Get("sku") == "" && row.Get("barcode") == "" {
		failed.Add("sku", "Give each product a SKU or a barcode.")
	}

	return failed, nil
}}
```

A cell that doesn't parse into its field, such as `many` for an `int`, fails the row too. Invalid rows are skipped and listed in `result.Failures`, each with its row number, column, messages, and cells. `result.Err()` returns them as an `*excel.FailuresError`, which `web.Fail` answers with a `422`, and whose `ValidationErrors` you may pass to `web.InvalidErrors` to show them on the form:

```go
if err := result.Err(); err != nil {
	failures, _ := excel.IsFailures(err)

	return web.InvalidErrors(failures.ValidationErrors()) // rows.7.email: "Row 7: The email field must be a valid email address."
}
```

Two options change what happens to the rest of the file:

- `StopOnFailure` stops reading at the first invalid row.
- `AllOrNothing` runs the whole import in one transaction and rolls it back if any row is invalid, returning the `*excel.FailuresError` as the error.

<a name="importing-models"></a>
### Importing models

When the file's headings match a model's fields, `excel.ToModels` reads each row into the model and inserts the valid rows with `model.InsertMany`, chunk by chunk. `InsertMany` skips model hooks and events:

```go
result, err := excel.ToModels[models.Product](r, excel.FromUpload(form.File), excel.Options{})
```

Give the model's fields `excel` tags where the file's headings differ from their `json` names, and `excel:"-"` to keep a column from setting a field.

<a name="importing-into-a-table"></a>
### Importing into a table

`excel.ToTable` inserts each row with `db.Table(table).Insert`. Pass a function that builds the row to insert:

```go
result, err := excel.ToTable(ctx, excel.FromDisk(nil, "imports/contacts.csv"), excel.Options{}, "contacts",
	func(row excel.Row) db.Values {
		return db.Values{"name": row.Get("full_name"), "email": row.Get("email")}
	})
```

A nil function inserts each row's cells under their snake_case headings as columns, so use it only for files whose headings you trust.

<a name="the-excelimport-command"></a>
### The excel:import command

`excel:import` inserts a file's rows into a table with the file's snake_case headings as columns, and lists any rows that failed:

```shell
laravel excel:import storage/imports/contacts.csv contacts
laravel excel:import --disk=s3 --sheet=Contacts imports/contacts.xlsx contacts
laravel excel:import --all-or-nothing contacts.csv contacts
```

<a name="testing"></a>
## Testing

Exports and imports use your test application's database and disks, so fake the disk and assert on the file:

```go
func TestOrdersExport(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk("local"))

	err := excel.Store(client.Context(), excel.FromSlice([][]any{{"A-1"}}).WithHeadings("Number"), nil, "orders.csv")
	if err != nil {
		t.Fatal(err)
	}

	client.Disk("local").AssertContents("orders.csv", "Number\nA-1\n")
}
```

Test a download with `client.Get(...).AssertDownload("orders.csv")` and read the file from the response's `Body`, a queued export with `client.Attempt(excel.StoreExport{...}).AssertSucceeded()`, and an upload with `client.Upload` and a `webtest.File`.

To run the package's own tests:

```shell
go mod tidy
go test ./...
```

<a name="roadmap"></a>
## Roadmap

- Import from a queued job (chunk reading for very large uploads in the background).
- Upserts on import (`model.Upsert`) and row-to-model functions for `ToModels`.
- Styling beyond number formats and widths: fonts, fills, frozen headings, auto filters.
- Formulas and hyperlinks in exports.
- Protection against CSV formula injection for exports of user-entered text.
- `.xls` and `.ods` files.

## More packages

This package is one of crenspire's community packages for Laravel Go. See them all at [github.com/crenspire](https://github.com/crenspire).

## License

MIT. See [LICENSE](LICENSE).
