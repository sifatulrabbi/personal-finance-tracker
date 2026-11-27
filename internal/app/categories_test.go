package app_test

import (
	"errors"
	"fmt"
	"simply-finance/internal/ledger"
	"sync"
	"testing"
)

func TestConcurrentCategoryCreationKeepsOneExactName(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := s.CreateCategory(ctx, u.ID, fmt.Sprint("category-", i), ledger.CategoryInput{Name: "Food", Type: "expense"})
			results <- e
		}(i)
	}
	wg.Wait()
	close(results)
	successes := 0
	for e := range results {
		if e == nil {
			successes++
		} else if !errors.Is(e, ledger.ErrDuplicateName) {
			t.Fatal(e)
		}
	}
	if successes != 1 {
		t.Fatalf("created %d categories", successes)
	}
	c, e := s.CreateCategory(ctx, u.ID, "income-food", ledger.CategoryInput{Name: "Food", Type: "income"})
	if e != nil || c.Type != "income" {
		t.Fatalf("separate type: %+v %v", c, e)
	}
	for i, name := range []string{"", "   "} {
		if _, e = s.CreateCategory(ctx, u.ID, fmt.Sprint("invalid-", i), ledger.CategoryInput{Name: name, Type: "expense"}); !errors.Is(e, ledger.ErrInvalid) {
			t.Fatalf("empty name: %v", e)
		}
	}
}

func TestBillKeepsCategoryFromOccurrence(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	c, e := s.CreateCategory(ctx, u.ID, "internet", ledger.CategoryInput{Name: "Wi-Fi", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.CreateSchedule(ctx, u.ID, "schedule", ledger.ScheduleInput{Name: "Internet", WalletID: w.ID, Amount: "100", StartDate: "2026-09-01", Frequency: "monthly", CategoryID: c.ID})
	if e != nil {
		t.Fatal(e)
	}
	bills, e := s.Due(ctx)
	if e != nil || len(bills) != 1 {
		t.Fatalf("due: %+v %v", bills, e)
	}
	a.CategoryID = ""
	if _, e = s.UpdateSchedule(ctx, u.ID, "change-category", a); e != nil {
		t.Fatal(e)
	}
	r, e := s.ConfirmBill(ctx, u.ID, "pay", bills[0].ID, ledger.PaymentInput{Date: "2026-09-14"})
	if e != nil || r.CategoryID != c.ID {
		t.Fatalf("payment: %+v %v", r, e)
	}
}

// Regression (C3): a correction that omits category_id keeps the prior category, like rate;
// moving a record to Others takes an explicit Others ID.
func TestCorrectionWithoutCategoryKeepsPriorCategory(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	groceries, e := s.CreateCategory(ctx, u.ID, "groceries", ledger.CategoryInput{Name: "Test pet care", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	r, e := s.CreateTransaction(ctx, u.ID, "expense", ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "100", Date: "2026-09-14", CategoryID: groceries.ID})
	if e != nil {
		t.Fatal(e)
	}
	r, e = s.ReviseTransaction(ctx, u.ID, "amount", r.ID, 1, ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "120", Date: "2026-09-14"}, false)
	if e != nil || r.CategoryID != groceries.ID {
		t.Fatalf("omitted category: %+v %v", r, e)
	}
	month, e := s.Monthly(ctx, "2026-09")
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range month.Categories {
		if c.CategoryID == groceries.ID && c.Spent != "120.00" {
			t.Fatalf("monthly moved spending: %+v", month.Categories)
		}
	}
	r, e = s.ReviseTransaction(ctx, u.ID, "others", r.ID, 2, ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "120", Date: "2026-09-14", CategoryID: "others-expense"}, false)
	if e != nil || r.CategoryID != "others-expense" {
		t.Fatalf("explicit others: %+v %v", r, e)
	}
}

func TestCategoriesKeepNamesAndEnforceTransactionType(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	all, e := s.Categories(ctx)
	if e != nil || len(all) != 11 {
		t.Fatalf("defaults: %+v %v", all, e)
	}
	c, e := s.CreateCategory(ctx, u.ID, "category", ledger.CategoryInput{Name: " Eating out / FOOD ", Type: "expense"})
	if e != nil || c.Name != " Eating out / FOOD " {
		t.Fatalf("name: %+v %v", c, e)
	}
	again, e := s.CreateCategory(ctx, u.ID, "category", ledger.CategoryInput{Name: c.Name, Type: c.Type})
	if e != nil || again.ID != c.ID {
		t.Fatalf("retry: %+v %v", again, e)
	}
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	in := ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "100", Date: "2026-09-14", CategoryID: c.ID}
	r, e := s.CreateTransaction(ctx, u.ID, "expense", in)
	if e != nil || r.CategoryID != c.ID {
		t.Fatalf("category: %+v %v", r, e)
	}
	in.Kind = "income"
	if _, e = s.CreateTransaction(ctx, u.ID, "wrong-type", in); !errors.Is(e, ledger.ErrInvalid) {
		t.Fatalf("wrong type: %v", e)
	}
	in.CategoryID = ""
	r, e = s.CreateTransaction(ctx, u.ID, "income", in)
	if e != nil || r.CategoryID != "others-income" {
		t.Fatalf("default: %+v %v", r, e)
	}
	in.Kind = "transfer"
	in.CategoryID = c.ID
	if _, e = s.CreateTransaction(ctx, u.ID, "transfer", in); !errors.Is(e, ledger.ErrInvalid) {
		t.Fatalf("transfer: %v", e)
	}
}

