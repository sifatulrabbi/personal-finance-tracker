package app_test

import (
	"errors"
	"reflect"
	"testing"

	"simply-finance/internal/app"
	"simply-finance/internal/ledger"
)

const correctionID = "00000000-0000-4000-8000-0000000000c1"

func TestACorrectionChangesOnlyWhatItSendsAndKeepsHistory(t *testing.T) {
	s := openStore(t)
	author := user(t, s)
	editor, e := s.EnsureUser(ctx, "afra@example.test", "Afra")
	if e != nil {
		t.Fatal(e)
	}
	cash := createWallet(t, s, author, "Cash", "BDT", "", "1000")
	bank := createWallet(t, s, author, "Bank", "BDT", "", "1000")
	category(t, s, author, "Boots")
	hobby := category(t, s, author, "Hobby")
	first, e := s.AddExpense(ctx, author.ID, requestID, app.ExpenseRequest{Amount: "100", Wallet: "Cash", Date: "2026-09-10", Category: "Boots", Note: "scarf"})
	if e != nil {
		t.Fatal(e)
	}
	want := first
	want.Version, want.CategoryID, want.Reason, want.ActorEmail = 2, hobby.ID, "wrong category", editor.Email
	second, e := s.CorrectRecord(ctx, editor.ID, correctionID, app.CorrectionRequest{ID: first.ID, Version: 1, Category: "hobby", Reason: "wrong category"})
	if e != nil || !reflect.DeepEqual(second, want) {
		t.Fatalf("got %+v %v\nwant %+v", second, e, want)
	}
	empty := ""
	third, e := s.CorrectRecord(ctx, editor.ID, anotherRequest(1), app.CorrectionRequest{ID: first.ID, Version: 2, Amount: "40", Wallet: "bank", Date: "2026-09-11", Note: &empty})
	if e != nil || third.Amount != "40.00" || third.WalletID != bank.ID || third.Date != "2026-09-11" || third.Note != "" || third.CategoryID != hobby.ID || third.Reason != "" {
		t.Fatalf("%+v %v", third, e)
	}
	if got := balances(t, s); got[cash.ID] != "1000.00" || got[bank.ID] != "960.00" {
		t.Error(got)
	}
	history, e := s.History(ctx, first.ID)
	if e != nil || !reflect.DeepEqual(history, []ledger.Transaction{first, second, third}) {
		t.Errorf("%+v %v", history, e)
	}
}

func TestACorrectedTransferKeepsItsAmountsConsistent(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	for name, currency := range map[string]string{"Cash": "BDT", "Bank": "BDT", "Dollars": "USD", "Savings": "USD"} {
		createWallet(t, s, u, name, currency, "", "1000")
	}
	same := app.TransferRequest{Amount: "100", FromWallet: "Cash", ToWallet: "Bank"}
	exchange := app.TransferRequest{Amount: "250", FromWallet: "Cash", ToWallet: "Dollars", ReceivedAmount: "2.1", Rate: "125"}
	for i, tc := range []struct {
		name           string
		sent           app.TransferRequest
		edit           app.CorrectionRequest
		amount, gained string
	}{
		{"same currency follows the amount", same, app.CorrectionRequest{Amount: "80"}, "80.00", "80.00"},
		{"exchange keeps what was received", exchange, app.CorrectionRequest{Amount: "260"}, "260.00", "2.10"},
		{"exchange moved within its currencies", exchange, app.CorrectionRequest{ToWallet: "Savings"}, "250.00", "2.10"},
		{"new received amount", exchange, app.CorrectionRequest{ReceivedAmount: "2"}, "250.00", "2.00"},
		{"destination now in dollars", same, app.CorrectionRequest{ToWallet: "Dollars", Rate: "125"}, "100.00", "0.80"},
		{"destination now in taka", exchange, app.CorrectionRequest{ToWallet: "Bank"}, "250.00", "250.00"},
	} {
		r, e := s.RecordTransfer(ctx, u.ID, anotherRequest(2*i), tc.sent)
		if e != nil {
			t.Fatal(tc.name, e)
		}
		tc.edit.ID, tc.edit.Version = r.ID, 1
		got, e := s.CorrectRecord(ctx, u.ID, anotherRequest(2*i+1), tc.edit)
		if e != nil || got.Amount != tc.amount || got.ReceivedAmount != tc.gained {
			t.Errorf("%s: %+v %v", tc.name, got, e)
		}
	}
}

