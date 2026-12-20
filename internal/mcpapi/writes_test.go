package mcpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"simply-finance/internal/app"
	"simply-finance/internal/ledger"
)

const requestID = "3f2b8c1e-5a4d-4c6b-9e7f-0a1b2c3d4e5f"

func anotherID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func (f *fixture) member(t *testing.T) ledger.User {
	t.Helper()
	u, e := f.EnsureUser(t.Context(), "member@example.test", "Member")
	if e != nil {
		t.Fatal(e)
	}
	return u
}

func (f *fixture) cash(t *testing.T) ledger.Wallet {
	t.Helper()
	return f.wallet(t, f.member(t), ledger.WalletInput{Name: "Cash", Type: "physical", OpeningBalance: "1000"})
}

func (f *fixture) balance(t *testing.T, id string) string {
	t.Helper()
	w, e := f.Service.Wallet(t.Context(), id)
	if e != nil {
		t.Fatal(e)
	}
	return w.Balance
}

func (f *fixture) count(t *testing.T, kind string) int {
	t.Helper()
	page, e := f.TransactionsPage(t.Context(), app.TransactionFilter{Kind: kind}, "", 200)
	if e != nil {
		t.Fatal(e)
	}
	return len(page.Items)
}

func fields(t *testing.T, result *mcp.CallToolResult) map[string]string {
	t.Helper()
	if result.IsError {
		t.Fatal(text(result))
	}
	out := map[string]string{}
	if e := json.Unmarshal([]byte(text(result)), &out); e != nil {
		t.Fatal(e)
	}
	return out
}

func TestWriteToolsDescribeThemselvesAsSafeToRetry(t *testing.T) {
	tools, e := start(t).connect(t).ListTools(t.Context(), nil)
	if e != nil {
		t.Fatal(e)
	}
	writes := 0
	for _, tool := range tools.Tools {
		if strings.HasPrefix(tool.Name, "list_") {
			continue
		}
		writes++
		a := tool.Annotations
		if a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint != (tool.Name == "correct_record") || !a.IdempotentHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: %+v", tool.Name, a)
		}
		schema, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(schema), "author") || strings.Contains(string(schema), `"number"`) {
			t.Errorf("%s: %s", tool.Name, schema)
		}
	}
	if writes != 3 {
		t.Error(writes)
	}
}

