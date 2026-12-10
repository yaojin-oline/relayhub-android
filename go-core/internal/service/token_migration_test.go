package service

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"relayhub/internal/model"
	"relayhub/internal/netx"
	"relayhub/internal/secure"
	"relayhub/internal/store"
)

func TestMigratePlaintextAccessTokenToEncryptedSession(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	keyring, err := secure.LoadKeyring(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	site := &model.Site{
		BaseURL: "https://relay.example.com", Domain: "relay.example.com",
		Account: "tester", CurrencyRate: 1, QuotaPerUnit: 500000,
		Status: "active", AccessToken: "legacy-token", TokenType: "Bearer",
	}
	if _, err := st.CreateSite(site); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(st, keyring, dir)
	if err != nil {
		t.Fatal(err)
	}
	m.MigratePlaintextTokens()

	loaded, err := st.GetSite(site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.AccessToken != "" {
		t.Fatalf("plaintext token still present: %q", loaded.AccessToken)
	}
	raw, err := keyring.Decrypt(loaded.SessionEnc)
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
