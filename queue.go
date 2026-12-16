package excel

import (
	"cmp"
	"context"
	"fmt"

	"go.laravel.com/config"
	"go.laravel.com/event"
	"go.laravel.com/queue"
)

// StoreExport is a queued job that builds the export named Export (from
// Config.Exports) and stores it at Path on a disk, then dispatches
// [ExportStored]. If the job fails for good, it dispatches [ExportFailed].
//
// Register the exports a job may build when you install the package, then
// queue the job with [Queue]:
//
//	excel.New(func(cfg *excel.Config) {
//		cfg.Exports = map[string]excel.ExportFunc{
//			"orders": func(ctx context.Context, params map[string]string) (excel.Export, error) {
//				return excel.FromQuery(model.Query[models.Order]().WhereEq("status", params["status"])), nil
//			},
//		}
//	})
//
//	excel.Queue(r, excel.StoreExport{Export: "orders", Path: "exports/orders.xlsx", Params: map[string]string{"status": "paid"}})
type StoreExport struct {
	// Export names the export in Config.Exports.
	Export string
	// Params are passed to the export's function, and to the events.
	Params map[string]string
	// Disk names the disk to store the file on. EXCEL_DISK, or the
	// application's default disk, is used unless set.
	Disk string
	// Path is the file's path on the disk. Its extension chooses the format.
	Path string
}

// JobName keeps the job's queued name stable.
func (StoreExport) JobName() string {
	return "excel.store-export"
}

// Handle builds and stores the export.
func (j StoreExport) Handle(ctx context.Context) error {
	x := From(ctx)
	build, ok := x.cfg.Exports[j.Export]
	if !ok {
		// Retrying can't help, so fail the job for good.
		return queue.Fail(fmt.Errorf("excel: no export named %q is in Config.Exports", j.Export))
	}
	export, err := build(ctx, j.Params)
	if err != nil {
		return err
	}
	rows, err := x.store(ctx, export, x.disk(ctx, j.Disk), j.Path)
	if err != nil {
		return err
	}

	return event.Dispatch(ctx, ExportStored{
		Export: j.Export,
		Params: j.Params,
		Disk:   j.diskName(ctx, x),
		Path:   j.Path,
		Rows:   rows,
	})
}

// Failed dispatches ExportFailed once the job has failed for good.
func (j StoreExport) Failed(ctx context.Context, err error) error {
	return event.Dispatch(ctx, ExportFailed{
		Export: j.Export,
		Params: j.Params,
		Disk:   j.diskName(ctx, From(ctx)),
		Path:   j.Path,
		Error:  err.Error(),
	})
}

func (j StoreExport) diskName(ctx context.Context, x *Excel) string {
	return cmp.Or(j.Disk, x.cfg.Disk, config.From(ctx).Filesystems.Default)
}

// Queue checks job and dispatches it to the default queue connection. To
// choose a connection, queue, or delay, check it with [StoreExport.Check]
// and dispatch it yourself, such as with queue.OnQueue("exports").Dispatch.
func Queue(ctx context.Context, job StoreExport) (queue.JobID, error) {
	if err := job.Check(ctx); err != nil {
		return "", err
	}

	return queue.Dispatch(ctx, job)
}

// Check returns an error if Config.Exports has no export named j.Export or
// j.Path has no known spreadsheet extension.
func (j StoreExport) Check(ctx context.Context) error {
	if _, ok := From(ctx).cfg.Exports[j.Export]; !ok {
		return fmt.Errorf("excel: no export named %q is in Config.Exports: add it in the function you pass to excel.New", j.Export)
	}
	_, err := FormatOf(j.Path)

	return err
}

// ExportStored is dispatched when a [StoreExport] job has stored its file.
// Listen for it to notify the user who asked for the export, such as one
// whose ID you put in Params:
//
//	laravel.Listen(func(ctx context.Context, e excel.ExportStored) error {
//		// Email a temporary URL of e.Path on e.Disk to the user in e.Params["user_id"]...
//	})
type ExportStored struct {
	Export string
	Params map[string]string
	Disk   string
	Path   string
	// Rows counts the rows written, not counting heading rows.
	Rows int
}

// ExportFailed is dispatched when a [StoreExport] job has failed for good.
type ExportFailed struct {
	Export string
	Params map[string]string
	Disk   string
	Path   string
	Error  string
}