func TestRenamedCategoryRelabelsItsRecordsAndSpending(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	food, e := s.CreateCategory(ctx, u.ID, "food", ledger.CategoryInput{Name: "Food", Type: "expense"})
	if e != nil || food.Version != 1 {
		t.Fatalf("create: %+v %v", food, e)
	}
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	r, e := s.CreateTransaction(ctx, u.ID, "lunch", ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "100", Date: "2026-09-14", CategoryID: food.ID})
	if e != nil {
		t.Fatal(e)
	}
	renamed, e := s.RenameCategory(ctx, u.ID, "rename", food.ID, 1, "Eating out")
	want := ledger.Category{CategoryInput: ledger.CategoryInput{Name: "Eating out", Type: "expense"}, ID: food.ID, Version: 2}
	if e != nil || renamed != want {
		t.Fatalf("rename: %+v %v", renamed, e)
	}
	if again, e := s.RenameCategory(ctx, u.ID, "rename", food.ID, 1, "Eating out"); e != nil || again != want {
		t.Fatalf("retry replays: %+v %v", again, e)
	}
	all, e := s.Categories(ctx)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range all {
		if c.ID == food.ID && c != want {
			t.Fatalf("listed: %+v", c)
		}
	}
	month, e := s.Monthly(ctx, "2026-09")
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range month.Categories {
		if c.CategoryID == food.ID && (c.Name != "Eating out" || c.Spent != "100.00") {
			t.Fatalf("monthly: %+v", c)
		}
	}
	if got, e := s.Transaction(ctx, r.ID); e != nil || got.CategoryID != food.ID || got.Version != 1 {
		t.Fatalf("record rewritten: %+v %v", got, e)
	}
	events, e := s.Audit(ctx, 1, 0)
	if e != nil || len(events) != 1 || events[0].Action != "category.rename" || events[0].EntityID != food.ID {
		t.Fatalf("audit: %+v %v", events, e)
	}
}

