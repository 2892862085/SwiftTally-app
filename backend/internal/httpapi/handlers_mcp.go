package httpapi

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/mcp"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// ---- MCP 接入 ----

// mcpDraftTTL 是 MCP 草稿有效期（契约：15 分钟）。
const mcpDraftTTL = 15 * time.Minute

// jsonRPCRequest 是 JSON-RPC 2.0 请求。
type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// jsonRPCResponse 是 JSON-RPC 2.0 响应。
type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

// jsonRPCError 是 JSON-RPC 错误对象。
type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// JSON-RPC 错误码。
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

// mcpConnection 是通过授权令牌解析出的连接上下文。
type mcpConnection struct {
	Allowed []string
	Write   bool
	Books   map[string][]string
	ID      string
	UserID  string
	Scopes  []string
	BookID  string
}

// authorizeMCP 校验 Bearer 令牌并返回连接上下文。
func (s *Server) authorizeMCP(r *http.Request) (*mcpConnection, *domain.AppError) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return nil, domain.NewError(domain.CodeSessionExpired, "缺少访问令牌")
	}
	token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	if token == "" {
		return nil, domain.NewError(domain.CodeSessionExpired, "缺少访问令牌")
	}
	// 令牌摘要匹配连接
	digest := hashToken(token)
	var id, userID, state string
	var expires sql.NullTime
	var tools []byte
	var canWrite bool
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, user_id, state, expires_at,allowed_tools,can_write FROM connections
		  WHERE client_id = ? AND EXISTS(SELECT 1 FROM users u WHERE u.id=connections.user_id AND NOT banned AND deleted_at IS NULL) LIMIT 1`), digest).
		Scan(&id, &userID, &state, &expires, &tools, &canWrite)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.NewError(domain.CodeSessionExpired, "访问令牌无效")
		}
		return nil, domain.NewError(domain.CodeTemporary, "校验令牌失败")
	}
	if state != "active" {
		return nil, domain.NewError(domain.CodeConsentRevoked, "授权已停用")
	}
	if expires.Valid && store.Now().After(expires.Time) {
		return nil, domain.NewError(domain.CodeConsentRevoked, "授权已过期")
	}
	conn := &mcpConnection{ID: id, UserID: userID, Write: canWrite, Books: map[string][]string{}}
	if len(tools) > 0 && (json.Unmarshal(tools, &conn.Allowed) != nil || len(conn.Allowed) == 0) {
		return nil, domain.ErrScopeDenied("未授权工具")
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT g.book_id,g.scopes FROM grants g JOIN members m ON m.book_id=g.book_id AND m.user_id=? AND m.state='active' JOIN books b ON b.id=g.book_id AND b.state='active' WHERE g.connection_id=? AND g.state='active' AND (g.expires_at IS NULL OR g.expires_at>now())`), userID, id)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取授权失败")
	}
	defer rows.Close()
	scopeSet := map[string]bool{}
	for rows.Next() {
		var bookID, scopes string
		if err := rows.Scan(&bookID, &scopes); err != nil {
			continue
		}
		conn.BookID = bookID
		list := []string{}
		_ = unmarshalJSONInto(scopes, &list)
		conn.Books[bookID] = list
		for _, sc := range list {
			scopeSet[sc] = true
		}
	}
	if rows.Err() != nil || len(conn.Books) == 0 {
		return nil, domain.ErrScopeDenied("尚无生效的账本授权")
	}
	for sc := range scopeSet {
		conn.Scopes = append(conn.Scopes, sc)
	}
	return conn, nil
}

// hashToken 计算令牌摘要。服务端只保存摘要。
func hashToken(token string) string {
	h := sha256.Sum256([]byte("swifttally-mcp:" + token))
	return hex.EncodeToString(h[:])
}

// requireScope 校验工具所需授权范围。
func requireScope(conn *mcpConnection, tool string) *domain.AppError {
	if tool == "entry_record" && (!conn.Write || !containsString(conn.Allowed, tool)) {
		return domain.ErrScopeDenied("未授权直接入账")
	}
	if conn.Allowed != nil && (!containsString(conn.Allowed, tool) || (!conn.Write && (tool == "entry_prepare" || tool == "entry_record"))) {
		return domain.ErrScopeDenied("未开启该工具")
	}
	need, ok := mcp.ToolScope[tool]
	if !ok {
		return domain.NewError(domain.CodeScopeDenied, "未知工具")
	}
	for _, sc := range conn.Scopes {
		if sc == need {
			return nil
		}
	}
	return domain.ErrScopeDenied("授权不含 " + need)
}

// requireBookScope 校验连接对指定账本有授权，并返回账本上下文。
func (s *Server) requireBookScope(r *http.Request, conn *mcpConnection,
	bookID string) (service.Context, *domain.AppError) {

	if _, ok := conn.Books[bookID]; !ok {
		return service.Context{}, domain.ErrNotVisible("账本不可见")
	}
	return s.Ledger.LoadMember(r.Context(), conn.UserID, bookID)
}