func TestATransferRecordedWithoutARateKeepsNone(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	createWallet(t, s, u, "Cash", "BDT", "", "20000")
	createWallet(t, s, u, "Dollars", "USD", "", "1000")
	createWallet(t, s, u, "Savings", "USD", "", "1000")
	var sent []ledger.Transaction
	for i, in := range []app.TransferRequest{
		{Amount: "100", FromWallet: "Dollars", ToWallet: "Cash", ReceivedAmount: "11000"},
		{Amount: "100", FromWallet: "Dollars", ToWallet: "Savings"},
		{Amount: "110", FromWallet: "Cash", ToWallet: "Dollars", ReceivedAmount: "1"},
	} {
		r, e := s.RecordTransfer(ctx, u.ID, anotherRequest(i), in)
		if e != nil {
			t.Fatal(e)
		}
		sent = append(sent, r)
	}
	if _, e := s.SetRate(ctx, u.ID, "rate", "130", 1); e != nil {
		t.Fatal(e)
	}
	note := "checked"
	for i, want := range sent {
		want.Version, want.Note = 2, note
		got, e := s.CorrectRecord(ctx, u.ID, anotherRequest(10+i), app.CorrectionRequest{ID: want.ID, Version: 1, Note: &note})
		if e != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v %v\nwant %+v", got, e, want)
		}
	}
	moved, e := s.CorrectRecord(ctx, u.ID, anotherRequest(20), app.CorrectionRequest{ID: sent[0].ID, Version: 2, Wallet: "Savings"})
	if e != nil || moved.Rate != "130.000000" {
		t.Errorf("a newly named wallet takes the default rate: %+v %v", moved, e)
	}
}

