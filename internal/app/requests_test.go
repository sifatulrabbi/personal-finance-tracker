package app_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"simply-finance/internal/app"
	"simply-finance/internal/apptest"
	"simply-finance/internal/ledger"
)

const requestID = "3f2b8c1e-5a4d-4c6b-9e7f-0a1b2c3d4e5f"

func records(t *testing.T, s *apptest.Household, kind string) []ledger.Transaction {
	t.Helper()
	page, e := s.TransactionsPage(ctx, app.TransactionFilter{Kind: kind, IncludeVoided: true}, "", 200)
	if e != nil {
		t.Fatal(e)
	}
	return page.Items
}

func category(t *testing.T, s *apptest.Household, u ledger.User, name string) ledger.Category {
	t.Helper()
	c, e := s.CreateCategory(ctx, u.ID, "category-"+name, ledger.CategoryInput{Name: name, Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	return c
}

func editWallet(t *testing.T, s *apptest.Household, u ledger.User, id string, edit func(*ledger.Wallet)) {
	t.Helper()
	w, e := s.Wallet(ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	edit(&w)
	if _, e = s.UpdateWallet(ctx, u.ID, "edit-"+id+w.Name, w); e != nil {
		t.Fatal(e)
	}
}

func refused(t *testing.T, e error, code, field string) {
	t.Helper()
	var known *ledger.Error
	if !errors.As(e, &known) || known.Code != code || known.Field != field {
		t.Errorf("got %v (%+v), want %s on %q", e, known, code, field)
	}
}

func TestAnExpenseIsRecordedFromNamesWithDefaults(t *testing.T) {
	s, c, _ := clockedStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	food := category(t, s, u, "Snacks")
	c.Set(time.Date(2026, 9, 14, 18, 30, 0, 0, time.UTC))
	r, e := s.AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "12.5", Wallet: "cash"})
	if e != nil || r.Kind != "expense" || r.WalletID != w.ID || r.Amount != "12.50" || r.Date != "2026-09-15" || r.CategoryID != "others-expense" || r.ActorEmail != u.Email {
		t.Fatalf("%+v %v", r, e)
	}
	r, e = s.AddExpense(ctx, u.ID, "00000000-0000-4000-8000-000000000001", app.ExpenseRequest{Amount: "1", Wallet: w.ID, Date: "2026-09-01", Category: "SNACKS", Note: "tea"})
	if e != nil || r.Date != "2026-09-01" || r.CategoryID != food.ID || r.Note != "tea" {
		t.Fatalf("%+v %v", r, e)
	}
	if got := balances(t, s)[w.ID]; got != "986.50" {
		t.Fatal(got)
	}
}

func TestARetryReplaysAfterWhatItDependedOnChanged(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *apptest.Household, *clock, ledger.User, map[string]string){
		"midnight passed": func(_ *testing.T, _ *apptest.Household, c *clock, _ ledger.User, _ map[string]string) {
			c.Set(c.Now().Add(24 * time.Hour))
		},
		"wallets renamed": func(t *testing.T, s *apptest.Household, _ *clock, u ledger.User, ids map[string]string) {
			editWallet(t, s, u, ids["Cash"], func(w *ledger.Wallet) { w.Name = "Pocket" })
			editWallet(t, s, u, ids["Savings"], func(w *ledger.Wallet) { w.Name = "Vault" })
		},
		"wallets archived": func(t *testing.T, s *apptest.Household, _ *clock, u ledger.User, ids map[string]string) {
			editWallet(t, s, u, ids["Cash"], func(w *ledger.Wallet) { w.Archived = true })
			editWallet(t, s, u, ids["Savings"], func(w *ledger.Wallet) { w.Archived = true })
		},
		"wallet names taken again": func(t *testing.T, s *apptest.Household, _ *clock, u ledger.User, _ map[string]string) {
			createWallet(t, s, u, "CASH", "BDT", "", "50")
			createWallet(t, s, u, "SAVINGS", "BDT", "", "50")
		},
		"category renamed": func(t *testing.T, s *apptest.Household, _ *clock, u ledger.User, ids map[string]string) {
			if _, e := s.RenameCategory(ctx, u.ID, "rename", ids["Snacks"], 1, "Treats"); e != nil {
				t.Fatal(e)
			}
		},
		"category archived": func(t *testing.T, s *apptest.Household, _ *clock, u ledger.User, ids map[string]string) {
			if _, e := s.ArchiveCategory(ctx, u.ID, "archive", ids["Snacks"]); e != nil {
				t.Fatal(e)
			}
		},
		"category name taken again": func(t *testing.T, s *apptest.Household, _ *clock, u ledger.User, _ map[string]string) {
			category(t, s, u, "SNACKS")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, c, _ := clockedStore(t)
			u := user(t, s)
			cash := createWallet(t, s, u, "Cash", "BDT", "", "1000")
			savings := createWallet(t, s, u, "Savings", "BDT", "", "0")
			snacks := category(t, s, u, "Snacks")
			expense := app.ExpenseRequest{Amount: "100", Wallet: "cash", Category: "snacks"}
			transfer := app.TransferRequest{Amount: "200", FromWallet: "cash", ToWallet: "savings"}
			const transferID = "00000000-0000-4000-8000-000000000002"
			first, e := s.AddExpense(ctx, u.ID, requestID, expense)
			if e != nil {
				t.Fatal(e)
			}
			moved, e := s.RecordTransfer(ctx, u.ID, transferID, transfer)
			if e != nil {
				t.Fatal(e)
			}
			change(t, s, c, u, map[string]string{"Cash": cash.ID, "Savings": savings.ID, "Snacks": snacks.ID})
			if again, e := s.AddExpense(ctx, u.ID, strings.ToUpper(requestID), expense); e != nil || !reflect.DeepEqual(again, first) {
				t.Errorf("expense: got %+v %v\nwant %+v", again, e, first)
			}
			if again, e := s.RecordTransfer(ctx, u.ID, transferID, transfer); e != nil || !reflect.DeepEqual(again, moved) {
				t.Errorf("transfer: got %+v %v\nwant %+v", again, e, moved)
			}
			if got := balances(t, s); got[cash.ID] != "700.00" || got[savings.ID] != "200.00" {
				t.Errorf("balances %v", got)
			}
			if len(records(t, s, "expense")) != 1 || len(records(t, s, "transfer")) != 1 {
				t.Error("a retry recorded again")
			}
		})
	}
}

