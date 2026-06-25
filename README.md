# gsheets-orm

A type-safe, generic ORM for Google Sheets written in Go 1.26.

Structs map to sheet tabs; struct fields map to spreadsheet columns via
`sheet` tags.  All network access goes through the official
[Google Sheets v4 API](https://pkg.go.dev/google.golang.org/api/sheets/v4).

---

## Quick start

```go
import "github.com/example/gsheets-orm/orm"

// 1. Define your model
type Product struct {
    ID       int     `sheet:"ID,pk"`
    Name     string  `sheet:"Name"`
    Price    float64 `sheet:"Price"`
    InStock  bool    `sheet:"InStock,omitempty"`
}

// 2. Connect
db, _ := orm.NewWithServiceAccount(ctx, "credentials.json", "SPREADSHEET_ID")

// 3. Get a typed table
products, _ := orm.Table[Product](db, "Products")

// 4. Bootstrap headers (idempotent)
products.EnsureHeaders(ctx)

// 5. Insert
products.Insert(ctx, Product{ID: 1, Name: "Widget", Price: 9.99, InStock: true})

// 6. Query
cheap, _ := orm.NewQuery(products).
    Filter(func(p Product) bool { return p.Price < 20 }).
    SortBy(func(a, b Product) bool { return a.Price < b.Price }).
    Limit(10).
    Exec(ctx)

// 7. Update
products.UpdateByPK(ctx, "1", func(p Product) Product {
    p.Price = 7.99
    return p
})

// 8. Delete
products.DeleteByPK(ctx, "1")
```

---

## Struct tags

| Tag part    | Effect                                       |
|-------------|----------------------------------------------|
| `sheet:"Header"` | Maps field to the column with this header |
| `,pk`       | Marks this field as the primary key          |
| `,omitempty`| Skips writing when the Go value is zero      |
| `sheet:"-"` | Excludes the field from all sheet operations |

---

## API reference

### Connection

```go
// Service-account (recommended for servers/CI)
db, err := orm.NewWithServiceAccount(ctx, "key.json", spreadsheetID)

// OAuth2 (interactive CLI)
db, err := orm.NewWithOAuth(ctx, orm.OAuthConfig{
    ClientID:     "...",
    ClientSecret: "...",
    RedirectURL:  "urn:ietf:wg:oauth:2.0:oob",
    TokenFile:    "token.json",
}, spreadsheetID)

// Bring your own *sheets.Service
db := orm.New(svc, spreadsheetID)
```

### Table handle

```go
tbl, err := orm.Table[T](db, "SheetTabName")
```

### CRUD

| Method | Description |
|--------|-------------|
| `EnsureHeaders(ctx)` | Write header row if missing (idempotent) |
| `Insert(ctx, records...)` | Append one or more rows |
| `FindAll(ctx)` | Return all rows |
| `FindOne(ctx, pred)` | First row matching pred |
| `FindByPK(ctx, pkValue)` | Lookup by primary key |
| `Where(ctx, pred)` | All rows matching pred |
| `Update(ctx, pred, transform)` | Update matching rows in one batch call |
| `UpdateByPK(ctx, pk, transform)` | Update single row by PK |
| `Upsert(ctx, record)` | Insert or replace by PK |
| `Delete(ctx, pred)` | Delete matching rows |
| `DeleteByPK(ctx, pk)` | Delete single row by PK |
| `Count(ctx)` | Count of data rows |
| `Exists(ctx, pred)` | True if any row matches pred |

### Query builder

```go
results, err := orm.NewQuery(tbl).
    Filter(func(t T) bool { ... }).   // AND-ed predicates
    SortBy(func(a, b T) bool { ... }). // stable sort
    Offset(10).
    Limit(5).
    Exec(ctx)

first, err := orm.NewQuery(tbl).Filter(...).First(ctx)
count, err := orm.NewQuery(tbl).Filter(...).CountQ(ctx)
```

### Aggregates

```go
// Sum any numeric field by name
total, err := orm.Sum[T, float64](ctx, query, "Salary")
```

### Batch writes

```go
b := orm.NewBatch(db)
b.Set("Sheet1", "A1", [][]interface{}{{"value"}})
b.Set("Sheet1", "B1", [][]interface{}{{"other"}})
b.Flush(ctx) // single API round-trip
```

---

## Supported field types

| Go type             | Sheet cell format         |
|---------------------|---------------------------|
| `string`            | Raw text                  |
| `bool`              | `true` / `false`          |
| `int`, `int64`, …   | Decimal integer           |
| `uint`, `uint64`, … | Decimal unsigned integer  |
| `float32`, `float64`| Decimal (no trailing zeros)|
| `time.Time`         | RFC 3339                  |
| `*T` (pointer)      | Same as T, empty = nil    |

---

## Setup: Google Cloud

1. Create a project at <https://console.cloud.google.com>.
2. Enable **Google Sheets API**.
3. Create a **Service Account**, download the JSON key → `credentials.json`.
4. Share your spreadsheet with the service account email (Editor role).

---

## Running the tests

Unit tests run without any Google credentials:

```bash
go test ./orm/...
```

Integration tests are skipped by default; set up credentials and uncomment
`t.Skip(...)` in `orm_test.go` to run them against a real spreadsheet.

---

## Project layout

```
gsheets-orm/
├── go.mod
├── orm/
│   ├── orm.go      – Core DB, Sheet[T], CRUD, marshal/unmarshal
│   ├── auth.go     – Service-account & OAuth2 helpers
│   ├── query.go    – Composable Query[T] builder + Sum aggregate
│   ├── batch.go    – Batch write buffer
│   └── orm_test.go – Unit tests (no network required)
└── example/
    └── main.go     – Full runnable demo
```
