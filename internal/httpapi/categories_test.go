package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"simply-finance/internal/ledger"
	"testing"
	"time"
)

type handlerTransport struct{ handler http.Handler }

func (transport handlerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	transport.handler.ServeHTTP(recorder, request)
	return recorder.Result(), nil
}

func TestCategoryAndMonthlyHTTP(t *testing.T) {
	s, e := openPrepared(t, filepath.Join(t.TempDir(), "http.sqlite"), time.Now)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	h, e := newHandler(s, testConfig{Users: credentials(t), Origin: "http://localhost:8080", InsecureCookies: true})
	if e != nil {
		t.Fatal(e)
	}
	server := struct{ URL string }{URL: "http://localhost:8080"}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Transport: handlerTransport{handler: h}}
	for _, path := range []string{"/categories", "/monthly?month=2026-09"} {
		status, _ := request(t, c, "GET", server.URL+"/api/v1"+path, nil, "")
		if status != 401 {
			t.Fatal(status)
		}
	}
	if status, _ := request(t, c, "PUT", server.URL+"/api/v1/categories/others-expense", map[string]any{"name": "Misc", "version": 1}, "signed-out"); status != 401 {
		t.Fatalf("signed-out rename %d", status)
	}
	status, body := request(t, c, "POST", server.URL+"/api/v1/login", map[string]string{"email": "sifatul@example.test", "password": "correct horse battery"}, "")
	if status != 200 {
		t.Fatalf("login %d %s", status, body)
	}
	status, body = request(t, c, "POST", server.URL+"/api/v1/categories", ledger.CategoryInput{Name: "Food", Type: "expense"}, "food")
	if status != 200 {
		t.Fatalf("category %d %s", status, body)
	}
	var category ledger.Category
	if e = json.Unmarshal(body, &category); e != nil {
		t.Fatal(e)
	}
	status, body = request(t, c, "PUT", server.URL+"/api/v1/categories/"+category.ID, map[string]any{"name": "Meals", "version": category.Version}, "rename")
	if status != 200 {
		t.Fatalf("rename %d %s", status, body)
	}
	if e = json.Unmarshal(body, &category); e != nil || category.Name != "Meals" || category.Version != 2 {
		t.Fatalf("renamed: %+v %v", category, e)
	}
	status, _ = request(t, c, "PUT", server.URL+"/api/v1/categories/"+category.ID, map[string]any{"name": "Food", "version": 1}, "stale-rename")
	if status != 409 {
		t.Fatalf("stale rename %d", status)
	}
	status, _ = request(t, c, "PUT", server.URL+"/api/v1/categories/no-such-category", map[string]any{"name": "Food", "version": 1}, "unknown-rename")
	if status != 404 {
		t.Fatalf("unknown rename %d", status)
	}
	status, body = request(t, c, "POST", server.URL+"/api/v1/wallets", ledger.WalletInput{Name: "Cash", Type: "physical", OpeningBalance: "1000"}, "wallet")
	if status != 200 {
		t.Fatalf("wallet %d %s", status, body)
	}
	var wallet ledger.Wallet
	if e = json.Unmarshal(body, &wallet); e != nil {
		t.Fatal(e)
	}
	status, body = request(t, c, "POST", server.URL+"/api/v1/transactions", ledger.TransactionInput{Kind: "expense", WalletID: wallet.ID, Amount: "100", Date: "2026-09-14", CategoryID: category.ID}, "expense")
	if status != 200 {
		t.Fatalf("expense %d %s", status, body)
	}
	status, _ = request(t, c, "POST", server.URL+"/api/v1/transactions", ledger.TransactionInput{Kind: "income", WalletID: wallet.ID, Amount: "100", Date: "2026-09-14", CategoryID: category.ID}, "wrong-type")
	if status != 400 {
		t.Fatalf("category type %d", status)
	}
	status, body = request(t, c, "GET", server.URL+"/api/v1/monthly?month=2026-09", nil, "")
	if status != 200 {
		t.Fatalf("monthly %d %s", status, body)
	}
	var monthly ledger.MonthlySpending
	if e = json.Unmarshal(body, &monthly); e != nil {
		t.Fatal(e)
	}
	if monthly.Spent != "100.00" {
		t.Fatalf("monthly: %+v", monthly)
	}
	found := false
	for _, row := range monthly.Categories {
		if row.CategoryID == category.ID {
			found = true
			if row.Percentage != "100.00" {
				t.Fatalf("category share: %+v", row)
			}
		}
	}
	if !found {
		t.Fatal("missing expense category")
	}
	status, body = request(t, c, "PUT", server.URL+"/api/v1/monthly/2026-09/target", map[string]any{"amount": "40000", "version": monthly.Target.Version}, "target")
	if status != 200 {
		t.Fatalf("target %d %s", status, body)
	}
	status, _ = request(t, c, "PUT", server.URL+"/api/v1/monthly/2026-09/target", map[string]any{"amount": "50000", "version": monthly.Target.Version}, "stale")
	if status != 409 {
		t.Fatalf("stale target %d", status)
	}
	status, _ = request(t, c, "GET", server.URL+"/api/v1/monthly?month=bad", nil, "")
	if status != 400 {
		t.Fatal(status)
	}
}

