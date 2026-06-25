package gshorm

import (
	"context"
	"reflect"
	"sort"
)

// ────────────────────────────────────────────────────────────────────────────
// Query — composable, lazy query builder
// ────────────────────────────────────────────────────────────────────────────

// Query is a lazy, chainable query builder for a Sheet[T].
// Nothing hits the network until Exec, First, or Count is called.
type Query[T any] struct {
	sheet      *Sheet[T]
	predicates []func(T) bool
	sortKey    func(a, b T) bool // nil = no sort
	limitN     int               // 0 = no limit
	offsetN    int
}

// NewQuery returns a Query over the sheet.
func NewQuery[T any](s *Sheet[T]) *Query[T] {
	return &Query[T]{sheet: s}
}

// Filter narrows results to rows satisfying pred (AND-ed together).
func (q *Query[T]) Filter(pred func(T) bool) *Query[T] {
	q.predicates = append(q.predicates, pred)
	return q
}

// SortBy orders results; less should return true when a comes before b.
func (q *Query[T]) SortBy(less func(a, b T) bool) *Query[T] {
	q.sortKey = less
	return q
}

// Limit caps the number of returned rows.
func (q *Query[T]) Limit(n int) *Query[T] {
	q.limitN = n
	return q
}

// Offset skips the first n matching rows.
func (q *Query[T]) Offset(n int) *Query[T] {
	q.offsetN = n
	return q
}

// Exec fetches and returns all matching rows.
func (q *Query[T]) Exec(ctx context.Context) ([]T, error) {
	all, err := q.sheet.FindAll(ctx)
	if err != nil {
		return nil, err
	}

	// Apply predicates
	filtered := all[:0]
	for _, rec := range all {
		if q.matches(rec) {
			filtered = append(filtered, rec)
		}
	}

	// Sort
	if q.sortKey != nil {
		sort.SliceStable(filtered, func(i, j int) bool {
			return q.sortKey(filtered[i], filtered[j])
		})
	}

	// Offset
	if q.offsetN > 0 {
		if q.offsetN >= len(filtered) {
			return nil, nil
		}
		filtered = filtered[q.offsetN:]
	}

	// Limit
	if q.limitN > 0 && len(filtered) > q.limitN {
		filtered = filtered[:q.limitN]
	}

	return filtered, nil
}

// First returns the first matching row after sorting/offsetting, or ErrNotFound.
func (q *Query[T]) First(ctx context.Context) (T, error) {
	results, err := q.Limit(1).Exec(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	if len(results) == 0 {
		var zero T
		return zero, ErrNotFound
	}
	return results[0], nil
}

// CountQ returns the count of matching rows (executes the full query sans limit/offset).
func (q *Query[T]) CountQ(ctx context.Context) (int, error) {
	all, err := q.sheet.FindAll(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, rec := range all {
		if q.matches(rec) {
			n++
		}
	}
	return n, nil
}

func (q *Query[T]) matches(rec T) bool {
	for _, pred := range q.predicates {
		if !pred(rec) {
			return false
		}
	}
	return true
}

// ────────────────────────────────────────────────────────────────────────────
// Aggregate helpers
// ────────────────────────────────────────────────────────────────────────────

// Sum sums a numeric field across all records returned by the query.
// fieldName must match the struct field name (not the sheet column).
func Sum[T any, N int | int8 | int16 | int32 | int64 |
	uint | uint8 | uint16 | uint32 | uint64 | float32 | float64](
	ctx context.Context, q *Query[T], fieldName string,
) (N, error) {
	records, err := q.Exec(ctx)
	if err != nil {
		return 0, err
	}
	var total N
	for _, rec := range records {
		rv := reflect.ValueOf(rec).FieldByName(fieldName)
		if !rv.IsValid() {
			continue
		}
		switch rv.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			total += N(rv.Int())
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			total += N(rv.Uint())
		case reflect.Float32, reflect.Float64:
			total += N(rv.Float())
		}
	}
	return total, nil
}
