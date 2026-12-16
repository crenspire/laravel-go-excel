package excel_test

import (
	"context"
	"errors"
	"testing"

	"go.laravel.com/eventtest"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"

	"github.com/crenspire/laravel-go-excel"
)

func withOrdersExport(cfg *excel.Config) {
	cfg.Exports = map[string]excel.ExportFunc{
		"orders": func(ctx context.Context, params map[string]string) (excel.Export, error) {
			return excel.FromQuery(model.Query[Order]().WhereEq("customer", params["customer"])).
				WithHeadings("Number").
				WithMap(func(o Order) []any { return []any{o.Number} }), nil
		},
		"broken": func(ctx context.Context, params map[string]string) (excel.Export, error) {
			return nil, errors.New("broken export")
		},
	}
}

func TestTheStoreExportJobStoresTheFileAndDispatchesAnEvent(t *testing.T) {
	client := newAppWith(t, withOrdersExport)
	createOrders(t, client,
		Order{Number: "A-1", Customer: "Ada", Quantity: 1},
		Order{Number: "A-2", Customer: "Grace", Quantity: 1},
		Order{Number: "A-3", Customer: "Ada", Quantity: 1},
	)
	dispatched := eventtest.New(client, eventtest.Only(excel.ExportStored{}))

	client.Attempt(excel.StoreExport{
		Export: "orders",
		Params: map[string]string{"customer": "Ada", "user_id": "7"},
		Path:   "exports/ada.csv",
	}).AssertSucceeded()

	client.Disk("local").AssertContents("exports/ada.csv", "Number\nA-1\nA-3\n")
	dispatched.AssertDispatched(func(e excel.ExportStored) bool {
		return e.Export == "orders" && e.Path == "exports/ada.csv" && e.Disk == "local" && e.Rows == 2 && e.Params["user_id"] == "7"
	})
}

func TestQueueDispatchesTheJob(t *testing.T) {
	client := newAppWith(t, withOrdersExport)
	queued := queuetest.New(client)

	if _, err := excel.Queue(client.Context(), excel.StoreExport{Export: "orders", Path: "exports/orders.xlsx"}); err != nil {
		t.Fatal(err)
	}
	queued.AssertPushed(func(job queuetest.Job[excel.StoreExport]) bool {
		return job.Job.Export == "orders" && job.Job.Path == "exports/orders.xlsx"
	})
}

func TestQueueRefusesUnknownExportsAndFormats(t *testing.T) {
	client := newAppWith(t, withOrdersExport)
	queued := queuetest.New(client)

	if _, err := excel.Queue(client.Context(), excel.StoreExport{Export: "missing", Path: "a.csv"}); err == nil {
		t.Error("queued an export that isn't registered")
	}
	if _, err := excel.Queue(client.Context(), excel.StoreExport{Export: "orders", Path: "a.pdf"}); err == nil {
		t.Error("queued an export to a .pdf")
	}
	queued.AssertNothingPushed()
}

func TestAFailingExportFailsTheJob(t *testing.T) {
	client := newAppWith(t, withOrdersExport)

	client.Attempt(excel.StoreExport{Export: "broken", Path: "exports/broken.csv"}).AssertFailed()
	client.Disk("local").AssertMissing("exports/broken.csv")
}

func TestTheFailedMethodDispatchesExportFailed(t *testing.T) {
	client := newAppWith(t, withOrdersExport)
	dispatched := eventtest.New(client, eventtest.Only(excel.ExportFailed{}))

	job := excel.StoreExport{Export: "broken", Path: "exports/broken.csv"}
	if err := job.Failed(client.Context(), errors.New("broken export")); err != nil {
		t.Fatal(err)
	}
	dispatched.AssertDispatched(func(e excel.ExportFailed) bool {
		return e.Export == "broken" && e.Error == "broken export"
	})
}