func TestCategoryRenameRefusesStaleDuplicateAndUnknown(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	food, e := s.CreateCategory(ctx, u.ID, "food", ledger.CategoryInput{Name: "Food", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.RenameCategory(ctx, u.ID, "duplicate", food.ID, 1, "Groceries"); !errors.Is(e, ledger.ErrDuplicateName) {
		t.Fatalf("duplicate in type: %v", e)
	}
	if _, e = s.CreateCategory(ctx, u.ID, "salary", ledger.CategoryInput{Name: "Salary", Type: "income"}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.RenameCategory(ctx, u.ID, "other-type", food.ID, 1, "Salary"); e != nil {
		t.Fatalf("name used by the other type: %v", e)
	}
	if _, e = s.RenameCategory(ctx, u.ID, "stale", food.ID, 1, "Meals"); !errors.Is(e, ledger.ErrStaleVersion) {
		t.Fatalf("stale: %v", e)
	}
	if same, e := s.RenameCategory(ctx, u.ID, "same", food.ID, 2, "Salary"); e != nil || same.Version != 3 {
		t.Fatalf("own name: %+v %v", same, e)
	}
	if _, e = s.RenameCategory(ctx, u.ID, "unknown", "no-such-category", 1, "Meals"); !errors.Is(e, ledger.ErrNotFound) {
		t.Fatalf("unknown: %v", e)
	}
	if others, e := s.RenameCategory(ctx, u.ID, "others", "others-expense", 1, "Misc"); e != nil || others.Name != "Misc" {
		t.Fatalf("default keeps its ID under a new name: %+v %v", others, e)
	}
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	r, e := s.CreateTransaction(ctx, u.ID, "default", ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "1", Date: "2026-09-14"})
	if e != nil || r.CategoryID != "others-expense" {
		t.Fatalf("default after rename: %+v %v", r, e)
	}
}

func TestConcurrentCategoryRenamesKeepOneWinner(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	food, e := s.CreateCategory(ctx, u.ID, "food", ledger.CategoryInput{Name: "Food", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, e := s.RenameCategory(ctx, u.ID, fmt.Sprint("rename-", i), food.ID, 1, fmt.Sprint("Food ", i))
			results <- e
		}(i)
	}
	wg.Wait()
	close(results)
	successes := 0
	for e := range results {
		if e == nil {
			successes++
		} else if !errors.Is(e, ledger.ErrStaleVersion) {
			t.Fatal(e)
		}
	}
	if successes != 1 {
		t.Fatalf("renamed %d times", successes)
	}
}

func TestArchivedCategoryKeepsItsRecordsUntilUnarchived(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	food, e := s.CreateCategory(ctx, u.ID, "food", ledger.CategoryInput{Name: "Food", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	r, e := s.CreateTransaction(ctx, u.ID, "lunch", ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "100", Date: "2026-09-14", CategoryID: food.ID})
	if e != nil {
		t.Fatal(e)
	}
	archived, e := s.ArchiveCategory(ctx, u.ID, "archive", food.ID)
	want := ledger.Category{CategoryInput: food.CategoryInput, ID: food.ID, Version: 2, Archived: true}
	if e != nil || archived != want {
		t.Fatalf("archive: %+v %v", archived, e)
	}
	if again, e := s.ArchiveCategory(ctx, u.ID, "archive", food.ID); e != nil || again != want {
		t.Fatalf("retry replays: %+v %v", again, e)
	}
	if again, e := s.ArchiveCategory(ctx, u.ID, "archive-twice", food.ID); e != nil || again != want {
		t.Fatalf("archiving an archived category changes nothing: %+v %v", again, e)
	}
	all, e := s.Categories(ctx)
	if e != nil {
		t.Fatal(e)
	}
	listed := false
	for _, c := range all {
		listed = listed || c == want
	}
	if !listed {
		t.Fatalf("archived category not listed: %+v", all)
	}
	if got, e := s.Transaction(ctx, r.ID); e != nil || got.CategoryID != food.ID || got.Version != 1 {
		t.Fatalf("record rewritten: %+v %v", got, e)
	}
	if _, e = s.RenameCategory(ctx, u.ID, "stale-rename", food.ID, 1, "Meals"); !errors.Is(e, ledger.ErrStaleVersion) {
		t.Fatalf("rename read before archiving: %v", e)
	}
	if _, e = s.CreateCategory(ctx, u.ID, "same-name", ledger.CategoryInput{Name: "Food", Type: "expense"}); !errors.Is(e, ledger.ErrDuplicateName) {
		t.Fatalf("archived name stays taken: %v", e)
	}
	active, e := s.UnarchiveCategory(ctx, u.ID, "unarchive", food.ID)
	if e != nil || active != (ledger.Category{CategoryInput: food.CategoryInput, ID: food.ID, Version: 3}) {
		t.Fatalf("unarchive: %+v %v", active, e)
	}
	events, e := s.Audit(ctx, 2, 0)
	if e != nil || len(events) != 2 || events[0].Action != "category.unarchive" || events[1].Action != "category.archive" || events[1].EntityID != food.ID {
		t.Fatalf("one audit entry per change: %+v %v", events, e)
	}
}

func TestCategoryArchiveRefusesOthersAndUnknown(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	for _, id := range []string{"others-expense", "others-income"} {
		if _, e := s.ArchiveCategory(ctx, u.ID, "archive-"+id, id); !errors.Is(e, ledger.ErrInvalid) {
			t.Fatalf("archive %s: %v", id, e)
		}
	}
	if _, e := s.ArchiveCategory(ctx, u.ID, "unknown", "no-such-category"); !errors.Is(e, ledger.ErrNotFound) {
		t.Fatalf("unknown: %v", e)
	}
	if _, e := s.UnarchiveCategory(ctx, u.ID, "unknown-unarchive", "no-such-category"); !errors.Is(e, ledger.ErrNotFound) {
		t.Fatalf("unknown unarchive: %v", e)
	}
}

func TestConcurrentCategoryArchivesHaveOneEffect(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	food, e := s.CreateCategory(ctx, u.ID, "food", ledger.CategoryInput{Name: "Food", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, e := s.ArchiveCategory(ctx, u.ID, fmt.Sprint("archive-", i), food.ID)
			if e == nil && (!c.Archived || c.Version != 2) {
				e = fmt.Errorf("archived as %+v", c)
			}
			results <- e
		}(i)
	}
	wg.Wait()
	close(results)
	for e := range results {
		if e != nil {
			t.Fatal(e)
		}
	}
	events, e := s.Audit(ctx, 10, 0)
	if e != nil {
		t.Fatal(e)
	}
	archives := 0
	for _, ev := range events {
		if ev.Action == "category.archive" {
			archives++
		}
	}
	if archives != 1 {
		t.Fatalf("archived %d times", archives)
	}
}

func archivedCategoryError(t *testing.T, what string, e error) {
	t.Helper()
	var fe *ledger.Error
	if !errors.As(e, &fe) || fe.Code != ledger.CodeArchivedCategory || fe.Field != "category_id" {
		t.Fatalf("%s: %v", what, e)
	}
}

func TestArchivedCategoryCannotBeNewlyChosen(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	food, e := s.CreateCategory(ctx, u.ID, "food", ledger.CategoryInput{Name: "Food", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	salary, e := s.CreateCategory(ctx, u.ID, "salary", ledger.CategoryInput{Name: "Salary", Type: "income"})
	if e != nil {
		t.Fatal(e)
	}
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	expense := func(key, amount, category string) (ledger.Transaction, error) {
		return s.CreateTransaction(ctx, u.ID, key, ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: amount, Date: "2026-09-14", CategoryID: category})
	}
	lunch, e := expense("lunch", "100", food.ID)
	if e != nil {
		t.Fatal(e)
	}
	dinner, e := expense("dinner", "40", food.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []ledger.Category{food, salary} {
		if _, e = s.ArchiveCategory(ctx, u.ID, "archive-"+c.ID, c.ID); e != nil {
			t.Fatal(e)
		}
	}
	_, e = expense("new-expense", "10", food.ID)
	archivedCategoryError(t, "new expense", e)
	_, e = s.CreateTransaction(ctx, u.ID, "new-income", ledger.TransactionInput{Kind: "income", WalletID: w.ID, Amount: "10", Date: "2026-09-14", CategoryID: salary.ID})
	archivedCategoryError(t, "new income", e)
	lunch, e = s.ReviseTransaction(ctx, u.ID, "fix-lunch", lunch.ID, 1, ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "120", Date: "2026-09-15", Note: "receipt"}, false)
	if e != nil || lunch.CategoryID != food.ID || lunch.Amount != "120.00" {
		t.Fatalf("a correction keeps its archived category: %+v %v", lunch, e)
	}
	if _, e = s.ReviseTransaction(ctx, u.ID, "void-dinner", dinner.ID, 1, ledger.TransactionInput{Reason: "duplicate"}, true); e != nil {
		t.Fatalf("void in an archived category: %v", e)
	}
	lunch, e = s.ReviseTransaction(ctx, u.ID, "move-off", lunch.ID, 2, ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "120", Date: "2026-09-15", CategoryID: "others-expense"}, false)
	if e != nil || lunch.CategoryID != "others-expense" {
		t.Fatalf("move off an archived category: %+v %v", lunch, e)
	}
	_, e = s.ReviseTransaction(ctx, u.ID, "move-back", lunch.ID, 3, ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "120", Date: "2026-09-15", CategoryID: food.ID}, false)
	archivedCategoryError(t, "move onto an archived category", e)
}

func TestArchivedCategoryKeepsItsSchedulesAndDueBills(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	internet, e := s.CreateCategory(ctx, u.ID, "internet", ledger.CategoryInput{Name: "Internet", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.CreateSchedule(ctx, u.ID, "schedule", ledger.ScheduleInput{Name: "Internet", WalletID: w.ID, Amount: "100", StartDate: "2026-09-01", Frequency: "monthly", CategoryID: internet.ID})
	if e != nil {
		t.Fatal(e)
	}
	bills, e := s.Due(ctx)
	if e != nil || len(bills) != 1 {
		t.Fatalf("due: %+v %v", bills, e)
	}
	if _, e = s.ArchiveCategory(ctx, u.ID, "archive", internet.ID); e != nil {
		t.Fatal(e)
	}
	_, e = s.CreateSchedule(ctx, u.ID, "new-schedule", ledger.ScheduleInput{Name: "Fiber", WalletID: w.ID, Amount: "50", StartDate: "2026-09-01", Frequency: "monthly", CategoryID: internet.ID})
	archivedCategoryError(t, "new schedule", e)
	a.Name, a.Active = "Home internet", false
	if a, e = s.UpdateSchedule(ctx, u.ID, "rename-and-pause", a); e != nil {
		t.Fatalf("edit and pause keeping an archived category: %v", e)
	}
	a.Active = true
	_, e = s.UpdateSchedule(ctx, u.ID, "resume", a)
	archivedCategoryError(t, "resume in an archived category", e)
	r, e := s.ConfirmBill(ctx, u.ID, "pay", bills[0].ID, ledger.PaymentInput{Date: "2026-09-14"})
	if e != nil || r.CategoryID != internet.ID {
		t.Fatalf("a due bill keeps its archived category: %+v %v", r, e)
	}
}

func TestMonthlyShowsAnArchivedCategoryOnlyWhereItHasSpending(t *testing.T) {
	s := openStore(t)
	u := user(t, s)
	w := createWallet(t, s, u, "Cash", "BDT", "", "1000")
	food, e := s.CreateCategory(ctx, u.ID, "food", ledger.CategoryInput{Name: "Food", Type: "expense"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.CreateTransaction(ctx, u.ID, "lunch", ledger.TransactionInput{Kind: "expense", WalletID: w.ID, Amount: "100", Date: "2026-08-14", CategoryID: food.ID}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.ArchiveCategory(ctx, u.ID, "archive", food.ID); e != nil {
		t.Fatal(e)
	}
	listed := func(month string) (ledger.CategorySpending, bool) {
		t.Helper()
		m, e := s.Monthly(ctx, month)
		if e != nil {
			t.Fatal(e)
		}
		for _, c := range m.Categories {
			if c.CategoryID == food.ID {
				return c, true
			}
		}
		return ledger.CategorySpending{}, false
	}
	if c, ok := listed("2026-08"); !ok || !c.Archived || c.Spent != "100.00" || c.Percentage != "100.00" {
		t.Fatalf("month with spending: %+v %v", c, ok)
	}
	if c, ok := listed("2026-09"); ok {
		t.Fatalf("empty month lists archived category: %+v", c)
	}
	if _, e = s.UnarchiveCategory(ctx, u.ID, "unarchive", food.ID); e != nil {
		t.Fatal(e)
	}
	if c, ok := listed("2026-09"); !ok || c.Archived || c.Spent != "0.00" {
		t.Fatalf("unarchived category in an empty month: %+v %v", c, ok)
	}
}
