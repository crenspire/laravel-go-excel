package excel_test

import (
	"context"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/schema"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/crenspire/laravel-go-excel"
)

// Order is a test-only model.
type Order struct {
	ID        int64     `json:"id"`
	Number    string    `json:"number"`
	Customer  string    `json:"customer"`
	Quantity  int       `json:"quantity"`
	Total     float64   `json:"total"`
	CreatedAt time.Time `json:"created_at" excel:"-"`
	UpdatedAt time.Time `json:"updated_at" excel:"-"`
}

// OrderRow is an imported order, validated with the framework's rules.
type OrderRow struct {
	Number   string  `json:"number" excel:"Order Number"`
	Customer string  `json:"customer"`
	Quantity int     `json:"quantity"`
	Total    float64 `json:"total"`
}

func (o *OrderRow) Rules() validation.Rules {
	return validation.For(o,
		rule.Field(&o.Number, rule.Required),
		rule.Field(&o.Customer, rule.Required),
		rule.Field(&o.Quantity, rule.Min(1)),
	)
}

var testMigrations = []db.Migration{
	{Name: "2026_01_01_000001_create_orders_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "orders", func(table *schema.Blueprint) {
			table.ID()
			table.String("number")
			table.String("customer")
			table.Integer("quantity")
			table.Float("total")
			table.Timestamps()
		})
	}},
	{Name: "2026_01_01_000002_create_contacts_table", Run: func(ctx context.Context) error {
		return schema.Create(ctx, "contacts", func(table *schema.Blueprint) {
			table.ID()
			table.String("name")
			table.String("email")
		})
	}},
}

func newApp(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	return newAppWith(t, nil, with...)
}

func newAppWith(t testing.TB, configure func(cfg *excel.Config), with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()

	with = append([]laraveltest.Option{
		laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}),
		laraveltest.RefreshDatabase,
		laraveltest.FakeDisk("local"),
	}, with...)

	var configures []func(cfg *excel.Config)
	if configure != nil {
		configures = append(configures, configure)
	}

	return laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver},
		Packages:   []laravel.Package{excel.New(configures...)},
		Migrations: testMigrations,
		Routes: laravel.Routes{
			Web: func(route *routing.Router, _ *config.Config) {
				route.Get("/orders/export.csv", func(r *web.Request) *web.Response {
					return excel.Download(r, excel.FromQuery(model.Query[Order]()).
						WithHeadings("Number", "Customer", "Total").
						WithMap(func(o Order) []any { return []any{o.Number, o.Customer, o.Total} }),
						"orders.csv")
				})
				route.Get("/orders/export.xlsx", func(r *web.Request) *web.Response {
					return excel.Download(r, excel.FromQuery(model.Query[Order]()), "orders.xlsx")
				})
				route.Post("/orders/import", func(r *web.Request) *web.Response {
					var form struct {
						File *web.Upload `json:"file"`
					}
					if err := r.BindInto(&form); err != nil {
						return web.Fail(err)
					}
					result, err := excel.ToModels[Order](r, excel.FromUpload(form.File), excel.Options{})
					if err != nil {
						return web.Fail(err)
					}
					return web.JSON(map[string]int{"imported": result.Imported, "failures": len(result.Failures)})
				})
			},
		},
	}, with...)
}

func createOrders(t testing.TB, client *laraveltest.Client, orders ...Order) {
	t.Helper()

	if err := model.InsertMany(client.Context(), orders); err != nil {
		t.Fatal(err)
	}
}
