package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/cache"
	"github.com/2892862085/SwiftTally-app/backend/internal/captcha"
	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
)

type signup struct {
	PictureType string `json:"picture_type"`
	Email       bool   `json:"email"`
	Picture     bool   `json:"picture"`
	Cooldown    bool   `json:"cooldown"`
	Seconds     int    `json:"seconds"`
	Turnstile   bool   `json:"turnstile"`
	SiteKey     string `json:"site_key"`
	Secret      string `json:"secret,omitempty"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Mode        string `json:"mode"`
	From        string `json:"from"`
	Username    string `json:"username"`
	Password    string `json:"password,omitempty"`
	Version     int64  `json:"version"`
	HasPassword bool   `json:"has_password"`
	HasSecret   bool   `json:"has_secret"`
}

func (s *Server) readSignup(ctx context.Context) (signup, error) {
	cfg := signup{PictureType: captcha.DefaultMode, Picture: true, Cooldown: true, Seconds: 60, Port: 465, Mode: "tls"}
	var data []byte
	var version int64
	if err := s.DB.QueryRowContext(ctx, "SELECT config,version FROM site_settings WHERE id=1").Scan(&data, &version); err != nil {
		return cfg, err
	}
	err := json.Unmarshal(data, &cfg)
	cfg.Version = version
	cfg.HasSecret = cfg.Secret != ""
	cfg.HasPassword = cfg.Password != ""
	return cfg, err
}
func (s *Server) signupConfig(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	ctx := r.Context()
	old, err := s.readSignup(ctx)
	if err != nil {
		return nil, unavailable()
	}
	if r.Method == "GET" {
		old.Secret = ""
		old.Password = ""
		return old, nil
	}
	var c signup
	if e := decodeJSON(r, &c); e != nil {
		return nil, e
	}
	if c.PictureType == "" {
		c.PictureType = old.PictureType
	}
	if !captcha.Valid(c.PictureType) {
		return nil, invalid("请选择普通、算术或中文验证码")
	}
	c.Host = strings.ToLower(strings.TrimSpace(c.Host))
	c.SiteKey = strings.TrimSpace(c.SiteKey)
	if c.Seconds < 1 || c.Seconds > 3600 || c.Port < 1 || c.Port > 65535 || strings.ContainsAny(c.Host, " \t\r\n/@:#") || (c.Mode != "tls" && c.Mode != "starttls" && c.Mode != "local") {
		return nil, invalid("请检查 SMTP 主机、端口、加密方式与发送间隔")
	}
	var backupEnabled bool
	if err = s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM email_backup WHERE enabled)").Scan(&backupEnabled); err != nil {
		return nil, unavailable()
	}
	if c.Email || backupEnabled {
		from, e := service.NormalizeEmail(c.From)
		if e != nil || c.Host == "" {
			return nil, invalid("请设置 SMTP 主机和有效发件人")
		}
		c.From = from
	}
	if c.Password == "" {
		if old.Host == c.Host && old.Port == c.Port && old.Username == c.Username && old.Mode == c.Mode {
			c.Password = old.Password
		}
	} else {
		c.Password, err = cryptValue("smtp", c.Password, false)
		if err != nil {
			return nil, unavailable()
		}
	}
	if c.Mode == "local" && (c.Password != "" || c.Username != "" || !isLoopback(c.Host)) {
		return nil, invalid("明文仅可用于无密码的本机测试邮箱")
	}
	if (c.Email || backupEnabled) && c.Username != "" && c.Password == "" {
		return nil, invalid("请重新填写 SMTP 密码或授权码")
	}
	if c.Secret == "" {
		if c.SiteKey == old.SiteKey {
			c.Secret = old.Secret
		}
	} else {
		c.Secret, err = cryptValue("turnstile", c.Secret, false)
		if err != nil {
			return nil, unavailable()
		}
	}
	if c.Turnstile && (c.SiteKey == "" || c.Secret == "") {
		return nil, invalid("请配置 Turnstile 站点和私密密钥")
	}
	if c.Email && c.Picture {
		if _, _, err = s.Captcha.Render(ctx, c.PictureType); err != nil {
			if err == captcha.ErrFont {
				return nil, invalid("请先在 API 服务器安装简体中文字体")
			}
			return nil, invalid("无法生成图片，请检查 API 服务器的 JDK 和字体配置")
		}
	}
	q, err := s.DB.ExecContext(ctx, "UPDATE site_settings SET config=$1,version=version+1 WHERE id=1 AND version=$2", jsonText(c), c.Version)
	if err != nil {
		return nil, unavailable()
	}
	if n, _ := q.RowsAffected(); n != 1 {
		return nil, invalid("设置已变更，请重新打开")
	}
	c.HasPassword = c.Password != ""
	c.HasSecret = c.Secret != ""
	c.Password = ""
	c.Secret = ""
	c.Version++
	return c, nil
}
func (s *Server) publicSignup(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	c, err := s.readSignup(r.Context())
	if err != nil {
		return nil, unavailable()
	}
	if !c.Turnstile {
		c.SiteKey = ""
	}
	return result{"email": c.Email, "picture": c.Picture && c.Email, "picture_type": c.PictureType, "site_key": c.SiteKey}, nil
}
func digestCode(email, code string) string {
	k, _ := appKey()
	h := hmac.New(sha256.New, k)
	h.Write([]byte(email + "|" + code))
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Server) verifyRegistration(r *http.Request, m *service.LoginMeta, email, name, code, token string) *domain.AppError {
	m.Name = strings.TrimSpace(name)
	if m.Name != "" && !validName(m.Name) {
		return invalid("用户名最多 24 个字符")
	}
	email, e := service.NormalizeEmail(email)
	if e != nil {
		return e
	}
	c, err := s.readSignup(r.Context())
	if err != nil {
		return unavailable()
	}
	m.Policy = c.Version
	m.VerifyEmail = c.Email
	if c.Email {
		if len(code) != 6 {
			return invalid("请输入 6 位邮箱验证码")
		}
		if _, err := appKey(); err != nil {
			return unavailable()
		}
		m.CodeDigest = digestCode(email, code)
	}
	if !c.Turnstile {
		return nil
	}
	if token == "" || len(token) > 2048 {
		return invalid("请先完成人机验证")
	}
	key, err := cryptValue("turnstile", c.Secret, true)
	if err != nil {
		return unavailable()
	}
	form := url.Values{"secret": {key}, "response": {token}, "remoteip": {m.IP}}
	req, _ := http.NewRequestWithContext(r.Context(), "POST", "https://challenges.cloudflare.com/turnstile/v0/siteverify", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := serviceHTTP.Do(req)
	if err != nil {
		return invalid("人机验证服务连接失败，请稍后重试")
	}
	defer resp.Body.Close()
	var v struct {
		Success          bool
		Hostname, Action string
	}
	host, _, err := net.SplitHostPort(requestHost(r))
	if err != nil {
		host = requestHost(r)
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 32768)).Decode(&v) != nil || !v.Success || !strings.EqualFold(v.Hostname, host) || v.Action != "register" {
		return invalid("人机验证失败，请重新验证")
	}
	return nil
}
func (s *Server) cooldown(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	var in struct{ Email string }
	if e := decodeJSON(r, &in); e != nil {
		return nil, e
	}
	email, e := service.NormalizeEmail(in.Email)
	if e != nil {
		return nil, e
	}
	cfg, err := s.readSignup(r.Context())
	if err != nil {
		return nil, unavailable()
	}
	var secs int
	if cfg.Email && cfg.Cooldown {
		err = s.DB.QueryRowContext(r.Context(), "SELECT greatest(0,ceil(extract(epoch from next_at-now())))::int FROM signup_codes WHERE email=$1", email).Scan(&secs)
		if err != nil && err != sql.ErrNoRows {
			return nil, unavailable()
		}
	}
	return result{"retry_after": secs}, nil
}
func (s *Server) rateSignup(r *http.Request, bucket string, limit int) *domain.AppError {
	// 优先用 Redis 计数：窗口固定、写入廉价，失败回退主库。
	if s.Cache != nil && s.Cache.Enabled() {
		key := "st:limit:" + bucket + ":" + clientIP(r)
		if n, err := s.Cache.Incr(r.Context(), key, 10*time.Minute); err == nil {
			if n > int64(limit) {
				return domain.NewError(domain.CodeRateLimited, "操作过于频繁，请稍后再试")
			}
			return nil
		} else if !errors.Is(err, cache.ErrMiss) {
			log.Printf("[cache] 限流计数失败，回退主库：%v", err)
		}
	}
	var attempts int
	if err := s.DB.QueryRowContext(r.Context(), `INSERT INTO signup_limits AS l VALUES($1,1,now()+interval '10 minutes')
 ON CONFLICT(ip) DO UPDATE SET attempts=CASE WHEN l.until_at<=now() THEN 1 ELSE l.attempts+1 END,
 until_at=CASE WHEN l.until_at<=now() THEN excluded.until_at ELSE l.until_at END RETURNING attempts`, bucket+clientIP(r)).Scan(&attempts); err != nil {
		return unavailable()
	}
	if attempts > limit {
		return domain.NewError(domain.CodeRateLimited, "操作过于频繁，请稍后再试")
	}
	return nil
}
func (s *Server) sendCode(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	ctx := r.Context()
	c, err := s.readSignup(ctx)
	if err != nil {
		return nil, unavailable()
	}
	if !c.Email {
		return nil, invalid("未开启注册邮箱验证")
	}
	var in struct {
		Email, Puzzle, Answer string
	}
	if e := decodeJSON(r, &in); e != nil {
		return nil, e
	}
	email, e := service.NormalizeEmail(in.Email)
	if e != nil {
		return nil, e
	}
	if e = s.rateSignup(r, "mail", 30); e != nil {
		return nil, e
	}
	if c.Picture {
		if e = s.consumePuzzle(ctx, c, in.Puzzle, in.Answer); e != nil {
			return nil, e
		}
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return nil, unavailable()
	}
	code := fmt.Sprintf("%06d", n.Int64())
	if _, err = appKey(); err != nil {
		return nil, unavailable()
	}
	digest := digestCode(email, code)
	if !c.Cooldown {
		c.Seconds = 0
	}
	// Reserve before SMTP so two requests on separate nodes cannot both send.
	q, err := s.DB.ExecContext(ctx, `INSERT INTO signup_codes AS c(email,digest,expires_at,next_at) VALUES($1,$2,now()+interval '10 minutes',now()+$3*interval '1 second')
 ON CONFLICT(email) DO UPDATE SET digest=excluded.digest,attempts=0,expires_at=excluded.expires_at,next_at=excluded.next_at,sent=false
 WHERE (c.next_at<=now() OR $4) AND (c.sent OR c.expires_at<now()+interval '9 minutes')`, email, digest, c.Seconds, !c.Cooldown)
	if err != nil {
		return nil, unavailable()
	}
	if count, _ := q.RowsAffected(); count == 0 {
		e := domain.NewError(domain.CodeRateLimited, "请稍后再发送验证码")
		_ = s.DB.QueryRowContext(ctx, "SELECT greatest(1,ceil(extract(epoch from next_at-now())))::int FROM signup_codes WHERE email=$1", email).Scan(&e.RetryAfter)
		return nil, e
	}
	err = sendSMTP(ctx, c, email, code)
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		_, _ = s.DB.ExecContext(finish, "DELETE FROM signup_codes WHERE email=$1 AND digest=$2", email, digest)
		return nil, invalid("邮件发送失败，请联系管理员检查 SMTP 设置")
	}
	if _, err = s.DB.ExecContext(finish, "UPDATE signup_codes SET sent=true WHERE email=$1 AND digest=$2", email, digest); err != nil {
		return nil, unavailable()
	}
	return result{"retry_after": c.Seconds}, nil
}
func sendSMTP(ctx context.Context, c signup, to, code string) error {
	return deliverSMTP(ctx, c, to, 12*time.Second, func(msg io.Writer) error {
		_, err := fmt.Fprintf(msg, "From: SwiftTally <%s>\r\nTo: %s\r\nSubject: SwiftTally verification code\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n爪爪记账注册验证码为 %s，10 分钟内有效。请勿转发。\r\n", c.From, to, code)
		return err
	})
}

func deliverSMTP(ctx context.Context, c signup, to string, timeout time.Duration, write func(io.Writer) error) error {
	conn, err := serviceDial(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	raw := conn
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	config := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	if c.Mode == "tls" {
		conn = tls.Client(conn, config)
	}
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return err
	}
	defer cl.Close()
	if c.Mode == "starttls" {
		if err = cl.StartTLS(config); err != nil {
			return err
		}
	}
	if c.Username != "" {
		pass, e := cryptValue("smtp", c.Password, true)
		if e != nil {
			return e
		}
		if err = cl.Auth(smtp.PlainAuth("", c.Username, pass, c.Host)); err != nil {
			return err
		}
	}
	if err = cl.Mail(c.From); err != nil {
		return err
	}
	if err = cl.Rcpt(to); err != nil {
		return err
	}
	msg, err := cl.Data()
	if err != nil {
		return err
	}
	if err = write(msg); err != nil {
		return err
	}
	return msg.Close()
}
