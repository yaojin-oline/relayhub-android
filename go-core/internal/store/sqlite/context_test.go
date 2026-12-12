package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestOperationCancellationAndTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := testStore(t)
	if _, err := st.ListSites(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	// Hold the only connection so the query must wait in database/sql. This
	// verifies the configured bound without relying on SQLite lock timing.
	st.db.SetMaxOpenConns(1)
	conn, err := st.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st.queryTimeout = 20 * time.Millisecond
	_, err = st.ListSites(context.Background())
	conn.Close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout lost: %v", err)
	}
	defaultCtx, done := (&Store{}).operationContext(context.Background())
	defer done()
	deadline, ok := defaultCtx.Deadline()
	if !ok || time.Until(deadline) > 10*time.Second || time.Until(deadline) < 9*time.Second {
		t.Fatal("default timeout is not 10s")
	}
	if _, err := Open(ctx, Options{Path: filepath.Join(t.TempDir(), "cancelled.db")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("open ignores cancellation: %v", err)
	}
}
