package mcpapi_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"simply-finance/internal/ledger"
)

type listed struct {
	Records    []map[string]any `json:"records"`
	NextCursor string           `json:"next_cursor"`
}

func (f *fixture) list(t *testing.T, session *mcp.ClientSession, arguments map[string]any) listed {
	t.Helper()
	var out listed
	result := callTool(t, session, "list_records", arguments)
	if e := json.Unmarshal([]byte(text(result)), &out); result.IsError || e != nil {
		t.Fatal(text(result), e)
	}
	return out
}

func TestAClientFindsARecordAndCorrectsItOnce(t *testing.T) {
	f := start(t)
	cash := f.cash(t)
	bank := f.wallet(t, f.member(t), ledger.WalletInput{Name: "Bank", Type: "bank", OpeningBalance: "500"})
	session := f.connect(t)
	fields(t, callTool(t, session, "add_expense", map[string]any{"amount": "100", "wallet": "Cash", "request_id": anotherID(1), "date": "2026-09-14", "note": "rice"}))
	found := f.list(t, session, map[string]any{"kind": "expense", "from": "2026-09-14", "to": "2026-09-14"}).Records
	if len(found) != 1 {
		t.Fatal(found)
	}
	id := found[0]["id"]
	want := map[string]any{"id": id, "version": 1.0, "kind": "expense", "date": "2026-09-14", "amount": "100.00", "wallet_id": cash.ID, "category_id": "others-expense", "bdt_amount": "100.00", "note": "rice"}
	if fmt.Sprint(found[0]) != fmt.Sprint(want) {
		t.Errorf("got %v\nwant %v", found[0], want)
	}
	correction := map[string]any{"id": id, "version": 1, "request_id": anotherID(2), "category": "groceries", "amount": "80", "wallet": "bank", "note": "", "date": "2026-09-13", "reason": "typo"}
	want = map[string]any{"id": id, "version": 2.0, "kind": "expense", "date": "2026-09-13", "amount": "80.00", "wallet_id": bank.ID, "category_id": "expense-groceries", "bdt_amount": "80.00"}
	for range 2 {
		result := callTool(t, session, "correct_record", correction)
		var got map[string]any
		if e := json.Unmarshal([]byte(text(result)), &got); e != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("got %s\nwant %v", text(result), want)
		}
	}
	history, e := f.History(t.Context(), id.(string))
	if e != nil || len(history) != 2 || history[0].Note != "rice" || history[1].Reason != "typo" || history[1].ActorEmail != "member@example.test" {
		t.Errorf("%+v %v", history, e)
	}
	if f.balance(t, cash.ID) != "1000.00" || f.balance(t, bank.ID) != "420.00" {
		t.Error(f.balance(t, cash.ID), f.balance(t, bank.ID))
	}
}

func TestATransferIsCorrectedWithItsOwnInputs(t *testing.T) {
	f := start(t)
	f.cash(t)
	f.wallet(t, f.member(t), ledger.WalletInput{Name: "Dollars", Type: "bank", Currency: "USD"})
	savings := f.wallet(t, f.member(t), ledger.WalletInput{Name: "Savings", Type: "bank", Currency: "USD"})
	session := f.connect(t)
	sent := fields(t, callTool(t, session, "record_transfer", map[string]any{"amount": "250", "from_wallet": "Cash", "to_wallet": "Dollars", "rate": "125", "request_id": anotherID(1)}))
	result := callTool(t, session, "correct_record", map[string]any{"id": sent["id"], "version": 1, "request_id": anotherID(2), "to_wallet": "savings", "received_amount": "2.5", "rate": "100"})
	want := map[string]any{"id": sent["id"], "version": 2.0, "kind": "transfer", "date": sent["date"], "amount": "250.00", "wallet_id": sent["from_wallet_id"], "to_wallet_id": savings.ID, "received_amount": "2.50", "rate": "100.000000", "bdt_amount": "250.00"}
	if got := f.list(t, session, map[string]any{"kind": "transfer"}).Records; len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	record, e := f.Transaction(t.Context(), sent["id"])
	if e != nil || result.IsError || record.ToWalletID != savings.ID || record.ReceivedAmount != "2.50" || record.Rate != "100.000000" || f.balance(t, savings.ID) != "2.50" {
		t.Errorf("%s %+v %v", text(result), record, e)
	}
}

