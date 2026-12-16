package excel_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/storage"
	"go.laravel.com/validation"
	"go.laravel.com/webtest"

	"github.com/crenspire/laravel-go-excel"
)

const ordersCSV = "Order Number,Customer,Quantity,Total\n" +
	"A-1,Ada,1,10.50\n" +
	",Grace,2,20\n" + // row 3: no number
	"A-3,Linus,many,30\n" + // row 4: quantity isn't a number
	"\n" + // row 5: blank, skipped
	"A-6,Ken,0,40\n" + // row 6: quantity below 1
	"A-7,Rob,7,70\n"

func TestRowsYieldsMapsKeyedBySnakeCaseHeadings(t *testing.T) {
	client := newApp(t)

	var rows []excel.Row
	for row, err := range excel.Rows(client.Context(), excel.FromReader(strings.NewReader(ordersCSV)), excel.Options{}) {
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}

	if len(rows) != 5 {
		t.Fatalf("got %d rows, want 5 (the blank row is skipped)", len(rows))
	}
	first := rows[0]
	if first.Number != 2 || first.Values["order_number"] != "A-1" || first.Get("Order Number") != "A-1" || first.Get("total") != "10.50" {
		t.Errorf("got %+v", first)
	}
	if rows[3].Number != 6 {
		t.Errorf("the row after the blank row is numbered %d, want 6", rows[3].Number)
	}
}

func TestRowsCanKeepHeadingsAndSkipRowsAboveThem(t *testing.T) {
	client := newApp(t)
	file := "Orders export\n\nName;Email\nTaylor;taylor@example.com\n"

	var rows []excel.Row
	opts := excel.Options{HeadingRow: 3, KeepHeadings: true}
	for row, err := range excel.Rows(client.Context(), excel.FromReader(strings.NewReader(strings.ReplaceAll(file, ";", ","))), opts) {
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if len(rows) != 1 || rows[0].Number != 4 || rows[0].Values["Email"] != "taylor@example.com" {
		t.Errorf("got %+v", rows)
	}
}

func TestRowsWithoutHeadingsAreKeyedByColumnLetter(t *testing.T) {
	client := newApp(t)

	var got []map[string]string
	src := excel.FromReader(strings.NewReader("a,b\nc,d\n"))
	for row, err := range excel.Rows(client.Context(), src, excel.Options{HeadingRow: -1}) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, row.Values)
	}
	if len(got) != 2 || got[0]["a"] != "a" || got[1]["b"] != "d" {
		t.Errorf("got %v", got)
	}
}

