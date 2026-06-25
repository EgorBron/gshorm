package gshorm

import (
	"context"
	"fmt"

	"google.golang.org/api/sheets/v4"
)

// ────────────────────────────────────────────────────────────────────────────
// Batch — buffer multiple writes, flush in one API round-trip
// ────────────────────────────────────────────────────────────────────────────

// Batch accumulates value updates and flushes them in a single
// batchUpdate call. Useful when you need to write to several ranges at once.
//
// Note: Batch does NOT support row deletions (which require a different API
// call); use Sheet.Delete for those.
type Batch struct {
	db   *DB
	data []*sheets.ValueRange
}

// NewBatch creates a new Batch for the given DB.
func NewBatch(db *DB) *Batch {
	return &Batch{db: db}
}

// Set queues a value update for the given A1 range.
// sheetName may be "" to use the default sheet.
func (b *Batch) Set(sheetName, a1Range string, values [][]interface{}) {
	full := a1Range
	if sheetName != "" {
		full = sheetName + "!" + a1Range
	}
	b.data = append(b.data, &sheets.ValueRange{
		Range:  full,
		Values: values,
	})
}

// Append queues all records from a Sheet into the batch.
func BatchInsert[T any](b *Batch, s *Sheet[T], records ...T) {
	if len(records) == 0 {
		return
	}
	rows := make([][]interface{}, len(records))
	for i, r := range records {
		rows[i] = s.marshalRow(r)
	}
	// Use "append" semantic: write past the end of existing data.
	// Sheets doesn't support append in batchUpdate, so callers using Batch
	// for inserts should call EnsureHeaders first and track the next row.
	b.data = append(b.data, &sheets.ValueRange{
		Range:  s.a1Range(""),
		Values: rows,
	})
}

// Flush sends all queued updates to the API in a single round-trip.
// The Batch is reset after a successful flush.
func (b *Batch) Flush(ctx context.Context) error {
	if len(b.data) == 0 {
		return nil
	}
	req := &sheets.BatchUpdateValuesRequest{
		ValueInputOption: "USER_ENTERED",
		Data:             b.data,
	}
	_, err := b.db.svc.Spreadsheets.Values.
		BatchUpdate(b.db.spreadsheetID, req).
		Context(ctx).
		Do()
	if err != nil {
		return fmt.Errorf("batch flush: %w", err)
	}
	b.data = b.data[:0]
	return nil
}

// Len returns the number of pending updates in the batch.
func (b *Batch) Len() int { return len(b.data) }
