package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

type plannerClient struct {
	h       http.Handler
	session service.Session
	cookies []*http.Cookie
}

func newPlannerClient(t *testing.T, h http.Handler, name string) plannerClient {
	t.Helper()
	c := plannerClient{h: h}
	w := c.request("POST", "/api/v1/auth/register", fmt.Sprintf(`{"email":"%s@example.com","password":"test-only-password"}`, name), -1, "")
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &c.session) != nil {
		t.Fatal("registration failed", w.Code)
	}
	c.cookies = w.Result().Cookies()
	return c
}

func (c plannerClient) request(method, path, body string, version int64, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if key == "" {
		key = store.NewID("test")
	}
	r.Header.Set("Idempotency-Key", key)
	if version >= 0 {
		r.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
	}
	if c.session.CSRFToken != "" {
		r.Header.Set("X-CSRF-Token", c.session.CSRFToken)
	}
	for _, cookie := range c.cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func (c plannerClient) call(t *testing.T, method, path, body string, version int64, want int) service.Receipt {
	t.Helper()
	w := c.request(method, path, body, version, "")
	var out service.Receipt
	if w.Code != want || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	return out
}

func (c plannerClient) list(t *testing.T, path string) []plannerItem {
	t.Helper()
	w := c.request("GET", path, "", -1, "")
	var out struct {
		Items []plannerItem `json:"items"`
	}
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Items == nil {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	return out.Items
}

func planningPair(t *testing.T) (*store.DB, plannerClient, plannerClient) {
	t.Helper()
	db := registrationDB(t)
	h := NewServer(service.NewLedger(db), service.NewAuth(db), db, false).Handler(true)
	a, b := newPlannerClient(t, h, "alice"), newPlannerClient(t, h, "bob")
	if _, err := db.Exec(`INSERT INTO books (id,kind,name,owner_id) VALUES ('pair','pair','两个人的账本',$1)`, a.session.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO members(id,book_id,user_id,role) VALUES ('ma','pair',$1,'owner'),('mb','pair',$2,'partner')`, a.session.User.ID, b.session.User.ID); err != nil {
		t.Fatal(err)
	}
	return db, a, b
}

const pairBase = "/api/v1/books/pair/"
const pairCalendar = pairBase + "planner?view=calendar&month=2025-01"

func TestPlannerSharingAndVersion(t *testing.T) {
	db, a, b := planningPair(t)
	const path = pairBase + "planner/calendar"
	const body = `{"hidden":["万圣节"],"anniversaries":[{"title":"结婚纪念日","day":"2020-02-14","lunar":false}]}`
	a.call(t, "PUT", path, strings.Replace(body, "2020-02-14", "2021-02-29", 1), 0, 422)
	a.call(t, "PUT", path, `{"hidden":[],"anniversaries":[],"author_id":"another"}`, 0, 422)
	key := store.NewID("save")
	first := a.request("PUT", path, body, 0, key)
	var saved service.Receipt
	if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &saved) != nil || saved.Version < 1 {
		t.Fatalf("create: %d %s", first.Code, first.Body)
	}
	if replay := a.request("PUT", path, body, 0, key); replay.Code != 200 || replay.Body.String() != first.Body.String() {
		t.Fatal("expected identical replay", replay.Code, replay.Body)
	}
	got := b.list(t, pairCalendar)
	if len(got) != 1 || got[0].AuthorID != a.session.User.ID || !strings.Contains(string(got[0].Data), "结婚纪念日") {
		t.Fatal("shared settings missing")
	}
	// 真实并发：双方都以同一版本写入，必须恰好一个成功。
	writes := make(chan *httptest.ResponseRecorder, 2)
	for i, c := range []plannerClient{a, b} {
		go func() {
			writes <- c.request("PUT", path, strings.Replace(body, "万圣节", fmt.Sprintf("节日%d", i), 1), saved.Version, "")
		}()
	}
	x, y := <-writes, <-writes
	if !(x.Code == 200 && y.Code == 409 || x.Code == 409 && y.Code == 200) {
		t.Fatalf("concurrent writes: %d %s / %d %s", x.Code, x.Body, y.Code, y.Body)
	}
	if latest := a.list(t, pairCalendar); len(latest) != 1 || latest[0].Version <= saved.Version {
		t.Fatal("losing write must not replace accepted edit")
	}
	b.call(t, "DELETE", path, "", saved.Version, 409)

	const wish = pairBase + "planner/date-12345678"
	const proposal = `{"title":"看海","wish":true,"budget_minor":10000}`
	const changes = `{"title":"看海","wish":true,"budget_minor":20000}`
	const scheduled = `{"title":"看海","wish":true,"budget_minor":20000,"day":"2025-01-03"}`
	v := a.call(t, "PUT", wish, proposal, 0, 200).Version
	a.call(t, "PUT", wish, scheduled, v, 422)
	v = b.call(t, "PUT", wish+"/like", `{"liked":true}`, v, 200).Version
	a.call(t, "PUT", wish, scheduled, v, 422)
	v = a.call(t, "PUT", wish, changes, v, 200).Version
	rows := b.list(t, pairBase+"planner?view=wishes&month=2025-01")
	if len(rows) != 1 || len(rows[0].Likes) != 1 || rows[0].Likes[0] != a.session.User.ID {
		t.Fatal("changed proposal needs new approval")
	}
	v = b.call(t, "PUT", wish+"/like", `{"liked":true}`, v, 200).Version
	b.call(t, "PUT", wish, scheduled, v, 200)
	if len(a.list(t, pairCalendar)) != 2 {
		t.Fatal("mutual wish not shown on calendar")
	}
	var seq int
	if err := db.QueryRow("SELECT change_seq FROM books WHERE id='pair'").Scan(&seq); err != nil || seq != 0 {
		t.Fatal("votes should not touch ledger", seq, err)
	}
}

func TestPlannerPersonalPrivacyAndLink(t *testing.T) {
	db, a, b := planningPair(t)
	base := "/api/v1/books/" + a.session.DefaultBookID + "/"
	salary := base + "planner/salary-2025-01"
	view := base + "planner?view=salary&month=2025-01"
	const sheet = `{"mode":"salary","base_minor":500000,"fund_minor":50000,"start":"09:00","end":"18:00","break_minutes":60,"work_days":21}`
	b.call(t, "GET", view, "", -1, 404)
	b.call(t, "PUT", salary, sheet, 0, 404)
	a.call(t, "GET", pairBase+"planner?view=salary&month=2025-01", "", -1, 404)
	a.call(t, "PUT", pairBase+"planner/salary-2025-01", sheet, 0, 404)
	a.call(t, "PUT", base+"planner/calendar", `{"hidden":[],"anniversaries":[]}`, 0, 404)
	a.call(t, "PUT", salary, strings.Replace(sheet, "500000", "-5", 1), 0, 422)
	v := a.call(t, "PUT", salary, sheet, 0, 200).Version
	if rows := a.list(t, view); len(rows) != 1 || !strings.Contains(string(rows[0].Data), "50000") || string(rows[0].Entries) != "[]" {
		t.Fatal("expected saved estimate only")
	}
	if rows := b.list(t, "/api/v1/books/"+b.session.DefaultBookID+"/planner?view=salary&month=2025-01"); len(rows) != 0 {
		t.Fatal("partner can read private salary")
	}
	var account string
	if err := db.QueryRow("SELECT id FROM accounts WHERE book_id=$1 ORDER BY id LIMIT 1", a.session.DefaultBookID).Scan(&account); err != nil {
		t.Fatal(err)
	}
	entry := func(kind, id string, version, amount int64) string {
		return fmt.Sprintf(`{"kind":%q,"amount_minor":%d,"currency":"CNY","account_id":%q,"occurred_at":"2025-01-29T12:00:00+08:00","new_category":{"name":%q},"planner":{"id":%q,"version":%d}}`, kind, amount, account, "test-"+kind, id, version)
	}
	// 创建后才发现关联错误也必须回滚流水、余额和新增分类。
	a.call(t, "POST", base+"entries", entry("expense", "salary-2025-01", v, 10), -1, 422)
	a.call(t, "POST", base+"entries", entry("income", "salary-2025-01", v+1, 10), -1, 409)
	future := a.call(t, "PUT", base+"planner/salary-2099-02", sheet, 0, 200)
	a.call(t, "POST", base+"entries", entry("income", future.ID, future.Version, 10), -1, 422)
	paycheck := entry("income", "salary-2025-01", v, 445000)
	a.call(t, "POST", base+"entries", paycheck, -1, 201)
	a.call(t, "POST", base+"entries", paycheck, -1, 409)
	if rows := a.list(t, view); len(rows) != 1 || !strings.Contains(string(rows[0].Entries), "445000") {
		t.Fatal("must show actual posted salary")
	}
	const quote = `{"title":"耳机","category":"数码","amount_minor":12000,"until":"2099-12-31"}`
	const cid = "cool-12345678"
	cool := base + "planner/" + cid
	v = a.call(t, "PUT", cool, quote, 0, 200).Version
	a.call(t, "POST", base+"entries", entry("expense", cid, v, 12000), -1, 422)
	ready := strings.Replace(quote, "2099", "2024", 1)
	v = a.call(t, "PUT", cool, ready, v, 200).Version
	charge := entry("expense", cid, v, 10000)
	a.call(t, "POST", base+"entries", charge, -1, 201)
	a.call(t, "POST", base+"entries", charge, -1, 409)
	a.call(t, "PUT", cool, ready, v, 409)
	a.call(t, "DELETE", cool, "", v, 200)
	var count, total int
	if err := db.QueryRow("SELECT count(*),sum(delta_minor) FROM movements WHERE book_id=$1", a.session.DefaultBookID).Scan(&count, &total); err != nil || count != 2 || total != 435000 {
		t.Fatalf("expected 2 movements and actual cash only: %d %d %v", count, total, err)
	}
}

func TestPlannerActualCostAndSharedRefund(t *testing.T) {
	db, a, b := planningPair(t)
	const path = pairBase + "planner/date-12345678"
	v := a.call(t, "PUT", path, `{"title":"约会","day":"2025-01-28","budget_minor":12000}`, 0, 200).Version
	add := func() string {
		charge := fmt.Sprintf(`{"kind":"expense","amount_minor":8000,"occurred_at":"2025-01-29T12:00:00+08:00","new_category":{"name":"用餐"},"planner":{"id":"date-12345678","version":%d},"splits":[{"member_id":"ma","paid_minor":8000,"share_minor":4000},{"member_id":"mb","share_minor":4000}]}`, v)
		return a.call(t, "POST", pairBase+"entries", charge, -1, 201).ID
	}
	check := func(count, net, paid, share int) {
		t.Helper()
		rows := b.list(t, pairCalendar)
		var amounts []struct {
			Net int `json:"net_minor"`
		}
		if len(rows) != 1 || json.Unmarshal(rows[0].Entries, &amounts) != nil || len(amounts) != count {
			t.Fatalf("expected %d linked entries: %v", count, rows)
		}
		total := 0
		for _, entry := range amounts {
			total += entry.Net
		}
		if total != net {
			t.Fatalf("expected %d, got %d", net, total)
		}
		var p, s int
		if err := db.QueryRow(`SELECT paid_minor,share_minor FROM member_totals WHERE book_id='pair' AND member_id='ma'`).Scan(&p, &s); err != nil || p != paid || s != share {
			t.Fatalf("shared totals %d/%d, expected %d/%d, %v", p, s, paid, share, err)
		}
	}
	main := pairBase + "entries/" + add()
	second := pairBase + "entries/" + add()
	check(2, 16000, 16000, 8000)
	a.call(t, "POST", second+"/void", `{"reason":"重复支付"}`, 1, 200)
	check(1, 8000, 8000, 4000)
	a.call(t, "POST", main+"/revisions", `{"reason":"更正","amount_minor":10000,"occurred_at":"2025-01-29T12:00:00+08:00","splits":[{"member_id":"ma","paid_minor":10000,"share_minor":5000},{"member_id":"mb","share_minor":5000}]}`, 1, 200)
	check(1, 10000, 10000, 5000)
	refund := func(amount int, receiver string) string {
		t.Helper()
		body := fmt.Sprintf(`{"amount_minor":%d,"occurred_at":"2025-02-02T10:00:00+08:00","refund_member_id":%q}`, amount, receiver)
		key := store.NewID("refund")
		first := b.request("POST", main+"/refunds", body, 2, key)
		replay := b.request("POST", main+"/refunds", body, 2, key)
		var out, again service.Receipt
		if first.Code != 201 || replay.Code != 201 || json.Unmarshal(first.Body.Bytes(), &out) != nil ||
			json.Unmarshal(replay.Body.Bytes(), &again) != nil || !reflect.DeepEqual(out, again) ||
			out.ID == "" || out.Impact.AccountDeltaMinor != nil || out.Impact.ExpenseDeltaMinor != -int64(amount) {
			t.Fatal("unexpected refund or replay", first.Code, first.Body, replay.Code, replay.Body)
		}
		if stale := b.request("POST", main+"/refunds", body, 1, key); stale.Code != 409 {
			t.Fatal("same refund key with different revision should conflict", stale.Code)
		}
		return out.ID
	}
	id := refund(1, a.session.User.ID)
	check(1, 9999, 9999, 4999)
	refund(1, "mb")
	check(1, 9998, 9999, 4999)
	b.call(t, "POST", pairBase+"entries/"+id+"/void", `{"reason":"退错了"}`, 1, 200)
	check(1, 9999, 10000, 5000)
	refund(9999, "ma")
	check(1, 0, 1, 0)
	a.call(t, "DELETE", path, "", v, 200)
	b.call(t, "GET", main, "", -1, 200)
	if len(b.list(t, pairCalendar)) != 0 {
		t.Fatal("planner item should be gone")
	}
}
