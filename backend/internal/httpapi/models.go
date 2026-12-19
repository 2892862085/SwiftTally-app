package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
)

type aiProfile struct {
	Endpoint string   `json:"endpoint"`
	Models   []string `json:"models"`
	Active   string   `json:"active"`
	HasKey   bool     `json:"has_key"`
	Version  int      `json:"version"`
	Presets  []result `json:"presets,omitempty"`
	secret   string
}

func (s *Server) modelProfile(ctx context.Context, uid string) (aiProfile, error) {
	c := aiProfile{Endpoint: "https://api.deepseek.com", Models: []string{}}
	var models []byte
	err := s.DB.QueryRowContext(ctx, "SELECT endpoint,secret,models,active,version FROM ai_profiles WHERE user_id=$1", uid).Scan(&c.Endpoint, &c.secret, &models, &c.Active, &c.Version)
	if err == sql.ErrNoRows {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	c.HasKey = c.secret != ""
	return c, json.Unmarshal(models, &c.Models)
}
func (s *Server) publicProfile(ctx context.Context, uid string, c aiProfile) (any, *domain.AppError) {
	rows, err := s.DB.QueryContext(ctx, "SELECT endpoint,models,active FROM saved_endpoints WHERE user_id=$1 ORDER BY endpoint", uid)
	if err != nil {
		return nil, unavailable()
	}
	defer rows.Close()
	for rows.Next() {
		var url, active string
		var list json.RawMessage
		if rows.Scan(&url, &list, &active) != nil {
			return nil, unavailable()
		}
		c.Presets = append(c.Presets, result{"endpoint": url, "models": list, "active": active})
	}
	if rows.Err() != nil {
		return nil, unavailable()
	}
	return c, nil
}
func callProvider(ctx context.Context, uid string, c aiProfile, path string, body any, out any) *domain.AppError {
	key, err := cryptValue("ai:"+uid, c.secret, true)
	if err != nil || key == "" {
		return invalid("请先设置模型密钥")
	}
	method := "GET"
	var payload io.Reader
	if body != nil {
		method = "POST"
		payload = strings.NewReader(jsonText(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Endpoint+path, payload)
	if err != nil {
		return invalid("API 端点无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := serviceHTTP.Do(req)
	if err != nil {
		return invalid("无法连接模型服务，请检查端点与网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out) != nil {
		return invalid("模型服务请求失败（HTTP " + itoa(resp.StatusCode) + "），请核对密钥、模型和端点")
	}
	return nil
}
func (s *Server) aiSettings(r *http.Request, u *service.ActiveSession) (any, *domain.AppError) {
	ctx := r.Context()
	c, err := s.modelProfile(ctx, u.UserID)
	if err != nil {
		return nil, unavailable()
	}
	if r.Method == "GET" {
		return s.publicProfile(ctx, u.UserID, c)
	}
	var in struct {
		Endpoint, Key, Active string
		Models                []string
		Version               int
	}
	if e := decodeJSON(r, &in); e != nil {
		return nil, e
	}
	if in.Version != c.Version {
		return nil, invalid("模型配置已变更，请重新打开设置")
	}
	endpoint := strings.TrimRight(strings.TrimSpace(in.Endpoint), "/")
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || len(endpoint) > 400 ||
		(parsed.Scheme != "https" && !(os.Getenv("ST_ALLOW_LOCAL_SERVICES") == "true" && parsed.Scheme == "http" && isLoopback(parsed.Host))) {
		return nil, invalid("请填写有效的 HTTPS API 根地址，不能携带参数或密码")
	}
	if endpoint != c.Endpoint {
		c.secret = ""
		err = s.DB.QueryRowContext(ctx, "SELECT secret FROM saved_endpoints WHERE user_id=$1 AND endpoint=$2", u.UserID, endpoint).Scan(&c.secret)
		if err != nil && err != sql.ErrNoRows {
			return nil, unavailable()
		}
	}
	if key := strings.TrimSpace(in.Key); key != "" {
		if strings.ContainsAny(key, "\r\n") || len(key) > 4096 {
			return nil, invalid("密钥格式不正确")
		}
		c.secret, err = cryptValue("ai:"+u.UserID, key, false)
		if err != nil {
			return nil, unavailable()
		}
	}
	if c.secret == "" {
		return nil, invalid("首次配置或更换端点时需要填写密钥")
	}
	c.HasKey = true
	c.Endpoint = endpoint
	if r.Method == "POST" {
		var out struct{ Data []struct{ ID string } }
		if e := callProvider(ctx, u.UserID, c, "/models", nil, &out); e != nil {
			return nil, e
		}
		if len(out.Data) == 0 {
			return nil, invalid("未返回模型列表，可手动添加模型 ID")
		}
		for _, row := range out.Data {
			in.Models = append(in.Models, row.ID)
		}
	}
	c.Models = []string{}
	for _, id := range in.Models {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > 200 || strings.ContainsAny(id, "\r\n") || len(c.Models) >= 1000 {
			return nil, invalid("模型列表或模型名称无效")
		}
		if !slices.Contains(c.Models, id) {
			c.Models = append(c.Models, id)
		}
	}
	c.Active = in.Active
	if !slices.Contains(c.Models, c.Active) {
		c.Active = ""
		if len(c.Models) > 0 {
			c.Active = c.Models[0]
		}
	}
	err = s.DB.QueryRowContext(ctx, `WITH updated AS (INSERT INTO ai_profiles(user_id,endpoint,secret,models,active) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(user_id) DO UPDATE SET endpoint=excluded.endpoint,secret=excluded.secret,models=excluded.models,active=excluded.active,version=ai_profiles.version+1
 WHERE ai_profiles.version=$6 RETURNING *), saved AS (INSERT INTO saved_endpoints SELECT user_id,endpoint,secret,models,active FROM updated ON CONFLICT(user_id,endpoint) DO UPDATE SET secret=excluded.secret,models=excluded.models,active=excluded.active) SELECT version FROM updated`, u.UserID, c.Endpoint, c.secret, jsonText(c.Models), c.Active, c.Version).Scan(&c.Version)
	if err != nil {
		return nil, invalid("保存失败，请重新打开模型设置后重试")
	}
	return s.publicProfile(ctx, u.UserID, c)
}

// Pass only the user's current message and the requested aggregate to the provider.
// A remote response is display text only and never authorizes a ledger mutation.
func (s *Server) modelReply(r *http.Request, c service.Context, uid, text, summary string) (string, *domain.AppError) {
	if c.IsPair() {
		return "", nil
	}
	cfg, err := s.modelProfile(r.Context(), uid)
	if err != nil {
		return "", unavailable()
	}
	if cfg.Active == "" {
		return "", nil
	}
	var enabled bool
	if err = s.DB.QueryRowContext(r.Context(), "SELECT ai_enabled FROM user_settings WHERE user_id=$1", uid).Scan(&enabled); err != nil {
		return "", unavailable()
	}
	if !enabled {
		return "", nil
	}
	var out struct {
		Choices []struct{ Message struct{ Content string } }
	}
	body := result{"model": cfg.Active, "messages": []result{
		{"role": "system", "content": "你是爪爪记账的栗子助手。简洁用中文回答。只根据提供的统计回答账本问题，不编造数字，不声称进行了任何操作。" + summary},
		{"role": "user", "content": text}}}
	if e := callProvider(r.Context(), uid, cfg, "/chat/completions", body, &out); e != nil {
		return "", e
	}
	if len(out.Choices) == 0 {
		return "", invalid("模型未返回答复")
	}
	answer := out.Choices[0].Message.Content
	if _, tail, ok := strings.Cut(answer, "</think>"); ok {
		answer = tail
	}
	if strings.TrimSpace(answer) == "" {
		return "", invalid("模型未返回答复")
	}
	return strings.TrimSpace(answer), nil
}