func TestCategoryArchiveHTTP(t *testing.T) {
	h := newHousehold(t)
	signedOut := &http.Client{}
	if status, _ := request(t, signedOut, "POST", h.base+"/categories/others-expense/archive", map[string]any{}, "signed-out"); status != 401 {
		t.Fatalf("signed-out archive %d", status)
	}
	var wallet ledger.Wallet
	var category ledger.Category
	h.me.ok("POST", "/categories", ledger.CategoryInput{Name: "Food", Type: "expense"}, "food", &category)
	h.me.ok("POST", "/wallets", ledger.WalletInput{Name: "Cash", Type: "physical", OpeningBalance: "1000"}, "wallet", &wallet)
	want := ledger.Category{CategoryInput: category.CategoryInput, ID: category.ID, Version: 2, Archived: true}
	for _, attempt := range []struct {
		m   *member
		key string
	}{{h.me, "archive"}, {h.me, "archive"}, {h.spouse, "spouse-archive"}} {
		var got ledger.Category
		attempt.m.ok("POST", "/categories/"+category.ID+"/archive", nil, attempt.key, &got)
		if got != want {
			t.Fatalf("archive with %s: %+v", attempt.key, got)
		}
	}
	var listed []ledger.Category
	h.me.ok("GET", "/categories", nil, "", &listed)
	found := false
	for _, c := range listed {
		found = found || c == want
	}
	if !found {
		t.Fatalf("archived category not listed: %+v", listed)
	}
	expense := ledger.TransactionInput{Kind: "expense", WalletID: wallet.ID, Amount: "10", Date: "2026-09-14", CategoryID: category.ID}
	if env := h.me.fails("POST", "/transactions", expense, "archived-expense", 400, "archived_category"); env.Error.Field != "category_id" {
		t.Fatalf("field: %+v", env)
	}
	h.me.fails("POST", "/categories/"+category.ID+"/archive", nil, "", 400, "validation_failed")
	h.me.fails("POST", "/categories/"+category.ID+"/archive", map[string]any{"version": 2}, "unknown-field", 400, "validation_failed")
	h.me.fails("POST", "/categories/others-expense/archive", nil, "archive-others", 400, "validation_failed")
	h.me.fails("POST", "/categories/no-such-category/archive", nil, "archive-unknown", 404, "not_found")
	h.me.fails("POST", "/categories/no-such-category/unarchive", nil, "unarchive-unknown", 404, "not_found")
	var active ledger.Category
	h.spouse.ok("POST", "/categories/"+category.ID+"/unarchive", nil, "unarchive", &active)
	if active.Archived || active.Version != 3 {
		t.Fatalf("unarchive: %+v", active)
	}
	h.me.ok("POST", "/transactions", expense, "active-expense", nil)
}
