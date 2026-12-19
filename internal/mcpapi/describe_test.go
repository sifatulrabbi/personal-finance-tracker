package mcpapi

import (
	"errors"
	"fmt"
	"testing"

	"simply-finance/internal/ledger"
)

func TestErrorsWithoutAFixedMessageMapLikeTheHTTPAPI(t *testing.T) {
	for _, tc := range []struct {
		e            error
		result, text string
	}{
		{fmt.Errorf("private: %w", ledger.ErrInvalid), "validation_failed", "The request is invalid."},
		{fmt.Errorf("private: %w", ledger.ErrConflict), "stale_version", "This record changed since it was loaded. Reload it and try again."},
	} {
		if result, shown := describe(tc.e, map[string]string{"amount": "amount"}); result != tc.result || shown.Error() != tc.text {
			t.Errorf("%v: %s %v", tc.e, result, shown)
		}
	}
	if result, _ := describe(errors.New("private"), nil); result != resultInternal {
		t.Error(result)
	}
}
