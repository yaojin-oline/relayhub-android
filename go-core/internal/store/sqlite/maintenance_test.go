package sqlite

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"relayhub/internal/store"
	"testing"
	"time"
)

func TestCheckpointTruncatesWALAndStopsOnClose(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "wal.db")
	st, err := Open(ctx, Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close(ctx) })
	if err := st.SetKV(ctx, "wal", "data"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path + "-wal")
	if err != nil || info.Size() == 0 {
		t.Fatal("no WAL to checkpoint", err)
	}
	if ran, err := st.maintain(ctx, time.Now().Add(checkpointInterval), true); err != nil || !ran {
		t.Fatal("checkpoint not run", err)
	}
	info, err = os.Stat(path + "-wal")
	if err != nil || info.Size() != 0 {
		t.Fatal("WAL not truncated", err)
	}
	if err := st.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-st.maintenance.done:
	default:
		t.Fatal("maintenance leaked after Close")
	}
	// Opening a populated WAL checkpoints startup before returning the store.
	raw, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES('startup','persisted')`); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(ctx)
	info, err = os.Stat(path + "-wal")
	if err != nil || info.Size() != 0 {
		t.Fatal("startup WAL not truncated", err)
	}
	if value, ok := reopened.GetKV(ctx, "startup"); !ok || value != "persisted" {
		t.Fatal("checkpoint lost data")
	}
}

func TestVacuumIsOptInIdleAndYieldsToTransactions(t *testing.T) {
	ctx := context.Background()
	st := testStore(t)
	if st.maintenance.vacuum {
		t.Fatal("VACUUM enabled by default")
	}
	if _, err := st.db.ExecContext(ctx, `CREATE TABLE vacuum_fixture(data BLOB); INSERT INTO vacuum_fixture(data) VALUES(zeroblob(100000)); DROP TABLE vacuum_fixture`); err != nil {
		t.Fatal(err)
	}
	freelist := func() int {
		t.Helper()
		var n int
		if err := st.db.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := freelist()
	if before == 0 {
		t.Fatal("fixture lacks free pages")
	}
	if _, err := st.maintain(ctx, time.Now().Add(24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if freelist() != before {
		t.Fatal("default ran VACUUM")
	}
	st.maintenance.vacuum = true
	if _, err := st.maintain(ctx, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	if freelist() != before {
		t.Fatal("VACUUM ran while recently active")
	}
	if err := st.WithTx(ctx, func(_ store.Store) error {
		if ran, err := st.maintain(ctx, time.Now().Add(24*time.Hour), true); err != nil || ran {
			t.Fatal("maintenance did not yield", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.maintain(ctx, time.Now().Add(24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if freelist() != 0 {
		t.Fatal("idle opt-in VACUUM not run")
	}
}
