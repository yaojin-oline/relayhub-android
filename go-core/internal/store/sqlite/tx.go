package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"relayhub/internal/store"
	"sync/atomic"
)

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	PrepareContext(context.Context, string) (*sql.Stmt, error)
}

func (s *Store) executor() executor {
	if s.tx != nil {
		return s.tx
	}
	return s.db
}

// transaction owns either the write transaction or a savepoint inside it.
// Nested store methods must never commit or roll back the caller's transaction.
type transaction struct {
	*sql.Tx
	name string
	ctx  context.Context
	done bool
}

var savepointID atomic.Uint64

func (s *Store) beginTx(ctx context.Context) (*transaction, error) {
	if s.tx == nil {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		return &transaction{Tx: tx, ctx: ctx}, nil
	}
	name := fmt.Sprintf("store_%d", savepointID.Add(1))
	if _, err := s.tx.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return nil, err
	}
	return &transaction{Tx: s.tx, name: name, ctx: ctx}, nil
}
func (t *transaction) Commit() error {
	if t.done {
		return sql.ErrTxDone
	}
	t.done = true
	if t.name == "" {
		return t.Tx.Commit()
	}
	_, err := t.Tx.ExecContext(t.ctx, "RELEASE SAVEPOINT "+t.name)
	return err
}
func (t *transaction) Rollback() error {
	if t.done {
		return sql.ErrTxDone
	}
	t.done = true
	if t.name == "" {
		return t.Tx.Rollback()
	}
	ctx := context.WithoutCancel(t.ctx)
	_, err := t.Tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+t.name)
	_, releaseErr := t.Tx.ExecContext(ctx, "RELEASE SAVEPOINT "+t.name)
	return errors.Join(err, releaseErr)
}

// WithTx commits only after fn succeeds; errors, cancellation and panics roll
// back. fn must use its supplied store sequentially and never retain it.
func (s *Store) WithTx(ctx context.Context, fn func(store.Store) error) error {
	ctx, cancel := s.operationContext(ctx)
	defer cancel()
	tx, err := s.beginTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	child := *s
	child.tx = tx.Tx
	if err := fn(&child); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}