// mcpPost 处理 JSON-RPC 请求。
func (s *Server) mcpPost(w http.ResponseWriter, r *http.Request) {
	if e := checkOrigin(r); e != nil {
		writeError(w, r, e)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req jsonRPCRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeRPC(w, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: rpcParseError, Message: "请求不是合法 JSON"},
		})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		writeRPC(w, jsonRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &jsonRPCError{Code: rpcInvalidRequest, Message: "不是合法的 JSON-RPC 2.0 请求"},
		})
		return
	}

	conn, appErr := s.authorizeMCP(r)
	if appErr != nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, appErr.HTTPStatus(), jsonRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &jsonRPCError{Code: rpcInvalidRequest, Message: appErr.Message, Data: appErr.Code},
		})
		return
	}

	switch req.Method {
	case "ping":
		writeRPC(w, jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: result{}})
	case "initialize":
		var init struct{ ProtocolVersion string }
		_ = json.Unmarshal(req.Params, &init)
		version := mcp.ProtocolVersion
		if init.ProtocolVersion == "2025-06-18" || init.ProtocolVersion == "2025-03-26" {
			version = init.ProtocolVersion
		}
		writeRPC(w, jsonRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Result: map[string]any{
				"protocolVersion": version,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name": "swifttally", "version": "0.2.3-bata",
				},
			},
		})
	case "notifications/initialized":
		// 通知无响应体
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		tools := []mcp.Tool{}
		for _, tool := range mcp.Tools() {
			if requireScope(conn, tool.Name) == nil {
				tools = append(tools, tool)
			}
		}
		writeRPC(w, jsonRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Result: map[string]any{"tools": tools},
		})
	case "tools/call":
		if len(req.ID) == 0 || string(req.ID) == "null" {
			writeRPC(w, jsonRPCResponse{Error: &jsonRPCError{Code: rpcInvalidRequest, Message: "工具调用必须带请求编号"}})
			return
		}
		s.mcpCall(w, r, conn, req)
	default:
		writeRPC(w, jsonRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &jsonRPCError{Code: rpcMethodNotFound, Message: "不支持的方法"},
		})
	}
}

// mcpGet 用于探测端点。SSE 未启用，直接返回 405。
func (s *Server) mcpGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Allow", "POST")
	w.WriteHeader(http.StatusMethodNotAllowed)
}

// writeRPC 输出 JSON-RPC 响应。
func writeRPC(w http.ResponseWriter, resp jsonRPCResponse) {
	resp.JSONRPC = "2.0"
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = newJSONEncoder(w).Encode(resp)
}

// mcpCall 分发工具调用。
func (s *Server) mcpCall(w http.ResponseWriter, r *http.Request, conn *mcpConnection,
	req jsonRPCRequest) {

	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeRPC(w, jsonRPCResponse{
				JSONRPC: "2.0", ID: req.ID,
				Error: &jsonRPCError{Code: rpcInvalidParams, Message: "params 不是合法 JSON"},
			})
			return
		}
	}
	if params.Name == "" {
		writeRPC(w, jsonRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &jsonRPCError{Code: rpcInvalidParams, Message: "缺少工具名"},
		})
		return
	}
	if appErr := requireScope(conn, params.Name); appErr != nil {
		writeRPC(w, jsonRPCResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &jsonRPCError{Code: rpcInvalidRequest, Message: appErr.Message, Data: appErr.Code},
		})
		return
	}

	result, appErr := s.runTool(r, conn, params.Name, params.Arguments)
	if appErr != nil {
		writeRPC(w, jsonRPCResponse{ID: req.ID, Result: map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": appErr.Message}}}})
		return
	}
	writeRPC(w, jsonRPCResponse{
		JSONRPC: "2.0", ID: req.ID,
		Result: map[string]any{
			"content": []any{map[string]any{
				"type": "text", "text": marshalJSONString(result),
			}},
			"structuredContent": result,
			"isError":           false,
		},
	})
}

// runTool 执行具体工具。
func (s *Server) runTool(r *http.Request, conn *mcpConnection, name string,
	raw json.RawMessage) (any, *domain.AppError) {

	var fields map[string]json.RawMessage
	if name != "books_list" {
		var book string
		if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields["book_id"], &book) != nil || !containsString(conn.Books[book], mcp.ToolScope[name]) {
			return nil, domain.ErrScopeDenied("工具未获此账本授权")
		}
	}
	switch name {
	case "entry_record":
		return s.recordEntry(r, conn, raw)
	case "books_list":
		return s.toolBooksList(r, conn)
	case "entry_options":
		return s.toolEntryOptions(r, conn, raw)
	case "entries_search":
		return s.toolEntriesSearch(r, conn, raw)
	case "spending_summary":
		return s.toolSpendingSummary(r, conn, raw)
	case "budget_status":
		return s.toolBudgetStatus(r, conn, raw)
	case "goals_list":
		return s.toolGoalsList(r, conn, raw)
	case "savings_simulate":
		return s.toolSavingsSimulate(r, conn, raw)
	case "entry_prepare":
		return s.toolEntryPrepare(r, conn, raw)
	case "draft_status":
		return s.toolDraftStatus(r, conn, raw)
	default:
		return nil, domain.NewError(domain.CodeScopeDenied, "未知工具")
	}
}

