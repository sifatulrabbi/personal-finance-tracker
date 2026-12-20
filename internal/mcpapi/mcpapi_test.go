package mcpapi_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/crypto/bcrypt"

	"simply-finance/internal/app"
	"simply-finance/internal/apptest"
	"simply-finance/internal/auth"
	"simply-finance/internal/httpapi"
	"simply-finance/internal/ledger"
	"simply-finance/internal/mcpapi"
)

type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

type fixture struct {
	*apptest.Household
	path, url, secret string
	log               *logBuffer
	mu                sync.Mutex
	requestIDs        []string
	served            chan context.Context
}

func (f *fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+f.secret)
	resp, e := http.DefaultTransport.RoundTrip(r)
	if e == nil {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requestIDs = append(f.requestIDs, resp.Header.Get("X-Request-ID"))
	}
	return resp, e
}

func start(t *testing.T) *fixture {
	t.Helper()
	return startAt(t, time.Now, time.Now)
}

func startAt(t *testing.T, finance, accountsClock func() time.Time) *fixture {
	t.Helper()
	f := &fixture{path: filepath.Join(t.TempDir(), "mcp.sqlite"), log: &logBuffer{}, served: make(chan context.Context, 1000)}
	var e error
	if f.Household, e = apptest.Open(f.path, finance); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	secret, entry, e := auth.IssueToken(rand.Reader, accountsClock(), "laptop", "member@example.test")
	if e != nil {
		t.Fatal(e)
	}
	f.secret = secret
	tokens, e := auth.ParseTokens("[" + entry + "]")
	if e != nil {
		t.Fatal(e)
	}
	hash, e := bcrypt.GenerateFromPassword([]byte("correct horse battery"), 10)
	if e != nil {
		t.Fatal(e)
	}
	accounts, e := auth.New(context.Background(), f.Store, auth.Config{Users: []auth.Credential{{Email: "member@example.test", PasswordHash: string(hash), Name: "Member"}}, Tokens: tokens, Now: accountsClock})
	if e != nil {
		t.Fatal(e)
	}
	logger := slog.New(slog.NewJSONHandler(f.log, nil))
	h, e := httpapi.New(httpapi.Deps{Finance: f.Service, Auth: accounts, MCP: mcpapi.New(f.Service, logger), Ready: f.Health}, httpapi.Config{Origin: "http://localhost:8080", InsecureCookies: true, Logger: logger})
	if e != nil {
		t.Fatal(e)
	}
	app := httpapi.WithFrontend(h, t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.served <- r.Context()
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	f.url = server.URL + "/mcp"
	return f
}

func (f *fixture) connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, e := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.url, HTTPClient: &http.Client{Transport: f}, DisableStandaloneSSE: true}, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, arguments any) *mcp.CallToolResult {
	t.Helper()
	result, e := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if e != nil {
		t.Fatal(e)
	}
	return result
}

func text(result *mcp.CallToolResult) string { return result.Content[0].(*mcp.TextContent).Text }

func (f *fixture) wallet(t *testing.T, actor ledger.User, in ledger.WalletInput) ledger.Wallet {
	t.Helper()
	w, e := f.CreateWallet(t.Context(), actor.ID, "wallet "+in.Name, in)
	if e != nil {
		t.Fatal(e)
	}
	return w
}

