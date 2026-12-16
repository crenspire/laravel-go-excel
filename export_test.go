package excel_test

import (
	"bytes"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/storage"

	"github.com/crenspire/laravel-go-excel"
)

func TestFormatOfChoosesTheFormatByExtension(t *testing.T) {
	cases := map[string]excel.Format{
		"orders.xlsx": excel.XLSX,
		"ORDERS.XLSX": excel.XLSX,
		"orders.csv":  excel.CSV,
		"orders.txt":  excel.CSV,
		"orders.tsv":  excel.TSV,
	}
	for name, want := range cases {
		got, err := excel.FormatOf(name)
		if err != nil || got != want {
			t.Errorf("FormatOf(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := excel.FormatOf("orders.pdf"); err == nil {
		t.Error("FormatOf(orders.pdf) succeeded, want an error")
	}
}

func TestWritingASliceAsCSV(t *testing.T) {
	client := newApp(t)

	type line struct {
		Name    string  `excel:"Full Name"`
		Email   string  `json:"email"`
		Balance float64 `json:"balance"`
		Secret  string  `excel:"-"`
		Joined  time.Time
		Nick    *string
	}
	joined := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	nick := "tay"
	export := excel.FromSlice([]line{
		{Name: "Taylor Otwell", Email: "taylor@example.com", Balance: 12.5, Secret: "x", Joined: joined, Nick: &nick},
		{Name: "O'Brien, Pat", Email: "pat@example.com", Balance: -3},
	})

	var out bytes.Buffer
	if err := excel.Write(client.Context(), &out, export, excel.CSV); err != nil {
		t.Fatal(err)
	}

	want := "Full Name,email,balance,Joined,Nick\n" +
		"Taylor Otwell,taylor@example.com,12.5,2026-03-04 05:06:07,tay\n" +
		"\"O'Brien, Pat\",pat@example.com,-3,,\n"
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
}

func TestHeadingsMapAndDelimiterAndBOM(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{
		"EXCEL_CSV_DELIMITER": ";",
		"EXCEL_CSV_BOM":       "true",
	}))

	export := excel.FromSlice([]int{1, 2}).
		WithHeadings("N", "Double").
		WithMap(func(n int) []any { return []any{n, n * 2} })

	var out bytes.Buffer
	if err := excel.Write(client.Context(), &out, export, excel.CSV); err != nil {
		t.Fatal(err)
	}
	if want := "\uFEFFN;Double\n1;2\n2;4\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestATableWithoutHeadings(t *testing.T) {
	client := newApp(t)

	export := excel.FromSlice([][]any{{"a", 1}, {"b", true}}).WithHeadings()

	var out bytes.Buffer
	if err := excel.Write(client.Context(), &out, export, excel.TSV); err != nil {
		t.Fatal(err)
	}
	if want := "a\t1\nb\ttrue\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestDownloadingAQueryStreamsItInChunks(t *testing.T) {
	client := newApp(t, laraveltest.Env(map[string]string{"EXCEL_CHUNK_SIZE": "2"}))
	createOrders(t, client,
		Order{Number: "A-1", Customer: "Ada", Quantity: 1, Total: 10},
		Order{Number: "A-2", Customer: "Grace", Quantity: 2, Total: 20.5},
		Order{Number: "A-3", Customer: "Linus", Quantity: 3, Total: 30},
		Order{Number: "A-4", Customer: "Ken", Quantity: 4, Total: 40},
		Order{Number: "A-5", Customer: "Rob", Quantity: 5, Total: 50},
	)

	res := client.Get("/orders/export.csv").
		AssertOK().
		AssertDownload("orders.csv").
		AssertHeaderContains("Content-Type", "text/csv")

	want := "Number,Customer,Total\nA-1,Ada,10\nA-2,Grace,20.5\nA-3,Linus,30\nA-4,Ken,40\nA-5,Rob,50\n"
	if res.Body != want {
		t.Errorf("got\n%s\nwant\n%s", res.Body, want)
	}
}

func TestQueryExportsKeepTheirOrderWhenAsked(t *testing.T) {
	client := newApp(t)
	createOrders(t, client,
		Order{Number: "B", Customer: "x", Quantity: 1},
		Order{Number: "C", Customer: "x", Quantity: 1},
		Order{Number: "A", Customer: "x", Quantity: 1},
	)

	export := excel.FromQuery(model.Query[Order]().OrderBy("number")).
		InQueryOrder().
		WithHeadings().
		WithMap(func(o Order) []any { return []any{o.Number} })
	export.ChunkSize = 2

	var out bytes.Buffer
	if err := excel.Write(client.Context(), &out, export, excel.CSV); err != nil {
		t.Fatal(err)
	}
	if want := "A\nB\nC\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

func TestStoringAnExportOnADisk(t *testing.T) {
	client := newApp(t)
	createOrders(t, client, Order{Number: "A-1", Customer: "Ada", Quantity: 1, Total: 10})

	export := excel.FromQuery(model.Query[Order]()).WithHeadings("Number").
		WithMap(func(o Order) []any { return []any{o.Number} })

	if err := excel.Store(client.Context(), export, nil, "exports/orders.csv"); err != nil {
		t.Fatal(err)
	}
	client.Disk("local").AssertContents("exports/orders.csv", "Number\nA-1\n")

	if err := excel.Store(client.Context(), export, storage.Use("local"), "exports/orders.xlsx"); err != nil {
		t.Fatal(err)
	}
	client.Disk("local").AssertExists("exports/orders.xlsx")
}

func TestAFailingSourceFailsTheExportAndStoresNothing(t *testing.T) {
	client := newApp(t)
	boom := errors.New("boom")

	var seq iter.Seq2[string, error] = func(yield func(string, error) bool) {
		if yield("first", nil) {
			yield("", boom)
		}
	}
	export := excel.FromSeq(seq).WithMap(func(s string) []any { return []any{s} })

	err := excel.Store(client.Context(), export, nil, "exports/broken.csv")
	if !errors.Is(err, boom) {
		t.Fatalf("got %v, want boom", err)
	}
	client.Disk("local").AssertMissing("exports/broken.csv")
}

func TestCSVCantHoldSeveralSheets(t *testing.T) {
	client := newApp(t)

	export := excel.Sheets(excel.FromSlice([][]any{{1}}), excel.FromSlice([][]any{{2}}))
	var out bytes.Buffer
	err := excel.Write(client.Context(), &out, export, excel.CSV)
	if err == nil || !strings.Contains(err.Error(), "one sheet") {
		t.Fatalf("got %v, want an error about one sheet", err)
	}
}

func TestInvalidSettingsStopTheApplication(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"chunk size": {"EXCEL_CHUNK_SIZE": "0"},
		"delimiter":  {"EXCEL_CSV_DELIMITER": ";;"},
		"disk":       {"EXCEL_DISK": "nowhere"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := laravel.New(laravel.Options{
				Config:   laraveltest.Config(),
				Env:      config.NewEnv(env),
				Packages: []laravel.Package{excel.New()},
			})
			if err == nil {
				t.Fatalf("the application started with %v", env)
			}
		})
	}
}
