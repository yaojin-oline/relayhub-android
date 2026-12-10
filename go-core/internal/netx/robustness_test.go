package netx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"relayhub/internal/model"
)

func TestDecodeJSONPreservesHTTPStatusAndRetryAfter(t *testing.T) {
	resp := &Response{
		Status: http.StatusTooManyRequests,
		Header: http.Header{"Retry-After": []string{"7"}},
		Body:   []byte(`{"message":"slow down"}`),
		URL:    "http://relay.test/api/logs",
	}
	_, err := decodeJSON(resp)
	var netErr *Error
	if !errors.As(err, &netErr) || netErr.Status != http.StatusTooManyRequests || netErr.RetryAfter != 7*time.Second || netErr.Message != "slow down" {
		t.Fatalf("HTTP JSON error lost metadata: %v", err)
	}
}

func TestGetJSONResponseRejectsJSONUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"session expired"}`))
	}))
	defer srv.Close()
	client, err := New(srv.URL, model.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, _, err = client.GetJSONResponse(context.Background(), "/api/logs")
	var netErr *Error
	if !errors.As(err, &netErr) || netErr.Status != http.StatusUnauthorized || netErr.Message != "session expired" {
		t.Fatalf("JSON 401 was accepted: %v", err)
	}
}

func TestDoOncePreservesContextCancellation(t *testing.T) {
	client, err := New("http://127.0.0.1:1", model.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.doOnce(ctx, http.MethodGet, "/", nil, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("context cancellation was not preserved: %v", err)
	}
}

func TestRetryAfterCannotOverflow(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", 0}, {"-1", 0}, {"60", time.Minute},
		{strconv.FormatInt(1<<63-1, 10), time.Duration(1<<63 - 1)},
	} {
		if got := ParseRetryAfter(tc.raw); got != tc.want {
			t.Errorf("RetryAfter(%q)=%v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestOversizedResponsesAreRejected(t *testing.T) {
	for _, subscription := range []bool{false, true} {
		t.Run(strconv.FormatBool(subscription), func(t *testing.T) {
			size := (32 << 20) + 1
			if subscription {
				size = (4 << 20) + 1
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				chunk := strings.Repeat(" ", 64<<10)
				for remaining := size; remaining > 0; {
					n := min(remaining, len(chunk))
					if _, err := w.Write([]byte(chunk[:n])); err != nil {
						return
					}
					remaining -= n
				}
			}))
			defer srv.Close()
			var err error
			if subscription {
				_, err = FetchSubscription(context.Background(), srv.URL, 5*time.Second)
			} else {
				client, createErr := New(srv.URL, model.DefaultSettings())
				if createErr != nil {
					t.Fatal(createErr)
				}
				defer client.Close()
				_, err = client.doOnce(context.Background(), http.MethodGet, "/", nil, "")
			}
			if err == nil || !strings.Contains(err.Error(), "MiB") {
				t.Fatalf("oversized body was not rejected: %v", err)
			}
		})
	}
}
