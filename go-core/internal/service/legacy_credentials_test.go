package service

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"relayhub/internal/secure"
	"relayhub/internal/store"
	"relayhub/internal/store/migrate"
)

func TestLegacyDatabasePasswordStillLogsIn(t *testing.T) {
	relay := newMockRelayServer(t)
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")
	key := bytes.Repeat([]byte{0x42}, 32)
	keyPath := filepath.Join(dir, "secret.key")
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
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
	cipher := "v1:AAECAwQFBgcICQoLdrvyr9RYwzmuYx22FFZDLVfplV+TcQ6GLg"
	if _, err = db.ExecContext(ctx, `INSERT INTO sites(id,base_url,domain,adapter,account,password_enc,created_at,updated_at) VALUES(1,?,'127.0.0.1','new-api','alice',?,'legacy','legacy')`, relay.srv.URL, cipher); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, store.Options{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(ctx)
	k, err := secure.LoadKeyring(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(ctx, st, k, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.LoginAndPrime(ctx, 1); err != nil {
		t.Fatal(err)
	}
	site, err := st.GetSite(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if relay.loginCount.Load() == 0 || site.LastLoginAt == "" || string(site.PasswordEnc) != cipher {
		t.Fatal("legacy password login did not complete or rewrote password")
	}
	snapshot, err := st.LatestSnapshot(ctx, 1)
	if err != nil || snapshot == nil {
		t.Fatal("login snapshot missing", err)
	}
	if raw, err := k.DecryptBytes([]byte(site.SessionEnc)); err != nil || len(raw) == 0 {
		t.Fatal("new session not decryptable", err)
	}
	if actual, err := os.ReadFile(keyPath); err != nil || !bytes.Equal(actual, key) {
		t.Fatal("key file changed")
	}
}
