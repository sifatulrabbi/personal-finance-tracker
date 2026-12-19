package httpapi_test

import (
	"bytes"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"simply-finance/internal/auth"
	"simply-finance/internal/httpapi"
)

const (
	appOrigin = "http://localhost:8080"
	pingBody  = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
)

func issueToken(t *testing.T, issued time.Time, name, email string) (string, string) {
	t.Helper()
	secret, entry, e := auth.IssueToken(rand.Reader, issued, name, email)
	if e != nil {
		t.Fatal(e)
	}
	return secret, entry
}

func mcpServer(t *testing.T, logger *slog.Logger, now func() time.Time, entries ...string) *httptest.Server {
	t.Helper()
	tokens, e := auth.ParseTokens("[" + strings.Join(entries, ",") + "]")
	if e != nil {
		t.Fatal(e)
	}
	s, e := openPrepared(t, filepath.Join(t.TempDir(), "mcp.sqlite"), now)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	h, e := newHandler(s, testConfig{Users: credentials(t), Tokens: tokens, Origin: appOrigin, InsecureCookies: true, Logger: logger, Now: now})
	if e != nil {
		t.Fatal(e)
	}
	web := t.TempDir()
	if e = os.WriteFile(filepath.Join(web, "index.html"), []byte("<h1>Simply Finance</h1>"), 0600); e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(httpapi.WithFrontend(h, web))
	t.Cleanup(server.Close)
	return server
}

func send(t *testing.T, method, url string, body io.Reader, header http.Header) (*http.Response, string) {
	t.Helper()
	r, e := http.NewRequest(method, url, body)
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range header {
		r.Header[k] = v
	}
	if host := header.Get("Host"); host != "" {
		r.Host = host
	}
	resp, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	dump, e := httputil.DumpResponse(resp, true)
	if e != nil {
		t.Fatal(e)
	}
	return resp, string(dump)
}

func bearer(secret string) http.Header {
	return http.Header{"Authorization": {"Bearer " + secret}}
}

func with(h http.Header, key string, values ...string) http.Header {
	h = h.Clone()
	h[key] = values
	return h
}

func TestMCPIsNotFoundForEveryMethodWithoutTokens(t *testing.T) {
	server := mcpServer(t, nil, time.Now)
	for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "PROPFIND"} {
		for _, path := range []string{"/mcp", "/mcp/", "/mcp/nested"} {
			resp, dump := send(t, method, server.URL+path, strings.NewReader(pingBody), bearer("sfmcp_"+strings.Repeat("ab", 32)))
			if resp.StatusCode != 404 || strings.Contains(dump, "Simply Finance") {
				t.Errorf("%s %s: %s", method, path, dump)
			}
		}
	}
}

func TestMCPNeverLogsATokenSentInTheURL(t *testing.T) {
	var log syncBuffer
	secret, entry := issueToken(t, time.Now(), "laptop", "sifatul@example.test")
	server := mcpServer(t, slog.New(slog.NewJSONHandler(&log, nil)), time.Now, entry)
	send(t, "POST", server.URL+"/mcp?access_token="+secret, strings.NewReader(pingBody), bearer(secret))
	if !strings.Contains(log.String(), `"route":"/mcp"`) || strings.Contains(log.String(), secret) {
		t.Errorf("%s", log.String())
	}
}

func TestMCPAnswersKeepTheSecurityHeaders(t *testing.T) {
	secret, entry := issueToken(t, time.Now(), "laptop", "sifatul@example.test")
	server := mcpServer(t, nil, time.Now, entry)
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_wallets"}}`
	for name, tc := range map[string]struct {
		header http.Header
		body   string
	}{"refusal": {http.Header{}, pingBody}, "tool call": {bearer(secret), call}} {
		resp, _ := send(t, "POST", server.URL+"/mcp", strings.NewReader(tc.body), tc.header)
		if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %v", name, resp.Header)
		}
	}
}

func TestMCPRefusesABodyWithDataAfterTheFirstObject(t *testing.T) {
	secret, entry := issueToken(t, time.Now(), "laptop", "sifatul@example.test")
	server := mcpServer(t, nil, time.Now, entry)
	for name, body := range map[string]string{
		"second object": pingBody + pingBody,
		"garbage":       pingBody + " trailing garbage",
	} {
		if resp, dump := send(t, "POST", server.URL+"/mcp", strings.NewReader(body), bearer(secret)); resp.StatusCode != 400 {
			t.Errorf("%s: %s", name, dump)
		}
	}
}

