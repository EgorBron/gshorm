// Package orm provides an ORM layer over Google Sheets.
// Structs map to sheets; fields map to columns via struct tags.
//
// Tag syntax:  `sheet:"ColumnHeader,omitempty"`
//
// Example:
//
//	type Product struct {
//	    ID    int     `sheet:"ID"`
//	    Name  string  `sheet:"Name"`
//	    Price float64 `sheet:"Price,omitempty"`
//	}
package gshorm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/sheets/v4"
)

// ────────────────────────────────────────────────────────────────────────────
// Sentinel errors
// ────────────────────────────────────────────────────────────────────────────

var (
	ErrNotFound        = errors.New("gsheets-orm: record not found")
	ErrNotPointer      = errors.New("gsheets-orm: destination must be a pointer")
	ErrNotStruct       = errors.New("gsheets-orm: destination must be a pointer to a struct")
	ErrNoTaggedFields  = errors.New("gsheets-orm: struct has no fields with `sheet:\"...\"` tags")
	ErrNoPrimaryKey    = errors.New("gsheets-orm: no field tagged with `sheet:\",pk\"`")
	ErrDuplicatePK     = errors.New("gsheets-orm: duplicate primary-key value")
	ErrColumnMismatch  = errors.New("gsheets-orm: header row does not match struct schema")
	ErrInvalidRowIndex = errors.New("gsheets-orm: row index out of range")
)

// ────────────────────────────────────────────────────────────────────────────
// Tag parsing
// ────────────────────────────────────────────────────────────────────────────

type fieldMeta struct {
	index     int    // struct field index
	column    string // spreadsheet column header
	omitEmpty bool
	isPK      bool
}

// parseSchema reflects on T and extracts column metadata.
// It returns ordered fieldMeta and a header→meta lookup.
func parseSchema[T any]() ([]fieldMeta, map[string]*fieldMeta, error) {
	var zero T
	rt := reflect.TypeOf(zero)
	if rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if rt.Kind() != reflect.Struct {
		return nil, nil, ErrNotStruct
	}

	var fields []fieldMeta
	byHeader := make(map[string]*fieldMeta)

	for i := range rt.NumField() {
		f := rt.Field(i)
		tag, ok := f.Tag.Lookup("sheet")
		if !ok || tag == "-" {
			continue
		}
		parts := strings.Split(tag, ",")
		col := strings.TrimSpace(parts[0])
		if col == "" {
			col = f.Name
		}
		meta := fieldMeta{
			index:  i,
			column: col,
		}
		for _, opt := range parts[1:] {
			switch strings.TrimSpace(opt) {
			case "omitempty":
				meta.omitEmpty = true
			case "pk":
				meta.isPK = true
			}
		}
		fields = append(fields, meta)
		byHeader[col] = &fields[len(fields)-1]
	}
	if len(fields) == 0 {
		return nil, nil, ErrNoTaggedFields
	}
	return fields, byHeader, nil
}

// ────────────────────────────────────────────────────────────────────────────
// Value ↔ cell conversion
// ────────────────────────────────────────────────────────────────────────────

