package browserauto

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestSolveTurnstileWithLocalPage(t *testing.T) {
	if os.Getenv("RELAYHUB_BROWSER_TEST") != "1" {
		t.Skip("set RELAYHUB_BROWSER_TEST=1 to run the real browser test")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<input type="hidden" name="cf-turnstile-response" id="token">
<script>
setTimeout(function(){
  document.cookie = "cf_clearance=test-clearance; path=/";
  document.getElementById("token").value = "test-turnstile-token";
}, 1200);
</script>
</body></html>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	result, err := SolveTurnstile(ctx, srv.URL+"/login", "test-site-key", 30*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Token != "test-turnstile-token" {
		t.Fatalf("token = %q", result.Token)
	}
	found := false
	for _, ck := range result.Cookies {
		if ck.Name == "cf_clearance" && ck.Value == "test-clearance" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cf_clearance cookie not captured: %+v", result.Cookies)
	}
}
func TestSolveCloudflareReturnsCookies(t *testing.T) {
	if os.Getenv("RELAYHUB_BROWSER_TEST") != "1" {
		t.Skip("set RELAYHUB_BROWSER_TEST=1 to run the real browser test")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body><h1>ok</h1>
<script>document.cookie = "cf_clearance=cf-test; path=/"</script></body></html>`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cookies, err := SolveCloudflare(ctx, srv.URL+"/", 20*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ck := range cookies {
		if ck.Name == "cf_clearance" && ck.Value == "cf-test" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cf_clearance not found: %+v", cookies)
	}
}