func TestEveryRefusedMCPRequestGetsTheSameResponse(t *testing.T) {
	valid, a := issueToken(t, time.Now(), "laptop", "sifatul@example.test")
	expired, b := issueToken(t, time.Now().Add(-auth.TokenLifetime), "expired", "sifatul@example.test")
	removed, c := issueToken(t, time.Now(), "removed", "former@example.test")
	server := mcpServer(t, nil, time.Now, a, b, c)
	login, _ := send(t, "POST", server.URL+"/api/v1/login", strings.NewReader(`{"email":"sifatul@example.test","password":"correct horse battery"}`), http.Header{"X-Csrf-Protection": {"1"}})
	if login.StatusCode != 200 {
		t.Fatal(login.Status)
	}
	session := login.Cookies()[0].Value

	type attempt struct {
		target, body string
		header       http.Header
	}
	attempts := map[string]attempt{
		"missing":                {header: http.Header{}},
		"empty":                  {header: bearer("")},
		"no scheme":              {header: http.Header{"Authorization": {valid}}},
		"wrong scheme":           {header: http.Header{"Authorization": {"Basic " + valid}}},
		"two tokens in one line": {header: bearer(valid + ", Bearer " + valid)},
		"two headers":            {header: http.Header{"Authorization": {"Bearer " + valid, "Bearer " + valid}}},
		"trailing text":          {header: bearer(valid + " x")},
		"unknown":                {header: bearer("sfmcp_" + strings.Repeat("ab", 32))},
		"session as token":       {header: bearer(session)},
		"expired":                {header: bearer(expired)},
		"removed member":         {header: bearer(removed)},
		"foreign origin":         {header: with(bearer(valid), "Origin", "https://evil.example")},
		"null origin":            {header: with(bearer(valid), "Origin", "null")},
		"origin by prefix":       {header: with(bearer(valid), "Origin", appOrigin+".evil.example")},
		"second foreign origin":  {header: with(bearer(valid), "Origin", appOrigin, "https://evil.example")},
		"token in the URL":       {target: "?access_token=" + valid + "&token=" + valid, header: http.Header{}},
		"token in the body":      {body: `{"jsonrpc":"2.0","id":1,"method":"ping","access_token":"` + valid + `"}`, header: http.Header{}},
		"token in a cookie":      {header: http.Header{"Cookie": {"sf_session=" + valid + "; token=" + valid}}},
		"session cookie":         {header: http.Header{"Cookie": {"sf_session=" + session}, "X-Csrf-Protection": {"1"}}},
		"oversized body":         {body: strings.Repeat("x", 40*1024), header: http.Header{}},
	}
	perRequest := regexp.MustCompile(`(?m)^(X-Request-Id|Date): .*\r\n`)
	for _, method := range []string{"POST", "GET", "DELETE", "OPTIONS"} {
		want := ""
		for name, in := range attempts {
			body := in.body
			if body == "" {
				body = pingBody
			}
			resp, dump := send(t, method, server.URL+"/mcp"+in.target, strings.NewReader(body), in.header)
			got := perRequest.ReplaceAllString(dump, "")
			if resp.StatusCode != 401 || resp.Header.Get("X-Request-Id") == "" || !strings.Contains(got, `"code":"unauthenticated"`) {
				t.Errorf("%s %s: %s", method, name, dump)
			}
			if want == "" {
				want = got
			}
			if got != want {
				t.Errorf("%s %s differs:\n%s\nfrom:\n%s", method, name, got, want)
			}
		}
	}
	if resp, dump := send(t, "POST", server.URL+"/mcp", strings.NewReader(pingBody), bearer(valid)); resp.StatusCode != 200 {
		t.Fatalf("the valid token stopped working: %s", dump)
	}
}

func TestMCPAcceptsTheTokenAloneBehindAnyHost(t *testing.T) {
	secret, entry := issueToken(t, time.Now(), "laptop", "sifatul@example.test")
	server := mcpServer(t, nil, time.Now, entry)
	for name, header := range map[string]http.Header{
		"token only":         bearer(secret),
		"lower-case scheme":  {"Authorization": {"bearer " + secret}},
		"own origin":         with(bearer(secret), "Origin", appOrigin),
		"proxied host":       with(bearer(secret), "Host", "finance.example.test"),
		"bad session cookie": with(bearer(secret), "Cookie", "sf_session=nonsense"),
	} {
		resp, dump := send(t, "POST", server.URL+"/mcp", strings.NewReader(pingBody), header)
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/json" || !strings.Contains(dump, `"result":{}`) {
			t.Errorf("%s: %s", name, dump)
		}
	}
	for _, method := range []string{"GET", "DELETE", "PUT", "OPTIONS"} {
		if resp, dump := send(t, method, server.URL+"/mcp", nil, bearer(secret)); resp.StatusCode != 405 || resp.Header.Get("Allow") != "POST" {
			t.Errorf("%s: %s", method, dump)
		}
	}
	if resp, _ := send(t, "POST", server.URL+"/mcp/", strings.NewReader(pingBody), bearer(secret)); resp.StatusCode != 404 {
		t.Errorf("/mcp/: %d", resp.StatusCode)
	}
}

