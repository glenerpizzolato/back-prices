package db

import (
	"context"
	"database/sql"
	"fmt"
)

// migrations run in order on every start. They must be idempotent: the service
// has no migration version table yet, so each statement is written to be safe
// to repeat.
var migrations = []string{
	`CREATE TABLE IF NOT EXISTS watch_items (
		id              SERIAL PRIMARY KEY,
		item            VARCHAR(120) NOT NULL,
		observations    TEXT NOT NULL DEFAULT '',
		emoji           VARCHAR(16) NOT NULL DEFAULT '',
		price           NUMERIC(10,2) NOT NULL CHECK (price > 0),
		active          BOOLEAN NOT NULL DEFAULT TRUE,
		last_price      NUMERIC(10,2),
		last_checked_at TIMESTAMPTZ,
		last_alerted_at TIMESTAMPTZ,
		created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		UNIQUE (item)
	);`,
	`ALTER TABLE watch_items ADD COLUMN IF NOT EXISTS emoji VARCHAR(16) NOT NULL DEFAULT '';`,
	`CREATE INDEX IF NOT EXISTS watch_items_active_idx ON watch_items (active);`,
}

// RunMigrations creates the schema the service needs.
func RunMigrations(ctx context.Context, pool *sql.DB) error {
	for index, statement := range migrations {
		if _, err := pool.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("migration %d: %w", index+1, err)
		}
	}
	return nil
}