// cellToField writes a raw cell string into a struct field.
func cellToField(rv reflect.Value, raw string) error {
	if !rv.CanSet() {
		return nil
	}
	raw = strings.TrimSpace(raw)

	switch rv.Kind() {
	case reflect.String:
		rv.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("bool parse %q: %w", raw, err)
		}
		rv.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if raw == "" {
			rv.SetInt(0)
			return nil
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("int parse %q: %w", raw, err)
		}
		rv.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if raw == "" {
			rv.SetUint(0)
			return nil
		}
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("uint parse %q: %w", raw, err)
		}
		rv.SetUint(n)
	case reflect.Float32, reflect.Float64:
		if raw == "" {
			rv.SetFloat(0)
			return nil
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("float parse %q: %w", raw, err)
		}
		rv.SetFloat(f)
	case reflect.Slice, reflect.Map:
		// JSON serialize
		if raw == "" {
			rv.Set(reflect.Zero(rv.Type()))
			return nil
		}
		if err := json.Unmarshal([]byte(raw), rv.Addr().Interface()); err != nil {
			return fmt.Errorf("json parse: %w", err)
		}
	case reflect.Struct:
		// Support time.Time via RFC3339
		if rv.Type() == reflect.TypeFor[time.Time]() {
			if raw == "" {
				rv.Set(reflect.Zero(rv.Type()))
				return nil
			}
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return fmt.Errorf("time parse %q: %w", raw, err)
			}
			rv.Set(reflect.ValueOf(t))
		} else {
			// JSON serialize
			if raw == "" {
				rv.Set(reflect.Zero(rv.Type()))
				return nil
			}
			if err := json.Unmarshal([]byte(raw), rv.Addr().Interface()); err != nil {
				return fmt.Errorf("json parse: %w", err)
			}
		}
	case reflect.Pointer:
		if raw == "" {
			rv.Set(reflect.Zero(rv.Type()))
			return nil
		}
		ptr := reflect.New(rv.Type().Elem())
		if err := cellToField(ptr.Elem(), raw); err != nil {
			return err
		}
		rv.Set(ptr)
	}
	return nil
}