// decodeArgs 解码工具参数。
func decodeArgs(raw json.RawMessage, dst any) *domain.AppError {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return domain.NewError(domain.CodeMalformed, "参数不是合法 JSON 或含未声明字段").
			WithField("", "DECODE_FAILED", err.Error())
	}
	return nil
}

// toolBooksList 仅列连接有权访问的账本。
func (s *Server) toolBooksList(r *http.Request, conn *mcpConnection) (any, *domain.AppError) {
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT b.id, b.name, b.currency, b.timezone FROM books b
		   JOIN grants g ON g.book_id = b.id AND g.connection_id = ? AND g.state = 'active'
		  JOIN members m ON m.book_id=b.id AND m.user_id=? AND m.state='active' WHERE b.state='active' AND (g.expires_at IS NULL OR g.expires_at>now())
		  ORDER BY b.created_at ASC LIMIT 500`), conn.ID, conn.UserID)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取账本失败")
	}
	defer rows.Close()
	books := []map[string]any{}
	for rows.Next() {
		var id, name, currency, tz string
		if err := rows.Scan(&id, &name, &currency, &tz); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "读取账本失败")
		}
		if !containsString(conn.Books[id], mcp.ToolScope["books_list"]) {
			continue
		}
		books = append(books, map[string]any{
			"id": id, "alias": name, "currency": currency, "timezone": tz,
		})
	}
	return map[string]any{"books": books}, nil
}

// toolEntryOptions 返回分类、脱敏账户和成员别名。共同本账户列表为空，始终不含余额。
func (s *Server) toolEntryOptions(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID string `json:"book_id"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	categories := []map[string]any{}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, name, kind FROM category_catalog
		  WHERE book_id = ? AND archived_at IS NULL ORDER BY name LIMIT 500`), c.BookID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, name, kind string
			if err := rows.Scan(&id, &name, &kind); err == nil {
				categories = append(categories, map[string]any{"id": id, "alias": name, "kind": kind})
			}
		}
	}
	// 共同本账户列表为空：不得暴露对方私人账户
	accounts := []map[string]any{}
	if c.IsPersonal() {
		arows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
			`SELECT id, name FROM accounts
			  WHERE book_id = ? AND archived_at IS NULL ORDER BY name LIMIT 500`), c.BookID)
		if err == nil {
			defer arows.Close()
			for arows.Next() {
				var id, name string
				if err := arows.Scan(&id, &name); err == nil {
					// 只给别名，不给余额
					accounts = append(accounts, map[string]any{"id": id, "alias": name})
				}
			}
		}
	}
	members := []map[string]any{}
	mrows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT m.id, COALESCE(u.display_name, '成员') FROM members m
		   JOIN users u ON u.id = m.user_id
		  WHERE m.book_id = ? AND m.state = 'active' LIMIT 500`), c.BookID)
	if err == nil {
		defer mrows.Close()
		for mrows.Next() {
			var id, alias string
			if err := mrows.Scan(&id, &alias); err == nil {
				members = append(members, map[string]any{"id": id, "alias": alias})
			}
		}
	}
	return map[string]any{
		"categories": categories, "accounts": accounts, "members": members,
	}, nil
}

