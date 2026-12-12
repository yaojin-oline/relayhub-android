// Package migrate applies the embedded SQLite schema in numeric version order.
package migrate

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed sqlite/*.sql
var Files embed.FS

type migration struct {
	version int
	name    string
}

// Apply serializes discovery, legacy adoption and upgrades under one write
// transaction. A failed migration rolls back its SQL and version record together.
// upgrade handles conditional ALTERs that SQLite cannot express in SQL.
func Apply(ctx context.Context, db *sql.DB, upgrade func(context.Context, *sql.Tx, int) error) error {
	names, err := fs.Glob(Files, "sqlite/*.sql")
	if err != nil {
		return err
	}
	steps := make([]migration, 0, len(names))
	seen := map[int]bool{}
	for _, name := range names {
		prefix, _, ok := strings.Cut(strings.TrimPrefix(name, "sqlite/"), "_")
		version, err := strconv.Atoi(prefix)
		if !ok || err != nil || version < 1 || seen[version] {
			return fmt.Errorf("invalid migration: %s", name)
		}
		seen[version] = true
		steps = append(steps, migration{version, name})
	}
	sort.Slice(steps, func(i, j int) bool { return steps[i].version < steps[j].version })
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var legacy, tracked int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='sites'`).Scan(&legacy); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&tracked); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY, applied_at TEXT)`); err != nil {
		return err
	}
	stamp := func(version int) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version,applied_at) VALUES(?,?)`, version, time.Now().UTC().Format(time.RFC3339))
		return err
	}
	if legacy > 0 && tracked == 0 {
		if err := stamp(1); err != nil {
			return err
		}
	}
	applied := map[int]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return err
		}
		applied[v] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, step := range steps {
		if applied[step.version] {
			continue
		}
		script, err := Files.ReadFile(step.name)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			return fmt.Errorf("migration %s: %w", step.name, err)
		}
		if upgrade != nil {
			if err := upgrade(ctx, tx, step.version); err != nil {
				return fmt.Errorf("migration %s: %w", step.name, err)
			}
		}
		if err := stamp(step.version); err != nil {
			return err
		}
	}
	return tx.Commit()
}
