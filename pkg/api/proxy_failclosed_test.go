package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInvalidProxyNeverFallsBackToDirect(t *testing.T) {
	directHit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	for _, badProxy := range []string{
		"://bad-proxy",
		"not-a-proxy-url",
		"ftp://127.0.0.1:21",
		"http://",
	} {
		client := NewClient("secret", badProxy)
		req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.httpClient.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		if err == nil {
			t.Fatalf("proxy %q unexpectedly succeeded instead of failing closed", badProxy)
		}
		if !strings.Contains(err.Error(), "已阻止直连防关联") {
			t.Fatalf("proxy %q returned unexpected error: %v", badProxy, err)
		}
		if directHit {
			t.Fatalf("proxy %q leaked a direct request to target server", badProxy)
		}
	}
}
