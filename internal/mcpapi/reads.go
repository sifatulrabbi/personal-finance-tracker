package mcpapi

import (
	"context"

	"simply-finance/internal/app"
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

type recordFilter struct {
	Kind   string `json:"kind,omitempty" jsonschema:"list only this kind: income, expense, transfer, opening, or adjustment"`
	From   string `json:"from,omitempty" jsonschema:"earliest date to list, as YYYY-MM-DD"`
	To     string `json:"to,omitempty" jsonschema:"latest date to list, as YYYY-MM-DD"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor from the previous page, sent with the same filters"`
}

type recordItem struct {
	ID             string `json:"id"`
	Version        int    `json:"version" jsonschema:"changes with every correction; correct_record needs the current one"`
	Kind           string `json:"kind" jsonschema:"income, expense, transfer, opening, or adjustment"`
	Date           string `json:"date"`
	Amount         string `json:"amount" jsonschema:"in the wallet's currency, as a decimal string"`
	WalletID       string `json:"wallet_id"`
	ToWalletID     string `json:"to_wallet_id,omitempty"`
	ReceivedAmount string `json:"received_amount,omitempty"`
	CategoryID     string `json:"category_id,omitempty"`
	Rate           string `json:"rate,omitempty"`
	BDTAmount      string `json:"bdt_amount,omitempty"`
	Note           string `json:"note,omitempty"`
}

func newRecordItem(r ledger.Transaction) recordItem {
	return recordItem{ID: r.ID, Version: r.Version, Kind: r.Kind, Date: r.Date, Amount: r.Amount, WalletID: r.WalletID, ToWalletID: r.ToWalletID, ReceivedAmount: r.ReceivedAmount, CategoryID: r.CategoryID, Rate: r.Rate, BDTAmount: r.BDTAmount, Note: r.Note}
}

type recordList struct {
	Records    []recordItem `json:"records"`
	NextCursor string       `json:"next_cursor,omitempty" jsonschema:"present when older records remain"`
}

const recordsPerPage = 50

func (a *API) recordTools() {
	addReadTool(a, "list_records", "List the household's records with their IDs and versions, newest date first, 50 at a time. Voided records are left out.", func(ctx context.Context, in recordFilter) (recordList, error) {
		out := recordList{Records: []recordItem{}}
		page, e := a.finance.TransactionsPage(ctx, app.TransactionFilter{Kind: in.Kind, From: in.From, To: in.To}, in.Cursor, recordsPerPage)
		for _, r := range page.Items {
			out.Records = append(out.Records, newRecordItem(r))
		}
		if page.NextCursor != nil {
			out.NextCursor = *page.NextCursor
		}
		return out, e
	})
}
