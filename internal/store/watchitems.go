// Package store persists the items the service watches for price drops.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

var (
	// ErrNotFound is returned when no watch item matches the id.
	ErrNotFound = errors.New("watch item not found")
	// ErrDuplicate is returned when the item name is already watched.
	ErrDuplicate = errors.New("watch item already exists")
)

// WatchItem is one product the service tracks: the term searched on SEFAZ, the
// observations used to filter the offers, the emoji shown in the alert and the
// price that triggers it.
type WatchItem struct {
	ID            int64      `json:"id"`
	Item          string     `json:"item"`
	Observations  string     `json:"observations"`
	Emoji         string     `json:"emoji"`
	Price         float64    `json:"price"`
	Active        bool       `json:"active"`
	LastPrice     *float64   `json:"last_price,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	LastAlertedAt *time.Time `json:"last_alerted_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

const watchItemColumns = `id, item, observations, emoji, price, active, last_price, last_checked_at, last_alerted_at, created_at, updated_at`

// WatchItems is the Postgres-backed store of watch items.
type WatchItems struct {
	pool *sql.DB
}

func NewWatchItems(pool *sql.DB) *WatchItems {
	return &WatchItems{pool: pool}
}

// List returns every watch item, ordered by name.
func (s *WatchItems) List(ctx context.Context) ([]WatchItem, error) {
	return s.query(ctx, `SELECT `+watchItemColumns+` FROM watch_items ORDER BY item`)
}

// ListActive returns only the items enabled for the checks, ordered by name.
func (s *WatchItems) ListActive(ctx context.Context) ([]WatchItem, error) {
	return s.query(ctx, `SELECT `+watchItemColumns+` FROM watch_items WHERE active ORDER BY item`)
}

// Get returns one item or ErrNotFound.
func (s *WatchItems) Get(ctx context.Context, id int64) (*WatchItem, error) {
	row := s.pool.QueryRowContext(ctx, `SELECT `+watchItemColumns+` FROM watch_items WHERE id = $1`, id)

	item, err := scanWatchItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get watch item: %w", err)
	}
	return &item, nil
}

// Create inserts a new watch item and returns it with the generated fields.
func (s *WatchItems) Create(ctx context.Context, item WatchItem) (*WatchItem, error) {
	row := s.pool.QueryRowContext(ctx, `
		INSERT INTO watch_items (item, observations, emoji, price, active)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+watchItemColumns,
		item.Item, item.Observations, item.Emoji, item.Price, item.Active)

	created, err := scanWatchItem(row)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicate
		}
		return nil, fmt.Errorf("create watch item: %w", err)
	}
	return &created, nil
}

// Update replaces the editable fields of an item.
func (s *WatchItems) Update(ctx context.Context, id int64, item WatchItem) (*WatchItem, error) {
	row := s.pool.QueryRowContext(ctx, `
		UPDATE watch_items
		SET item = $2, observations = $3, emoji = $4, price = $5, active = $6, updated_at = NOW()
		WHERE id = $1
		RETURNING `+watchItemColumns,
		id, item.Item, item.Observations, item.Emoji, item.Price, item.Active)

	updated, err := scanWatchItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicate
		}
		return nil, fmt.Errorf("update watch item: %w", err)
	}
	return &updated, nil
}

// Delete removes an item or returns ErrNotFound.
func (s *WatchItems) Delete(ctx context.Context, id int64) error {
	result, err := s.pool.ExecContext(ctx, `DELETE FROM watch_items WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete watch item: %w", err)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete watch item: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkChecked records the result of one check. belowTarget keeps the alert
// timestamp of the current drop (setting it on the first below-target check)
// and clears it as soon as the item is back at or above the target, so the next
// drop alerts again.
func (s *WatchItems) MarkChecked(ctx context.Context, id int64, price *float64, belowTarget bool) error {
	lastPrice := sql.NullFloat64{}
	if price != nil {
		lastPrice = sql.NullFloat64{Float64: *price, Valid: true}
	}

	_, err := s.pool.ExecContext(ctx, `
		UPDATE watch_items
		SET last_price = $2,
		    last_checked_at = NOW(),
		    last_alerted_at = CASE WHEN $3 THEN COALESCE(last_alerted_at, NOW()) ELSE NULL END,
		    updated_at = NOW()
		WHERE id = $1`,
		id, lastPrice, belowTarget)
	if err != nil {
		return fmt.Errorf("mark watch item checked: %w", err)
	}
	return nil
}

func (s *WatchItems) query(ctx context.Context, statement string) ([]WatchItem, error) {
	rows, err := s.pool.QueryContext(ctx, statement)
	if err != nil {
		return nil, fmt.Errorf("list watch items: %w", err)
	}
	defer rows.Close()

	items := make([]WatchItem, 0)
	for rows.Next() {
		item, err := scanWatchItem(rows)
		if err != nil {
			return nil, fmt.Errorf("list watch items: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list watch items: %w", err)
	}
	return items, nil
}

// scanner is the slice of *sql.Row and *sql.Rows the scan needs.
type scanner interface {
	Scan(dest ...any) error
}

func scanWatchItem(row scanner) (WatchItem, error) {
	var (
		item      WatchItem
		lastPrice sql.NullFloat64
		checked   sql.NullTime
		alerted   sql.NullTime
	)

	err := row.Scan(
		&item.ID,
		&item.Item,
		&item.Observations,
		&item.Emoji,
		&item.Price,
		&item.Active,
		&lastPrice,
		&checked,
		&alerted,
		&item.CreatedAt,
		&item.UpdatedAt,
	)
	if err != nil {
		return WatchItem{}, err
	}

	if lastPrice.Valid {
		item.LastPrice = &lastPrice.Float64
	}
	if checked.Valid {
		item.LastCheckedAt = &checked.Time
	}
	if alerted.Valid {
		item.LastAlertedAt = &alerted.Time
	}
	return item, nil
}

func isUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}