func TestAddExpenseRecordsOnceForTheTokensMember(t *testing.T) {
	f := start(t)
	cash := f.cash(t)
	session := f.connect(t)
	arguments := map[string]any{"amount": "100.5", "wallet": "CASH", "request_id": requestID, "date": "2026-09-14", "category": "groceries", "note": "rice"}
	got := fields(t, callTool(t, session, "add_expense", arguments))
	record, e := f.Transaction(t.Context(), got["id"])
	if e != nil || record.ActorEmail != "member@example.test" || record.Note != "rice" || record.Kind != "expense" {
		t.Fatalf("%+v %v", record, e)
	}
	want := map[string]string{"id": record.ID, "date": "2026-09-14", "amount": "100.50", "wallet_id": cash.ID, "category_id": "expense-groceries", "bdt_amount": "100.50"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	arguments["request_id"] = strings.ToUpper(requestID)
	if again := fields(t, callTool(t, session, "add_expense", arguments)); fmt.Sprint(again) != fmt.Sprint(got) {
		t.Errorf("retry: %v", again)
	}
	arguments["amount"] = "7"
	if refused := callTool(t, session, "add_expense", arguments); !refused.IsError || text(refused) != "request_id: This request_id was already used with different arguments. To retry, repeat the first call's exact arguments. Use a new UUID only for a different expense, transfer, or correction." {
		t.Errorf("%s", text(refused))
	}
	arguments["request_id"], arguments["author"] = anotherID(1), "other@example.test"
	if refused := callTool(t, session, "add_expense", arguments); !refused.IsError {
		t.Error("accepted an author")
	}
	if f.balance(t, cash.ID) != "899.50" || f.count(t, "expense") != 1 {
		t.Error("recorded more than once")
	}
}

func TestRecordTransferRepaysACardAndExchangesCurrencies(t *testing.T) {
	f := start(t)
	cash := f.cash(t)
	card := f.wallet(t, f.member(t), ledger.WalletInput{Name: "Card", Type: "card", CardType: "credit", OpeningBalance: "500"})
	dollars := f.wallet(t, f.member(t), ledger.WalletInput{Name: "Dollars", Type: "bank", Currency: "USD"})
	session := f.connect(t)
	fields(t, callTool(t, session, "record_transfer", map[string]any{"amount": "200", "from_wallet": "cash", "to_wallet": "card", "request_id": anotherID(1), "date": "2026-09-14"}))
	got := fields(t, callTool(t, session, "record_transfer", map[string]any{"amount": "250", "from_wallet": cash.ID, "to_wallet": dollars.ID, "received_amount": "2", "rate": "125", "note": "travel", "request_id": anotherID(2), "date": "2026-09-14"}))
	want := map[string]string{"id": got["id"], "date": "2026-09-14", "amount": "250.00", "from_wallet_id": cash.ID, "to_wallet_id": dollars.ID, "received_amount": "2.00", "rate": "125.000000", "bdt_amount": "250.00"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if record, e := f.Transaction(t.Context(), got["id"]); e != nil || record.Note != "travel" {
		t.Errorf("%+v %v", record, e)
	}
	repaid, e := f.Service.Wallet(t.Context(), card.ID)
	if e != nil || repaid.Debt != "300.00" || f.balance(t, cash.ID) != "550.00" || f.balance(t, dollars.ID) != "2.00" || f.count(t, "expense") != 0 {
		t.Errorf("%+v %v", repaid, e)
	}
}

func TestRefusalsNameTheToolsOwnInputAndRecordNothing(t *testing.T) {
	f := start(t)
	f.cash(t)
	member := f.member(t)
	f.wallet(t, member, ledger.WalletInput{Name: "Dollars", Type: "bank", Currency: "USD", OpeningBalance: "10"})
	closed := f.wallet(t, member, ledger.WalletInput{Name: "Closed", Type: "bank"})
	closed.Archived = true
	if _, e := f.UpdateWallet(t.Context(), member.ID, "archive", closed); e != nil {
		t.Fatal(e)
	}
	session := f.connect(t)
	for _, tc := range []struct{ tool, input, value, want string }{
		{"add_expense", "wallet", "Nowhere", "wallet: Wallet not found."},
		{"add_expense", "wallet", "Closed", "wallet: This wallet is archived. Choose an active wallet."},
		{"add_expense", "wallet", "Dollars", "rate: Enter a BDT per USD rate or set a default rate in Settings."},
		{"add_expense", "category", "Nothing", "category: Choose an existing expense category."},
		{"add_expense", "amount", "-5", "amount: Enter a positive amount with at most two decimal places."},
		{"add_expense", "date", "yesterday", "date: Enter a date as YYYY-MM-DD."},
		{"add_expense", "rate", "zero", "rate: Enter a positive rate with at most six decimal places."},
		{"add_expense", "note", strings.Repeat("n", 2001), "note: Keep the note to at most 2,000 bytes."},
		{"add_expense", "request_id", "payment-1", "request_id: Send a UUID, such as one from a random generator, and reuse it only to retry the same request."},
		{"record_transfer", "from_wallet", "Nowhere", "from_wallet: Wallet not found."},
		{"record_transfer", "to_wallet", "Nowhere", "to_wallet: Wallet not found."},
		{"record_transfer", "to_wallet", "cash", "to_wallet: Choose a different wallet to transfer to."},
		{"record_transfer", "received_amount", "none", "received_amount: Enter a positive received amount with at most two decimal places."},
	} {
		arguments := map[string]any{"amount": "1", "wallet": "Cash", "request_id": requestID}
		if tc.tool == "record_transfer" {
			arguments = map[string]any{"amount": "1", "from_wallet": "Cash", "to_wallet": "Dollars", "request_id": requestID}
		}
		arguments[tc.input] = tc.value
		if got := callTool(t, session, tc.tool, arguments); !got.IsError || text(got) != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.tool, tc.input, text(got), tc.want)
		}
	}
	if f.count(t, "expense")+f.count(t, "transfer") != 0 {
		t.Error("a refused call recorded something")
	}
}