func TestARequestIDIsRefusedForDifferentInputs(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	createWallet(t, s, u, "Bank", "BDT", "", "1000")
	original := app.ExpenseRequest{Amount: "100", Wallet: "Cash"}
	if _, e := s.AddExpense(ctx, u.ID, requestID, original); e != nil {
		t.Fatal(e)
	}
	for name, edit := range map[string]func(*app.ExpenseRequest){
		"amount":   func(in *app.ExpenseRequest) { in.Amount = "101" },
		"wallet":   func(in *app.ExpenseRequest) { in.Wallet = "Bank" },
		"date":     func(in *app.ExpenseRequest) { in.Date = "2026-09-14" },
		"category": func(in *app.ExpenseRequest) { in.Category = "Groceries" },
		"note":     func(in *app.ExpenseRequest) { in.Note = "other" },
		"rate":     func(in *app.ExpenseRequest) { in.Rate = "120" },
	} {
		changed := original
		edit(&changed)
		if _, e := s.AddExpense(ctx, u.ID, requestID, changed); !errors.Is(e, ledger.ErrIdempotencyKeyReused) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if _, e := s.RecordTransfer(ctx, u.ID, requestID, app.TransferRequest{Amount: "100", FromWallet: "Cash", ToWallet: "Bank"}); !errors.Is(e, ledger.ErrIdempotencyKeyReused) {
		t.Errorf("another operation: %v", e)
	}
	if got := balances(t, s)[w.ID]; got != "900.00" {
		t.Error(got)
	}
}

func TestATransfersRequestIDIsRefusedForDifferentInputs(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	createWallet(t, s, u, "Bank", "BDT", "", "1000")
	original := app.TransferRequest{Amount: "100", FromWallet: "Cash", ToWallet: "Bank"}
	if _, e := s.RecordTransfer(ctx, u.ID, requestID, original); e != nil {
		t.Fatal(e)
	}
	for name, edit := range map[string]func(*app.TransferRequest){
		"amount":          func(in *app.TransferRequest) { in.Amount = "101" },
		"from wallet":     func(in *app.TransferRequest) { in.FromWallet = "Savings" },
		"to wallet":       func(in *app.TransferRequest) { in.ToWallet = "Savings" },
		"date":            func(in *app.TransferRequest) { in.Date = "2026-09-14" },
		"note":            func(in *app.TransferRequest) { in.Note = "other" },
		"received amount": func(in *app.TransferRequest) { in.ReceivedAmount = "100" },
		"rate":            func(in *app.TransferRequest) { in.Rate = "120" },
	} {
		changed := original
		edit(&changed)
		if _, e := s.RecordTransfer(ctx, u.ID, requestID, changed); !errors.Is(e, ledger.ErrIdempotencyKeyReused) {
			t.Errorf("%s: %v", name, e)
		}
	}
	if got := balances(t, s)[w.ID]; got != "900.00" {
		t.Error(got)
	}
}

func TestARequestIDMustBeAUUIDAndFailuresLeaveItUnused(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	in := app.ExpenseRequest{Amount: "100", Wallet: "Cash"}
	for _, id := range []string{"", "payment-1", strings.ReplaceAll(requestID, "-", ""), "{" + requestID + "}", "urn:uuid:" + requestID, requestID + "\n", " " + requestID, strings.Replace(requestID, "3", "g", 1)} {
		_, e := s.AddExpense(ctx, u.ID, id, in)
		refused(t, e, ledger.CodeValidationFailed, "request_id")
	}
	if len(records(t, s, "expense")) != 0 {
		t.Fatal("recorded without a UUID")
	}
	if _, e := s.AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "100", Wallet: "Csah"}); e == nil {
		t.Fatal("accepted an unknown wallet")
	}
	if _, e := s.AddExpense(ctx, u.ID, requestID, in); e != nil || balances(t, s)[w.ID] != "900.00" {
		t.Fatalf("corrected request after a refusal: %v", e)
	}
}

