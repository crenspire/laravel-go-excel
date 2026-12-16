package excel

import (
	"context"
	"errors"
	"flag"
	"strconv"

	laravel "go.laravel.com"
	"go.laravel.com/console"
)

// ImportCommand is excel:import, which inserts the rows of a spreadsheet
// into a table, using the file's snake_case headings as column names:
//
//	laravel excel:import storage/imports/contacts.csv contacts
//	laravel excel:import --disk=s3 imports/contacts.xlsx contacts
type ImportCommand struct {
	disk         string
	sheet        string
	allOrNothing bool
}

// Name returns excel:import.
func (*ImportCommand) Name() string { return "excel:import" }

// Description returns the command's summary.
func (*ImportCommand) Description() string {
	return "Import the rows of an XLSX or CSV file into a database table"
}

// Flags defines --disk, --sheet, and --all-or-nothing.
func (c *ImportCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&c.disk, "disk", "", "Read the file from this storage `disk` instead of a local path")
	flags.StringVar(&c.sheet, "sheet", "", "The XLSX `sheet` to read, instead of the first")
	flags.BoolVar(&c.allOrNothing, "all-or-nothing", false, "Import nothing if any row fails")
}

// Arguments describes the file and the table.
func (*ImportCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "FILE", Description: "The file to import", Required: true},
		{Name: "TABLE", Description: "The table to insert the rows into", Required: true},
	}
}

// Run imports the file.
func (c *ImportCommand) Run(ctx context.Context, out *console.Console) error {
	if len(out.Args) < 2 {
		return errors.New("excel:import needs a FILE and a TABLE")
	}
	file, table := out.Args[0], out.Args[1]

	src := FromFile(file)
	if c.disk != "" {
		src = FromDisk(From(ctx).disk(ctx, c.disk), file)
	}
	result, err := ToTable(ctx, src, Options{Sheet: c.sheet, AllOrNothing: c.allOrNothing}, table, nil)
	if result != nil && result.Failed() {
		rows := make([][]string, 0, len(result.Failures))
		for _, f := range result.Failures {
			rows = append(rows, []string{strconv.Itoa(f.Row), f.Column, joinMessages(f.Messages)})
		}
		out.Table([]string{"Row", "Column", "Problem"}, rows)
	}
	if err != nil {
		return err
	}
	out.Infof("Imported %d rows into %s.", result.Imported, table)
	if result.Failed() {
		return errors.New("excel: some rows were invalid and weren't imported")
	}

	return nil
}

func joinMessages(messages []string) string {
	s := ""
	for i, m := range messages {
		if i > 0 {
			s += " "
		}
		s += m
	}

	return s
}