func TestAnAmbiguousNameReturnsItsMatchesToTheClient(t *testing.T) {
	f := start(t)
	member := f.member(t)
	f.cash(t)
	bank := f.wallet(t, member, ledger.WalletInput{Name: "City", Type: "bank"})
	card := f.wallet(t, member, ledger.WalletInput{Name: "city", Type: "card", CardType: "debit", BankWalletID: bank.ID})
	refused := callTool(t, f.connect(t), "record_transfer", map[string]any{"amount": "1", "from_wallet": "Cash", "to_wallet": "CITY", "request_id": requestID})
	message, matches, found := strings.Cut(text(refused), " Matches: ")
	if !refused.IsError || !found || message != "to_wallet: More than one active record has this name. Use an ID instead." {
		t.Fatal(text(refused))
	}
	var got []map[string]string
	if e := json.Unmarshal([]byte(matches), &got); e != nil {
		t.Fatal(e)
	}
	want := []map[string]string{
		{"id": bank.ID, "name": "City", "type": "bank", "currency": "BDT"},
		{"id": card.ID, "name": "city", "type": "card", "card_type": "debit", "currency": "BDT"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) || f.count(t, "transfer") != 0 {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func TestJSONNumbersAreRefusedForAmountsAndRates(t *testing.T) {
	f := start(t)
	f.cash(t)
	session := f.connect(t)
	for _, tc := range []struct{ tool, input string }{{"add_expense", "amount"}, {"add_expense", "rate"}, {"record_transfer", "amount"}, {"record_transfer", "received_amount"}, {"record_transfer", "rate"}} {
		arguments := map[string]any{"amount": "1", "wallet": "Cash", "request_id": requestID}
		if tc.tool == "record_transfer" {
			arguments = map[string]any{"amount": "1", "from_wallet": "Cash", "to_wallet": "Cash", "request_id": requestID}
		}
		arguments[tc.input] = json.Number("1.5")
		if got := callTool(t, session, tc.tool, arguments); !got.IsError || !strings.Contains(text(got), tc.input) {
			t.Errorf("%s %s: %s", tc.tool, tc.input, text(got))
		}
	}
	if got := strings.Count(f.log.String(), `"result":"invalid_arguments"`); got != 5 || f.count(t, "expense") != 0 {
		t.Error(got)
	}
}

func TestAFailedWriteAsksForARetryWithTheSameRequestID(t *testing.T) {
	f := start(t)
	session := f.connect(t)
	database, e := sql.Open("sqlite", f.path)
	if e != nil {
		t.Fatal(e)
	}
	defer database.Close()
	if _, e = database.Exec(`ALTER TABLE wallets RENAME TO private_table`); e != nil {
		t.Fatal(e)
	}
	failed := callTool(t, session, "add_expense", map[string]any{"amount": "1", "wallet": "Cash", "request_id": requestID})
	if !failed.IsError || text(failed) != "Something went wrong on the server. Try again with the same request_id and exactly the same arguments." {
		t.Error(text(failed))
	}
}

func TestWritesHaveTheirOwnHourlyAllowance(t *testing.T) {
	var elapsed atomic.Int64
	begin := time.Now()
	f := startAt(t, time.Now, func() time.Time { return begin.Add(time.Duration(elapsed.Load())) })
	cash := f.cash(t)
	session := f.connect(t)
	expense := func(n int) *mcp.CallToolResult {
		return callTool(t, session, "add_expense", map[string]any{"amount": "1", "wallet": "Cash", "request_id": anotherID(n)})
	}
	for n := range 30 {
		fields(t, expense(n))
		elapsed.Add(int64(time.Minute))
	}
	refused := expense(30)
	if !refused.IsError || text(refused) != "This token used up its write calls for the hour. Try again in 1800 seconds with the same request_id." {
		t.Fatal(text(refused))
	}
	if !strings.Contains(f.log.String(), `"tool":"add_expense","result":"rate_limited"`) || f.balance(t, cash.ID) != "970.00" {
		t.Error("the refused write was not logged or was recorded")
	}
	if listed := callTool(t, session, "list_wallets", nil); listed.IsError {
		t.Error(text(listed))
	}
	elapsed.Add(int64(30 * time.Minute))
	fields(t, expense(30))
}

func TestParallelCallsWithOneRequestIDRecordOnce(t *testing.T) {
	f := start(t)
	cash := f.cash(t)
	session := f.connect(t)
	ids := make([]string, 12)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			result, e := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "add_expense", Arguments: map[string]any{"amount": "100", "wallet": "Cash", "request_id": requestID}})
			var out struct{ ID string }
			if e != nil || result.IsError || json.Unmarshal([]byte(text(result)), &out) != nil {
				t.Errorf("%+v %v", result, e)
				return
			}
			ids[i] = out.ID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatal(ids)
		}
	}
	if f.balance(t, cash.ID) != "900.00" {
		t.Error(f.balance(t, cash.ID))
	}
}