func TestRequestIDsNeverMeetOtherKeysOfTheSameMember(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	for _, key := range []string{requestID, "mcp:" + requestID} {
		if _, e := s.CreateTransaction(ctx, u.ID, key, ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "1", Date: "2026-09-14"}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "10", Wallet: "Cash"}); e != nil {
		t.Fatal(e)
	}
	if got := balances(t, s)[w.ID]; got != "988.00" {
		t.Error(got)
	}
}

func TestRefusedNamesRecordNothing(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	createWallet(t, s, u, "Cash", "BDT", "", "1000")
	createWallet(t, s, u, "Twin", "BDT", "", "1000")
	createWallet(t, s, u, "twin", "BDT", "", "1000")
	closed := createWallet(t, s, u, "Closed", "BDT", "", "0")
	editWallet(t, s, u, closed.ID, func(w *ledger.Wallet) { w.Archived = true })
	retired := category(t, s, u, "Retired")
	if _, e := s.ArchiveCategory(ctx, u.ID, "archive", retired.ID); e != nil {
		t.Fatal(e)
	}
	before := balances(t, s)
	for _, tc := range []struct{ wallet, category, code, field string }{
		{"TWIN", "", ledger.CodeAmbiguousName, "wallet_id"},
		{"Nowhere", "", ledger.CodeNotFound, "wallet_id"},
		{"", "", ledger.CodeNotFound, "wallet_id"},
		{"closed", "", ledger.CodeArchivedWallet, "wallet_id"},
		{closed.ID, "", ledger.CodeArchivedWallet, "wallet_id"},
		{"Cash", "Nothing", ledger.CodeValidationFailed, "category_id"},
		{"Cash", "others-income", ledger.CodeValidationFailed, "category_id"},
		{"Cash", "retired", ledger.CodeArchivedCategory, "category_id"},
		{"Cash", retired.ID, ledger.CodeArchivedCategory, "category_id"},
	} {
		_, e := s.AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "1", Wallet: tc.wallet, Category: tc.category})
		refused(t, e, tc.code, tc.field)
	}
	for _, tc := range []struct{ from, to, code, field string }{
		{"Cash", "Twin", ledger.CodeAmbiguousName, "to_wallet_id"},
		{"Twin", "Cash", ledger.CodeAmbiguousName, "wallet_id"},
		{"Cash", "Nowhere", ledger.CodeNotFound, "to_wallet_id"},
		{"Cash", "Closed", ledger.CodeArchivedWallet, "to_wallet_id"},
		{"Cash", "cash", ledger.CodeValidationFailed, "to_wallet_id"},
	} {
		_, e := s.RecordTransfer(ctx, u.ID, requestID, app.TransferRequest{Amount: "1", FromWallet: tc.from, ToWallet: tc.to})
		refused(t, e, tc.code, tc.field)
	}
	if !reflect.DeepEqual(balances(t, s), before) || len(records(t, s, "expense"))+len(records(t, s, "transfer")) != 0 {
		t.Error("a refused request recorded something")
	}
}

