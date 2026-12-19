package service

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// Auth 负责邮箱密码认证与数据库会话。
type Auth struct {
	db          *store.DB
	SessionTTL  time.Duration // absolute lifetime, even for active sessions
	IdleTimeout time.Duration
}

func NewAuth(db *store.DB) *Auth {
	return &Auth{db: db, SessionTTL: 30 * 24 * time.Hour, IdleTimeout: 30 * time.Minute}
}

// Person 是用户公开信息。
type Person struct {
	Admin       bool   `json:"is_admin,omitempty"`
	ID          string `json:"id"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name"`
}

// Session 是会话响应。Cookie 由服务端下发，JSON 不含 Cookie。
type Session struct {
	User          Person    `json:"user"`
	CSRFToken     string    `json:"csrf_token"`
	ExpiresAt     time.Time `json:"expires_at"`
	DefaultBookID string    `json:"default_book_id"`
}

func normalizeEmail(raw string) (string, *domain.AppError) {
	email := strings.ToLower(strings.TrimSpace(raw))
	addr, err := mail.ParseAddress(email)
	_, host, _ := strings.Cut(email, "@")
	if err != nil || addr.Address != email || len(email) > 254 || !strings.Contains(host, ".") || strings.ContainsAny(email, " <>\x00") {
		return "", domain.ErrValidation("请输入有效的邮箱地址").WithField("/email", "FORMAT", "邮箱格式不正确")
	}
	return email, nil
}

const hashPrefix = "pbkdf2-sha256$600000$"

func derivePassword(password, salt string) (string, error) {
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), 600000, 32)
	if err != nil {
		return "", err
	}
	return hashPrefix + salt + "$" + hex.EncodeToString(key), nil
}

func hashPassword(password string) (string, *domain.AppError) {
	n := utf8.RuneCountInString(password)
	if n < 8 || n > 128 || strings.TrimSpace(password) == "" {
		return "", domain.ErrValidation("密码需为 8 至 128 个字符，不能全为空格").WithField("/password", "LENGTH", "请检查密码长度")
	}
	hash, err := derivePassword(password, rand.Text())
	if err != nil {
		return "", domain.NewError(domain.CodeTemporary, "暂时无法设置密码")
	}
	return hash, nil
}

func checkPassword(password, hash string) bool {
	// 没有密码或账号不存在时也执行相同的派生运算。
	salt, _, ok := strings.Cut(strings.TrimPrefix(hash, hashPrefix), "$")
	if !ok {
		salt = rand.Text()
	}
	actual, err := derivePassword(password, salt)
	return err == nil && subtle.ConstantTimeCompare([]byte(actual), []byte(hash)) == 1
}

