package httpapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
)

type result = map[string]any
type endpoint func(*http.Request, *service.ActiveSession) (any, *domain.AppError)

func unavailable() *domain.AppError {
	return domain.NewError(domain.CodeTemporary, "操作暂时无法完成，请稍后再试")
}
func invalid(msg string) *domain.AppError { return domain.ErrValidation(msg) }

func (s *Server) settingsRoutes(rt *Router) {
	route := func(method, path string, fn endpoint) {
		rt.Handle(method, "/api/v1/"+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			var u *service.ActiveSession
			var e *domain.AppError
			if strings.HasPrefix(path, "auth/") {
				if method != "GET" {
					e = checkOrigin(r)
				}
			} else if method == "GET" {
				u, e = s.requireSession(r)
			} else {
				u, e = s.requireMutation(r)
			}
			if e == nil && strings.HasPrefix(path, "admin/") && !u.Admin {
				e = domain.ErrScopeDenied("仅限管理员")
			}
			if e != nil {
				writeError(w, r, e)
				return
			}
			body, e := fn(r, u)
			if e != nil {
				writeError(w, r, e)
				return
			}
			writeJSON(w, 200, body)
		})
	}
	route("PATCH", "me/profile", s.profile)
	route("GET", "admin/users", s.users)
	route("PATCH", "admin/users/{uid}", s.manageUser)
	route("GET", "admin/signup", s.signupConfig)
	route("GET", "admin/puzzle", s.previewPuzzle)
	route("PUT", "admin/signup", s.signupConfig)
	route("GET", "admin/backup", s.backupConfig)
	route("PUT", "admin/backup", s.backupConfig)
	route("POST", "admin/backup/send", s.queueBackup)
	route("GET", "auth/signup", s.publicSignup)
	route("GET", "auth/puzzle", s.puzzle)
	route("POST", "auth/code", s.sendCode)
	route("POST", "auth/cooldown", s.cooldown)
	route("GET", "me/ai", s.aiSettings)
	route("PUT", "me/ai", s.aiSettings)
	route("POST", "me/ai/models", s.aiSettings)
	route("GET", "me/agents", s.agents)
	route("POST", "me/agents", s.agents)
	route("DELETE", "me/agents/{cid}", s.revokeKey)
	route("POST", "books/{book_id}/category-import", s.importCategories)
	rt.Handle("GET", "/api/v1/install/{file}", s.downloadAgent)
}
func clientIP(r *http.Request) string {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if isLoopback(r.RemoteAddr) {
		list := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if parsed := net.ParseIP(strings.TrimSpace(list[len(list)-1])); parsed != nil {
			return parsed.String()
		}
	}
	return ip
}
func browserName(ua string) string {
	for _, p := range [][2]string{{"EdgiOS/", "Edge"}, {"EdgA/", "Edge"}, {"Edg/", "Edge"}, {"SamsungBrowser/", "三星浏览器"}, {"UCBrowser/", "UC 浏览器"}, {"QQBrowser/", "QQ 浏览器"}, {"OPR/", "Opera"}, {"MicroMessenger/", "微信"}, {"Firefox/", "Firefox"}, {"FxiOS/", "Firefox"}, {"Chrome/", "Chrome"}, {"CriOS/", "Chrome"}, {"Safari/", "Safari"}} {
		if strings.Contains(ua, p[0]) {
			return p[1]
		}
	}
	return "其他"
}
func validName(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 24 && strings.IndexFunc(s, unicode.IsControl) < 0
}
func (s *Server) profile(r *http.Request, u *service.ActiveSession) (any, *domain.AppError) {
	var in struct {
		Name string `json:"display_name"`
	}
	if e := decodeJSON(r, &in); e != nil {
		return nil, e
	}
	name := strings.TrimSpace(in.Name)
	if !validName(name) {
		return nil, invalid("用户名需为 1 至 24 个字符")
	}
	ctx := r.Context()
	tx, err := s.DB.BeginLedgerTx(ctx, "", u.UserID)
	if err != nil {
		return nil, unavailable()
	}
	defer tx.Rollback()
	if _, err = tx.Exec(ctx, "UPDATE users SET display_name=?, updated_at=now() WHERE id=?", name, u.UserID); err != nil {
		return nil, unavailable()
	}
	var title string
	err = tx.QueryRow(ctx, `UPDATE books SET name=?,updated_at=now(),version=version+1
 WHERE owner_id=? AND kind='personal' AND follows_owner_name AND name<>?
 RETURNING name`, name+"的账本", u.UserID, name+"的账本").Scan(&title)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, unavailable()
	}
	if tx.Commit() != nil {
		return nil, unavailable()
	}
	return result{"display_name": name, "personal_book_name": title}, nil
}
func (s *Server) users(r *http.Request, u *service.ActiveSession) (any, *domain.AppError) {
	rows, err := s.DB.QueryContext(r.Context(), `SELECT u.id,u.email,u.display_name,u.is_admin,u.banned,
 COALESCE(u.last_login_at, (SELECT max(s.created_at) FROM sessions s WHERE s.user_id=u.id)) AS last_login,
 u.login_ip,u.login_browser,u.password_hash IS NOT NULL
 FROM users u WHERE u.deleted_at IS NULL
 ORDER BY last_login DESC NULLS LAST,u.created_at DESC,u.id`)
	if err != nil {
		return nil, unavailable()
	}
	defer rows.Close()
	list := []result{}
	for rows.Next() {
		var id, email, name, ip, browser string
		var admin, ban, ready bool
		var at *time.Time
		if rows.Scan(&id, &email, &name, &admin, &ban, &at, &ip, &browser, &ready) != nil {
			return nil, unavailable()
		}
		item := result{"id": id, "email": email, "display_name": name, "is_admin": admin, "banned": ban, "last_login": at, "ip": ip, "browser": browser, "ready": ready}
		// A request made today is not evidence of an earlier login's network or device.
		if id == u.UserID {
			item["current_connection"] = result{"ip": clientIP(r), "browser": browserName(r.UserAgent())}
		}
		list = append(list, item)
	}
	if rows.Err() != nil {
		return nil, unavailable()
	}
	return list, nil
}
func (s *Server) manageUser(r *http.Request, u *service.ActiveSession) (any, *domain.AppError) {
	var in struct {
		Email, Password string
		Banned          *bool
	}
	if e := decodeJSON(r, &in); e != nil {
		return nil, e
	}
	uid := PathParam(r, "uid")
	if uid == u.UserID && in.Banned != nil {
		return nil, invalid("不能封禁自己")
	}
	var e *domain.AppError
	if in.Email != "" {
		in.Email, e = service.NormalizeEmail(in.Email)
		if e != nil {
			return nil, e
		}
	}
	if in.Password != "" {
		in.Password, e = service.HashPassword(in.Password)
		if e != nil {
			return nil, e
		}
	}
	if in.Password == "" && in.Email == "" && in.Banned == nil {
		return nil, invalid("请填写需要修改的内容")
	}
	ctx := r.Context()
	tx, err := s.DB.BeginLedgerTx(ctx, "", u.UserID)
	if err != nil {
		return nil, unavailable()
	}
	defer tx.Rollback()
	q, err := tx.Exec(ctx, `UPDATE users SET email=coalesce(nullif(?,''),email),password_hash=coalesce(nullif(?,''),password_hash),banned=coalesce(?,banned),failed_logins=0,login_locked_until=null,updated_at=now() WHERE id=? AND deleted_at IS NULL`, in.Email, in.Password, in.Banned, uid)
	if err != nil {
		return nil, invalid("修改失败，请检查邮箱是否已使用")
	}
	if n, _ := q.RowsAffected(); n != 1 {
		return nil, invalid("用户不存在")
	}
	for _, sql := range []string{"UPDATE sessions SET revoked_at=now() WHERE user_id=? AND revoked_at IS NULL", "UPDATE connections SET state='revoked',revoked_at=now() WHERE user_id=? AND state IN ('active','pending')", "DELETE FROM agent_documents WHERE connection_id IN (SELECT id FROM connections WHERE user_id=?)"} {
		if _, err = tx.Exec(ctx, sql, uid); err != nil {
			return nil, unavailable()
		}
	}
	if tx.Commit() != nil {
		return nil, unavailable()
	}
	return result{"ok": true}, nil
}

