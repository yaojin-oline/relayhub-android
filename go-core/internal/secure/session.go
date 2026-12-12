package secure

import (
	"bytes"
	"encoding/json"
	"strings"
)

type CookieState struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	Secure   bool   `json:"secure"`
	HTTPOnly bool   `json:"http_only"`
}

type SessionState struct {
	Cookies     []CookieState `json:"cookies"`
	AccessToken string        `json:"access_token"`
}

// MigrateAccessToken preserves cookies and any token already in the encrypted
// envelope. Legacy token normalization is unchanged; callers clear access_token
// only after this encrypted payload is successfully persisted.
func (k *Keyring) MigrateAccessToken(sessionEnc, legacyToken []byte) ([]byte, error) {
	var state SessionState
	if raw, err := k.DecryptBytes(sessionEnc); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &state)
	}
	token := strings.TrimSpace(string(legacyToken))
	if state.AccessToken == "" {
		if !bytes.HasPrefix(bytes.ToLower([]byte(token)), []byte("bearer ")) {
			token = "Bearer " + token
		}
		state.AccessToken = token
	}
	blob, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	return k.EncryptBytes(blob)
}