// Register 在同一事务中创建账号、个人本和会话。邮箱唯一索引裁决并发注册。
func (a *Auth) Register(ctx context.Context, rawEmail, password string, meta LoginMeta) (*Session, string, *domain.AppError) {
	email, appErr := normalizeEmail(rawEmail)
	if appErr != nil {
		return nil, "", appErr
	}
	hash, appErr := hashPassword(password)
	if appErr != nil {
		return nil, "", appErr
	}
	tx, err := a.db.BeginLedgerTx(ctx, "", "")
	if err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "开启事务失败")
	}
	defer tx.Rollback()
	// 锁住站点配置直到注册提交，确保并发请求中只有首个成功注册的账号获得管理员权限。
	var configVersion int64
	var adminInitialized bool
	if err := tx.QueryRow(ctx, "SELECT version, admin_initialized FROM site_settings WHERE id=1 FOR UPDATE").Scan(&configVersion, &adminInitialized); err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "读取注册设置失败")
	}
	if configVersion != meta.Policy {
		return nil, "", domain.ErrValidation("注册设置已变更，请刷新页面")
	}
	if meta.VerifyEmail {
		var valid bool
		err = tx.QueryRow(ctx, "UPDATE signup_codes SET attempts=attempts+1 WHERE email=? AND sent AND expires_at>now() AND attempts<5 RETURNING digest=?", email, meta.CodeDigest).Scan(&valid)
		if err != nil || !valid {
			if err == nil {
				_ = tx.Commit()
			}
			return nil, "", domain.ErrValidation("邮箱验证码有误或已失效，请重新获取")
		}
		if _, err = tx.Exec(ctx, "UPDATE signup_codes SET sent=false,digest='' WHERE email=?", email); err != nil {
			return nil, "", domain.NewError(domain.CodeTemporary, "验证码校验失败")
		}
	}
	userID, displayName := store.NewID("usr"), defaultDisplayName(email)
	if meta.Name != "" {
		displayName = meta.Name
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO users (id, email, display_name, password_hash, is_admin, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, statement_timestamp(), statement_timestamp())
		 ON CONFLICT (lower(email)) DO NOTHING RETURNING id`,
		userID, email, displayName, hash, !adminInitialized).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", domain.NewError(domain.CodeEmailTaken, "该邮箱已注册，请直接登录")
	}
	if err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "创建账号失败")
	}
	if !adminInitialized {
		if _, err := tx.Exec(ctx, "UPDATE site_settings SET admin_initialized=true WHERE id=1"); err != nil {
			return nil, "", domain.NewError(domain.CodeTemporary, "初始化管理员失败")
		}
	}
	if appErr := bootstrapPersonalBook(ctx, tx, userID, displayName); appErr != nil {
		return nil, "", appErr
	}
	return a.createSession(ctx, tx, userID, email, displayName, meta)
}

// InitializePassword 只供本地管理命令使用。不能通过重复注册接管旧账号。
func (a *Auth) InitializePassword(ctx context.Context, rawEmail, password string) *domain.AppError {
	email, appErr := normalizeEmail(rawEmail)
	if appErr != nil {
		return appErr
	}
	hash, appErr := hashPassword(password)
	if appErr != nil {
		return appErr
	}
	tx, err := a.db.BeginLedgerTx(ctx, "", "")
	if err != nil {
		return domain.NewError(domain.CodeTemporary, "开启事务失败")
	}
	defer tx.Rollback()
	var userID string
	err = tx.QueryRow(ctx,
		`UPDATE users SET password_hash = ?, updated_at = ?, failed_logins = 0, login_locked_until = NULL
		  WHERE lower(email) = ? AND password_hash IS NULL AND deleted_at IS NULL RETURNING id`,
		hash, store.Now(), email).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrValidation("未找到该旧账号或已经设置过密码")
	}
	if err != nil {
		return domain.NewError(domain.CodeTemporary, "初始化密码失败")
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`,
		store.Now(), userID); err != nil || tx.Commit() != nil {
		return domain.NewError(domain.CodeTemporary, "初始化密码失败")
	}
	return nil
}