// toolEntriesSearch 按条件查询明细。跨度不超过 93 天，每页最多 50 条。
func (s *Server) toolEntriesSearch(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID     string `json:"book_id"`
		From       string `json:"from"`
		To         string `json:"to"`
		CategoryID string `json:"category_id,omitempty"`
		Kind       string `json:"kind,omitempty"`
		Cursor     string `json:"cursor,omitempty"`
		Limit      int    `json:"limit,omitempty"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	from, err := store.ParseDate(args.From)
	if err != nil {
		return nil, domain.ErrValidation("from 须为 YYYY-MM-DD").
			WithField("from", "FORMAT", "日期格式错误")
	}
	to, err := store.ParseDate(args.To)
	if err != nil {
		return nil, domain.ErrValidation("to 须为 YYYY-MM-DD").
			WithField("to", "FORMAT", "日期格式错误")
	}
	loc := c.Loc()
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
	if !end.After(start) || end.Sub(start) > 93*24*time.Hour {
		return nil, domain.ErrValidation("日期跨度不得超过 93 天").
			WithField("to", "RANGE", "跨度超出上限")
	}
	limit := args.Limit
	if limit < 1 || limit > 50 {
		limit = 50
	}
	query := `SELECT e.id, rv.occurred_at, e.kind, rv.amount_minor, rv.category_id
	            FROM entries e
	            JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
	                               AND rv.revision = e.current_version
	           WHERE e.book_id = ? AND e.status = 'posted'
	             AND rv.occurred_at >= ? AND rv.occurred_at < ?`
	qargs := []any{c.BookID, start.UTC(), end.UTC()}
	if args.CategoryID != "" {
		query += ` AND rv.category_id = ?`
		qargs = append(qargs, args.CategoryID)
	}
	if args.Kind != "" {
		query += ` AND e.kind = ?`
		qargs = append(qargs, args.Kind)
	}
	if args.Cursor != "" {
		query += " AND (rv.occurred_at,e.id)<(SELECT r.occurred_at,x.id FROM entries x JOIN entry_revisions r ON r.entry_id=x.id AND r.revision=x.current_version WHERE x.book_id=? AND x.id=?)"
		qargs = append(qargs, c.BookID, args.Cursor)
	}
	query += ` ORDER BY rv.occurred_at DESC, e.id DESC LIMIT ?`
	qargs = append(qargs, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), qargs...)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "查询明细失败")
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, kind string
		var at time.Time
		var amount int64
		var catID sql.NullString
		if err := rows.Scan(&id, &at, &kind, &amount, &catID); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "查询明细失败")
		}
		m := map[string]any{
			"id": id, "occurred_at": store.FormatTime(at),
			"kind": kind, "amount_minor": amount,
		}
		if catID.Valid {
			m["category_id"] = catID.String
		}
		// 隐去原图、备注、商户原文和订单号：这里只返回上述字段
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
		out["next_cursor"] = items[limit-1]["id"]
	}
	return out, nil
}

// toolSpendingSummary 返回汇总与报告引用。
func (s *Server) toolSpendingSummary(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID  string `json:"book_id"`
		From    string `json:"from"`
		To      string `json:"to"`
		GroupBy string `json:"group_by,omitempty"`
		Window  string `json:"window,omitempty"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	from, err := store.ParseDate(args.From)
	if err != nil {
		return nil, domain.ErrValidation("from 须为 YYYY-MM-DD").
			WithField("from", "FORMAT", "日期格式错误")
	}
	to, err := store.ParseDate(args.To)
	if err != nil {
		return nil, domain.ErrValidation("to 须为 YYYY-MM-DD").
			WithField("to", "FORMAT", "日期格式错误")
	}
	loc := c.Loc()
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)

	net, appErr := s.monthNetExpense(r, c, start, end)
	if appErr != nil {
		return nil, appErr
	}
	if !end.After(start) {
		return nil, invalid("起始日期不能晚于截止日期")
	}
	var income int64
	err = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(rv.amount_minor), 0) FROM entries e
		   JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
		                          AND rv.revision = e.current_version
		  WHERE e.book_id = ? AND e.status = 'posted' AND e.kind = 'income'
		    AND rv.occurred_at >= ? AND rv.occurred_at < ?`),
		c.BookID, start.UTC(), end.UTC()).Scan(&income)

	if err != nil {
		return nil, unavailable()
	}
	// 用同一批有效月份计算月均和计数。窗口 all 覆盖全部历史。
	monthEnd := time.Date(end.Year(), end.Month(), 1, 0, 0, 0, 0, loc)
	floor := ""
	switch args.Window {
	case "", "3":
		floor = monthEnd.AddDate(0, -3, 0).Format("2006-01")
	case "6":
		floor = monthEnd.AddDate(0, -6, 0).Format("2006-01")
	case "12":
		floor = monthEnd.AddDate(0, -12, 0).Format("2006-01")
	case "all":
	default:
		return nil, invalid("不支持的月均窗口")
	}
	var sum, included int64
	err = s.DB.QueryRowContext(r.Context(), `WITH totals AS (
 SELECT to_char(rv.occurred_at AT TIME ZONE $2,'YYYY-MM') AS m,
 SUM(CASE WHEN e.kind='expense' THEN rv.amount_minor ELSE -rv.amount_minor END) AS net
 FROM entries e JOIN entry_revisions rv ON rv.entry_id=e.id AND rv.book_id=e.book_id AND rv.revision=e.current_version
 WHERE e.book_id=$1 AND e.status='posted' AND e.kind IN ('expense','refund','reimbursement') AND rv.occurred_at<$3 GROUP BY 1
 ), coverage AS (SELECT month AS m,coverage FROM month_stats WHERE book_id=$1 AND owner_scope='')
 SELECT COALESCE(sum(net),0),count(*) FROM totals FULL JOIN coverage USING(m)
 WHERE m>=$4 AND m<$5 AND coverage.coverage IS DISTINCT FROM 'missing'
 AND (net<>0 OR coverage.coverage IN ('confirmed_zero','complete'))`, c.BookID, c.Timezone, monthEnd.UTC(), floor, monthEnd.Format("2006-01")).Scan(&sum, &included)
	if err != nil {
		return nil, unavailable()
	}

	// 分组
	groupBy := args.GroupBy
	if groupBy != "" && groupBy != "category" && groupBy != "day" && groupBy != "month" {
		return nil, invalid("不支持该分组方式")
	}
	if groupBy == "" {
		groupBy = "category"
	}
	changes := []map[string]any{}
	var groupQuery string
	switch groupBy {
	case "day":
		groupQuery = `SELECT to_char(rv.occurred_at AT TIME ZONE ?, 'YYYY-MM-DD') AS k,
		                     COALESCE(SUM(CASE WHEN e.kind = 'expense' THEN rv.amount_minor
		                                       WHEN e.kind IN ('refund','reimbursement') THEN -rv.amount_minor
		                                       ELSE 0 END), 0)
		                FROM entries e
		                JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
		                                       AND rv.revision = e.current_version
		               WHERE e.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense','refund','reimbursement')
		                 AND rv.occurred_at >= ? AND rv.occurred_at < ?
		               GROUP BY k ORDER BY k LIMIT 500`
	case "month":
		groupQuery = `SELECT to_char(rv.occurred_at AT TIME ZONE ?, 'YYYY-MM') AS k,
		                     COALESCE(SUM(CASE WHEN e.kind = 'expense' THEN rv.amount_minor
		                                       WHEN e.kind IN ('refund','reimbursement') THEN -rv.amount_minor
		                                       ELSE 0 END), 0)
		                FROM entries e
		                JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
		                                       AND rv.revision = e.current_version
		               WHERE e.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense','refund','reimbursement')
		                 AND rv.occurred_at >= ? AND rv.occurred_at < ?
		               GROUP BY k ORDER BY k LIMIT 500`
	default:
		groupQuery = `SELECT COALESCE(rv.category_id, 'uncategorized') AS k,
		                     COALESCE(SUM(CASE WHEN e.kind = 'expense' THEN rv.amount_minor
		                                       WHEN e.kind IN ('refund','reimbursement') THEN -rv.amount_minor
		                                       ELSE 0 END), 0)
		                FROM entries e
		                JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
		                                       AND rv.revision = e.current_version
		               WHERE e.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense','refund','reimbursement')
		                 AND rv.occurred_at >= ? AND rv.occurred_at < ?
		               GROUP BY k ORDER BY k LIMIT 500`
	}
	var grows *sql.Rows
	if groupBy == "category" {
		grows, err = s.DB.QueryContext(r.Context(), s.DB.Rebind(groupQuery),
			c.BookID, start.UTC(), end.UTC())
	} else {
		grows, err = s.DB.QueryContext(r.Context(), s.DB.Rebind(groupQuery),
			c.Timezone, c.BookID, start.UTC(), end.UTC())
	}
	if err != nil {
		return nil, unavailable()
	}
	defer grows.Close()
	for grows.Next() {
		var key string
		var amount int64
		if grows.Scan(&key, &amount) != nil {
			return nil, unavailable()
		}
		changes = append(changes, result{"key": key, "amount_minor": amount})
	}
	if grows.Err() != nil {
		return nil, unavailable()
	}
	out := map[string]any{
		"net_expense_minor": net,
		"income_minor":      income,
		"included_count":    included,
		"changes":           changes,
	}
	if included > 0 {
		out["average_minor"] = domain.RoundHalfUpDiv(sum, included)
	}
	return out, nil
}

// toolBudgetStatus 只返回预算与预算内待付，隐藏私人账户余额。
func (s *Server) toolBudgetStatus(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID string `json:"book_id"`
		Month  string `json:"month"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	if _, _, err := store.ParseMonth(args.Month); err != nil {
		return nil, domain.ErrValidation("month 须为 YYYY-MM").
			WithField("month", "FORMAT", "月份格式错误")
	}
	var limitMinor int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT limit_minor FROM budgets WHERE book_id = ? AND period_month = ?`),
		c.BookID, args.Month).Scan(&limitMinor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, domain.NewError(domain.CodeTemporary, "读取预算失败")
	}

	loc := c.Loc()
	mYear, mMonth, _ := store.ParseMonth(args.Month)
	start := time.Date(mYear, mMonth, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 1, 0)
	net, appErr := s.monthNetExpense(r, c, start, end)
	if appErr != nil {
		return nil, appErr
	}
	var pending int64
	err = s.DB.QueryRowContext(r.Context(), "SELECT COALESCE(SUM(remaining_minor),0) FROM occurrences WHERE book_id=$1 AND due_date >= $2 AND due_date < $3 AND state IN ('pending','partial')", c.BookID, start, end).Scan(&pending)
	if err != nil {
		return nil, unavailable()
	}
	now := store.Now().In(loc)
	daysLeft := int64(start.AddDate(0, 1, -1).Day())
	if !now.Before(end) {
		daysLeft = 0
	} else if !now.Before(start) {
		daysLeft -= int64(now.Day() - 1)
	}
	remaining := limitMinor - net - pending
	var daily int64
	if daysLeft > 0 && remaining > 0 {
		daily = remaining / daysLeft
	}
	gap := int64(0)
	if remaining < 0 {
		gap = -remaining
	}
	return map[string]any{
		"limit_minor":     limitMinor,
		"remaining_minor": remaining,
		"pending_minor":   pending,
		"daily_minor":     daily,
		"gap_minor":       gap,
	}, nil
}

// toolGoalsList 只展示获授权目标进度和主动公开的承诺。
func (s *Server) toolGoalsList(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID string `json:"book_id"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT g.id,g.name,g.target_minor,CASE WHEN ? THEN
 (SELECT coalesce(sum(pledge_minor),0) FROM goal_members WHERE book_id=g.book_id AND goal_id=g.id AND published)
 ELSE (SELECT coalesce(sum(CASE WHEN type IN ('reserve','declare') THEN delta_minor ELSE -delta_minor END),0)
 FROM goal_events WHERE book_id=g.book_id AND goal_id=g.id) END
 FROM goals g WHERE book_id=? AND state IN ('active','reached','using')
 ORDER BY priority DESC, created_at DESC LIMIT 500`), c.IsPair(), c.BookID)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取目标失败")
	}
	defer rows.Close()
	goals := []map[string]any{}
	for rows.Next() {
		var id, name string
		var target, reserved int64
		if err := rows.Scan(&id, &name, &target, &reserved); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "读取目标失败")
		}
		gap := target - reserved
		if gap < 0 {
			gap = 0
		}
		goals = append(goals, map[string]any{
			"id": id, "name": name, "reserved_minor": reserved, "gap_minor": gap,
		})
	}
	return map[string]any{"goals": goals}, nil
}

// toolSavingsSimulate 只返回简化试算和缺项，不返回候选写入权限。
func (s *Server) toolSavingsSimulate(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID      string `json:"book_id"`
		GoalID      string `json:"goal_id"`
		TargetMinor *int64 `json:"target_minor,omitempty"`
		Deadline    string `json:"deadline,omitempty"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	var target int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT target_minor FROM goals WHERE book_id = ? AND id = ? AND state IN ('active','reached','using')`),
		c.BookID, args.GoalID).Scan(&target); err != nil {
		return nil, domain.ErrNotVisible("目标不存在")
	}
	if args.TargetMinor != nil {
		if domain.ValidatePositiveAmount(*args.TargetMinor) != nil {
			return nil, invalid("目标金额无效")
		}
		target = *args.TargetMinor
	}
	var reserved int64
	var loadErr error
	if c.IsPair() {
		loadErr = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(pledge_minor), 0) FROM goal_members
			  WHERE book_id = ? AND goal_id = ? AND published = true`),
			c.BookID, args.GoalID).Scan(&reserved)
	} else {
		loadErr = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(CASE WHEN type IN ('reserve','declare') THEN delta_minor
			                          ELSE -delta_minor END), 0)
			   FROM goal_events WHERE book_id = ? AND goal_id = ?`),
			c.BookID, args.GoalID).Scan(&reserved)
	}
	if loadErr != nil {
		return nil, unavailable()
	}
	gap := target - reserved
	if gap < 0 {
		gap = 0
	}

	loc := c.Loc()
	asOf := store.Now().In(loc)
	months := 12
	if args.Deadline != "" {
		d, err := store.ParseDate(args.Deadline)
		if err != nil {
			return nil, domain.ErrValidation("deadline 须为 YYYY-MM-DD").
				WithField("deadline", "FORMAT", "日期格式错误")
		}
		months = monthsBetween(asOf, d)
		if months < 1 {
			months = 1
		}
	}
	avg, ok, appErr := s.averageExpense(r, c, asOf, 3)
	if appErr != nil {
		return nil, appErr
	}
	income, appErr := s.stableIncome(r, c, asOf)
	if appErr != nil {
		return nil, appErr
	}
	missing := []string{}
	if !ok {
		missing = append(missing, "average_monthly_expense")
	}
	if income == 0 {
		missing = append(missing, "stable_income")
	}

	// 简化试算：只看稳定结余
	surplus := income - avg
	if surplus < 0 {
		surplus = 0
	}
	scenarios := []map[string]any{}
	for _, m := range []struct {
		mode   string
		factor float64
	}{{"easy", 1.5}, {"on_time", 1.0}, {"early", 0.75}} {
		n := int(float64(months) * m.factor)
		if n < 1 {
			n = 1
		}
		per := domain.CeilDiv(gap, int64(n))
		if per > surplus {
			per = surplus
		}
		shortfall := gap - per*int64(n)
		if shortfall < 0 {
			shortfall = 0
		}
		sc := map[string]any{
			"mode": m.mode, "suggested_minor": per, "shortfall_minor": shortfall,
		}
		if per > 0 {
			sc["reaches_on"] = store.FormatDate(asOf.AddDate(0, n, 0))
		}
		scenarios = append(scenarios, sc)
	}
	// 不返回候选写入权限：没有 candidate_id、没有写入
	return map[string]any{"scenarios": scenarios, "missing": missing}, nil
}

// toolEntryPrepare 只建 15 分钟草稿。
//
// 契约：个人收支需账户，情侣支出用 payer 与 split；缺关键字段先追问；
// 复用 request_id 不能改变内容。
func (s *Server) toolEntryPrepare(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID      string `json:"book_id"`
		RequestID   string `json:"request_id"`
		Kind        string `json:"kind"`
		AmountMinor int64  `json:"amount_minor"`
		Currency    string `json:"currency"`
		OccurredAt  string `json:"occurred_at"`
		AccountID   string `json:"account_id,omitempty"`
		CategoryID  string `json:"category_id,omitempty"`
		NewCategory *struct {
			Name     string `json:"name"`
			ParentID string `json:"parent_id,omitempty"`
		} `json:"new_category,omitempty"`
		Payer          string `json:"payer,omitempty"`
		Split          string `json:"split,omitempty"`
		SelfShareMinor *int64 `json:"self_share_minor,omitempty"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	if len(args.RequestID) < 8 || len(args.RequestID) > 96 {
		return nil, domain.ErrValidation("request_id 须为 8–96 位").
			WithField("request_id", "LENGTH", "长度超出范围")
	}
	if args.Kind != "expense" && args.Kind != "income" {
		return nil, domain.ErrValidation("kind 须为 expense 或 income").
			WithField("kind", "ENUM", "kind 取值不合法")
	}
	if domain.ValidatePositiveAmount(args.AmountMinor) != nil {
		return nil, domain.ErrValidation("amount_minor 必须为正").
			WithField("amount_minor", "POSITIVE", "金额必须为正")
	}
	if args.Currency != "CNY" {
		return nil, domain.ErrValidation("currency 须为 CNY").
			WithField("currency", "ENUM", "币种不受支持")
	}
	if _, err := store.ParseTime(args.OccurredAt); err != nil {
		return nil, domain.ErrValidation("occurred_at 须为 RFC 3339 时间戳").
			WithField("occurred_at", "FORMAT", "时间格式错误")
	}

	if args.CategoryID != "" && args.NewCategory != nil {
		return nil, invalid("请仅提供一种分类")
	}
	if args.NewCategory != nil && !validName(strings.TrimSpace(args.NewCategory.Name)) {
		return nil, invalid("新分类名称无效")
	}
	if args.CategoryID != "" {
		var ok bool
		if err := s.DB.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM category_catalog WHERE book_id=$1 AND id=$2 AND kind=$3 AND archived_at IS NULL)", c.BookID, args.CategoryID, args.Kind).Scan(&ok); err != nil || !ok {
			return nil, invalid("分类不存在或方向不符")
		}
	}
	if args.AccountID != "" {
		var ok bool
		if err := s.DB.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM accounts WHERE book_id=$1 AND id=$2 AND archived_at IS NULL)", c.BookID, args.AccountID).Scan(&ok); err != nil || !ok {
			return nil, invalid("账户不可用")
		}
	}
	// 复用 request_id 不能改变内容
	digest := payloadDigest("MCP", "entry_prepare", args.RequestID, []byte(jsonText(args)))
	var existingDigest string
	// 个人收支需账户，情侣支出用 payer 与 split
	missing := []string{}
	if c.IsPersonal() {
		if args.AccountID == "" {
			missing = append(missing, "account_id")
		}
		if args.Payer != "" || args.Split != "" {
			return nil, domain.ErrValidation("个人账本不接受 payer 与 split").
				WithField("payer", "NOT_ALLOWED", "个人本须用 account_id")
		}
	} else {
		if args.Kind != "expense" {
			return nil, domain.ErrValidation("共同账本只接受支出草稿").
				WithField("kind", "NOT_ALLOWED", "共同本只支持 expense")
		}
		if args.AccountID != "" {
			return nil, domain.ErrValidation("共同账本不接受私人账户").
				WithField("account_id", "NOT_ALLOWED", "须用 payer 与 split")
		}
		if args.Payer == "" || args.Split == "" {
			missing = append(missing, "payer", "split")
		}
	}
	if args.CategoryID == "" && args.NewCategory == nil {
		missing = append(missing, "category_id")
	}
	// 缺关键字段先追问，不建草稿
	if len(missing) > 0 {
		return map[string]any{
			"status":  "needs_input",
			"missing": missing,
		}, nil
	}

	// 计算分摊
	selfShare := int64(0)
	receivable := int64(0)
	splits := []map[string]any{}
	if c.IsPair() {
		if (args.Payer != "self" && args.Payer != "partner") || (args.Split != "equal" && args.Split != "custom") {
			return nil, invalid("付款人或分摊方式有误")
		}
		if args.Split == "equal" {
			// 两人均分，尾差优先付款人
			parts := domain.SplitEqual(args.AmountMinor, []int64{1, 1}, 0)
			if args.Payer == "partner" {
				parts = domain.SplitEqual(args.AmountMinor, []int64{1, 1}, 1)
			}
			selfShare = parts[0]
			receivable = parts[1]
		} else {
			if args.SelfShareMinor == nil {
				return map[string]any{
					"status":  "needs_input",
					"missing": []string{"self_share_minor"},
				}, nil
			}
			selfShare = *args.SelfShareMinor
			receivable = args.AmountMinor - selfShare
			if selfShare < 0 || receivable < 0 {
				return nil, domain.ErrValidation("self_share_minor 超出总额").
					WithField("self_share_minor", "OUT_OF_RANGE", "自担金额超过总额")
			}
		}
		var partner string
		if err := s.DB.QueryRowContext(r.Context(), "SELECT id FROM members WHERE book_id=$1 AND id<>$2 AND state='active'", c.BookID, c.MemberID).Scan(&partner); err != nil {
			return nil, invalid("尚未完成配对")
		}
		paid := args.AmountMinor
		if args.Payer == "partner" {
			paid = 0
			receivable = 0
		}
		splits = []map[string]any{
			{"member_id": c.MemberID, "paid_minor": paid, "share_minor": selfShare},
			{"member_id": partner, "paid_minor": args.AmountMinor - paid, "share_minor": args.AmountMinor - selfShare},
		}
	} else {
		selfShare = args.AmountMinor
	}

	data := map[string]any{
		"kind":         args.Kind,
		"amount_minor": args.AmountMinor,
		"currency":     "CNY",
		"occurred_at":  args.OccurredAt,
	}
	if args.AccountID != "" {
		data["account_id"] = args.AccountID
	}
	if args.CategoryID != "" {
		data["category_id"] = args.CategoryID
	}
	if args.NewCategory != nil {
		data["new_category"] = map[string]any{
			"name": args.NewCategory.Name, "parent_id": args.NewCategory.ParentID,
		}
	}
	if len(splits) > 0 {
		data["splits"] = splits
	}

	draftID := store.NewID("drf")
	expires := store.Now().Add(mcpDraftTTL)
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`INSERT INTO drafts (id, book_id, owner_id, client_id, origin, input, warnings,
		                     state, missing, request_key,payload_digest, expires_at, version, created_at)
		 VALUES (?, ?, ?, ?, 'mcp', ?, '[]', 'pending_review', '[]', ?, ?, ?, 1, ?) ON CONFLICT DO NOTHING`),
		draftID, c.BookID, conn.UserID, conn.ID, marshalJSONString(data),
		args.RequestID, digest, expires, store.Now()); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "创建草稿失败")
	}
	if err := s.DB.QueryRowContext(r.Context(), "SELECT id,payload_digest FROM drafts WHERE client_id=$1 AND book_id=$2 AND request_key=$3", conn.ID, c.BookID, args.RequestID).Scan(&draftID, &existingDigest); err != nil || existingDigest != digest {
		return nil, domain.NewError(domain.CodeKeyReused, "请求内容不一致")
	}
	out, appErr := s.draftPrepareResult(r, c, draftID, selfShare)
	if appErr != nil {
		return nil, appErr
	}
	out.(map[string]any)["receivable_minor"] = receivable
	return out, nil
}