func TestListWalletsShowsActiveWalletsWithoutTheirDetails(t *testing.T) {
	f := start(t)
	member, e := f.EnsureUser(t.Context(), "member@example.test", "Member")
	if e != nil {
		t.Fatal(e)
	}
	cash := f.wallet(t, member, ledger.WalletInput{Name: "Cash", Type: "physical", OpeningBalance: "1250.50", Details: "under the mattress"})
	bank := f.wallet(t, member, ledger.WalletInput{Name: "Bank", Type: "bank", Currency: "USD", OpeningBalance: "0", Details: "account 998877"})
	debit := f.wallet(t, member, ledger.WalletInput{Name: "Debit", Type: "card", CardType: "debit", BankWalletID: bank.ID})
	credit := f.wallet(t, member, ledger.WalletInput{Name: "Credit", Type: "card", CardType: "credit", CreditLimit: "5000.25", OpeningBalance: "300"})
	old := f.wallet(t, member, ledger.WalletInput{Name: "Closed", Type: "digital"})
	old.Archived = true
	if _, e = f.UpdateWallet(t.Context(), member.ID, "archive", old); e != nil {
		t.Fatal(e)
	}
	result := callTool(t, f.connect(t), "list_wallets", nil)
	if result.IsError {
		t.Fatal(text(result))
	}
	raw, _ := json.Marshal(result.StructuredContent)
	for _, private := range []string{"mattress", "998877", "Closed", "5000.25"} {
		if strings.Contains(string(raw)+text(result), private) {
			t.Errorf("result contains %q", private)
		}
	}
	var got struct{ Wallets []map[string]string }
	if e = json.Unmarshal(raw, &got); e != nil {
		t.Fatal(e)
	}
	listed := map[string]map[string]string{}
	for _, w := range got.Wallets {
		listed[w["id"]] = w
	}
	want := map[string]map[string]string{
		cash.ID:   {"id": cash.ID, "name": "Cash", "type": "physical", "currency": "BDT", "balance": "1250.50"},
		bank.ID:   {"id": bank.ID, "name": "Bank", "type": "bank", "currency": "USD", "balance": "0.00"},
		debit.ID:  {"id": debit.ID, "name": "Debit", "type": "card", "card_type": "debit", "currency": "USD", "bank_wallet_id": bank.ID},
		credit.ID: {"id": credit.ID, "name": "Credit", "type": "card", "card_type": "credit", "currency": "BDT", "debt": "300.00"},
	}
	if !reflect.DeepEqual(listed, want) {
		t.Fatalf("got %v\nwant %v", listed, want)
	}
}