// Application secrets are stored separately from the database. In multi-instance
// deployments configure the same strong ST_SETTINGS_KEY on every API node.
var appKey = sync.OnceValues(func() ([]byte, error) {
	key := os.Getenv("ST_SETTINGS_KEY")
	if key == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(dir, "SwiftTally")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		path := filepath.Join(dir, "settings.key")
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			_, err = f.WriteString(rand.Text() + rand.Text())
			f.Close()
			if err != nil {
				return nil, err
			}
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			return nil, e
		}
		key = string(raw)
	}
	if len(key) < 32 {
		return nil, errors.New("ST_SETTINGS_KEY too short")
	}
	h := sha256.Sum256([]byte(key))
	return h[:], nil
})

func cryptValue(purpose, data string, decrypt bool) (string, error) {
	if data == "" {
		return "", nil
	}
	key, err := appKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return "", err
	}
	if !decrypt {
		return base64.StdEncoding.EncodeToString(aead.Seal(nil, nil, []byte(data), []byte(purpose))), nil
	}
	enc, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return "", err
	}
	plain, err := aead.Open(nil, nil, enc, []byte(purpose))
	return string(plain), err
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

func publicServiceIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !sharedAddressSpace.Contains(addr)
}
func serviceDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	list, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		ip := item.IP
		if !publicServiceIP(ip) {
			if !(ip.IsLoopback() && os.Getenv("ST_ALLOW_LOCAL_SERVICES") == "true") {
				continue
			}
		}
		d := net.Dialer{Timeout: 6 * time.Second}
		c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return c, nil
		}
	}
	return nil, errors.New("endpoint unavailable")
}

var serviceHTTP = &http.Client{Timeout: 25 * time.Second, Transport: &http.Transport{DialContext: serviceDial, TLSHandshakeTimeout: 8 * time.Second, MaxIdleConnsPerHost: 3, IdleConnTimeout: 60 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }

// RunExpiryCleanup removes stale secrets. Every access also checks its deadline.
func (s *Server) RunExpiryCleanup(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		for _, query := range []string{
			"DELETE FROM agent_documents WHERE expires_at<=now()",
			"DELETE FROM signup_puzzles WHERE expires_at<=now()",
			"DELETE FROM signup_limits WHERE until_at<=now()",
			"DELETE FROM signup_codes WHERE expires_at<=now() AND next_at<=now()",
		} {
			if _, err := s.DB.ExecContext(ctx, query); err != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
