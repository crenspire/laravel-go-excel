package excel

import (
	"context"
	"io"
	"os"

	"go.laravel.com/storage"
	"go.laravel.com/web"
)

// Source is a spreadsheet to import. Build one with [FromUpload],
// [FromDisk], [FromFile], or [FromReader].
type Source struct {
	open func(ctx context.Context) (io.ReadCloser, error)
}

// FromUpload reads an uploaded file. A nil upload, as a request without a
// file gives, makes the import fail with [ErrNoFile].
func FromUpload(upload *web.Upload) Source {
	return Source{open: func(context.Context) (io.ReadCloser, error) {
		if upload == nil {
			return nil, ErrNoFile
		}
		return upload.Open()
	}}
}

// FromDisk reads the file at path on disk. A nil disk means the disk that
// EXCEL_DISK names, or the application's default disk.
func FromDisk(disk *storage.Disk, path string) Source {
	return Source{open: func(ctx context.Context) (io.ReadCloser, error) {
		d := disk
		if d == nil {
			d = From(ctx).disk(ctx, "")
		}
		return d.ReadStream(ctx, path)
	}}
}

// FromFile reads the local file at path, such as one a console command
// receives. Never build path from user input.
func FromFile(path string) Source {
	return Source{open: func(context.Context) (io.ReadCloser, error) {
		return os.Open(path)
	}}
}

// FromReader reads r. If r is an io.Closer, the import closes it when done.
func FromReader(r io.Reader) Source {
	return Source{open: func(context.Context) (io.ReadCloser, error) {
		if closer, ok := r.(io.ReadCloser); ok {
			return closer, nil
		}
		return io.NopCloser(r), nil
	}}
}
