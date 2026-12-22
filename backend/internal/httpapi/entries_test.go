package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

func entryTestBook(t *testing.T) (*store.DB, string, func(string) *httptest.ResponseRecorder) {
	t.Helper()
	db := migratedDB(t, "0013_ledger_rollups.sql")
	h := NewServer(service.NewLedger(db), service.NewAuth(db), db, false).Handler(true)
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"ledger@example.com","password":"test-only-password"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Idempotency-Key", store.NewID("signup"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var sess service.Session
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &sess) != nil {
		t.Fatal(w.Body.String())
	}
	return db, sess.DefaultBookID, func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/books/"+sess.DefaultBookID+path, nil)
		for _, cookie := range w.Result().Cookies() {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != 200 {
			t.Fatalf("%s: %d %s", path, out.Code, out.Body.String())
		}
		return out
	}
}

func TestLargeLedger(t *testing.T) {
	db, book, get := entryTestBook(t)
	for _, query := range []string{
		`INSERT INTO entries(id,book_id,kind) SELECT 'ent_'||i,$1,'expense' FROM generate_series(1,12000) i`,
		`INSERT INTO entry_revisions(id,book_id,entry_id,revision,amount_minor,occurred_at,account_id)
   SELECT 'rev_'||i,$1,'ent_'||i,1,i, CASE WHEN i<=11760 THEN '2024-01-01 00:00+08'::timestamptz + i*interval '1 minute' ELSE '2026-12-01 00:00:00.123456+08'::timestamptz END,
    (SELECT id FROM accounts WHERE book_id=$1 ORDER BY id LIMIT 1) FROM generate_series(1,12000) i`,
		`INSERT INTO movements(id,book_id,revision_id,account_id,delta_minor,effective_at)
    SELECT 'mov_'||id,book_id,id,account_id,-amount_minor,occurred_at FROM entry_revisions WHERE book_id=$1`,
		`UPDATE accounts SET baseline_minor=0 WHERE book_id=$1`,
	} {
		if _, err := db.Exec(query, book); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟升级已有万笔流水的旧库。
	migration, err := os.ReadFile("../../migrations/0013_ledger_rollups.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"entries", "entry_revisions", "movements"} {
		if _, err := db.Exec("ANALYZE " + table); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/entries?limit=100&status=posted", "/accounts", "/budgets/2024-01"} {
		get(path)
		start := time.Now()
		for range 10 {
			get(path)
		}
		t.Logf("12000 rows, %s mean %s", path, time.Since(start)/10)
	}

	// 页边界既有相同的微秒时间，也有超过原前端 50 页上限的历史。
	seen := make(map[string]bool)
	for _, period := range []struct {
		from, to string
		want     int
	}{
		{"2026-12-01", "2027-01-01", 240}, {"2024-01-01", "2024-02-01", 11760},
	} {
		count := 0
		cursor := ""
		for {
			var page struct {
				Items []EntryView
				Next  string `json:"next_cursor"`
			}
			path := "/entries?status=all&limit=100&from=" + period.from + "&to=" + period.to + "&cursor=" + url.QueryEscape(cursor)
			if err := json.Unmarshal(get(path).Body.Bytes(), &page); err != nil {
				t.Fatal(err)
			}
			for _, ev := range page.Items {
				if seen[ev.ID] {
					t.Fatal("duplicate entry", ev.ID)
				}
				seen[ev.ID] = true
				count++
			}
			if page.Next == "" {
				break
			}
			if len(page.Items) == 0 || page.Next == cursor {
				t.Fatal("stuck cursor")
			}
			cursor = page.Next
		}
		if count != period.want {
			t.Fatalf("%s: got %d entries, want %d", period.from, count, period.want)
		}
	}
	var account string
	if err := db.QueryRow("SELECT id FROM accounts WHERE book_id=$1 ORDER BY id LIMIT 1", book).Scan(&account); err != nil {
		t.Fatal(err)
	}
	checkAccount := func(query string, expected int64) {
		t.Helper()
		var av AccountView
		if err := json.Unmarshal(get("/accounts/"+account+query).Body.Bytes(), &av); err != nil || av.BalanceMinor == nil || *av.BalanceMinor != expected || av.MovementMinor != expected {
			t.Fatalf("%s: expected %d, got %+v, err %v", query, expected, av, err)
		}
	}
	const past = 11760 * 11761 / 2
	const all = 12000 * 12001 / 2
	checkAccount("", -all)
	checkAccount("?at=2025-01-01T00:00:00Z", -past)
	checkMonth := func(month string, want int64) {
		t.Helper()
		var budget struct {
			Spent int64 `json:"spent_minor"`
		}
		if err := json.Unmarshal(get("/budgets/"+month).Body.Bytes(), &budget); err != nil || budget.Spent != want {
			t.Fatalf("%s: got %d, want %d (%v)", month, budget.Spent, want, err)
		}
	}
	checkMonth("2024-01", past)
	checkMonth("2026-12", all-past)
	var average struct {
		Count int   `json:"included_count"`
		Sum   int64 `json:"sum_minor"`
	}
	if err := json.Unmarshal(get("/reports/monthly-average?window=36&as_of=2027-01-01").Body.Bytes(), &average); err != nil || average.Count != 2 || average.Sum != all {
		t.Fatalf("monthly average %+v %v", average, err)
	}

	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q, book); err != nil {
			t.Fatal(err)
		}
	}
	// 跨月退款和批量撤回均不能重新扫描、丢失或重复计算原单。
	exec(`INSERT INTO entries(id,book_id,kind,origin_id) VALUES ('back',$1,'refund','ent_500')`)
	exec(`INSERT INTO entry_revisions(id,book_id,entry_id,revision,amount_minor,occurred_at,account_id)
 SELECT 'back_r',$1,'back',1,120,'2026-11-30 16:00:00Z',account_id FROM entry_revisions WHERE id='rev_500'`)
	exec(`INSERT INTO movements(id,book_id,revision_id,account_id,delta_minor,effective_at)
 SELECT 'back_m',$1,id,account_id,120,occurred_at FROM entry_revisions WHERE id='back_r'`)
	exec(`INSERT INTO change_log(book_id,seq,subject,subject_id,action) VALUES ($1,1,'entry','back','created')`)
	exec(`UPDATE books SET change_seq=1 WHERE id=$1`)
	checkAccount("", -all+120)
	checkMonth("2026-12", all-past-120)
	for _, q := range []string{"changed_after=0", "related_to=ent_500", "related_to=back"} {
		var page struct{ Items []EntryView }
		if err := json.Unmarshal(get("/entries?status=all&"+q).Body.Bytes(), &page); err != nil || len(page.Items) != 2 || page.Items[0].ID != "back" || page.Items[1].ID != "ent_500" || page.Items[1].RefundableMinor == nil || *page.Items[1].RefundableMinor != 380 {
			t.Fatalf("%s: %+v %v", q, page, err)
		}
	}
	exec(`UPDATE entries SET status='voided' WHERE id='back' AND book_id=$1`)
	checkMonth("2026-12", all-past)
	checkAccount("", -all)
	exec(`UPDATE entries SET status='posted' WHERE id='back' AND book_id=$1`)
	checkAccount("", -all+120)
	// 新版本只有切为当前版本时才计入支出。
	exec(`INSERT INTO entry_revisions(id,book_id,entry_id,revision,amount_minor,occurred_at)
 VALUES ('revision2',$1,'ent_100',2,325,'2026-11-30 16:00:00Z')`)
	checkMonth("2024-01", past)
	exec(`UPDATE entries SET current_version=2 WHERE book_id=$1 AND id='ent_100'`)
	checkMonth("2024-01", past-100)
	checkMonth("2026-12", all-past-120+325)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("UPDATE entries SET status='voided' WHERE id='ent_100'"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkMonth("2026-12", all-past-120+325)
	checkAccount("", -all+120)

	// 单次增量最多 500 次变更。日志缺口和整批分类迁移必须提示重读。
	server := &Server{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	checkExpired := func(after int64) {
		t.Helper()
		if _, err := server.changedEntries(req, book, after); err == nil || err.Code != domain.CodeCursorExpired {
			t.Fatalf("expected expired cursor after %d, got %v", after, err)
		}
	}
	exec(`INSERT INTO change_log(book_id,seq,subject,subject_id,action)
 SELECT $1,i,'entry','ent_'||i,'created' FROM generate_series(2,501) i`)
	exec(`UPDATE books SET change_seq=501 WHERE id=$1`)
	checkExpired(0)
	if ids, err := server.changedEntries(req, book, 1); err != nil || len(ids) != 500 {
		t.Fatalf("expected 500 changed entries, got %d, %v", len(ids), err)
	}
	exec(`DELETE FROM change_log WHERE book_id=$1 AND seq=2`)
	checkExpired(1)
	exec(`INSERT INTO change_log(book_id,seq,subject,subject_id,action) VALUES ($1,502,'category','cat','merged')`)
	exec(`UPDATE books SET change_seq=502 WHERE id=$1`)
	checkExpired(501)
}

func TestSharedRollups(t *testing.T) {
	db := registrationDB(t)
	if _, err := db.Exec(`INSERT INTO users (id,email) VALUES ('a','a@test.example'),('b','b@test.example');
 INSERT INTO books(id,kind,name,owner_id) VALUES ('pair','pair','test','a');
 INSERT INTO members(id,book_id,user_id,role) VALUES ('me','pair','a','owner'),('other','pair','b','partner');
 INSERT INTO entries(id,book_id,kind) VALUES ('expense','pair','expense');
 INSERT INTO entry_revisions(id,book_id,entry_id,revision,amount_minor,occurred_at) VALUES ('rev','pair','expense',1,500,now());
 INSERT INTO splits(id,book_id,revision_id,member_id,paid_minor,share_minor)
 VALUES ('s1','pair','rev','me',500,250),('s2','pair','rev','other',0,250)`); err != nil {
		t.Fatal(err)
	}
	check := func(paid, share int) {
		t.Helper()
		var p, s int
		if err := db.QueryRow(`SELECT paid_minor,share_minor FROM member_totals WHERE book_id='pair' AND member_id='me'`).Scan(&p, &s); err != nil || p != paid || s != share {
			t.Fatalf("got %d/%d, want %d/%d: %v", p, s, paid, share, err)
		}
	}
	check(500, 250)
	for _, flag := range []bool{true, false} {
		if _, err := db.Exec("UPDATE entries SET disputed=$1 WHERE id='expense'", flag); err != nil {
			t.Fatal(err)
		}
		if flag {
			check(0, 0)
		} else {
			check(500, 250)
		}
	}
	if _, err := db.Exec("UPDATE entries SET status='voided' WHERE id='expense'"); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
}