func TestListCategoriesFiltersByTypeAndLeavesOutArchivedOnes(t *testing.T) {
	f := start(t)
	member, e := f.EnsureUser(t.Context(), "member@example.test", "Member")
	if e != nil {
		t.Fatal(e)
	}
	retired, e := f.CreateCategory(t.Context(), member.ID, "category", ledger.CategoryInput{Name: "Retired", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.ArchiveCategory(t.Context(), member.ID, "archive", retired.ID); e != nil {
		t.Fatal(e)
	}
	all, e := f.Categories(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	session := f.connect(t)
	for _, kind := range []string{"", "income", "expense"} {
		want := map[string]string{}
		for _, c := range all {
			if c.ID != retired.ID && (kind == "" || c.Type == kind) {
				want[c.ID] = c.Name + "/" + c.Type
			}
		}
		arguments := map[string]any{}
		if kind != "" {
			arguments["type"] = kind
		}
		var out struct {
			Categories []struct{ ID, Name, Type string }
		}
		if e = json.Unmarshal([]byte(text(callTool(t, session, "list_categories", arguments))), &out); e != nil {
			t.Fatal(e)
		}
		got := map[string]string{}
		for _, c := range out.Categories {
			got[c.ID] = c.Name + "/" + c.Type
		}
		if len(want) == 0 || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %v, want %v", kind, got, want)
		}
	}
	if refused := callTool(t, session, "list_categories", map[string]any{"type": "transfer"}); !refused.IsError || text(refused) != "Choose income or expense." {
		t.Fatalf("%+v", refused)
	}
}

func TestEveryToolCallLogsOneLineWithoutPrivateData(t *testing.T) {
	f := start(t)
	session := f.connect(t)
	tools, e := session.ListTools(t.Context(), nil)
	if e != nil || len(tools.Tools) != 6 {
		t.Fatal(tools, e)
	}
	type line struct{ Token, Tool, Result, RequestID string }
	var want []line
	expect := func(tool, result string) {
		want = append(want, line{"laptop", tool, result, f.requestIDs[len(f.requestIDs)-1]})
	}
	callTool(t, session, "list_wallets", nil)
	expect("list_wallets", "ok")
	callTool(t, session, "list_categories", map[string]any{"type": "private-value"})
	expect("list_categories", "validation_failed")
	callTool(t, session, "list_categories", map[string]any{"private-field": "private-value"})
	expect("list_categories", "invalid_arguments")
	member, e := f.EnsureUser(t.Context(), "member@example.test", "Member")
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"Private Cash", "Private Bank", "Private Twin", "private twin"} {
		f.wallet(t, member, ledger.WalletInput{Name: name, Type: "bank", OpeningBalance: "98765.43"})
	}
	first, second, third := anotherID(1), anotherID(2), anotherID(3)
	write := func(tool, result string, arguments map[string]any) {
		arguments["amount"], arguments["note"] = "4321.09", "private note"
		callTool(t, session, tool, arguments)
		expect(tool, result)
	}
	write("add_expense", "ok", map[string]any{"wallet": "private cash", "request_id": first})
	write("add_expense", "idempotency_key_reused", map[string]any{"wallet": "private bank", "request_id": first})
	write("add_expense", "ambiguous_name", map[string]any{"wallet": "private twin", "request_id": second})
	write("add_expense", "validation_failed", map[string]any{"wallet": "private cash", "category": "private category", "request_id": second})
	write("record_transfer", "ok", map[string]any{"from_wallet": "private cash", "to_wallet": "private bank", "request_id": second})
	write("record_transfer", "not_found", map[string]any{"from_wallet": "private cash", "to_wallet": "private nowhere", "request_id": third})
	records, e := f.TransactionsPage(t.Context(), app.TransactionFilter{Kind: "expense"}, "", 1)
	if e != nil {
		t.Fatal(e)
	}
	write("correct_record", "ok", map[string]any{"id": records.Items[0].ID, "version": 1, "wallet": "private bank", "reason": "private reason", "request_id": third})
	callTool(t, session, "list_records", map[string]any{"kind": "expense"})
	expect("list_records", "ok")
	if _, e = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "private-tool"}); e == nil {
		t.Fatal("called an unknown tool")
	}
	expect("unknown", "unknown_tool")

	database, e := sql.Open("sqlite", f.path)
	if e != nil {
		t.Fatal(e)
	}
	defer database.Close()
	if _, e = database.Exec(`ALTER TABLE wallets RENAME TO private_table`); e != nil {
		t.Fatal(e)
	}
	failed := callTool(t, session, "list_wallets", nil)
	expect("list_wallets", "internal")
	if !failed.IsError || text(failed) != "Something went wrong on the server. Try again." {
		t.Fatalf("%+v", failed)
	}

	var got []line
	for raw := range strings.Lines(f.log.String()) {
		var entry map[string]any
		if e = json.Unmarshal([]byte(raw), &entry); e != nil {
			t.Fatal(e)
		}
		if entry["msg"] != "mcp tool call" {
			continue
		}
		if len(entry) != 7 {
			t.Errorf("unexpected fields: %s", raw)
		}
		got = append(got, line{entry["token"].(string), entry["tool"].(string), entry["result"].(string), entry["request_id"].(string)})
		if !strings.Contains(f.log.String(), `"msg":"request","request_id":"`+entry["request_id"].(string)+`","method":"POST","route":"/mcp"`) {
			t.Errorf("no access line shares the request ID of %s", raw)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	hash := sha256.Sum256([]byte(f.secret))
	for _, private := range []string{f.secret, hex.EncodeToString(hash[:]), "private", "Private", "4321.09", "98765.43", "no such table", "sfmcp_", "member@example.test"} {
		if strings.Contains(f.log.String(), private) {
			t.Errorf("log contains %q", private)
		}
	}
}

func TestAToolCallRefusedBeforeItReachesAToolStillLogsOneLine(t *testing.T) {
	f := start(t)
	meta := func(capabilities string) string {
		return `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"}` + capabilities + `}`
	}
	for name, tc := range map[string]struct {
		version, body string
		status        int
		mcpName       []string
	}{
		"name is not a string":   {"2025-11-25", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":5}}`, 200, nil},
		"params null":            {"2025-11-25", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":null}`, 200, nil},
		"params array":           {"2025-11-25", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":["private"]}`, 200, nil},
		"no params":              {"2025-11-25", `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, 400, nil},
		"no id":                  {"2025-11-25", `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"private"}}`, 400, nil},
		"unsupported version":    {"2023-01-01", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"private"}}`, 400, nil},
		"no Mcp-Name header":     {"2026-07-28", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_wallets",` + meta(`,"io.modelcontextprotocol/clientCapabilities":{}`) + `}}`, 400, nil},
		"no client capabilities": {"2026-07-28", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_wallets",` + meta("") + `}}`, 400, []string{"list_wallets"}},
	} {
		before := strings.Count(f.log.String(), "mcp tool call")
		if status, body := f.post(t, tc.version, tc.body, tc.mcpName...); status != tc.status {
			t.Errorf("%s: %d %s", name, status, body)
		}
		want := `"msg":"mcp tool call","token":"laptop","tool":"unknown","result":"invalid_arguments","request_id":"` + f.requestIDs[len(f.requestIDs)-1] + `"}`
		if log := f.log.String(); strings.Count(log, "mcp tool call") != before+1 || !strings.Contains(log, want) {
			t.Errorf("%s: want one line with %s", name, want)
		}
	}
	before := strings.Count(f.log.String(), "mcp tool call")
	f.post(t, "2025-11-25", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if log := f.log.String(); strings.Count(log, "mcp tool call") != before || strings.Contains(log, "private") {
		t.Error(log)
	}
}

func TestAStorageFailureWhileLookingUpTheMemberAnswersGenericallyAndRunsNoTool(t *testing.T) {
	f := start(t)
	database, e := sql.Open("sqlite", f.path)
	if e != nil {
		t.Fatal(e)
	}
	defer database.Close()
	if _, e = database.Exec(`ALTER TABLE users RENAME TO private_table`); e != nil {
		t.Fatal(e)
	}
	status, body := f.post(t, "2025-11-25", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_wallets"}}`)
	if status != 500 || !strings.Contains(body, `"code":"internal"`) || strings.Contains(body, "private_table") || strings.Contains(body, "users") {
		t.Errorf("%d %s", status, body)
	}
	if strings.Contains(f.log.String(), "mcp tool call") {
		t.Errorf("a tool ran: %s", f.log.String())
	}
}

func (f *fixture) post(t *testing.T, version, body string, mcpName ...string) (int, string) {
	t.Helper()
	r, e := http.NewRequestWithContext(t.Context(), "POST", f.url, strings.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Protocol-Version", version)
	var message struct{ Method string }
	json.Unmarshal([]byte(body), &message)
	r.Header.Set("Mcp-Method", message.Method)
	r.Header["Mcp-Name"] = mcpName
	resp, e := f.RoundTrip(r)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	out, e := io.ReadAll(resp.Body)
	if e != nil {
		t.Fatal(e)
	}
	return resp.StatusCode, string(out)
}

func TestHandshakeEraClientsAreServedWithoutASession(t *testing.T) {
	f := start(t)
	for _, version := range []string{"2025-03-26", "2025-06-18", "2025-11-25"} {
		status, body := f.post(t, version, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+`","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
		if status != 200 || !strings.Contains(body, `"protocolVersion":"`+version+`"`) {
			t.Fatalf("%s: %d %s", version, status, body)
		}
		status, body = f.post(t, version, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_wallets"}}`)
		if status != 200 || !strings.Contains(body, `"structuredContent":{"wallets":[]}`) {
			t.Fatalf("%s: %d %s", version, status, body)
		}
	}
}

func TestSubscriptionsDoNotHoldAConnectionOpen(t *testing.T) {
	f := start(t)
	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`
	done := make(chan string, 1)
	go func() {
		_, body := f.post(t, "2026-07-28", `{"jsonrpc":"2.0","id":1,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true},`+meta+`}}`)
		done <- body
	}()
	select {
	case body := <-done:
		if !strings.Contains(body, `"id":1`) {
			t.Fatalf("the subscription got no final answer: %s", body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the subscription stayed open")
	}
}
