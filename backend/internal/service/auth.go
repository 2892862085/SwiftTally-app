package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// Auth 负责登录挑战、会话与 CSRF。
type Auth struct {
	db *store.DB
	// Mailer 是验证码投递适配器。开发环境用模拟实现，禁止附真实凭证。
	Mailer Mailer
	// SessionTTL 会话有效期。
	SessionTTL time.Duration
	// ChallengeTTL 验证码有效期。
	ChallengeTTL time.Duration
}

// Mailer 投递登录验证码。
type Mailer interface {
	SendLoginCode(ctx context.Context, email, code string) error
}

// NewAuth 创建认证服务。
func NewAuth(db *store.DB, mailer Mailer) *Auth {
	return &Auth{
		db:           db,
		Mailer:       mailer,
		SessionTTL:   30 * 24 * time.Hour,
		ChallengeTTL: 10 * time.Minute,
	}
}

// Challenge 是登录挑战响应。验证码只经邮件送达，响应中不含验证码。
type Challenge struct {
	ChallengeID string `json:"challenge_id"`
	ExpiresAt   string `json:"expires_at"`
	// MaskedEmail 用于界面提示，不泄露完整邮箱。
	MaskedEmail string `json:"masked_email,omitempty"`
}

// Person 是用户公开信息。
type Person struct {
	ID          string `json:"id"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name"`
}

// Session 是会话响应。Cookie 由服务端下发，JSON 不含 Cookie。
type Session struct {
	User          Person `json:"user"`
	CSRFToken     string `json:"csrf_token"`
	ExpiresAt     string `json:"expires_at"`
	DefaultBookID string `json:"default_book_id"`
}

// SendLoginCode 发送登录验证码。
//
// 契约：相同身份返回同形响应，限时、限次。验证码只经邮件送达。
func (a *Auth) SendLoginCode(ctx context.Context, email string) (*Challenge, *domain.AppError) {
	email = strings.TrimSpace(strings.ToLower(email))
	if email == "" || !strings.Contains(email, "@") {
		return nil, domain.ErrValidation("邮箱格式不正确").
			WithField("/email", "FORMAT", "请输入有效邮箱")
	}
	digest := emailDigest(email)

	// 限次：同一邮箱 10 分钟内最多 5 次
	var recent int
	err := a.db.QueryRowContext(ctx, a.db.Rebind(
		`SELECT COUNT(*) FROM login_challenges
		  WHERE email_digest = ? AND created_at > ?`),
		digest, store.Now().Add(-10*time.Minute)).Scan(&recent)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取挑战记录失败")
	}
	if recent >= 5 {
		return nil, domain.NewError(domain.CodeRateLimited, "验证码发送过于频繁，请稍后再试").
			WithField("/email", "RATE_LIMITED", "10 分钟内最多 5 次")
	}

	code, err := randomDigits(6)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "生成验证码失败")
	}
	challengeID := store.NewID("chl")
	expiresAt := store.Now().Add(a.ChallengeTTL)

	if _, err := a.db.ExecContext(ctx, a.db.Rebind(
		`INSERT INTO login_challenges (id, email_digest, email, code_digest, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?)`),
		challengeID, digest, email, hashCode(code), store.Now(), expiresAt); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "保存挑战失败")
	}

	if a.Mailer != nil {
		if err := a.Mailer.SendLoginCode(ctx, email, code); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "验证码投递失败，请稍后重试")
		}
	}

	return &Challenge{
		ChallengeID: challengeID,
		ExpiresAt:   store.FormatTime(expiresAt),
		MaskedEmail: maskEmail(email),
	}, nil
}

