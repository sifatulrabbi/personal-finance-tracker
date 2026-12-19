package ledger

import (
	"errors"
	"testing"
)

func TestAWalletIsChosenByIDOrByExactNameIgnoringCase(t *testing.T) {
	wallets := []Wallet{
		{ID: "cash", Name: "Cash"},
		{ID: "closed-cash", Name: "cash", Archived: true},
		{ID: "bank", Name: "City Bank", Type: "bank"},
		{ID: "card", Name: "city bank", Type: "card", CardType: "debit", BankWalletID: "bank"},
		{ID: "closed", Name: "Old", Archived: true},
		{ID: "impostor", Name: "bank"},
		{ID: "bangla", Name: "বিকাশ"},
		{ID: "accent", Name: "Épargne"},
	}
	for ref, want := range map[string]string{
		"cash":        "cash",
		"CASH":        "cash",
		"closed-cash": "closed-cash",
		"bank":        "bank",
		"BANK":        "impostor",
		"card":        "card",
		"old":         "closed",
		"বিকাশ":       "bangla",
		"éPARGNE":     "accent",
	} {
		if got, e := ChooseWallet("wallet_id", ref, wallets); e != nil || got != want {
			t.Errorf("%q: got %q %v, want %q", ref, got, e, want)
		}
	}
	for _, ref := range []string{"", " ", "Cas", "Cash ", "City"} {
		_, e := ChooseWallet("to_wallet_id", ref, wallets)
		var known *Error
		if !errors.As(e, &known) || *known != (Error{Code: CodeNotFound, Message: "Wallet not found.", Field: "to_wallet_id"}) {
			t.Errorf("%q: %v", ref, e)
		}
	}
}

func TestAnAmbiguousNameReturnsItsActiveMatches(t *testing.T) {
	_, e := ChooseWallet("wallet_id", "CITY BANK", []Wallet{
		{ID: "bank", Name: "City Bank", Type: "bank", Currency: "USD"},
		{ID: "card", Name: "city bank", Type: "card", CardType: "debit", Currency: "USD", BankWalletID: "bank"},
		{ID: "closed", Name: "City Bank", Archived: true},
		{ID: "other", Name: "City Bank 2"},
	})
	var ambiguous *AmbiguousName
	var known *Error
	if !errors.As(e, &ambiguous) || !errors.As(e, &known) || !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	if known.Code != CodeAmbiguousName || known.Field != "wallet_id" || e.Error() != "More than one active record has this name. Use an ID instead." {
		t.Errorf("%+v", known)
	}
	want := []NameMatch{{ID: "bank", Name: "City Bank", Type: "bank", Currency: "USD"}, {ID: "card", Name: "city bank", Type: "card", CardType: "debit", Currency: "USD"}}
	if len(ambiguous.Matches) != 2 || ambiguous.Matches[0] != want[0] || ambiguous.Matches[1] != want[1] {
		t.Errorf("%+v", ambiguous.Matches)
	}
}

func TestACategoryIsChosenOnlyAmongItsOwnType(t *testing.T) {
	category := func(id, name, kind string) Category {
		return Category{ID: id, CategoryInput: CategoryInput{Name: name, Type: kind}}
	}
	categories := []Category{category("in", "Gifts", "income"), category("out", "Gifts", "expense"), category("salary", "Salary", "income"), category("a", "Food", "expense"), category("b", "food", "expense")}
	if got, e := ChooseCategory("expense", "gifts", categories); e != nil || got != "out" {
		t.Error(got, e)
	}
	for _, ref := range []string{"salary", "in", "nothing", ""} {
		_, e := ChooseCategory("expense", ref, categories)
		var known *Error
		if !errors.As(e, &known) || known.Code != CodeValidationFailed || known.Field != "category_id" || known.Message != "Choose an existing expense category." {
			t.Errorf("%q: %v", ref, e)
		}
	}
	var ambiguous *AmbiguousName
	if _, e := ChooseCategory("expense", "FOOD", categories); !errors.As(e, &ambiguous) || ambiguous.Field != "category_id" || len(ambiguous.Matches) != 2 {
		t.Error(e)
	}
}
