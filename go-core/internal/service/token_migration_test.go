package service

import "context"

import (
	"encoding/json"
	"path/filepath"
	_ "relayhub/internal/store/sqlite"
	"testing"

	"relayhub/internal/model"
	"relayhub/internal/netx"
	"relayhub/internal/secure"
	"relayhub/internal/store"
)

func TestMigratePlaintextAccessTokenToEncryptedSession(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), store.Options{Path: filepath.Join(dir, "test.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	keyring, err := secure.LoadKeyring(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	site := &model.Site{
		BaseURL: "https://relay.example.com", Domain: "relay.example.com",
		Account: "tester", CurrencyRate: 1, QuotaPerUnit: 500000,
		Status: "active", AccessToken: []byte("legacy-token"), TokenType: "Bearer",
	}
	if _, err := st.CreateSite(context.Background(), site); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(context.Background(), st, keyring, dir)
	if err != nil {
		t.Fatal(err)
	}
	m.MigratePlaintextTokens(context.Background())

	loaded, err := st.GetSite(context.Background(), site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.AccessToken) != 0 {
		t.Fatalf("plaintext token still present: %q", loaded.AccessToken)
	}
	raw, err := keyring.DecryptBytes(loaded.SessionEnc)
	if err != nil {
		t.Fatal(err)
	}
	var state netx.SessionState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	if state.AccessToken != "Bearer legacy-token" {
		t.Fatalf("encrypted session token = %q", state.AccessToken)
	}
}