// draftPrepareResult 装配 entry_prepare 的返回。
func (s *Server) draftPrepareResult(r *http.Request, c service.Context, draftID string,
	selfShare int64) (any, *domain.AppError) {

	var expires time.Time
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT expires_at FROM drafts WHERE book_id = ? AND id = ?`),
		c.BookID, draftID).Scan(&expires); err != nil {
		return nil, domain.ErrNotVisible("草稿不存在")
	}
	out := map[string]any{
		"draft_id":    draftID,
		"status":      "pending_review",
		"review_path": "/b/" + c.BookKind + "/assistant",
		"expires_at":  store.FormatTime(expires),
		"warnings":    []string{},
	}
	out["self_share_minor"] = selfShare
	return out, nil
}

// toolDraftStatus 只查由当前连接创建且权限仍有效的草稿。
func (s *Server) toolDraftStatus(r *http.Request, conn *mcpConnection,
	raw json.RawMessage) (any, *domain.AppError) {

	var args struct {
		BookID  string `json:"book_id"`
		DraftID string `json:"draft_id"`
	}
	if appErr := decodeArgs(raw, &args); appErr != nil {
		return nil, appErr
	}
	c, appErr := s.requireBookScope(r, conn, args.BookID)
	if appErr != nil {
		return nil, appErr
	}
	var state string
	var entryID sql.NullString
	var expires time.Time
	var clientID sql.NullString
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT state, posted_entry_id, expires_at, client_id FROM drafts
		  WHERE book_id = ? AND id = ?`), c.BookID, args.DraftID).
		Scan(&state, &entryID, &expires, &clientID)
	if err != nil {
		return nil, domain.ErrNotVisible("草稿不存在")
	}
	// 只查由当前连接创建的草稿
	if !clientID.Valid || clientID.String != conn.ID {
		return nil, domain.ErrNotVisible("草稿不存在")
	}
	if store.Now().After(expires) && state == "pending_review" {
		state = "expired"
	}
	// incomplete 不在返回枚举内，映射为 pending_review
	if state == "incomplete" {
		state = "pending_review"
	}
	out := map[string]any{"status": state}
	// 正式入账后才能提供流水编号
	if state == "posted" && entryID.Valid {
		out["entry_id"] = entryID.String
	}
	return out, nil
}
