package httpapi

import (
	"testing"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

func TestBudgetInsertLatency(t *testing.T) {
	db := registrationDB(t)
	var policy int64
	if err := db.QueryRow("SELECT version FROM site_settings WHERE id=1").Scan(&policy); err != nil {
		t.Fatal(err)
	}
	session, _, appErr := service.NewAuth(db).Register(t.Context(), "measure@example.com", "test-only-password", service.LoginMeta{Policy: policy})
	if appErr != nil {
		t.Fatal(appErr)
	}
	ledger := service.NewLedger(db)
	book := session.DefaultBookID
	c, appErr := ledger.LoadMember(t.Context(), session.User.ID, book)
	if appErr != nil {
		t.Fatal(appErr)
	}
	var account, category string
	if err := db.QueryRow("SELECT id FROM accounts WHERE book_id=$1 ORDER BY id LIMIT 1", book).Scan(&account); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT id FROM categories WHERE book_id=$1 AND kind='expense' LIMIT 1", book).Scan(&category); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO budgets(id,book_id,period_month,limit_minor) VALUES ('budget',$1,'2026-12',2000000)`,
		`INSERT INTO entries(id,book_id,kind) SELECT 'entry_'||i,$1,'expense' FROM generate_series(1,12000) i`,
		`INSERT INTO entry_revisions(id,book_id,entry_id,revision,amount_minor,occurred_at,account_id)
 SELECT 'rev_'||i,$1,'entry_'||i,1,100,'2026-12-01 00:00+08'::timestamptz+i*interval '1 minute',
 (SELECT id FROM accounts WHERE book_id=$1 ORDER BY id LIMIT 1) FROM generate_series(1,12000) i`,
		`INSERT INTO movements(id,book_id,revision_id,account_id,delta_minor,effective_at)
 SELECT 'mov_'||id,book_id,id,account_id,-amount_minor,occurred_at FROM entry_revisions WHERE book_id=$1`,
	} {
		if _, err := db.Exec(query, book); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("ANALYZE entries; ANALYZE entry_revisions; ANALYZE movements"); err != nil {
		t.Fatal(err)
	}
	input := service.EntryInput{Kind: "expense", Currency: "CNY", AmountMinor: 100, OccurredAt: "2026-12-12T12:00:00+08:00", CategoryID: category, AccountID: account}
	var start time.Time
	for i := range 53 {
		if i == 3 {
			start = time.Now()
		}
		receipt, err := ledger.PostEntry(t.Context(), c, input, store.IdempotencyScope{ActorID: c.UserID, BookID: book, RequestKey: store.NewID("bench")}, "POST", "/entries", "", "hash")
		if err != nil {
			t.Fatal(err)
		}
		if remaining := receipt.Impact.BudgetRemainingMinor; remaining == nil || *remaining != int64(800000-100*(i+1)) {
			t.Fatal("incorrect remaining budget", i, remaining)
		}
	}
	t.Logf("50 budgeted writes after 12000 existing expenses, mean %s", time.Since(start)/50)
}
