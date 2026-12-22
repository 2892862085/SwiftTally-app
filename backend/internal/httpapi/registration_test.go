package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
	"github.com/lib/pq"
)

// Always use a new schema, including on concurrent connections. Never use ST_DB_DSN.
func registrationDB(t *testing.T) *store.DB {
	return migratedDB(t, "")
}

func migratedDB(t *testing.T, before string) *store.DB {
	t.Helper()
	dsn := os.Getenv("ST_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("set ST_TEST_DB_DSN to a PostgreSQL test database URL")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("expected a PostgreSQL test database URL")
	}
	root, err := store.NewDB("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	schema := store.NewID("registration")
	if _, err := root.Exec("CREATE SCHEMA " + pq.QuoteIdentifier(schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := root.Exec("DROP SCHEMA " + pq.QuoteIdentifier(schema) + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := store.NewDB("postgres", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var active string
	if err := db.QueryRow("SELECT current_schema()").Scan(&active); err != nil || active != schema {
		t.Fatal("test schema was not selected")
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal("missing migrations", err)
	}
	for _, file := range files {
		if filepath.Base(file) == before {
			break
		}
		sql, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(sql)); err != nil {
			t.Fatal(file, err)
		}
	}
	return db
}

func TestFirstRegistrationAdmin(t *testing.T) {
	db := registrationDB(t)
	h := NewServer(service.NewLedger(db), service.NewAuth(db), db, false).Handler(true)
	register := func(n int) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"email":"member%d@example.com","password":"test-only-password"}`, n)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", store.NewID("register"))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Fail after the user and the initialization flag are written. Both must roll back.
	if _, err := db.Exec("ALTER TABLE sessions ADD CONSTRAINT fail_signup CHECK (false)"); err != nil {
		t.Fatal(err)
	}
	if w := register(0); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected registration rollback, got %d", w.Code)
	}
	if _, err := db.Exec("ALTER TABLE sessions DROP CONSTRAINT fail_signup"); err != nil {
		t.Fatal(err)
	}

	const count = 4
	results := make(chan *httptest.ResponseRecorder, count)
	for i := range count {
		go func() { results <- register(i) }()
	}
	var responses []*httptest.ResponseRecorder
	for range count {
		responses = append(responses, <-results)
	}
	var first string
	if err := db.QueryRow("SELECT id FROM users ORDER BY created_at, id LIMIT 1").Scan(&first); err != nil {
		t.Fatal(err)
	}
	admins := 0
	for _, w := range responses {
		var session service.Session
		if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &session) != nil {
			t.Fatalf("registration failed, status %d", w.Code)
		}
		want := http.StatusForbidden
		if session.User.ID == first {
			want = http.StatusOK
		}
		if session.User.Admin {
			admins++
		}
		r := httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil)
		for _, c := range w.Result().Cookies() {
			r.AddCookie(c)
		}
		users := httptest.NewRecorder()
		h.ServeHTTP(users, r)
		if users.Code != want || session.User.Admin != (session.User.ID == first) {
			t.Fatalf("first=%v, admin=%v, users status=%d, want %d", session.User.ID == first, session.User.Admin, users.Code, want)
		}
	}
	if admins != 1 {
		t.Fatalf("got %d initial admins", admins)
	}

	if _, err := db.Exec("UPDATE users SET is_admin=false WHERE is_admin"); err != nil {
		t.Fatal(err)
	}
	var later service.Session
	w := register(count)
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &later) != nil || later.User.Admin {
		t.Fatal("later registration must succeed without reclaiming admin privileges")
	}
}
