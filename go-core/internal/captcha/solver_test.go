package captcha

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestTwoCaptchaTurnstile(t *testing.T) {
	var polls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/in.php", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("method") != "turnstile" || r.FormValue("sitekey") != "site-key" {
			t.Errorf("unexpected form: %v", r.Form)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": 1, "request": "task-1"})
	})
	mux.HandleFunc("/res.php", func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&polls, 1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 0, "request": "CAPCHA_NOT_READY"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": 1, "request": "turnstile-token"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	solver := New("2captcha", srv.URL, "api-key", time.Second)
	solver.PollInterval = time.Millisecond
	token, err := solver.SolveTurnstile(context.Background(), "https://relay.example.com/login", "site-key")
	if err != nil {
		t.Fatal(err)
	}
	if token != "turnstile-token" {
		t.Fatalf("token = %q", token)
	}
}

func TestCapSolverTurnstile(t *testing.T) {
	var polls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/createTask", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["clientKey"] != "api-key" {
			t.Errorf("clientKey = %v", body["clientKey"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"errorId": 0, "taskId": "task-1"})
	})
	mux.HandleFunc("/getTaskResult", func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&polls, 1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"errorId": 0, "status": "processing"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errorId": 0, "status": "ready", "solution": map[string]any{"token": "capsolver-token"},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	solver := New("capsolver", srv.URL, "api-key", time.Second)
	solver.PollInterval = time.Millisecond
	token, err := solver.SolveTurnstile(context.Background(), "https://relay.example.com/login", "site-key")
	if err != nil {
		t.Fatal(err)
	}
	if token != "capsolver-token" {
		t.Fatalf("token = %q", token)
	}
}

func TestSolverNotConfigured(t *testing.T) {
	solver := New("", "", "", time.Second)
	if _, err := solver.SolveTurnstile(context.Background(), "https://x", "k"); err != ErrNotConfigured {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}