func TestALinkedDebitCardChosenByNameSpendsFromItsBank(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	bank := createWallet(t, s, u, "City Bank", "BDT", "", "1000")
	card, e := s.CreateWallet(ctx, u.ID, "card", ledger.WalletInput{Name: "City Card", Type: "card", CardType: "debit", BankWalletID: bank.ID})
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "100", Wallet: "city card"})
	if e != nil || r.WalletID != card.ID || balances(t, s)[bank.ID] != "900.00" {
		t.Fatalf("%+v %v %v", r, e, balances(t, s))
	}
	_, e = s.RecordTransfer(ctx, u.ID, "00000000-0000-4000-8000-000000000003", app.TransferRequest{Amount: "1", FromWallet: "City Bank", ToWallet: "City Card"})
	refused(t, e, ledger.CodeValidationFailed, "to_wallet_id")
	editWallet(t, s, u, bank.ID, func(w *ledger.Wallet) { w.Archived = true })
	_, e = s.AddExpense(ctx, u.ID, "00000000-0000-4000-8000-000000000004", app.ExpenseRequest{Amount: "1", Wallet: "City Card"})
	refused(t, e, ledger.CodeArchivedWallet, "wallet_id")
}

func TestARepaymentReducesDebtAndCurrencyTransfersKeepTheirRate(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	bank := createWallet(t, s, u, "Bank", "BDT", "", "5000")
	credit := createWallet(t, s, u, "Credit", "BDT", "credit", "800")
	dollars := createWallet(t, s, u, "Dollars", "USD", "", "0")
	move := func(id string, in app.TransferRequest) ledger.Transaction {
		t.Helper()
		r, e := s.RecordTransfer(ctx, u.ID, id, in)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	move(requestID, app.TransferRequest{Amount: "300", FromWallet: "bank", ToWallet: "credit", Note: "September"})
	if w, e := s.Wallet(ctx, credit.ID); e != nil || w.Debt != "500.00" {
		t.Errorf("%+v %v", w, e)
	}
	month, e := s.Monthly(ctx, "2026-09")
	if e != nil || month.Spent != "0.00" {
		t.Errorf("%+v %v", month, e)
	}
	derived := move("00000000-0000-4000-8000-000000000005", app.TransferRequest{Amount: "1200", FromWallet: "bank", ToWallet: "dollars", Rate: "120"})
	entered := move("00000000-0000-4000-8000-000000000006", app.TransferRequest{Amount: "1250", FromWallet: "bank", ToWallet: "dollars", ReceivedAmount: "10", Rate: "125"})
	if _, e = s.SetRate(ctx, u.ID, "rate", "130", 1); e != nil {
		t.Fatal(e)
	}
	for id, want := range map[string][2]string{derived.ID: {"120.000000", "10.00"}, entered.ID: {"125.000000", "10.00"}} {
		if r, e := s.Transaction(ctx, id); e != nil || r.Rate != want[0] || r.ReceivedAmount != want[1] {
			t.Errorf("%+v %v", r, e)
		}
	}
	if got := balances(t, s); got[bank.ID] != "2250.00" || got[dollars.ID] != "20.00" {
		t.Error(got)
	}
}

func TestParallelRequestsWithOneIDRecordOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parallel.sqlite")
	stores := make([]*apptest.Household, 2)
	for i := range stores {
		s, e := openPrepared(t, path, time.Now)
		if e != nil {
			t.Fatal(e)
		}
		defer s.Close()
		stores[i] = s
	}
	u := user(t, stores[0])
	w := createWallet(t, stores[0], u, "Cash", "BDT", "", "1000")
	ids := make([]string, 20)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			r, e := stores[i%2].AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "100", Wallet: "Cash"})
			if e != nil {
				t.Error(e)
			}
			ids[i] = r.ID
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatal(ids)
		}
	}
	if got := balances(t, stores[0])[w.ID]; got != "900.00" {
		t.Error(got)
	}
}

func anotherRequest(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
