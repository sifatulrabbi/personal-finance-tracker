package ledger

import "strings"

type NameMatch struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	CardType string `json:"card_type,omitempty"`
	Currency string `json:"currency,omitempty"`
}

type AmbiguousName struct {
	Field   string
	Matches []NameMatch
}

func (e *AmbiguousName) Error() string { return e.Unwrap().Error() }

func (e *AmbiguousName) Unwrap() error {
	return &Error{Code: CodeAmbiguousName, Message: "More than one active record has this name. Use an ID instead.", Field: e.Field}
}

type namedRecord struct {
	NameMatch
	archived bool
}

func ChooseWallet(field, ref string, wallets []Wallet) (string, error) {
	records := make([]namedRecord, 0, len(wallets))
	for _, w := range wallets {
		records = append(records, namedRecord{NameMatch{w.ID, w.Name, w.Type, w.CardType, w.Currency}, w.Archived})
	}
	return choose(ref, records, field, WalletNotFound(field, ErrNotFound))
}

func ChooseCategory(kind, ref string, categories []Category) (string, error) {
	records := make([]namedRecord, 0, len(categories))
	for _, c := range categories {
		if c.Type == kind {
			records = append(records, namedRecord{NameMatch{ID: c.ID, Name: c.Name, Type: c.Type}, c.Archived})
		}
	}
	return choose(ref, records, "category_id", CategoryMissing(kind))
}

func choose(ref string, records []namedRecord, field string, missing error) (string, error) {
	var active []NameMatch
	archivedID := ""
	for _, r := range records {
		if r.ID == ref {
			return r.ID, nil
		}
		if !strings.EqualFold(r.Name, ref) {
			continue
		}
		if r.archived {
			archivedID = r.ID
		} else {
			active = append(active, r.NameMatch)
		}
	}
	switch {
	case len(active) == 1:
		return active[0].ID, nil
	case len(active) > 1:
		return "", &AmbiguousName{Field: field, Matches: active}
	case archivedID != "":
		return archivedID, nil
	}
	return "", missing
}