func TestRefusedCorrectionsNameTheToolsInput(t *testing.T) {
	f := start(t)
	f.cash(t)
	session := f.connect(t)
	id := fields(t, callTool(t, session, "add_expense", map[string]any{"amount": "1", "wallet": "Cash", "request_id": anotherID(1)}))["id"]
	for _, tc := range []struct {
		input string
		value any
		want  string
	}{
		{"wallet", "Nowhere", "wallet: Wallet not found."},
		{"to_wallet", "Cash", "to_wallet: Only transfers have a destination wallet."},
		{"category", "Nothing", "category: Choose an existing expense category."},
		{"version", 2, "version: This record changed since it was loaded. Reload it and try again."},
		{"id", "missing", "Record not found."},
		{"reason", strings.Repeat("r", 501), "reason: Keep the reason to at most 500 bytes."},
	} {
		arguments := map[string]any{"id": id, "version": 1, "request_id": anotherID(2), "amount": "2"}
		arguments[tc.input] = tc.value
		if got := callTool(t, session, "correct_record", arguments); !got.IsError || text(got) != tc.want {
			t.Errorf("%s: got %q, want %q", tc.input, text(got), tc.want)
		}
	}
	if got := f.list(t, session, map[string]any{"kind": "expense"}).Records; len(got) != 1 || got[0]["version"] != 1.0 {
		t.Error(got)
	}
}

func TestListRecordsPagesWithoutRepeatsAndLeavesOutVoidedRecords(t *testing.T) {
	f := start(t)
	cash := f.cash(t)
	member := f.member(t)
	for n := range 60 {
		r, e := f.CreateTransaction(t.Context(), member.ID, anotherID(n), ledger.TransactionInput{Kind: "expense", WalletID: cash.ID, Amount: "1", Date: "2026-09-14"})
		if e != nil {
			t.Fatal(e)
		}
		if n == 0 {
			if _, e = f.ReviseTransaction(t.Context(), member.ID, "void", r.ID, 1, ledger.TransactionInput{Reason: "duplicate"}, true); e != nil {
				t.Fatal(e)
			}
		}
	}
	session := f.connect(t)
	first := f.list(t, session, map[string]any{"kind": "expense"})
	second := f.list(t, session, map[string]any{"kind": "expense", "cursor": first.NextCursor})
	seen := map[any]bool{}
	for _, r := range append(first.Records, second.Records...) {
		seen[r["id"]] = true
	}
	if len(first.Records) != 50 || len(second.Records) != 9 || len(seen) != 59 || second.NextCursor != "" {
		t.Error(len(first.Records), len(second.Records), len(seen), second.NextCursor)
	}
	if refused := callTool(t, session, "list_records", map[string]any{"cursor": "nonsense"}); !refused.IsError {
		t.Error("accepted an unreadable cursor")
	}
}

func TestListRecordsFiltersByDate(t *testing.T) {
	f := start(t)
	cash := f.cash(t)
	for n, date := range []string{"2026-09-13", "2026-09-14", "2026-09-15"} {
		if _, e := f.CreateTransaction(t.Context(), f.member(t).ID, anotherID(n), ledger.TransactionInput{Kind: "expense", WalletID: cash.ID, Amount: "1", Date: date}); e != nil {
			t.Fatal(e)
		}
	}
	session := f.connect(t)
	for want, filter := range map[string]map[string]any{
		"2026-09-15 2026-09-14": {"kind": "expense", "from": "2026-09-14"},
		"2026-09-14 2026-09-13": {"kind": "expense", "to": "2026-09-14"},
	} {
		var dates []string
		for _, r := range f.list(t, session, filter).Records {
			dates = append(dates, r["date"].(string))
		}
		if got := strings.Join(dates, " "); got != want {
			t.Errorf("%v: got %s, want %s", filter, got, want)
		}
	}
}