// fieldToCell serialises a struct field to a spreadsheet-friendly string.
func fieldToCell(rv reflect.Value) string {
	switch rv.Kind() {
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return strconv.FormatBool(rv.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(rv.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(rv.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(rv.Float(), 'f', -1, 64)
	case reflect.Slice, reflect.Map:
		data, _ := json.Marshal(rv.Interface())
		return string(data)
	case reflect.Struct:
		if t, ok := rv.Interface().(time.Time); ok {
			if t.IsZero() {
				return ""
			}
			return t.Format(time.RFC3339)
		} else {
			data, _ := json.Marshal(rv.Interface())
			return string(data)
		}
	case reflect.Pointer:
		if rv.IsNil() {
			return ""
		}
		return fieldToCell(rv.Elem())
	}
	return fmt.Sprintf("%v", rv.Interface())
}

// ────────────────────────────────────────────────────────────────────────────
// DB — the main entry point
// ────────────────────────────────────────────────────────────────────────────

// DB holds a connection to a single Google Spreadsheet.
type DB struct {
	svc           *sheets.Service
	spreadsheetID string
	mu            sync.Mutex
}

// New creates a DB from an already-authenticated *sheets.Service.
func New(svc *sheets.Service, spreadsheetID string) *DB {
	return &DB{svc: svc, spreadsheetID: spreadsheetID}
}

// ────────────────────────────────────────────────────────────────────────────
// Sheet[T] — typed accessor for one sheet tab
// ────────────────────────────────────────────────────────────────────────────

// Sheet is a generic, typed accessor for a single sheet tab.
// T must be a struct with at least one `sheet:"..."` tag.
type Sheet[T any] struct {
	db        *DB
	sheetName string
	fields    []fieldMeta
	byHeader  map[string]*fieldMeta
}

// Table returns a typed Sheet accessor for the given tab name.
func Table[T any](db *DB, sheetName string) (*Sheet[T], error) {
	fields, byHeader, err := parseSchema[T]()
	if err != nil {
		return nil, err
	}
	return &Sheet[T]{
		db:        db,
		sheetName: sheetName,
		fields:    fields,
		byHeader:  byHeader,
	}, nil
}

// ────────────────────────────────────────────────────────────────────────────
// Internal helpers
// ────────────────────────────────────────────────────────────────────────────

// a1Range builds an A1 notation range for the sheet.
func (s *Sheet[T]) a1Range(suffix string) string {
	if suffix == "" {
		return s.sheetName
	}
	return s.sheetName + "!" + suffix
}

// fetchAll reads every row (including header) from the sheet.
func (s *Sheet[T]) fetchAll(ctx context.Context) ([][]interface{}, error) {
	resp, err := s.db.svc.Spreadsheets.Values.
		Get(s.db.spreadsheetID, s.a1Range("")).
		Context(ctx).
		Do()
	if err != nil {
		return nil, fmt.Errorf("fetchAll: %w", err)
	}
	return resp.Values, nil
}

// headerIndex maps header string → column index (0-based) from the first row.
func headerIndex(header []interface{}) map[string]int {
	m := make(map[string]int, len(header))
	for i, h := range header {
		m[fmt.Sprint(h)] = i
	}
	return m
}

// unmarshalRow decodes a spreadsheet data row into a new T.
func (s *Sheet[T]) unmarshalRow(row []interface{}, colIdx map[string]int) (T, error) {
	var dst T
	rv := reflect.ValueOf(&dst).Elem()

	for _, fm := range s.fields {
		ci, ok := colIdx[fm.column]
		if !ok {
			continue
		}
		raw := ""
		if ci < len(row) {
			raw = fmt.Sprint(row[ci])
		}
		if err := cellToField(rv.Field(fm.index), raw); err != nil {
			return dst, fmt.Errorf("field %q: %w", fm.column, err)
		}
	}
	return dst, nil
}

// marshalRow encodes a T into a row of interface{} in schema order.
func (s *Sheet[T]) marshalRow(src T) []interface{} {
	rv := reflect.ValueOf(src)
	row := make([]interface{}, len(s.fields))
	for i, fm := range s.fields {
		row[i] = fieldToCell(rv.Field(fm.index))
	}
	return row
}

// headerRow returns a slice of column header strings in schema order.
func (s *Sheet[T]) headerRow() []interface{} {
	row := make([]interface{}, len(s.fields))
	for i, fm := range s.fields {
		row[i] = fm.column
	}
	return row
}

// pkMeta returns the primary-key fieldMeta, or nil if none.
func (s *Sheet[T]) pkMeta() *fieldMeta {
	for i := range s.fields {
		if s.fields[i].isPK {
			return &s.fields[i]
		}
	}
	return nil
}

// ────────────────────────────────────────────────────────────────────────────
// EnsureHeaders — idempotent schema migration
// ────────────────────────────────────────────────────────────────────────────

// EnsureHeaders writes the header row if it is missing or empty.
// It does NOT rename or reorder existing columns (non-destructive).
func (s *Sheet[T]) EnsureHeaders(ctx context.Context) error {
	rows, err := s.fetchAll(ctx)
	if err != nil {
		return err
	}
	if len(rows) > 0 && len(rows[0]) > 0 {
		return nil // headers already exist
	}

	vr := &sheets.ValueRange{
		Values: [][]interface{}{s.headerRow()},
	}
	_, err = s.db.svc.Spreadsheets.Values.
		Update(s.db.spreadsheetID, s.a1Range("A1"), vr).
		ValueInputOption("RAW").
		Context(ctx).
		Do()
	return err
}

// ────────────────────────────────────────────────────────────────────────────
// FindAll
// ────────────────────────────────────────────────────────────────────────────

// FindAll returns every record in the sheet.
func (s *Sheet[T]) FindAll(ctx context.Context) ([]T, error) {
	rows, err := s.fetchAll(ctx)
	if err != nil {
		return nil, err
	}
	if len(rows) < 2 {
		return nil, nil
	}
	colIdx := headerIndex(rows[0])
	var out []T
	for _, row := range rows[1:] {
		rec, err := s.unmarshalRow(row, colIdx)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}

// ────────────────────────────────────────────────────────────────────────────
// FindOne / FindByPK
// ────────────────────────────────────────────────────────────────────────────

// FindOne returns the first record matching the predicate, or ErrNotFound.
func (s *Sheet[T]) FindOne(ctx context.Context, pred func(T) bool) (T, error) {
	all, err := s.FindAll(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	for _, rec := range all {
		if pred(rec) {
			return rec, nil
		}
	}
	var zero T
	return zero, ErrNotFound
}

// FindByPK looks up a record by its primary-key value (string comparison).
// The struct must have exactly one field tagged with `sheet:",pk"`.
func (s *Sheet[T]) FindByPK(ctx context.Context, pkValue string) (T, error) {
	pk := s.pkMeta()
	if pk == nil {
		var zero T
		return zero, ErrNoPrimaryKey
	}
	return s.FindOne(ctx, func(rec T) bool {
		rv := reflect.ValueOf(rec)
		return fieldToCell(rv.Field(pk.index)) == pkValue
	})
}

// ────────────────────────────────────────────────────────────────────────────
// Where — filter + collect
// ────────────────────────────────────────────────────────────────────────────

// Where returns all records for which the predicate returns true.
func (s *Sheet[T]) Where(ctx context.Context, pred func(T) bool) ([]T, error) {
	all, err := s.FindAll(ctx)
	if err != nil {
		return nil, err
	}
	var out []T
	for _, rec := range all {
		if pred(rec) {
			out = append(out, rec)
		}
	}
	return out, nil
}

// ────────────────────────────────────────────────────────────────────────────
// Insert
// ────────────────────────────────────────────────────────────────────────────

// Insert appends one or more records to the sheet.
// If the sheet has a PK field and duplicate checking is desired, use
// InsertOrUpdate instead.
func (s *Sheet[T]) Insert(ctx context.Context, records ...T) error {
	if len(records) == 0 {
		return nil
	}
	rows := make([][]interface{}, len(records))
	for i, r := range records {
		rows[i] = s.marshalRow(r)
	}
	vr := &sheets.ValueRange{Values: rows}
	_, err := s.db.svc.Spreadsheets.Values.
		Append(s.db.spreadsheetID, s.a1Range("A1"), vr).
		ValueInputOption("USER_ENTERED").
		InsertDataOption("INSERT_ROWS").
		Context(ctx).
		Do()
	return err
}

// ────────────────────────────────────────────────────────────────────────────
// Update
// ────────────────────────────────────────────────────────────────────────────

// Update replaces every record for which pred returns true with the result of
// transform(existing). Returns the count of updated rows.
func (s *Sheet[T]) Update(ctx context.Context, pred func(T) bool, transform func(T) T) (int, error) {
	s.db.mu.Lock()
	defer s.db.mu.Unlock()

	rows, err := s.fetchAll(ctx)
	if err != nil {
		return 0, err
	}
	if len(rows) < 2 {
		return 0, nil
	}
	colIdx := headerIndex(rows[0])

	var data []*sheets.ValueRange
	count := 0

	for i, row := range rows[1:] {
		rec, err := s.unmarshalRow(row, colIdx)
		if err != nil {
			return count, err
		}
		if !pred(rec) {
			continue
		}
		updated := transform(rec)
		sheetRow := i + 2 // 1-based, skip header
		a1 := fmt.Sprintf("A%d", sheetRow)
		data = append(data, &sheets.ValueRange{
			Range:  s.a1Range(a1),
			Values: [][]interface{}{s.marshalRow(updated)},
		})
		count++
	}
	if len(data) == 0 {
		return 0, nil
	}

	req := &sheets.BatchUpdateValuesRequest{
		ValueInputOption: "USER_ENTERED",
		Data:             data,
	}
	_, err = s.db.svc.Spreadsheets.Values.
		BatchUpdate(s.db.spreadsheetID, req).
		Context(ctx).
		Do()
	return count, err
}

// UpdateByPK is a convenience wrapper that updates the single row whose PK
// matches pkValue by applying transform to it.
func (s *Sheet[T]) UpdateByPK(ctx context.Context, pkValue string, transform func(T) T) error {
	pk := s.pkMeta()
	if pk == nil {
		return ErrNoPrimaryKey
	}
	n, err := s.Update(ctx,
		func(rec T) bool {
			return fieldToCell(reflect.ValueOf(rec).Field(pk.index)) == pkValue
		},
		transform,
	)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ────────────────────────────────────────────────────────────────────────────
// Upsert (InsertOrUpdate)
// ────────────────────────────────────────────────────────────────────────────

// Upsert inserts the record if its PK is not found, or replaces the existing
// row if it is. Requires a PK field.
func (s *Sheet[T]) Upsert(ctx context.Context, record T) error {
	pk := s.pkMeta()
	if pk == nil {
		return ErrNoPrimaryKey
	}
	pkVal := fieldToCell(reflect.ValueOf(record).Field(pk.index))

	n, err := s.Update(ctx,
		func(rec T) bool {
			return fieldToCell(reflect.ValueOf(rec).Field(pk.index)) == pkVal
		},
		func(_ T) T { return record },
	)
	if err != nil {
		return err
	}
	if n == 0 {
		return s.Insert(ctx, record)
	}
	return nil
}

// ────────────────────────────────────────────────────────────────────────────
// Delete
// ────────────────────────────────────────────────────────────────────────────

// Delete removes all rows for which pred returns true.
// Sheets API requires deleting by sheet-internal row index; we batch the
// deletions from bottom to top to keep indices stable.
func (s *Sheet[T]) Delete(ctx context.Context, pred func(T) bool) (int, error) {
	s.db.mu.Lock()
	defer s.db.mu.Unlock()

	// Get the sheet's internal (numeric) sheetId first.
	ssMeta, err := s.db.svc.Spreadsheets.
		Get(s.db.spreadsheetID).
		Context(ctx).
		Do()
	if err != nil {
		return 0, fmt.Errorf("delete: get spreadsheet meta: %w", err)
	}
	var sheetID int64
	found := false
	for _, sh := range ssMeta.Sheets {
		if sh.Properties.Title == s.sheetName {
			sheetID = sh.Properties.SheetId
			found = true
			break
		}
	}
	if !found {
		return 0, fmt.Errorf("delete: sheet %q not found in spreadsheet", s.sheetName)
	}

	rows, err := s.fetchAll(ctx)
	if err != nil {
		return 0, err
	}
	if len(rows) < 2 {
		return 0, nil
	}
	colIdx := headerIndex(rows[0])

	// Collect 0-based data-row indices to delete (will shift to sheet rows below).
	var toDelete []int
	for i, row := range rows[1:] {
		rec, err := s.unmarshalRow(row, colIdx)
		if err != nil {
			return 0, err
		}
		if pred(rec) {
			toDelete = append(toDelete, i+1) // +1 because rows[0] is header
		}
	}
	if len(toDelete) == 0 {
		return 0, nil
	}

	// Build delete requests (bottom-up to preserve indices).
	var reqs []*sheets.Request
	for i := len(toDelete) - 1; i >= 0; i-- {
		rowIdx := int64(toDelete[i])
		reqs = append(reqs, &sheets.Request{
			DeleteDimension: &sheets.DeleteDimensionRequest{
				Range: &sheets.DimensionRange{
					SheetId:    sheetID,
					Dimension:  "ROWS",
					StartIndex: rowIdx,
					EndIndex:   rowIdx + 1,
				},
			},
		})
	}

	_, err = s.db.svc.Spreadsheets.BatchUpdate(s.db.spreadsheetID,
		&sheets.BatchUpdateSpreadsheetRequest{Requests: reqs}).
		Context(ctx).
		Do()
	return len(toDelete), err
}

// DeleteByPK deletes the single row whose PK matches pkValue.
func (s *Sheet[T]) DeleteByPK(ctx context.Context, pkValue string) error {
	pk := s.pkMeta()
	if pk == nil {
		return ErrNoPrimaryKey
	}
	n, err := s.Delete(ctx, func(rec T) bool {
		return fieldToCell(reflect.ValueOf(rec).Field(pk.index)) == pkValue
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ────────────────────────────────────────────────────────────────────────────
// Count / Exists
// ────────────────────────────────────────────────────────────────────────────

// Count returns the number of data rows (excluding the header).
func (s *Sheet[T]) Count(ctx context.Context) (int, error) {
	rows, err := s.fetchAll(ctx)
	if err != nil {
		return 0, err
	}
	if len(rows) < 2 {
		return 0, nil
	}
	return len(rows) - 1, nil
}

// Exists returns true if at least one row satisfies pred.
func (s *Sheet[T]) Exists(ctx context.Context, pred func(T) bool) (bool, error) {
	_, err := s.FindOne(ctx, pred)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}
