package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"relayhub/internal/model"
	"relayhub/internal/netx"
)

func newPasswordTestAdapter(t *testing.T, stepUp bool) (*NewAPI, *string) {
	t.Helper()
	proof := "proof-1"
	var updated string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/verify/methods", func(w http.ResponseWriter, r *http.Request) {
		if !stepUp {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("scope") != "account.password.change" {
			t.Errorf("unexpected scope: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"scope":                       "account.password.change",
				"methods":                     []map[string]any{{"method": "password", "available": true}},
				"password_encryption_enabled": false,
			},
		})
	})
	mux.HandleFunc("/api/verify", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["method"] != "password" || body["password"] != "oldpass123" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "Verification failed"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    map[string]any{"proof_token": proof, "method": "password"},
		})
	})
	mux.HandleFunc("/api/user/self", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("unexpected method: %s", r.Method)
			return
		}
		if stepUp && r.Header.Get("X-Security-Proof") != proof {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "code": "SECURITY_PROOF_REQUIRED", "message": "Additional verification required"})
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["original_password"] != "oldpass123" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "message": "old password invalid"})
			return
		}
		updated, _ = body["password"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	settings := model.DefaultSettings()
	client, err := netx.New(srv.URL, settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	site := &model.Site{BaseURL: srv.URL, Domain: "127.0.0.1", Account: "tester", QuotaPerUnit: 500000}
	return NewNewAPI(client, site, settings, Rule{}), &updated
}

func TestNewAPIChangePasswordUsesStepUpProof(t *testing.T) {
	adapter, updated := newPasswordTestAdapter(t, true)
	if err := adapter.ChangePassword(context.Background(), "oldpass123", "newpass456"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	if *updated != "newpass456" {
		t.Fatalf("updated password = %q", *updated)
	}
}

func TestNewAPIChangePasswordFallsBackForLegacyFork(t *testing.T) {
	adapter, updated := newPasswordTestAdapter(t, false)
	if err := adapter.ChangePassword(context.Background(), "oldpass123", "newpass456"); err != nil {
		t.Fatalf("change password: %v", err)
	}
	if *updated != "newpass456" {
		t.Fatalf("updated password = %q", *updated)
	}
}
