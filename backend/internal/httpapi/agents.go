package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/mcp"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

func publicAddress(r *http.Request) string {
	base := strings.TrimRight(os.Getenv("ST_PUBLIC_URL"), "/")
	if base == "" {
		scheme := "https"
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") != "https" {
			scheme = "http"
		}
		base = scheme + "://" + requestHost(r)
	}
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || strings.ContainsAny(base, " \t\r\n<>\x60") || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Host))) {
		return ""
	}
	return base
}
func (s *Server) agents(r *http.Request, u *service.ActiveSession) (any, *domain.AppError) {
	ctx := r.Context()
	base := publicAddress(r)
	if r.Method == "GET" {
		rows, err := s.DB.QueryContext(ctx, `SELECT c.id,c.client_name,c.allowed_tools,c.can_write,c.expires_at,g.book_id,
 CASE WHEN c.expires_at<=now() THEN 'expired' WHEN c.state='active' THEN g.state ELSE c.state END FROM connections c JOIN grants g ON g.connection_id=c.id WHERE c.user_id=$1 AND c.allowed_tools IS NOT NULL ORDER BY c.created_at DESC`, u.UserID)
		if err != nil {
			return nil, unavailable()
		}
		defer rows.Close()
		list := []result{}
		for rows.Next() {
			var id, name, book, state string
			var raw json.RawMessage
			var write bool
			var exp time.Time
			if rows.Scan(&id, &name, &raw, &write, &exp, &book, &state) != nil {
				return nil, unavailable()
			}
			list = append(list, result{"id": id, "name": name, "tools": raw, "write": write, "expires": exp, "book_id": book, "state": state})
		}
		if rows.Err() != nil {
			return nil, unavailable()
		}
		return result{"items": list, "base": base}, nil
	}
	var in struct {
		Name  string
		Book  string
		Tools []string
		Write bool
		Hours int
	}
	if e := decodeJSON(r, &in); e != nil {
		return nil, e
	}
	if base == "" {
		return nil, invalid("请设置 HTTPS 公网地址 ST_PUBLIC_URL")
	}
	c, e := s.Ledger.LoadMember(ctx, u.UserID, in.Book)
	if e != nil {
		return nil, e
	}
	if !validName(in.Name) || !slices.Contains([]int{1, 24, 168, 720, 2160, 8760}, in.Hours) || len(in.Tools) == 0 || len(in.Tools) > len(mcp.ToolScope) {
		return nil, invalid("请检查名称、时效和工具选择")
	}
	scopes := []string{}
	for _, name := range in.Tools {
		scope, ok := mcp.ToolScope[name]
		if !ok || (!in.Write && (name == "entry_prepare" || name == "entry_record")) || (name == "entry_record" && c.IsPair()) {
			return nil, invalid("所选工具超出了本次授权")
		}
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	id, grant, token, file := store.NewID("con"), store.NewID("grt"), "st_"+rand.Text()+rand.Text(), rand.Text()+".md"
	exp := time.Now().UTC().Add(time.Duration(in.Hours) * time.Hour)
	deadline := time.Now().UTC().Add(5 * time.Minute)
	state := "active"
	if c.IsPair() {
		state = "pending"
	}
	doc := fmt.Sprintf("# SwiftTally MCP 私密安装说明\n\n仅在用户授权的当前客户端添加名为 SwiftTally 的 Streamable HTTP 服务，保留其他配置。\n\n- URL 为 %s/mcp\n- 目标账本为 %s\n- 密钥到期时间为 %s\n- 已选工具为 %s\n\n将下列值直接写入客户端私密凭据存储或受保护的环境变量 SWIFTTALLY_MCP_TOKEN。将 Authorization 请求头设置为 Bearer 加空格和该变量的值，使用客户端支持的变量引用方式。不得在对话框、日志、终端回显、命令历史、代码仓库或共享配置里显示密钥和下载地址。若不能私密保存，请停止并说明原因。\n\n~~~text\n%s\n~~~\n\n完成后清除临时文件，仅使用 initialize、notifications/initialized 和 tools/list 验证。不要试写账本。只回复安装状态，所有写操作都需要用户明确意图，重试时复用 request_id。共同账本需对方批准。\n", base, c.BookID, exp.Format(time.RFC3339), strings.Join(in.Tools, ", "), token)
	sealed, err := cryptValue("doc:"+id, doc, false)
	if err != nil {
		return nil, unavailable()
	}
	tx, err := s.DB.BeginLedgerTx(ctx, c.BookID, u.UserID)
	if err != nil {
		return nil, unavailable()
	}
	defer tx.Rollback()
	if _, err = tx.Exec(ctx, `INSERT INTO connections(id,user_id,client_name,client_id,oauth_scopes,allowed_tools,can_write,expires_at) VALUES(?,?,?,?,?,?,?,?)`, id, u.UserID, in.Name, hashToken(token), jsonText(scopes), jsonText(in.Tools), in.Write, exp); err != nil {
		return nil, unavailable()
	}
	if _, err = tx.Exec(ctx, `INSERT INTO grants(id,connection_id,book_id,scopes,state,expires_at) VALUES(?,?,?,?,?,?)`, grant, id, c.BookID, jsonText(scopes), state, exp); err != nil {
		return nil, unavailable()
	}
	if c.IsPair() {
		var reviewer string
		if tx.QueryRow(ctx, "SELECT user_id FROM members WHERE book_id=? AND user_id<>? AND state='active'", c.BookID, u.UserID).Scan(&reviewer) != nil {
			return nil, invalid("请先完成配对")
		}
		if _, err = tx.Exec(ctx, `INSERT INTO approvals(id,book_id,kind,subject_id,subject_version,initiator_id,reviewer_id,summary,expires_at) VALUES(?,?,'grant',?,1,?,?,?,?)`, store.NewID("apr"), c.BookID, grant, u.UserID, reviewer, "授权 "+in.Name+" 至 "+exp.Format("2006-01-02 15:04 UTC")+" · "+strings.Join(in.Tools, "、"), exp); err != nil {
			return nil, unavailable()
		}
	}
	if _, err = tx.Exec(ctx, "INSERT INTO agent_documents VALUES(?,?,?,?)", hashToken(file), id, sealed, deadline); err != nil || tx.Commit() != nil {
		return nil, unavailable()
	}
	return result{"id": id, "url": base + "/api/v1/install/" + file, "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(doc))), "expires": deadline}, nil
}
func (s *Server) downloadAgent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	name := PathParam(r, "file")
	var id, enc string
	err := s.DB.QueryRowContext(r.Context(), `DELETE FROM agent_documents d USING connections c,users u,grants g WHERE digest=$1 AND d.expires_at>now() AND c.id=d.connection_id AND c.user_id=u.id AND c.state='active' AND c.expires_at>now() AND g.connection_id=c.id AND g.state IN ('active','pending') AND NOT u.banned AND u.deleted_at IS NULL RETURNING c.id,d.ciphertext`, hashToken(name)).Scan(&id, &enc)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	doc, err := cryptValue("doc:"+id, enc, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	_, _ = w.Write([]byte(doc))
}
func (s *Server) revokeKey(r *http.Request, u *service.ActiveSession) (any, *domain.AppError) {
	ctx := r.Context()
	id := PathParam(r, "cid")
	tx, err := s.DB.BeginLedgerTx(ctx, "", u.UserID)
	if err != nil {
		return nil, unavailable()
	}
	defer tx.Rollback()
	q, err := tx.Exec(ctx, "UPDATE connections SET state='revoked',revoked_at=now(),version=version+1 WHERE id=? AND user_id=?", id, u.UserID)
	if err != nil {
		return nil, unavailable()
	}
	if n, _ := q.RowsAffected(); n != 1 {
		return nil, invalid("未找到连接")
	}
	for _, sql := range []string{"UPDATE grants SET state='revoked',revoked_at=now() WHERE connection_id=?", "DELETE FROM agent_documents WHERE connection_id=?", "UPDATE drafts SET state='cancelled' WHERE client_id=? AND state IN ('incomplete','pending_review')", "UPDATE approvals SET status='cancelled' WHERE kind='grant' AND status='pending' AND subject_id IN (SELECT id FROM grants WHERE connection_id=?)"} {
		if _, err = tx.Exec(ctx, sql, id); err != nil {
			return nil, unavailable()
		}
	}
	if tx.Commit() != nil {
		return nil, unavailable()
	}
	return result{"ok": true}, nil
}
func (s *Server) recordEntry(r *http.Request, conn *mcpConnection, raw json.RawMessage) (any, *domain.AppError) {
	var a struct {
		BookID    string `json:"book_id"`
		RequestID string `json:"request_id"`
		Amount    int64  `json:"amount_minor"`
		Kind      string `json:"kind"`
		Currency  string `json:"currency"`
		Time      string `json:"occurred_at"`
		Account   string `json:"account_id"`
		Category  string `json:"category_id"`
		Merchant  string `json:"merchant"`
	}
	if e := decodeArgs(raw, &a); e != nil {
		return nil, e
	}
	c, e := s.requireBookScope(r, conn, a.BookID)
	if e != nil {
		return nil, e
	}
	if !c.IsPersonal() || len(a.RequestID) < 8 || len(a.RequestID) > 96 || (a.Kind != "expense" && a.Kind != "income") || a.Currency != "CNY" || a.Category == "" || a.Account == "" {
		return nil, invalid("直接记账仅支持已授权个人本的完整收支")
	}
	in := service.EntryInput{Kind: a.Kind, AmountMinor: a.Amount, OccurredAt: a.Time, Currency: a.Currency, AccountID: a.Account, CategoryID: a.Category, Merchant: a.Merchant, FromMCP: true}
	scope := store.IdempotencyScope{ActorID: conn.UserID, BookID: c.BookID, RequestKey: hashToken(conn.ID + ":" + a.RequestID)}
	receipt, e := s.Ledger.PostEntry(r.Context(), c, in, scope, "POST", "/mcp/entry_record", "", payloadDigest("POST", "/mcp/entry_record", "", []byte(jsonText(a))))
	if e != nil {
		return nil, e
	}
	return result{"entry_id": receipt.ID, "status": receipt.Status}, nil
}
