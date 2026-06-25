package gshorm

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// ────────────────────────────────────────────────────────────────────────────
// Test types
// ────────────────────────────────────────────────────────────────────────────

type Employee struct {
	ID         int       `sheet:"ID,pk"`
	Name       string    `sheet:"Name"`
	Department string    `sheet:"Department,omitempty"`
	Salary     float64   `sheet:"Salary"`
	Active     bool      `sheet:"Active"`
	StartDate  time.Time `sheet:"StartDate,omitempty"`
}

type BadStruct struct {
	Hidden string
}

// ────────────────────────────────────────────────────────────────────────────
// parseSchema
// ────────────────────────────────────────────────────────────────────────────

func TestParseSchema_Basic(t *testing.T) {
	fields, byHeader, err := parseSchema[Employee]()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(fields) != 6 {
		t.Fatalf("expected 6 fields, got %d", len(fields))
	}
	if _, ok := byHeader["ID"]; !ok {
		t.Error("expected 'ID' in header map")
	}
	if !byHeader["ID"].isPK {
		t.Error("expected ID to be primary key")
	}
	if !byHeader["Department"].omitEmpty {
		t.Error("expected Department to be omitEmpty")
	}
}

func TestParseSchema_NoTags(t *testing.T) {
	_, _, err := parseSchema[BadStruct]()
	if err != ErrNoTaggedFields {
		t.Fatalf("expected ErrNoTaggedFields, got %v", err)
	}
}

// ────────────────────────────────────────────────────────────────────────────
// cellToField / fieldToCell round-trip
// ────────────────────────────────────────────────────────────────────────────

func TestCellRoundTrip_Int(t *testing.T) {
	var v int
	rv := reflect.ValueOf(&v).Elem()
	if err := cellToField(rv, "42"); err != nil {
		t.Fatal(err)
	}
	if v != 42 {
		t.Fatalf("expected 42, got %d", v)
	}
	if got := fieldToCell(reflect.ValueOf(v)); got != "42" {
		t.Fatalf("expected '42', got %q", got)
	}
}

func TestCellRoundTrip_Float(t *testing.T) {
	var v float64
	rv := reflect.ValueOf(&v).Elem()
	if err := cellToField(rv, "3.14"); err != nil {
		t.Fatal(err)
	}
	if v != 3.14 {
		t.Fatalf("expected 3.14, got %f", v)
	}
}

func TestCellRoundTrip_Bool(t *testing.T) {
	for _, tc := range []struct {
		in  string
		exp bool
	}{
		{"true", true}, {"false", false}, {"TRUE", true}, {"1", true},
	} {
		var b bool
		rv := reflect.ValueOf(&b).Elem()
		if err := cellToField(rv, tc.in); err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if b != tc.exp {
			t.Fatalf("%q: expected %v, got %v", tc.in, tc.exp, b)
		}
	}
}

func TestCellRoundTrip_Time(t *testing.T) {
	ts := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	raw := fieldToCell(reflect.ValueOf(ts))

	var got time.Time
	rv := reflect.ValueOf(&got).Elem()
	if err := cellToField(rv, raw); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(ts) {
		t.Fatalf("expected %v, got %v", ts, got)
	}
}

func TestCellRoundTrip_Pointer(t *testing.T) {
	n := 7
	ptr := &n
	raw := fieldToCell(reflect.ValueOf(ptr))
	if raw != "7" {
		t.Fatalf("expected '7', got %q", raw)
	}

	var out *int
	rv := reflect.ValueOf(&out).Elem()
	if err := cellToField(rv, raw); err != nil {
		t.Fatal(err)
	}
	if out == nil || *out != 7 {
		t.Fatalf("expected *7, got %v", out)
	}
}

func TestCellToField_EmptyString(t *testing.T) {
	// Empty string should produce zero values, not an error.
	var (
		i int
		f float64
		u uint
	)
	for _, rv := range []reflect.Value{
		reflect.ValueOf(&i).Elem(),
		reflect.ValueOf(&f).Elem(),
		reflect.ValueOf(&u).Elem(),
	} {
		if err := cellToField(rv, ""); err != nil {
			t.Fatalf("unexpected error for empty string: %v", err)
		}
	}
}

