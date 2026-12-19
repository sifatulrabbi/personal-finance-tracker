package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"simply-finance/internal/httpapi"
)

func TestFrontendServesOnlyPublicFilesAndPreservesAPI(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>Simply Finance</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log('ok')"), 0600); err != nil {
		t.Fatal(err)
	}
	h := httpapi.WithFrontend(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }), dir)
	for _, tc := range []struct {
		path   string
		status int
	}{{"/", 200}, {"/wallets", 200}, {"/wallets/", 200}, {"/wallets//", 404}, {"/unknown/nested", 200}, {"/assets/app.js", 200}, {"/assets/missing.js", 404}, {"/assets/missing", 404}, {"/api/v1/wallets", 401}, {"/api", 401}, {"/mcp", 401}, {"/mcp/", 401}, {"/mcp/nested", 401}, {"/mcpx", 200}, {"/assets/", 404}, {"/.env", 404}, {"/../finance.sqlite", 404}} {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest("GET", tc.path, nil))
		if r.Code != tc.status {
			t.Fatalf("%s: %d", tc.path, r.Code)
		}
		if (tc.path == "/" || tc.path == "/wallets") && !strings.Contains(r.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatal("missing frontend CSP")
		}
		if (tc.path == "/wallets" || tc.path == "/wallets/") && !strings.Contains(r.Body.String(), "Simply Finance") {
			t.Fatalf("%s: client route did not serve the frontend document", tc.path)
		}
	}
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest("HEAD", "/wallets", nil))
	if r.Code != 200 || r.Body.Len() != 0 {
		t.Fatalf("HEAD client route: %d with %d body bytes", r.Code, r.Body.Len())
	}
}
