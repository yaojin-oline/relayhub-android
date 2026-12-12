package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"

	"relayhub/internal/store/migrate"
)

func schemaRows(t *testing.T, db *sql.DB) [][4]string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations' ORDER BY type,name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][4]string
	for rows.Next() {
		var r [4]string
		if err := rows.Scan(&r[0], &r[1], &r[2], &r[3]); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLegacyMigrationPreservesSchemaAndData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := migrate.Files.ReadFile("sqlite/0001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, string(baseline)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO sites(id,base_url,account,password_enc,created_at,updated_at) VALUES(17,'https://example.com','legacy','v1:unchanged','then','then'); INSERT INTO usage_records(site_id,ext_id,ts,day) VALUES(17,'legacy',123,'2026-12-09')`); err != nil {
		t.Fatal(err)
	}
	before := schemaRows(t, db)
	db.Close()
	st, err := Open(context.Background(), Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	if got := schemaRows(t, st.db); !reflect.DeepEqual(before, got) {
		t.Fatal("legacy schema changed")
	}
	var cipher string
	var count, version int
	if err := st.db.QueryRowContext(ctx, `SELECT password_enc FROM sites WHERE id=17`).Scan(&cipher); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM usage_records WHERE site_id=17`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT max(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if cipher != "v1:unchanged" || count != 1 || version != 2 {
		t.Fatalf("data changed: count=%d version=%d", count, version)
	}
}

func TestMigrationRollback(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sentinel := context.Canceled
	err = migrate.Apply(context.Background(), db, func(context.Context, *sql.Tx, int) error { return sentinel })
	if err == nil {
		t.Fatal("expected migration failure")
	}
	var count int
	if err := db.QueryRowContext(context.Background(), `SELECT count(*) FROM sqlite_master WHERE name IN ('sites','schema_migrations')`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("failed migration left partial schema")
	}
}
