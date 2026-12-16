// Package excel exports and imports spreadsheets (XLSX and CSV) in a Laravel
// Go application, in the spirit of maatwebsite/laravel-excel.
//
// Exports describe a sheet's rows, headings, and column formats, and stream
// to a browser download, a storage disk, or any io.Writer:
//
//	export := excel.FromQuery(model.Query[models.Order]().WhereEq("status", "paid")).
//		WithHeadings("Number", "Customer", "Total").
//		WithMap(func(o models.Order) []any { return []any{o.Number, o.Customer, o.Total} }).
//		WithFormat("C", excel.FormatNumber2)
//
//	return excel.Download(r, export, "orders.xlsx")
//
// Imports read an uploaded file, a file on a disk, or an io.Reader, map each
// row by its headings, validate it, and hand valid rows to your code in
// chunks inside database transactions:
//
//	result, err := excel.ToModels[models.Order](r, excel.FromUpload(form.File), excel.Options{})
//
// Install it by listing it in laravel.Options.Packages:
//
//	Packages: []laravel.Package{excel.New()},
package excel

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"unicode/utf8"

	laravel "go.laravel.com"
	"go.laravel.com/storage"
)

// ExportFunc builds the export that a queued [StoreExport] job stores, from
// the parameters the job was dispatched with. It runs on the worker, so read
// everything the export needs from ctx and params.
type ExportFunc func(ctx context.Context, params map[string]string) (Export, error)

// Config is the package's settings.
type Config struct {
	// ChunkSize is how many records an export reads from the database at a
	// time, and how many imported rows are handed to your code (and inserted)
	// per transaction. EXCEL_CHUNK_SIZE sets it, and it is 1000 unless set.
	ChunkSize int
	// Disk names the storage disk that Store, StoreExport, FromDisk, and the
	// excel:import command use when they aren't given one. EXCEL_DISK sets it,
	// and the application's default disk (FILESYSTEM_DISK) is used unless set.
	Disk string
	// Delimiter separates the fields of CSV files the package writes and
	// reads. EXCEL_CSV_DELIMITER sets it, and it is a comma unless set.
	Delimiter rune
	// BOM writes a UTF-8 byte order mark at the start of each CSV export, so
	// Microsoft Excel opens accented characters correctly. EXCEL_CSV_BOM sets
	// it, and it is off unless set.
	BOM bool
	// Exports are the exports a queued StoreExport job may build, by name.
	// Set them in code with the function you pass to New.
	Exports map[string]ExportFunc
}

// Excel is the package. Install it with laravel.Options.Packages.
type Excel struct {
	configure []func(cfg *Config)
	cfg       Config
}

// New returns the package. Each configure function changes the settings that
// the package read from the environment:
//
//	excel.New(func(cfg *excel.Config) {
//		cfg.Exports = map[string]excel.ExportFunc{"orders": exports.Orders}
//	})
func New(configure ...func(cfg *Config)) *Excel {
	return &Excel{configure: configure}
}

// Register installs the package in an application.
func (x *Excel) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := Config{
		ChunkSize: env.Int("EXCEL_CHUNK_SIZE", 1000),
		Disk:      env.String("EXCEL_DISK", ""),
		BOM:       env.Bool("EXCEL_CSV_BOM", false),
	}
	delimiter := env.String("EXCEL_CSV_DELIMITER", ",")
	if utf8.RuneCountInString(delimiter) != 1 {
		return fmt.Errorf("excel: EXCEL_CSV_DELIMITER is %q, but it must be a single character such as , or ;", delimiter)
	}
	cfg.Delimiter, _ = utf8.DecodeRuneInString(delimiter)
	for _, change := range x.configure {
		change(&cfg)
	}
	cfg.Exports = maps.Clone(cfg.Exports)

	if cfg.ChunkSize < 1 {
		return fmt.Errorf("excel: the chunk size is %d, but it must be at least 1: set EXCEL_CHUNK_SIZE to a positive number", cfg.ChunkSize)
	}
	switch cfg.Delimiter {
	case 0, '\r', '\n', '"', utf8.RuneError:
		return fmt.Errorf("excel: %q can't separate CSV fields: set EXCEL_CSV_DELIMITER to a character such as , or ;", cfg.Delimiter)
	}
	if appCfg := app.Config(); cfg.Disk != "" && appCfg != nil && appCfg.Filesystems.Disks != nil {
		if _, ok := appCfg.Filesystems.Disks[cfg.Disk]; !ok {
			return fmt.Errorf("excel: EXCEL_DISK names the disk %q, which config.Filesystems.Disks doesn't define", cfg.Disk)
		}
	}
	for name, build := range cfg.Exports {
		if build == nil {
			return fmt.Errorf("excel: the export %q in Config.Exports has no function", name)
		}
	}
	x.cfg = cfg

	app.Services(x)
	app.Jobs(StoreExport{})
	app.Commands(&ImportCommand{})

	return nil
}

// Config returns the settings the package registered with.
func (x *Excel) Config() Config {
	return x.cfg
}

// From returns the Excel that ctx's application installed. It panics if the
// application didn't list the package in laravel.Options.Packages.
func From(ctx context.Context) *Excel {
	return laravel.ServicesOf[*Excel](ctx)
}

// chunkSize returns size, or the configured chunk size when size is zero.
func (x *Excel) chunkSize(size int) int {
	return max(1, cmp.Or(size, x.cfg.ChunkSize, 1000))
}

// delimiter returns the configured CSV delimiter.
func (x *Excel) delimiter() rune {
	return cmp.Or(x.cfg.Delimiter, ',')
}

// disk returns the disk named name, or the configured disk when name is
// empty, or the application's default disk when neither names one.
func (x *Excel) disk(ctx context.Context, name string) *storage.Disk {
	name = cmp.Or(name, x.cfg.Disk)
	if name == "" {
		return storage.From(ctx)
	}

	return storage.Use(name)
}
