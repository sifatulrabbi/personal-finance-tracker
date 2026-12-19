package mcpapi

import (
	"context"

	"simply-finance/internal/ledger"
)

type walletItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Type         string `json:"type" jsonschema:"physical, bank, digital, or card"`
	CardType     string `json:"card_type,omitempty" jsonschema:"credit or debit; cards only"`
	Currency     string `json:"currency"`
	Balance      string `json:"balance,omitempty" jsonschema:"money held, as a decimal string; absent on credit cards and linked debit cards"`
	Debt         string `json:"debt,omitempty" jsonschema:"money owed, as a decimal string; credit cards only"`
	BankWalletID string `json:"bank_wallet_id,omitempty" jsonschema:"the bank wallet that a linked debit card draws from and whose balance it uses; if no listed wallet has this ID, the bank wallet is archived and the card cannot be used for spending"`
}

type walletList struct {
	Wallets []walletItem `json:"wallets"`
}

func (a *API) walletTools() {
	addReadTool(a, "list_wallets", "List the household's active wallets with their current balance, or the debt owed on credit cards.", func(ctx context.Context, _ struct{}) (walletList, error) {
		wallets, e := a.finance.Wallets(ctx)
		out := walletList{Wallets: []walletItem{}}
		for _, w := range wallets {
			if w.Archived {
				continue
			}
			item := walletItem{ID: w.ID, Name: w.Name, Type: w.Type, CardType: w.CardType, Currency: w.Currency, BankWalletID: w.BankWalletID}
			switch {
			case w.CardType == "credit":
				item.Debt = w.Debt
			case w.BankWalletID == "":
				item.Balance = w.Balance
			}
			out.Wallets = append(out.Wallets, item)
		}
		return out, e
	})
}

type categoryFilter struct {
	Type string `json:"type,omitempty" jsonschema:"list only this type: income or expense"`
}

type categoryItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type" jsonschema:"income or expense"`
}

type categoryList struct {
	Categories []categoryItem `json:"categories"`
}

func (a *API) categoryTools() {
	addReadTool(a, "list_categories", "List the household's active income and expense categories, optionally of one type.", func(ctx context.Context, in categoryFilter) (categoryList, error) {
		out := categoryList{Categories: []categoryItem{}}
		if in.Type != "" && in.Type != "income" && in.Type != "expense" {
			return out, ledger.Invalid("type", "Choose income or expense.")
		}
		categories, e := a.finance.Categories(ctx)
		for _, c := range categories {
			if !c.Archived && (in.Type == "" || c.Type == in.Type) {
				out.Categories = append(out.Categories, categoryItem{ID: c.ID, Name: c.Name, Type: c.Type})
			}
		}
		return out, e
	})
}