// VerifyLogin 验证邮箱并登录。
//
// 契约：挑战单次使用。首次登录原子创建个人本、日常钱包与默认分类。
// 重复验证不得重复建本。异常 401 INVALID_CODE。
func (a *Auth) VerifyLogin(ctx context.Context, challengeID, code string) (*Session, string, *domain.AppError) {
	if challengeID == "" || code == "" {
		return nil, "", domain.ErrValidation("challenge_id 与 code 必填").
			WithField("/challenge_id", "REQUIRED", "挑战编号与验证码必填")
	}

	tx, err := a.db.BeginLedgerTx(ctx, "", "")
	if err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "开启事务失败")
	}
	defer tx.Rollback()

	// 锁定挑战，核对有效期与使用状态
	var email, codeDig string
	var expiresAt time.Time
	var consumedAt sql.NullTime
	var attempts int
	err = tx.QueryRow(ctx,
		`SELECT email, code_digest, expires_at, consumed_at, attempt_count
		   FROM login_challenges WHERE id = ? FOR UPDATE`,
		challengeID).Scan(&email, &codeDig, &expiresAt, &consumedAt, &attempts)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", domain.NewError(domain.CodeInvalidCode, "验证码无效或已过期")
		}
		return nil, "", domain.NewError(domain.CodeTemporary, "读取挑战失败")
	}
	if consumedAt.Valid {
		// 挑战单次使用
		return nil, "", domain.NewError(domain.CodeInvalidCode, "验证码已使用，请重新获取")
	}
	if store.Now().After(expiresAt) {
		return nil, "", domain.NewError(domain.CodeInvalidCode, "验证码已过期，请重新获取")
	}
	if attempts >= 5 {
		return nil, "", domain.NewError(domain.CodeInvalidCode, "验证码错误次数过多，请重新获取")
	}
	if subtle.ConstantTimeCompare([]byte(hashCode(code)), []byte(codeDig)) != 1 {
		if _, err := tx.Exec(ctx,
			`UPDATE login_challenges SET attempt_count = attempt_count + 1 WHERE id = ?`,
			challengeID); err != nil {
			return nil, "", domain.NewError(domain.CodeTemporary, "更新尝试次数失败")
		}
		_ = tx.Commit()
		return nil, "", domain.NewError(domain.CodeInvalidCode, "验证码不正确")
	}

	// 消费挑战
	if _, err := tx.Exec(ctx,
		`UPDATE login_challenges SET consumed_at = ? WHERE id = ?`,
		store.Now(), challengeID); err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "消费挑战失败")
	}

	// 查找或创建用户。重复验证不得重复建本。
	var userID, displayName string
	err = tx.QueryRow(ctx,
		`SELECT id, display_name FROM users WHERE lower(email) = lower(?)`,
		email).Scan(&userID, &displayName)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", domain.NewError(domain.CodeTemporary, "查询用户失败")
	}
	if errors.Is(err, sql.ErrNoRows) {
		userID = store.NewID("usr")
		displayName = defaultDisplayName(email)
		if _, err := tx.Exec(ctx,
			`INSERT INTO users (id, email, display_name, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?)`,
			userID, email, displayName, store.Now(), store.Now()); err != nil {
			return nil, "", domain.NewError(domain.CodeTemporary, "创建用户失败")
		}
		// 原子创建个人本、日常钱包与默认分类
		if appErr := bootstrapPersonalBook(ctx, tx, userID, displayName); appErr != nil {
			return nil, "", appErr
		}
	}

	// 取默认个人本
	var defaultBookID string
	err = tx.QueryRow(ctx,
		`SELECT b.id FROM books b
		   JOIN members m ON m.book_id = b.id AND m.user_id = ?
		  WHERE b.kind = 'personal' AND b.state = 'active'
		  ORDER BY b.created_at LIMIT 1`,
		userID).Scan(&defaultBookID)
	if err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "读取默认账本失败")
	}

	// 创建会话
	sessionID := store.NewID("ses")
	csrf := randomToken(32)
	expiresAt = store.Now().Add(a.SessionTTL)
	if _, err := tx.Exec(ctx,
		`INSERT INTO sessions (id, user_id, csrf_token, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?)`,
		sessionID, userID, csrf, store.Now(), expiresAt); err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "创建会话失败")
	}

	if err := tx.Commit(); err != nil {
		return nil, "", domain.NewError(domain.CodeTemporary, "提交登录事务失败")
	}

	return &Session{
		User:          Person{ID: userID, Email: email, DisplayName: displayName},
		CSRFToken:     csrf,
		ExpiresAt:     store.FormatTime(expiresAt),
		DefaultBookID: defaultBookID,
	}, sessionID, nil
}

// ActiveSession 是已验证的会话。
type ActiveSession struct {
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
		        u.email, u.display_name
		   FROM sessions s JOIN users u ON u.id = s.user_id
		  WHERE s.id = ?`), sessionID).
		Scan(&s.SessionID, &s.UserID, &s.CSRFToken, &s.ExpiresAt, &revokedAt,
			&s.Email, &s.Name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.NewError(domain.CodeSessionExpired, "未登录或会话已失效")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取会话失败")
	}
	if revokedAt.Valid || store.Now().After(s.ExpiresAt) {
		return nil, domain.NewError(domain.CodeSessionExpired, "会话已过期，请重新登录")
	}
	return &s, nil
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

// bootstrapPersonalBook 原子创建个人本、日常钱包与默认分类。
//
// 契约：首次登录原子创建个人本、日常钱包与默认分类。
func bootstrapPersonalBook(ctx context.Context, tx *store.Tx, userID, displayName string) *domain.AppError {
	bookID := store.NewID("book")
	// 状态用 inviting 还是 active：个人本立即生效
	if _, err := tx.Exec(ctx,
		`INSERT INTO books (id, kind, name, currency, timezone, state, change_seq,
		                    version, owner_id, created_at, updated_at)
		 VALUES (?, 'personal', ?, 'CNY', 'Asia/Shanghai', 'active', 0, 1, ?, ?, ?)`,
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

	// 日常钱包：余额未知，不写零（契约「未知余额省略，不传 null」）
	walletID := store.NewID("acc")
	if _, err := tx.Exec(ctx,
		`INSERT INTO accounts (id, book_id, owner_id, name, class, subtype, currency,
		                       include_in_forecast, version, created_at, created_by)
		 VALUES (?, ?, ?, '日常钱包', 'ordinary', 'wallet', 'CNY', true, 1, ?, ?)`,
		walletID, bookID, userID, store.Now(), userID); err != nil {
		return domain.NewError(domain.CodeTemporary, "创建日常钱包失败")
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

// 辅助函数。

func emailDigest(email string) string {
	h := sha256.Sum256([]byte("swifttally-email:" + email))
	return hex.EncodeToString(h[:])
}

func hashCode(code string) string {
	h := sha256.Sum256([]byte("swifttally-code:" + code))
	return hex.EncodeToString(h[:])
}

func randomDigits(n int) (string, error) {
	out := make([]byte, n)
	for i := range out {
		v, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", err
		}
		out[i] = byte('0' + v.Int64())
	}
	return string(out), nil
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return store.NewID("tok")
	}
	return hex.EncodeToString(b)
}

func maskEmail(email string) string {
	at := strings.IndexByte(email, '@')
	if at <= 1 {
		return "***"
	}
	local := email[:at]
	domain := email[at:]
	if len(local) <= 2 {
		return local[:1] + "***" + domain
	}
	return local[:1] + "***" + local[len(local)-1:] + domain
}

func defaultDisplayName(email string) string {
	at := strings.IndexByte(email, '@')
	if at <= 0 {
		return "用户"
	}
	return email[:at]
}
