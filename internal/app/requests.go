package app

import (
	"context"
	"regexp"
	"strings"

	"simply-finance/internal/ledger"
)

type ExpenseRequest struct {
	Amount, Wallet, Date, Category, Note, Rate string
}

type TransferRequest struct {
	Amount, FromWallet, ToWallet, Date, Note, ReceivedAmount, Rate string
}

func (s *Service) AddExpense(ctx context.Context, actor, requestID string, in ExpenseRequest) (ledger.Transaction, error) {
	return writeRequest(ctx, s, actor, requestID, "expense.request", in, func(tx Tx) (ledger.Transaction, error) {
		record := ledger.TransactionInput{Kind: "expense", Amount: in.Amount, Date: s.dateOrToday(in.Date), Note: in.Note, Rate: in.Rate}
		wallets, e := tx.Wallets()
		if e != nil {
			return ledger.Transaction{}, e
		}
		if record.WalletID, e = ledger.ChooseWallet("wallet_id", in.Wallet, wallets); e != nil {
			return ledger.Transaction{}, e
		}
		if in.Category != "" {
			categories, e := tx.Categories()
			if e != nil {
				return ledger.Transaction{}, e
			}
			if record.CategoryID, e = ledger.ChooseCategory(record.Kind, in.Category, categories); e != nil {
				return ledger.Transaction{}, e
			}
		}
		return s.createTransaction(tx, actor, record, "")
	})
}

func (s *Service) RecordTransfer(ctx context.Context, actor, requestID string, in TransferRequest) (ledger.Transaction, error) {
	return writeRequest(ctx, s, actor, requestID, "transfer.request", in, func(tx Tx) (ledger.Transaction, error) {
		record := ledger.TransactionInput{Kind: "transfer", Amount: in.Amount, Date: s.dateOrToday(in.Date), Note: in.Note, ReceivedAmount: in.ReceivedAmount, Rate: in.Rate}
		wallets, e := tx.Wallets()
		if e != nil {
			return ledger.Transaction{}, e
		}
		if record.WalletID, e = ledger.ChooseWallet("wallet_id", in.FromWallet, wallets); e != nil {
			return ledger.Transaction{}, e
		}
		if record.ToWalletID, e = ledger.ChooseWallet("to_wallet_id", in.ToWallet, wallets); e != nil {
			return ledger.Transaction{}, e
		}
		return s.createTransaction(tx, actor, record, "")
	})
}

type CorrectionRequest struct {
	ID                                                                     string
	Version                                                                int
	Amount, Wallet, ToWallet, Date, Category, ReceivedAmount, Rate, Reason string
	Note                                                                   *string
}

func (in CorrectionRequest) changesNothing() bool {
	return in.Note == nil && in == CorrectionRequest{ID: in.ID, Version: in.Version, Reason: in.Reason}
}

func (s *Service) CorrectRecord(ctx context.Context, actor, requestID string, in CorrectionRequest) (ledger.Transaction, error) {
	return writeRequest(ctx, s, actor, requestID, "correction.request", in, func(tx Tx) (ledger.Transaction, error) {
		if in.changesNothing() {
			return ledger.Transaction{}, ledger.Invalid("", "Send at least one field to change.")
		}
		old, e := tx.Transaction(in.ID)
		if e != nil {
			return old, e
		}
		if old.Voided {
			return old, ledger.ErrVoided
		}
		if e = ledger.CheckRevisable(old, in.Version, false, in.Reason); e != nil {
			return old, e
		}
		record, e := correctedInput(tx, old, in)
		if e != nil {
			return old, e
		}
		return s.revise(tx, actor, old, in.Version, record, false)
	})
}

func correctedInput(tx Tx, old ledger.Transaction, in CorrectionRequest) (ledger.TransactionInput, error) {
	record := ledger.TransactionInput{Kind: old.Kind, WalletID: old.WalletID, ToWalletID: old.ToWalletID, Amount: in.Amount, ReceivedAmount: in.ReceivedAmount, Rate: in.Rate, Date: old.Date, Note: old.Note, Reason: in.Reason}
	if in.Date != "" {
		record.Date = in.Date
	}
	if in.Note != nil {
		record.Note = *in.Note
	}
	wallets, e := tx.Wallets()
	if e != nil {
		return record, e
	}
	if in.Wallet != "" {
		if record.WalletID, e = ledger.ChooseWallet("wallet_id", in.Wallet, wallets); e != nil {
			return record, e
		}
	}
	if in.ToWallet != "" {
		if record.ToWalletID, e = ledger.ChooseWallet("to_wallet_id", in.ToWallet, wallets); e != nil {
			return record, e
		}
	}
	if record.CategoryID = in.Category; in.Category != "" && old.Kind != "transfer" {
		categories, e := tx.Categories()
		if e != nil {
			return record, e
		}
		if record.CategoryID, e = ledger.ChooseCategory(old.Kind, in.Category, categories); e != nil {
			return record, e
		}
	}
	currency := map[string]string{}
	for _, w := range wallets {
		currency[w.ID] = w.Currency
	}
	was := ledger.Currencies{From: currency[old.WalletID], To: currency[old.ToWalletID]}
	now := ledger.Currencies{From: currency[record.WalletID], To: currency[record.ToWalletID]}
	return ledger.CarryAmounts(old, record, was, now)
}

func (s *Service) dateOrToday(date string) string {
	if date == "" {
		return s.today()
	}
	return date
}

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

const requestKeyPrefix = "request\n"

func writeRequest[T any](ctx context.Context, s *Service, actor, requestID, operation string, sent any, fn func(Tx) (T, error)) (T, error) {
	if !uuid.MatchString(requestID) {
		var zero T
		return zero, ledger.Invalid("request_id", "Send a UUID, such as one from a random generator, and reuse it only to retry the same request.")
	}
	return write(ctx, s, actor, requestKeyPrefix+strings.ToLower(requestID), operation, sent, fn)
}