const expenseCall = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_expense","arguments":{"amount":"100","wallet":"Cash","date":"2026-09-14","request_id":"` + requestID + `"}}}`

func (f *fixture) abandonableCall(ctx context.Context, body string) error {
	r, e := http.NewRequestWithContext(ctx, "POST", f.url, strings.NewReader(body))
	if e != nil {
		return e
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	resp, e := f.RoundTrip(r)
	if e == nil {
		resp.Body.Close()
	}
	return e
}

func (f *fixture) retryRecordsOnce(t *testing.T, cash ledger.Wallet) {
	t.Helper()
	for range 2 {
		if status, body := f.post(t, "2025-11-25", expenseCall); status != 200 || !strings.Contains(body, `"structuredContent":{`) {
			t.Fatalf("%d %s", status, body)
		}
	}
	if f.balance(t, cash.ID) != "900.00" || f.count(t, "expense") != 1 {
		t.Errorf("balance %s after %d expenses", f.balance(t, cash.ID), f.count(t, "expense"))
	}
}

func TestARetryReplaysAWriteWhoseAnswerWasLost(t *testing.T) {
	f := start(t)
	cash := f.cash(t)
	if e := f.abandonableCall(t.Context(), expenseCall); e != nil {
		t.Fatal(e)
	}
	if f.balance(t, cash.ID) != "900.00" {
		t.Fatal("the first call did not commit")
	}
	f.retryRecordsOnce(t, cash)
}

func TestARetryRecordsOnceAfterADisconnectInsideTheWrite(t *testing.T) {
	var armed atomic.Bool
	var readings atomic.Int32
	inside, release := make(chan struct{}), make(chan struct{})
	f := startAt(t, func() time.Time {
		if armed.Load() && readings.Add(1) == 2 {
			close(inside)
			<-release
		}
		return time.Now()
	}, time.Now)
	cash := f.cash(t)
	armed.Store(true)
	ctx, disconnect := context.WithCancel(t.Context())
	abandoned := make(chan error, 1)
	go func() { abandoned <- f.abandonableCall(ctx, expenseCall) }()
	served := <-f.served
	<-inside
	disconnect()
	if e := <-abandoned; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	<-served.Done()
	close(release)
	f.retryRecordsOnce(t, cash)
	if strings.Contains(f.log.String(), `"result":"canceled"`) {
		t.Error("a call that reached its tool was logged as never run")
	}
}

func TestDisconnectsAtAnyMomentNeverLoseOrRepeatAWrite(t *testing.T) {
	var elapsed atomic.Int64
	begin := time.Now()
	f := startAt(t, time.Now, func() time.Time { return begin.Add(time.Duration(elapsed.Load())) })
	cash := f.cash(t)
	const writes = 40
	for n := range writes {
		elapsed.Add(int64(time.Hour))
		body := strings.Replace(strings.Replace(expenseCall, requestID, anotherID(n), 1), `"100"`, `"1"`, 1)
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(n)*150*time.Microsecond)
		f.abandonableCall(ctx, body)
		cancel()
		if status, answer := f.post(t, "2025-11-25", body); status != 200 || !strings.Contains(answer, `"structuredContent":{`) {
			t.Fatalf("%d %s", status, answer)
		}
	}
	if f.balance(t, cash.ID) != "960.00" || f.count(t, "expense") != writes {
		t.Errorf("balance %s after %d expenses", f.balance(t, cash.ID), f.count(t, "expense"))
	}
}