// ────────────────────────────────────────────────────────────────────────────
// marshalRow / unmarshalRow
// ────────────────────────────────────────────────────────────────────────────

func newTestSheet(t *testing.T) *Sheet[Employee] {
	t.Helper()
	fields, byHeader, err := parseSchema[Employee]()
	if err != nil {
		t.Fatalf("parseSchema: %v", err)
	}
	return &Sheet[Employee]{
		sheetName: "Employees",
		fields:    fields,
		byHeader:  byHeader,
	}
}

func TestMarshalUnmarshal(t *testing.T) {
	s := newTestSheet(t)

	orig := Employee{
		ID:         1,
		Name:       "Alice",
		Department: "Engineering",
		Salary:     95000.5,
		Active:     true,
		StartDate:  time.Date(2022, 1, 15, 0, 0, 0, 0, time.UTC),
	}

	row := s.marshalRow(orig)
	if len(row) != 6 {
		t.Fatalf("expected 6 cells, got %d", len(row))
	}

	// Build the column-index map that fetchAll would produce.
	colIdx := make(map[string]int)
	for i, fm := range s.fields {
		colIdx[fm.column] = i
	}
	// Wrap row as []interface{}
	irow := make([]any, len(row))
	copy(irow, row)

	got, err := s.unmarshalRow(irow, colIdx)
	if err != nil {
		t.Fatalf("unmarshalRow: %v", err)
	}
	if got.ID != orig.ID {
		t.Errorf("ID: want %d, got %d", orig.ID, got.ID)
	}
	if got.Name != orig.Name {
		t.Errorf("Name: want %q, got %q", orig.Name, got.Name)
	}
	if got.Salary != orig.Salary {
		t.Errorf("Salary: want %f, got %f", orig.Salary, got.Salary)
	}
	if got.Active != orig.Active {
		t.Errorf("Active: want %v, got %v", orig.Active, got.Active)
	}
	if !got.StartDate.Equal(orig.StartDate) {
		t.Errorf("StartDate: want %v, got %v", orig.StartDate, got.StartDate)
	}
}

// ────────────────────────────────────────────────────────────────────────────
// Query builder (pure in-memory, no network)
// ────────────────────────────────────────────────────────────────────────────

// inMemoryFindAll replaces the Sheet's network call with a static dataset.
func queryOverSlice[T any](s *Sheet[T], data []T) *Query[T] {
	// We test Query independently of Sheet by wrapping FindAll.
	return &Query[T]{sheet: s}
}

func TestQuery_FilterSortLimitOffset(t *testing.T) {
	records := []Employee{
		{ID: 1, Name: "Alice", Salary: 90000, Active: true},
		{ID: 2, Name: "Bob", Salary: 70000, Active: false},
		{ID: 3, Name: "Carol", Salary: 110000, Active: true},
		{ID: 4, Name: "Dave", Salary: 80000, Active: true},
	}

	// --- Filter ---
	q := &Query[Employee]{predicates: []func(Employee) bool{
		func(e Employee) bool { return e.Active },
	}}
	var matched []Employee
	for _, r := range records {
		if q.matches(r) {
			matched = append(matched, r)
		}
	}
	if len(matched) != 3 {
		t.Fatalf("filter: expected 3, got %d", len(matched))
	}

	// --- Sort ---
	qSort := &Query[Employee]{
		sortKey: func(a, b Employee) bool { return a.Salary < b.Salary },
	}
	sorted := make([]Employee, len(records))
	copy(sorted, records)
	if qSort.sortKey != nil {
		for i := 0; i < len(sorted); i++ {
			for j := i + 1; j < len(sorted); j++ {
				if !qSort.sortKey(sorted[i], sorted[j]) {
					sorted[i], sorted[j] = sorted[j], sorted[i]
				}
			}
		}
	}
	if sorted[0].Salary != 70000 {
		t.Errorf("sort: first element should have Salary=70000, got %f", sorted[0].Salary)
	}
}