func TestMCPTokenWorksNowhereElse(t *testing.T) {
	secret, entry := issueToken(t, time.Now(), "laptop", "sifatul@example.test")
	server := mcpServer(t, nil, time.Now, entry)
	for name, header := range map[string]http.Header{
		"bearer":         bearer(secret),
		"cookie":         {"Cookie": {"sf_session=" + secret}},
		"trimmed cookie": {"Cookie": {"sf_session=" + strings.TrimPrefix(secret, "sfmcp_")}},
	} {
		for _, path := range []string{"/api/v1/me", "/api/v1/wallets", "/api/v1/audit"} {
			if resp, dump := send(t, "GET", server.URL+path, nil, header); resp.StatusCode != 401 {
				t.Errorf("%s %s: %s", name, path, dump)
			}
		}
		if resp, dump := send(t, "POST", server.URL+"/api/v1/wallets", strings.NewReader(`{}`), header); resp.StatusCode != 403 {
			t.Errorf("%s skipped the CSRF check: %s", name, dump)
		}
	}
}

func TestMCPBodyLimitCoversUndeclaredLengthsAndBatchesAreRefused(t *testing.T) {
	secret, entry := issueToken(t, time.Now(), "laptop", "sifatul@example.test")
	server := mcpServer(t, nil, time.Now, entry)
	padded := func(size int) string { return pingBody + strings.Repeat(" ", size-len(pingBody)) }
	undeclared := func(body string) io.Reader { return struct{ io.Reader }{strings.NewReader(body)} }
	for name, tc := range map[string]struct {
		body   io.Reader
		status int
	}{
		"declared at the limit":     {strings.NewReader(padded(32 * 1024)), 200},
		"undeclared at the limit":   {undeclared(padded(32 * 1024)), 200},
		"declared over the limit":   {strings.NewReader(padded(32*1024 + 1)), 400},
		"undeclared over the limit": {undeclared(padded(32*1024 + 1)), 400},
		"batch":                     {strings.NewReader("[" + pingBody + "," + strings.Replace(pingBody, "1", "2", 1) + "]"), 400},
		"batch of one":              {strings.NewReader(" \n[" + pingBody + "]"), 400},
		"empty":                     {strings.NewReader(""), 400},
	} {
		if resp, dump := send(t, "POST", server.URL+"/mcp", tc.body, bearer(secret)); resp.StatusCode != tc.status {
			t.Errorf("%s: %s", name, dump)
		}
	}
}

func TestMCPAllowanceIsPerTokenAndOnlyForAuthenticatedCalls(t *testing.T) {
	var log syncBuffer
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()) }
	laptop, a := issueToken(t, now(), "laptop", "sifatul@example.test")
	phone, b := issueToken(t, now(), "phone", "sifatul@example.test")
	server := mcpServer(t, slog.New(slog.NewJSONHandler(&log, nil)), now, a, b)
	post := func(header http.Header) (*http.Response, string) {
		return send(t, "POST", server.URL+"/mcp", strings.NewReader(pingBody), header)
	}
	for range 70 {
		if resp, _ := post(with(bearer(laptop), "Origin", "https://evil.example")); resp.StatusCode != 401 {
			t.Fatal(resp.Status)
		}
		if resp, _ := post(bearer("sfmcp_" + strings.Repeat("ab", 32))); resp.StatusCode != 401 {
			t.Fatal(resp.Status)
		}
	}
	for i := range 60 {
		if resp, dump := post(bearer(laptop)); resp.StatusCode != 200 {
			t.Fatalf("call %d: %s", i+1, dump)
		}
	}
	refused, dump := post(bearer(laptop))
	if refused.StatusCode != 429 || refused.Header.Get("Retry-After") != "60" || !strings.Contains(dump, `"code":"rate_limited"`) {
		t.Fatal(dump)
	}
	if resp, dump := post(bearer(phone)); resp.StatusCode != 200 {
		t.Fatalf("another token was throttled: %s", dump)
	}
	clock.Add(int64(time.Minute))
	if resp, dump := post(bearer(laptop)); resp.StatusCode != 200 {
		t.Fatalf("after the wait: %s", dump)
	}
	want := `"msg":"mcp request refused","token":"laptop","result":"rate_limited","request_id":"` + refused.Header.Get("X-Request-Id") + `"`
	if !strings.Contains(log.String(), want) {
		t.Errorf("log lacks %s", want)
	}
	if bytes.Contains([]byte(log.String()), []byte("sfmcp_")) {
		t.Error("log contains a token")
	}
}
