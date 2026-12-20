package mcpapi

import (
	"context"

	"simply-finance/internal/app"
)

type expenseInput struct {
	Amount    string `json:"amount" jsonschema:"positive amount in the wallet's currency, as a decimal string such as 125.50; never a JSON number"`
	Wallet    string `json:"wallet" jsonschema:"the wallet that paid: its ID or its exact name, ignoring case"`
	RequestID string `json:"request_id" jsonschema:"a new random UUID for each expense; to retry a call, send the same UUID with exactly the same arguments, and it is recorded only once"`
	Date      string `json:"date,omitempty" jsonschema:"YYYY-MM-DD; when omitted, today in Asia/Dhaka at the time the call is recorded, so send it if a retry may come after midnight"`
	Category  string `json:"category,omitempty" jsonschema:"an expense category: its ID or its exact name, ignoring case; Others when omitted"`
	Note      string `json:"note,omitempty"`
	Rate      string `json:"rate,omitempty" jsonschema:"BDT per USD as a decimal string, for a USD wallet; the household's default rate when omitted"`
}

type expenseResult struct {
	ID         string `json:"id"`
	Date       string `json:"date"`
	Amount     string `json:"amount"`
	WalletID   string `json:"wallet_id"`
	CategoryID string `json:"category_id"`
	Rate       string `json:"rate,omitempty"`
	BDTAmount  string `json:"bdt_amount"`
}

type transferInput struct {
	Amount         string `json:"amount" jsonschema:"positive amount sent, in the source wallet's currency, as a decimal string such as 125.50; never a JSON number"`
	FromWallet     string `json:"from_wallet" jsonschema:"the wallet the money leaves: its ID or its exact name, ignoring case"`
	ToWallet       string `json:"to_wallet" jsonschema:"the wallet the money reaches, or the credit card being repaid: its ID or its exact name, ignoring case"`
	RequestID      string `json:"request_id" jsonschema:"a new random UUID for each transfer; to retry a call, send the same UUID with exactly the same arguments, and it is recorded only once"`
	Date           string `json:"date,omitempty" jsonschema:"YYYY-MM-DD; when omitted, today in Asia/Dhaka at the time the call is recorded, so send it if a retry may come after midnight"`
	Note           string `json:"note,omitempty"`
	ReceivedAmount string `json:"received_amount,omitempty" jsonschema:"amount received, in the destination wallet's currency, as a decimal string; only needed between BDT and USD, where it is otherwise converted at the rate"`
	Rate           string `json:"rate,omitempty" jsonschema:"BDT per USD as a decimal string, for a transfer that involves USD; the household's default rate when omitted"`
}

type transferResult struct {
	ID             string `json:"id"`
	Date           string `json:"date"`
	Amount         string `json:"amount"`
	FromWalletID   string `json:"from_wallet_id"`
	ToWalletID     string `json:"to_wallet_id"`
	ReceivedAmount string `json:"received_amount"`
	Rate           string `json:"rate,omitempty"`
	BDTAmount      string `json:"bdt_amount,omitempty"`
}

type correctionInput struct {
	ID             string  `json:"id" jsonschema:"the record's ID"`
	Version        int     `json:"version" jsonschema:"the record's version, as last read; a correction based on an older version is refused"`
	RequestID      string  `json:"request_id" jsonschema:"a new random UUID for each correction; to retry a call, send the same UUID with exactly the same arguments, and it is applied only once"`
	Amount         string  `json:"amount,omitempty" jsonschema:"positive amount in the wallet's currency, as a decimal string such as 125.50; never a JSON number; required when the record moves to a wallet in another currency"`
	Wallet         string  `json:"wallet,omitempty" jsonschema:"the wallet of the income or expense, or the one a transfer leaves: its ID or its exact name, ignoring case"`
	ToWallet       string  `json:"to_wallet,omitempty" jsonschema:"transfers only: the wallet the money reaches: its ID or its exact name, ignoring case"`
	Date           string  `json:"date,omitempty" jsonschema:"YYYY-MM-DD"`
	Category       string  `json:"category,omitempty" jsonschema:"income and expenses only: a category of the record's kind: its ID or its exact name, ignoring case"`
	Note           *string `json:"note,omitempty" jsonschema:"the whole new note; an empty string clears it"`
	ReceivedAmount string  `json:"received_amount,omitempty" jsonschema:"transfers between BDT and USD only: amount received, in the destination wallet's currency, as a decimal string; when omitted, it stays as recorded, so send it too when a new amount or rate changes what was received"`
	Rate           string  `json:"rate,omitempty" jsonschema:"BDT per USD as a decimal string, for a record that involves USD; a new rate alone does not change what a transfer between BDT and USD received"`
	Reason         string  `json:"reason,omitempty" jsonschema:"why the record is corrected, kept in its history"`
}