func TestImportValidatesRowsAndReportsTheirNumbers(t *testing.T) {
	client := newApp(t)

	var imported []OrderRow
	result, err := excel.Import(client.Context(), excel.FromReader(strings.NewReader(ordersCSV)), excel.Options{},
		func(ctx context.Context, rows []OrderRow) error {
			imported = append(imported, rows...)
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}

	if result.Imported != 2 || len(imported) != 2 || imported[0].Number != "A-1" || imported[0].Total != 10.5 || imported[1].Quantity != 7 {
		t.Errorf("imported %d: %+v", result.Imported, imported)
	}

	failedRows := map[int]string{}
	for _, f := range result.Failures {
		failedRows[f.Row] = f.Column
	}
	for _, row := range []int{3, 4, 6} {
		if _, ok := failedRows[row]; !ok {
			t.Errorf("row %d didn't fail; failures: %+v", row, result.Failures)
		}
	}
	if failedRows[4] != "quantity" {
		t.Errorf("row 4 failed on %q, want quantity", failedRows[4])
	}

	var failures *excel.FailuresError
	if !errors.As(result.Err(), &failures) || failures.StatusCode() != http.StatusUnprocessableEntity {
		t.Fatalf("Err() = %v, want a FailuresError", result.Err())
	}
	if messages := failures.ValidationErrors().Messages("rows.4.quantity"); len(messages) == 0 || !strings.HasPrefix(messages[0], "Row 4:") {
		t.Errorf("got messages %v for rows.4.quantity", messages)
	}
}

func TestImportHandsRowsOverInChunks(t *testing.T) {
	client := newApp(t)

	var sizes []int
	src := excel.FromReader(strings.NewReader("name\na\nb\nc\nd\ne\n"))
	result, err := excel.Import(client.Context(), src, excel.Options{ChunkSize: 2},
		func(ctx context.Context, rows []map[string]string) error {
			sizes = append(sizes, len(rows))
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 5 || !slices.Equal(sizes, []int{2, 2, 1}) {
		t.Errorf("imported %d in chunks %v", result.Imported, sizes)
	}
}

func TestImportRunsACustomValidateFunction(t *testing.T) {
	client := newApp(t)

	opts := excel.Options{Validate: func(ctx context.Context, row excel.Row) (validation.Errors, error) {
		var failed validation.Errors
		if !strings.Contains(row.Get("email"), "@") {
			failed.Add("email", "The email must contain an @.")
		}
		return failed, nil
	}}
	src := excel.FromReader(strings.NewReader("name,email\nTaylor,taylor@example.com\nPat,nope\n"))
	result, err := excel.ToTable(client.Context(), src, opts, "contacts", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 || len(result.Failures) != 1 || result.Failures[0].Row != 3 || result.Failures[0].Values["name"] != "Pat" {
		t.Errorf("got %+v", result)
	}
	client.AssertDatabaseHas("contacts", db.Values{"name": "Taylor", "email": "taylor@example.com"})
	client.AssertDatabaseCount("contacts", 1)
}

func TestToModelsInsertsValidRowsAndStopsOnFailureWhenAsked(t *testing.T) {
	client := newApp(t)

	src := excel.FromReader(strings.NewReader("number,customer,quantity,total\nA-1,Ada,1,10\nA-2,Grace,two,20\nA-3,Linus,3,30\n"))
	result, err := excel.ToModels[Order](client.Context(), src, excel.Options{StopOnFailure: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Imported != 1 || len(result.Failures) != 1 {
		t.Errorf("got %+v", result)
	}
	client.AssertDatabaseHas("orders", db.Values{"number": "A-1", "customer": "Ada", "quantity": 1})
	client.AssertDatabaseCount("orders", 1)
}

func TestAllOrNothingRollsBackWhenAnyRowFails(t *testing.T) {
	client := newApp(t)

	src := excel.FromReader(strings.NewReader("number,customer,quantity,total\nA-1,Ada,1,10\nA-2,Grace,two,20\n"))
	result, err := excel.ToModels[Order](client.Context(), src, excel.Options{AllOrNothing: true, ChunkSize: 1})

	var failures *excel.FailuresError
	if !errors.As(err, &failures) || len(failures.Failures) != 1 || failures.Failures[0].Row != 3 {
		t.Fatalf("got %v, want a FailuresError for row 3", err)
	}
	if result.Imported != 0 {
		t.Errorf("Imported = %d after a rollback", result.Imported)
	}
	client.AssertDatabaseCount("orders", 0)
}

func TestAnErrorFromTheHandlerStopsTheImport(t *testing.T) {
	client := newApp(t)
	boom := errors.New("boom")

	src := excel.FromReader(strings.NewReader("name\na\nb\n"))
	_, err := excel.Import(client.Context(), src, excel.Options{}, func(ctx context.Context, rows []excel.Row) error {
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v, want boom", err)
	}
}

func TestImportingFromADisk(t *testing.T) {
	client := newApp(t)

	if err := storage.Use("local").Put(client.Context(), "imports/contacts.csv", []byte("Name,E-mail\nTaylor,taylor@example.com\n")); err != nil {
		t.Fatal(err)
	}
	result, err := excel.ToTable(client.Context(), excel.FromDisk(nil, "imports/contacts.csv"), excel.Options{}, "contacts",
		func(row excel.Row) db.Values {
			return db.Values{"name": row.Get("name"), "email": row.Get("e_mail")}
		})
	if err != nil || result.Imported != 1 {
		t.Fatalf("got %+v, %v", result, err)
	}
	client.AssertDatabaseHas("contacts", db.Values{"name": "Taylor", "email": "taylor@example.com"})
}

func TestImportingAnUpload(t *testing.T) {
	client := newApp(t)

	client.Upload("/orders/import", nil, webtest.File{
		Field:   "file",
		Name:    "orders.csv",
		Content: []byte("number,customer,quantity,total\nA-1,Ada,1,10\nA-2,Grace,2,20\n"),
	}).AssertOK()

	client.AssertDatabaseCount("orders", 2)
	client.AssertDatabaseHas("orders", db.Values{"number": "A-2", "customer": "Grace"})
}

func TestAMissingUploadIsUnprocessable(t *testing.T) {
	client := newApp(t)

	_, err := excel.ToModels[Order](client.Context(), excel.FromUpload(nil), excel.Options{})
	if !errors.Is(err, excel.ErrNoFile) || excel.ErrNoFile.StatusCode() != http.StatusUnprocessableEntity {
		t.Fatalf("got %v, want ErrNoFile", err)
	}
}

func TestAFileWithoutAHeadingRowFails(t *testing.T) {
	client := newApp(t)

	_, err := excel.Import(client.Context(), excel.FromReader(strings.NewReader("")), excel.Options{},
		func(context.Context, []excel.Row) error { return nil })
	var problem *excel.Error
	if !errors.As(err, &problem) {
		t.Fatalf("got %v, want an excel.Error", err)
	}
}

func TestImportRejectsUnsupportedRowTypes(t *testing.T) {
	client := newApp(t)

	_, err := excel.Import(client.Context(), excel.FromReader(strings.NewReader("a\n1\n")), excel.Options{},
		func(context.Context, []int) error { return nil })
	if err == nil {
		t.Fatal("importing into int succeeded")
	}
}

func TestXLSXRoundTrip(t *testing.T) {
	client := newApp(t)
	createOrders(t, client,
		Order{Number: "A-1", Customer: "Ada Lovelace", Quantity: 3, Total: 19.99},
		Order{Number: "A-2", Customer: "Grace Hopper", Quantity: 12, Total: 250},
	)

	export := excel.FromQuery(model.Query[Order]()).
		WithTitle("Orders: 2026").
		WithHeadings("Order Number", "Customer", "Quantity", "Total").
		WithMap(func(o Order) []any { return []any{o.Number, o.Customer, o.Quantity, o.Total} }).
		WithWidth("B", 30)

	var file bytes.Buffer
	if err := excel.Write(client.Context(), &file, export, excel.XLSX); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(file.Bytes(), []byte("PK")) {
		t.Fatal("the XLSX file isn't a ZIP archive")
	}

	var rows []OrderRow
	result, err := excel.Import(client.Context(), excel.FromReader(&file), excel.Options{},
		func(ctx context.Context, chunk []OrderRow) error {
			rows = append(rows, chunk...)
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if result.Failed() {
		t.Fatalf("failures: %v", result.Summary())
	}
	want := []OrderRow{
		{Number: "A-1", Customer: "Ada Lovelace", Quantity: 3, Total: 19.99},
		{Number: "A-2", Customer: "Grace Hopper", Quantity: 12, Total: 250},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("got %+v, want %+v", rows, want)
	}
}

func TestXLSXWorkbooksWithSeveralSheets(t *testing.T) {
	client := newApp(t)

	export := excel.Sheets(
		excel.FromSlice([][]any{{"a"}}).WithTitle("First").WithHeadings("Letter"),
		excel.FromSlice([][]any{{"b"}, {"c"}}).WithTitle("Second").WithHeadings("Letter").WithFormat("A", excel.FormatText),
	)
	path := filepath.Join(t.TempDir(), "letters.xlsx")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := excel.Write(client.Context(), out, export, excel.XLSX); err != nil {
		t.Fatal(err)
	}
	out.Close()

	var letters []string
	for row, err := range excel.Rows(client.Context(), excel.FromFile(path), excel.Options{Sheet: "Second"}) {
		if err != nil {
			t.Fatal(err)
		}
		letters = append(letters, row.Get("letter"))
	}
	if !slices.Equal(letters, []string{"b", "c"}) {
		t.Errorf("got %v from the second sheet", letters)
	}

	_, err = excel.Import(client.Context(), excel.FromFile(path), excel.Options{Sheet: "Missing"},
		func(context.Context, []excel.Row) error { return nil })
	var problem *excel.Error
	if !errors.As(err, &problem) {
		t.Errorf("got %v for a missing sheet, want an excel.Error", err)
	}
}

func TestDownloadingAnXLSX(t *testing.T) {
	client := newApp(t)
	createOrders(t, client, Order{Number: "A-1", Customer: "Ada", Quantity: 1, Total: 10})

	res := client.Get("/orders/export.xlsx").
		AssertOK().
		AssertDownload("orders.xlsx").
		AssertHeaderContains("Content-Type", "spreadsheetml")

	var numbers []string
	for row, err := range excel.Rows(client.Context(), excel.FromReader(strings.NewReader(res.Body)), excel.Options{}) {
		if err != nil {
			t.Fatal(err)
		}
		numbers = append(numbers, row.Get("number"))
	}
	if !slices.Equal(numbers, []string{"A-1"}) {
		t.Errorf("got %v", numbers)
	}
}

func TestTheImportCommand(t *testing.T) {
	client := newApp(t)

	path := filepath.Join(t.TempDir(), "contacts.csv")
	if err := os.WriteFile(path, []byte("Name,Email\nTaylor,taylor@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client.Command("excel:import " + path + " contacts").
		AssertSuccessful().
		AssertErrorOutputContains("Imported 1 rows into contacts.")
	client.AssertDatabaseHas("contacts", db.Values{"email": "taylor@example.com"})
}
