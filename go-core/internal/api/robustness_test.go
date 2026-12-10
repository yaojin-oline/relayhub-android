package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeBodyRejectsTruncationAndTrailingValues(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid", `{"x":1}`, true},
		{"whitespace", "{\"x\":1}\n\t", true},
		{"empty", "", false},
		{"invalid", `{"x":`, false},
		{"second value", `{"x":1} {"x":2}`, false},
		{"trailing garbage", `{"x":1} garbage`, false},
		{"exact limit", `{}` + strings.Repeat(" ", (2<<20)-2), true},
		{"oversized suffix", `{}` + strings.Repeat(" ", 2<<20), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			var dst map[string]any
			err := decodeBody(req, &dst)
			if (err == nil) != tc.valid {
				t.Fatalf("unexpected decode result: %v", err)
			}
		})
	}
}

func TestAPIGzipNegotiation(t *testing.T) {
	s := newTestServer(t)
	for _, tc := range []struct {
		encoding string
		gzip     bool
	}{
		{"", false}, {"gzip", true}, {"GZip; q=0.5", true},
		{"br, gzip;q=0", false}, {"x-gzip-invalid", false},
		{"gzip;q=garbage", false}, {"gzip;q=NaN", false}, {"gzip;q=2", false},
	} {
		t.Run(tc.encoding, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
			req.Header.Set("Accept-Encoding", tc.encoding)
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			if got := rec.Header().Get("Content-Encoding") == "gzip"; got != tc.gzip {
				t.Fatalf("wrong encoding: %v", rec.Header())
			}
			var reader io.Reader = rec.Body
			if tc.gzip {
				gz, err := gzip.NewReader(rec.Body)
				if err != nil {
					t.Fatal(err)
				}
				defer gz.Close()
				reader = gz
			}
			data, err := io.ReadAll(reader)
			if err != nil || !strings.Contains(string(data), `"ok":true`) {
				t.Fatalf("invalid response: %s %v", data, err)
			}
		})
	}
}