func (a *API) writeTools() {
	addWriteTool(a, "add_expense", "Record money spent from a wallet or charged to a credit card. Repaying a credit card is a transfer, not an expense.", false, map[string]string{
		"amount": "amount", "wallet_id": "wallet", "request_id": "request_id", "date": "date", "category_id": "category", "note": "note", "rate": "rate",
	}, func(ctx context.Context, member string, in expenseInput) (expenseResult, error) {
		r, e := a.finance.AddExpense(ctx, member, in.RequestID, app.ExpenseRequest{Amount: in.Amount, Wallet: in.Wallet, Date: in.Date, Category: in.Category, Note: in.Note, Rate: in.Rate})
		return expenseResult{ID: r.ID, Date: r.Date, Amount: r.Amount, WalletID: r.WalletID, CategoryID: r.CategoryID, Rate: r.Rate, BDTAmount: r.BDTAmount}, e
	})
	addWriteTool(a, "record_transfer", "Record money moved between two of the household's wallets, including a credit card repayment or an exchange between BDT and USD. A transfer is not spending.", false, map[string]string{
		"amount": "amount", "wallet_id": "from_wallet", "to_wallet_id": "to_wallet", "request_id": "request_id", "date": "date", "note": "note", "received_amount": "received_amount", "rate": "rate",
	}, func(ctx context.Context, member string, in transferInput) (transferResult, error) {
		r, e := a.finance.RecordTransfer(ctx, member, in.RequestID, app.TransferRequest{Amount: in.Amount, FromWallet: in.FromWallet, ToWallet: in.ToWallet, Date: in.Date, Note: in.Note, ReceivedAmount: in.ReceivedAmount, Rate: in.Rate})
		return transferResult{ID: r.ID, Date: r.Date, Amount: r.Amount, FromWalletID: r.WalletID, ToWalletID: r.ToWalletID, ReceivedAmount: r.ReceivedAmount, Rate: r.Rate, BDTAmount: r.BDTAmount}, e
	})
	addWriteTool(a, "correct_record", "Correct an income, expense, or transfer. Omitted fields keep their recorded values, and the prior version stays in the record's history. Find the record and its version with list_records. Opening balances, adjustments, and voided records cannot be corrected, and a record's kind cannot change.", true, map[string]string{
		"version": "version", "request_id": "request_id", "amount": "amount", "wallet_id": "wallet", "to_wallet_id": "to_wallet", "date": "date", "category_id": "category", "note": "note", "received_amount": "received_amount", "rate": "rate", "reason": "reason",
	}, func(ctx context.Context, member string, in correctionInput) (recordItem, error) {
		r, e := a.finance.CorrectRecord(ctx, member, in.RequestID, app.CorrectionRequest{ID: in.ID, Version: in.Version, Amount: in.Amount, Wallet: in.Wallet, ToWallet: in.ToWallet, Date: in.Date, Category: in.Category, Note: in.Note, ReceivedAmount: in.ReceivedAmount, Rate: in.Rate, Reason: in.Reason})
		return newRecordItem(r), e
	})
}