func TestRefusedCorrectionsChangeNothing(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	cash := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	createWallet(t, s, u, "Dollars", "USD", "", "1000")
	closed := createWallet(t, s, u, "Closed", "BDT", "", "0")
	editWallet(t, s, u, closed.ID, func(w *ledger.Wallet) { w.Archived = true })
	opening := records(t, s, "opening")[0]
	expense, e := s.AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "100", Wallet: "Cash"})
	if e != nil {
		t.Fatal(e)
	}
	transfer, e := s.RecordTransfer(ctx, u.ID, anotherRequest(1), app.TransferRequest{Amount: "125", FromWallet: "Cash", ToWallet: "Dollars", Rate: "125"})
	if e != nil {
		t.Fatal(e)
	}
	voided, e := s.AddExpense(ctx, u.ID, anotherRequest(2), app.ExpenseRequest{Amount: "5", Wallet: "Cash"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.ReviseTransaction(ctx, u.ID, "void", voided.ID, 1, ledger.TransactionInput{Reason: "duplicate"}, true); e != nil {
		t.Fatal(e)
	}
	before := balances(t, s)
	for name, tc := range map[string]struct {
		in          app.CorrectionRequest
		code, field string
	}{
		"nothing to change":      {app.CorrectionRequest{ID: expense.ID, Version: 1, Reason: "none"}, "validation_failed", ""},
		"unknown record":         {app.CorrectionRequest{ID: "missing", Version: 1, Amount: "1"}, "not_found", ""},
		"stale version":          {app.CorrectionRequest{ID: expense.ID, Version: 2, Wallet: "Dollars"}, "stale_version", "version"},
		"opening balance":        {app.CorrectionRequest{ID: opening.ID, Version: 1, Amount: "1"}, "not_correctable", ""},
		"voided record":          {app.CorrectionRequest{ID: voided.ID, Version: 2, Amount: "1"}, "already_settled", ""},
		"voided since it's read": {app.CorrectionRequest{ID: voided.ID, Version: 1, Amount: "1"}, "already_settled", ""},
		"unknown wallet":         {app.CorrectionRequest{ID: expense.ID, Version: 1, Wallet: "Nowhere"}, "not_found", "wallet_id"},
		"archived wallet":        {app.CorrectionRequest{ID: expense.ID, Version: 1, Wallet: "Closed"}, "archived_wallet", "wallet_id"},
		"currency, no amount":    {app.CorrectionRequest{ID: expense.ID, Version: 1, Wallet: "Dollars", Rate: "125"}, "validation_failed", "amount"},
		"unknown category":       {app.CorrectionRequest{ID: expense.ID, Version: 1, Category: "Nothing"}, "validation_failed", "category_id"},
		"category on transfer":   {app.CorrectionRequest{ID: transfer.ID, Version: 1, Category: "Others"}, "validation_failed", "category_id"},
		"destination on expense": {app.CorrectionRequest{ID: expense.ID, Version: 1, ToWallet: "Dollars"}, "validation_failed", "to_wallet_id"},
		"same wallet twice":      {app.CorrectionRequest{ID: transfer.ID, Version: 1, Amount: "1", Wallet: "Dollars"}, "validation_failed", "to_wallet_id"},
		"bad amount":             {app.CorrectionRequest{ID: expense.ID, Version: 1, Amount: "-1"}, "validation_failed", "amount"},
		"bad date":               {app.CorrectionRequest{ID: expense.ID, Version: 1, Date: "yesterday"}, "validation_failed", "date"},
	} {
		t.Run(name, func(t *testing.T) {
			_, e := s.CorrectRecord(ctx, u.ID, correctionID, tc.in)
			refused(t, e, tc.code, tc.field)
		})
	}
	if after := balances(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("balances %v, want %v", after, before)
	}
	if _, e = s.CorrectRecord(ctx, u.ID, correctionID, app.CorrectionRequest{ID: expense.ID, Version: 1, Amount: "60"}); e != nil || balances(t, s)[cash.ID] != "815.00" {
		t.Errorf("a refused call used up its request ID: %v %v", e, balances(t, s))
	}
}

func TestACorrectionsRequestIDReplaysOrRefuses(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	cash := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	createWallet(t, s, u, "Bank", "BDT", "", "1000")
	record, e := s.AddExpense(ctx, u.ID, requestID, app.ExpenseRequest{Amount: "100", Wallet: "Cash"})
	if e != nil {
		t.Fatal(e)
	}
	note, other, empty := "tea", "coffee", ""
	original := app.CorrectionRequest{ID: record.ID, Version: 1, Amount: "90", Note: &note}
	first, e := s.CorrectRecord(ctx, u.ID, correctionID, original)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.CorrectRecord(ctx, u.ID, anotherRequest(1), app.CorrectionRequest{ID: record.ID, Version: 2, Amount: "80"}); e != nil {
		t.Fatal(e)
	}
	again, e := s.CorrectRecord(ctx, u.ID, correctionID, original)
	if e != nil || !reflect.DeepEqual(again, first) || balances(t, s)[cash.ID] != "920.00" {
		t.Errorf("retry: %+v %v %v", again, e, balances(t, s))
	}
	for name, edit := range map[string]func(*app.CorrectionRequest){
		"id":              func(in *app.CorrectionRequest) { in.ID = "other" },
		"version":         func(in *app.CorrectionRequest) { in.Version = 2 },
		"amount":          func(in *app.CorrectionRequest) { in.Amount = "91" },
		"wallet":          func(in *app.CorrectionRequest) { in.Wallet = "Bank" },
		"to wallet":       func(in *app.CorrectionRequest) { in.ToWallet = "Bank" },
		"date":            func(in *app.CorrectionRequest) { in.Date = "2026-09-14" },
		"category":        func(in *app.CorrectionRequest) { in.Category = "Others" },
		"note":            func(in *app.CorrectionRequest) { in.Note = &other },
		"cleared note":    func(in *app.CorrectionRequest) { in.Note = &empty },
		"omitted note":    func(in *app.CorrectionRequest) { in.Note = nil },
		"received amount": func(in *app.CorrectionRequest) { in.ReceivedAmount = "90" },
		"rate":            func(in *app.CorrectionRequest) { in.Rate = "120" },
		"reason":          func(in *app.CorrectionRequest) { in.Reason = "typo" },
	} {
		changed := original
		edit(&changed)
		if _, e := s.CorrectRecord(ctx, u.ID, correctionID, changed); !errors.Is(e, ledger.ErrIdempotencyKeyReused) {
			t.Errorf("%s: %v", name, e)
		}
	}
}