func (a *Auth) Login(ctx context.Context, rawEmail, password string, meta LoginMeta) (*Session, string, *domain.AppError) {
	email, appErr := normalizeEmail(rawEmail)
	if appErr != nil {
		return nil, "", appErr
	}
	invalid := domain.NewError(domain.CodeInvalidCredentials, "邮箱或密码错误")
	if password == "" || utf8.RuneCountInString(password) > 128 {
		return nil, "", invalid
	}
	tx, err := a.db.BeginLedgerTx(ctx, "", "")
	if err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "开启事务失败")
	}
	defer tx.Rollback()
	var userID, displayName, hash string
	var failures int
	var locked sql.NullTime
	err = tx.QueryRow(ctx,
		`SELECT id, display_name, COALESCE(password_hash, ''), failed_logins, login_locked_until
		   FROM users WHERE lower(email) = ? AND deleted_at IS NULL AND NOT banned FOR UPDATE`,
		email).Scan(&userID, &displayName, &hash, &failures, &locked)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", domain.NewError(domain.CodeTemporary, "查询账号失败")
	}
	if locked.Valid && locked.Time.After(store.Now()) {
		appErr := domain.NewError(domain.CodeRateLimited, "登录尝试过多，请稍后再试")
		appErr.RetryAfter = int(time.Until(locked.Time).Seconds()) + 1
		return nil, "", appErr
	}
	if !checkPassword(password, hash) {
		if userID == "" {
			return nil, "", invalid
		}
		failures++
		var until *time.Time
		if failures >= 5 {
			t := store.Now().Add(10 * time.Minute)
			failures, until = 0, &t
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET failed_logins = ?, login_locked_until = ? WHERE id = ?`,
			failures, until, userID); err != nil || tx.Commit() != nil {
			return nil, "", domain.NewError(domain.CodeTemporary, "更新登录状态失败")
		}
		return nil, "", invalid
	}
	if failures > 0 || locked.Valid {
		if _, err := tx.Exec(ctx, `UPDATE users SET failed_logins = 0, login_locked_until = NULL WHERE id = ?`, userID); err != nil {
			return nil, "", domain.NewError(domain.CodeTemporary, "更新登录状态失败")
		}
	}
	return a.createSession(ctx, tx, userID, email, displayName, meta)
}

func (a *Auth) createSession(ctx context.Context, tx *store.Tx, userID, email, displayName string, meta LoginMeta) (*Session, string, *domain.AppError) {
	var admin bool
	if err := tx.QueryRow(ctx, "UPDATE users SET last_login_at=statement_timestamp(),login_ip=?,login_browser=? WHERE id=? AND NOT banned RETURNING is_admin", meta.IP, meta.Browser, userID).Scan(&admin); err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "保存登录信息失败")
	}
	// 取默认个人本
	var defaultBookID string
	err := tx.QueryRow(ctx,
		`SELECT b.id FROM books b
		   JOIN members m ON m.book_id = b.id AND m.user_id = ?
		  WHERE b.kind = 'personal' AND b.state = 'active'
		  ORDER BY b.created_at LIMIT 1`,
		userID).Scan(&defaultBookID)
	if err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "读取默认账本失败")
	}

	// 创建会话
	sessionID := "ses_" + rand.Text()
	csrf := rand.Text()
	createdAt := store.Now()
	expiresAt := createdAt.Add(min(a.IdleTimeout, a.SessionTTL))
	if _, err := tx.Exec(ctx,
		`INSERT INTO sessions (id, user_id, csrf_token, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?)`,
		sessionID, userID, csrf, createdAt, expiresAt); err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "创建会话失败")
	}

	if err := tx.Commit(); err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "提交登录事务失败")
	}

	return &Session{
		User:          Person{Admin: admin, ID: userID, Email: email, DisplayName: displayName},
		CSRFToken:     csrf,
		ExpiresAt:     expiresAt,
		DefaultBookID: defaultBookID,
	}, sessionID, nil
}

// ActiveSession 是已验证的会话。
type ActiveSession struct {
	Admin     bool
	SessionID string
	UserID    string
	CSRFToken string
	Email     string
	Name      string
	ExpiresAt time.Time
}

// LoadSession 读取并校验会话。
func (a *Auth) LoadSession(ctx context.Context, sessionID string) (*ActiveSession, *domain.AppError) {
	if sessionID == "" {
		return nil, domain.NewError(domain.CodeSessionExpired, "未登录或会话已失效")
	}
	var s ActiveSession
	var revokedAt sql.NullTime
	err := a.db.QueryRowContext(ctx, a.db.Rebind(
		`SELECT s.id, s.user_id, s.csrf_token, s.expires_at, s.revoked_at,
		        u.email, u.display_name,u.is_admin
		   FROM sessions s JOIN users u ON u.id = s.user_id
		  WHERE s.id = ? AND u.deleted_at IS NULL AND NOT u.banned`), sessionID).
		Scan(&s.SessionID, &s.UserID, &s.CSRFToken, &s.ExpiresAt, &revokedAt,
			&s.Email, &s.Name, &s.Admin)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.NewError(domain.CodeSessionExpired, "未登录或会话已失效")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取会话失败")
	}
	if revokedAt.Valid || !store.Now().Before(s.ExpiresAt) {
		return nil, domain.NewError(domain.CodeSessionExpired, "会话已过期，请重新登录")
	}
	return &s, nil
}

// RecordActivity is invoked only by the CSRF-protected activity endpoint.
// Recheck expiry in the UPDATE so an in-flight request cannot revive a session.
func (a *Auth) RecordActivity(ctx context.Context, sessionID string) (time.Time, *domain.AppError) {
	var expiry time.Time
	err := a.db.QueryRowContext(ctx, `UPDATE sessions SET expires_at=LEAST(
   created_at + $1 * interval '1 second',
   GREATEST(expires_at,now()+$2 * interval '1 second'))
  WHERE id=$3 AND revoked_at IS NULL AND expires_at>now()
    AND created_at + $1 * interval '1 second'>now()
  RETURNING expires_at`, a.SessionTTL.Seconds(), a.IdleTimeout.Seconds(), sessionID).Scan(&expiry)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, domain.NewError(domain.CodeSessionExpired, "会话已过期，请重新登录")
	}
	if err != nil {
		return time.Time{}, domain.NewError(domain.CodeTemporary, "无法更新会话")
	}
	return expiry.UTC(), nil
}

// RevokeSession 使会话失效。
func (a *Auth) RevokeSession(ctx context.Context, sessionID string) *domain.AppError {
	_, err := a.db.ExecContext(ctx, a.db.Rebind(
		`UPDATE sessions SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`),
		store.Now(), sessionID)
	if err != nil {
		return domain.NewError(domain.CodeTemporary, "退出会话失败")
	}
	return nil
}

// CreateDefaultAccounts 在创建个人本的事务中初始化钱包。未核对的余额保持未知。
func CreateDefaultAccounts(ctx context.Context, tx *store.Tx, bookID, userID string) *domain.AppError {
	// 账户列表按创建时间排序，保留日常钱包作为记账首选。
	created := store.Now().Truncate(time.Microsecond)
	for i, name := range []string{"日常钱包", "支付宝", "微信支付"} {
		if _, err := tx.Exec(ctx,
			`INSERT INTO accounts (id, book_id, owner_id, name, class, subtype, currency,
			                       include_in_forecast, version, created_at, created_by)
			 VALUES (?, ?, ?, ?, 'ordinary', 'wallet', 'CNY', true, 1, ?, ?)`,
			store.NewID("acc"), bookID, userID, name, created.Add(time.Duration(i)*time.Microsecond), userID); err != nil {
			return domain.NewError(domain.CodeTemporary, "创建默认账户失败")
		}
	}
	return nil
}

// bootstrapPersonalBook 注册时原子创建个人本、默认账户与分类。
func bootstrapPersonalBook(ctx context.Context, tx *store.Tx, userID, displayName string) *domain.AppError {
	bookID := store.NewID("book")
	// 状态用 inviting 还是 active：个人本立即生效
	if _, err := tx.Exec(ctx,
		`INSERT INTO books (id, kind, name, currency, timezone, state, change_seq,
		                    version, owner_id, created_at, updated_at,follows_owner_name)
		 VALUES (?, 'personal', ?, 'CNY', 'Asia/Shanghai', 'active', 0, 1, ?, ?, ?,true)`,
		bookID, displayName+"的账本", userID, store.Now(), store.Now()); err != nil {
		return domain.NewError(domain.CodeTemporary, "创建个人本失败")
	}

	memberID := store.NewID("mem")
	if _, err := tx.Exec(ctx,
		`INSERT INTO members (id, book_id, user_id, role, state, joined_at)
		 VALUES (?, ?, ?, 'owner', 'active', ?)`,
		memberID, bookID, userID, store.Now()); err != nil {
		return domain.NewError(domain.CodeTemporary, "创建成员失败")
	}

	if appErr := CreateDefaultAccounts(ctx, tx, bookID, userID); appErr != nil {
		return appErr
	}

	// 默认分类
	defaults := []struct {
		kind, name, icon string
	}{
		{"expense", "餐饮", "bowl-food"},
		{"expense", "交通", "bus"},
		{"expense", "居住", "house"},
		{"expense", "日用", "shopping-bag"},
		{"expense", "医疗", "first-aid"},
		{"expense", "学习", "book"},
		{"expense", "宠物", "paw-print"},
		{"expense", "娱乐", "game-controller"},
		{"expense", "人情", "gift"},
		{"expense", "旅行", "airplane"},
		{"expense", "其他", "dots-three"},
		{"income", "工资", "money"},
		{"income", "兼职", "briefcase"},
		{"income", "利息", "bank"},
		{"income", "其他收入", "dots-three"},
	}
	for i, d := range defaults {
		if _, err := tx.Exec(ctx,
			`INSERT INTO categories (id, book_id, kind, parent_key, name, normalized_name,
			                         icon, sort_order, version, created_at, created_by)
			 VALUES (?, ?, ?, '', ?, ?, ?, ?, 1, ?, ?)`,
			store.NewID("cat"), bookID, d.kind, d.name,
			NormalizeCategoryName(d.name), d.icon, i, store.Now(), userID); err != nil {
			return domain.NewError(domain.CodeTemporary, "创建默认分类失败")
		}
	}

	// 个人偏好
	if _, err := tx.Exec(ctx,
		`INSERT INTO user_settings (user_id, version, updated_at) VALUES (?, 1, ?)`,
		userID, store.Now()); err != nil {
		return domain.NewError(domain.CodeTemporary, "创建个人偏好失败")
	}
	return nil
}

func defaultDisplayName(email string) string {
	at := strings.IndexByte(email, '@')
	if at <= 0 {
		return "用户"
	}
	name := []rune(email[:at])
	return string(name[:min(len(name), 32)])
}

type LoginMeta struct {
	Name, IP, Browser, CodeDigest string
	VerifyEmail                   bool
	Policy                        int64
}

func NormalizeEmail(v string) (string, *domain.AppError) { return normalizeEmail(v) }
func HashPassword(v string) (string, *domain.AppError)   { return hashPassword(v) }