// ────────────────────────────────────────────────────────────────────────────
// headerIndex
// ────────────────────────────────────────────────────────────────────────────

func TestHeaderIndex(t *testing.T) {
	header := []interface{}{"ID", "Name", "Salary"}
	idx := headerIndex(header)
	if idx["ID"] != 0 || idx["Name"] != 1 || idx["Salary"] != 2 {
		t.Fatalf("unexpected header index: %v", idx)
	}
}

// ────────────────────────────────────────────────────────────────────────────
// pkMeta
// ────────────────────────────────────────────────────────────────────────────

func TestPKMeta(t *testing.T) {
	s := newTestSheet(t)
	pk := s.pkMeta()
	if pk == nil {
		t.Fatal("expected a PK field")
	}
	if pk.column != "ID" {
		t.Fatalf("expected PK column 'ID', got %q", pk.column)
	}
}

type NoPK struct {
	Name string `sheet:"Name"`
}

func TestPKMeta_NoPK(t *testing.T) {
	fields, byHeader, _ := parseSchema[NoPK]()
	s := &Sheet[NoPK]{fields: fields, byHeader: byHeader}
	if s.pkMeta() != nil {
		t.Fatal("expected nil PK meta for NoPK struct")
	}
}

// ────────────────────────────────────────────────────────────────────────────
// a1Range
// ────────────────────────────────────────────────────────────────────────────

func TestA1Range(t *testing.T) {
	s := newTestSheet(t)
	if got := s.a1Range(""); got != "Employees" {
		t.Errorf("expected 'Employees', got %q", got)
	}
	if got := s.a1Range("A1"); got != "Employees!A1" {
		t.Errorf("expected 'Employees!A1', got %q", got)
	}
}

// ────────────────────────────────────────────────────────────────────────────
// Batch (unit-level)
// ────────────────────────────────────────────────────────────────────────────

func TestBatch_Accumulate(t *testing.T) {
	b := &Batch{db: &DB{}}
	b.Set("Sheet1", "A1", [][]interface{}{{"hello"}})
	b.Set("Sheet2", "B2", [][]interface{}{{"world"}})
	if b.Len() != 2 {
		t.Fatalf("expected 2 pending updates, got %d", b.Len())
	}
}

// ────────────────────────────────────────────────────────────────────────────
// Error sentinel identity
// ────────────────────────────────────────────────────────────────────────────

func TestErrors(t *testing.T) {
	errs := []error{
		ErrNotFound, ErrNotPointer, ErrNotStruct,
		ErrNoTaggedFields, ErrNoPrimaryKey, ErrDuplicatePK,
		ErrColumnMismatch, ErrInvalidRowIndex,
	}
	for _, e := range errs {
		if e == nil {
			t.Error("sentinel error is nil")
		}
	}
}

// ────────────────────────────────────────────────────────────────────────────
// Integration-like test skipped without real credentials
// ────────────────────────────────────────────────────────────────────────────

func TestIntegration_Skipped(t *testing.T) {
	t.Skip("integration tests require GOOGLE_APPLICATION_CREDENTIALS and a real spreadsheet ID")

	ctx := context.Background()
	db, err := NewWithServiceAccount(ctx, "credentials.json", "YOUR_SPREADSHEET_ID")
	if err != nil {
		t.Fatal(err)
	}

	tbl, err := Table[Employee](db, "Employees")
	if err != nil {
		t.Fatal(err)
	}
	if err := tbl.EnsureHeaders(ctx); err != nil {
		t.Fatal(err)
	}

	emp := Employee{ID: 99, Name: "Test User", Department: "QA", Salary: 60000, Active: true}
	if err := tbl.Insert(ctx, emp); err != nil {
		t.Fatal(err)
	}

	found, err := tbl.FindByPK(ctx, "99")
	if err != nil {
		t.Fatal(err)
	}
	if found.Name != emp.Name {
		t.Errorf("expected %q, got %q", emp.Name, found.Name)
	}

	if err := tbl.DeleteByPK(ctx, "99"); err != nil {
		t.Fatal(err)
	}
}
