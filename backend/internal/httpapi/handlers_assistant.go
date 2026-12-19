package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// ---- 对话 ----

// draftTTL 是草稿有效期。
const draftTTL = 24 * time.Hour

// chat 处理助手对话。
//
// 契约：对话依账本和本人隔离；只读问题附来源引用；多笔请求返回可逐笔核对的草稿，
// 不能直接入账。
func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Text           string `json:"text"`
		ConversationID string `json:"conversation_id,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if strings.TrimSpace(in.Text) == "" {
		writeError(w, r, domain.ErrValidation("text 不能为空").
			WithField("/text", "REQUIRED", "消息内容必填"))
		return
	}
	if len(in.Text) > 2000 {
		writeError(w, r, domain.ErrValidation("text 最长 2000 字符").
			WithField("/text", "TOO_LONG", "内容超出长度"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 会话：只能用自己的
	convID := in.ConversationID
	if convID == "" {
		convID = store.NewID("cnv")
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO conversations (id, owner_id, book_id, created_at)
			 VALUES (?, ?, ?, ?)`, convID, sess.UserID, c.BookID, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "创建会话失败"))
			return
		}
	} else {
		var owner string
		if err := tx.QueryRow(r.Context(),
			`SELECT owner_id FROM conversations WHERE id = ? AND book_id = ?`,
			convID, c.BookID).Scan(&owner); err != nil {
			writeError(w, r, domain.ErrNotVisible("会话不存在"))
			return
		}
		if owner != sess.UserID {
			writeError(w, r, domain.ErrNotVisible("会话不存在"))
			return
		}
	}

	// 用户消息
	userMsgID := store.NewID("msg")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO messages (id, conversation_id, book_id, role, content, draft_ids, created_at)
		 VALUES (?, ?, ?, 'user', ?, '[]', ?)`,
		userMsgID, convID, c.BookID, in.Text, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存消息失败"))
		return
	}

	// 解析意图：只读问题给引用，多笔请求给草稿
	reply, draftIDs, appErr := s.assistantReply(r, c, sess.UserID, in.Text)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	assistantMsgID := store.NewID("msg")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO messages (id, conversation_id, book_id, role, content, draft_ids, created_at)
		 VALUES (?, ?, ?, 'assistant', ?, ?, ?)`,
		assistantMsgID, convID, c.BookID, reply,
		marshalJSONString(draftIDs), store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存回复失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	out := map[string]any{
		"id": assistantMsgID, "conversation_id": convID,
		"role": "assistant", "text": reply,
		"created_at": store.FormatTime(store.Now()),
	}
	if len(draftIDs) > 0 {
		drafts := []map[string]any{}
		for _, id := range draftIDs {
			dv, appErr := s.loadDraftView(r, c, sess.UserID, id)
			if appErr == nil {
				drafts = append(drafts, dv)
			}
		}
		out["drafts"] = drafts
	}
	writeJSON(w, http.StatusOK, out)
}

// assistantReply 生成助手回复。绝不直接入账，只产出草稿。
func (s *Server) assistantReply(r *http.Request, c service.Context,
	userID, text string) (string, []string, *domain.AppError) {

	// 只读问题：给出带来源引用的统计回答
	if isReadOnlyQuestion(text) {
		reply, appErr := s.readOnlyAnswer(r, c, text)
		if appErr != nil {
			return "", nil, appErr
		}
		if answer, e := s.modelReply(r, c, userID, text, reply); e != nil {
			return "", nil, e
		} else if answer != "" {
			return answer, nil, nil
		}
		return reply, nil, nil
	}

	// 多笔请求：产出草稿，不入账
	items := parseAmountMentions(text)
	if len(items) == 0 {
		if answer, e := s.modelReply(r, c, userID, text, ""); e != nil {
			return "", nil, e
		} else if answer != "" {
			return answer, nil, nil
		}
		return "我没有识别出可起草的金额。请说明金额与收支方向，例如「午饭 35 元」。",
			nil, nil
	}
	draftIDs := []string{}
	for _, it := range items {
		draftID := store.NewID("drf")
		data := map[string]any{
			"kind":         it.kind,
			"amount_minor": it.amount,
			"currency":     "CNY",
			"occurred_at":  store.FormatTime(store.Now()),
			"note":         it.note,
		}
		missing := []string{}
		if it.kind == "" {
			missing = append(missing, "kind")
		}
		// 分类与账户需人工确认
		missing = append(missing, "category_id", "account_id")
		state := "incomplete"
		if len(missing) == 0 {
			state = "pending_review"
		}
		if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
			`INSERT INTO drafts (id, book_id, owner_id, origin, input, warnings, state,
			                     missing, expires_at, version, created_at)
			 VALUES (?, ?, ?, 'assistant', ?, '[]', ?, ?, ?, 1, ?)`),
			draftID, c.BookID, userID, marshalJSONString(data), state,
			marshalJSONString(missing), store.Now().Add(draftTTL), store.Now()); err != nil {
			return "", nil, domain.NewError(domain.CodeTemporary, "创建草稿失败")
		}
		draftIDs = append(draftIDs, draftID)
	}
	reply := "已为你起草 " + itoa(len(draftIDs)) +
		" 笔，请逐笔核对后确认。草稿不会自动入账。"
	return reply, draftIDs, nil
}

// amountMention 是一笔待起草的金额。
type amountMention struct {
	amount int64
	kind   string
	note   string
}

// parseAmountMentions 从文本中识别金额。只识别明确带「元」的金额。
func parseAmountMentions(text string) []amountMention {
	out := []amountMention{}
	runes := []rune(text)
	i := 0
	for i < len(runes) {
		if !isDigit(runes[i]) {
			i++
			continue
		}
		start := i
		for i < len(runes) && (isDigit(runes[i]) || runes[i] == '.') {
			i++
		}
		num := string(runes[start:i])
		// 必须紧跟「元」
		if i >= len(runes) || runes[i] != '元' {
			continue
		}
		i++
		minor, err := domain.ParseYuanToMinor(num)
		if err != nil || minor <= 0 {
			continue
		}
		kind := ""
		if strings.Contains(text, "收入") || strings.Contains(text, "工资") ||
			strings.Contains(text, "奖金") || strings.Contains(text, "报销到账") {
			kind = "income"
		} else if strings.Contains(text, "花了") || strings.Contains(text, "买") ||
			strings.Contains(text, "支出") || strings.Contains(text, "付") {
			kind = "expense"
		}
		out = append(out, amountMention{amount: minor, kind: kind, note: text})
	}
	return out
}

func isDigit(ch rune) bool { return ch >= '0' && ch <= '9' }

// isReadOnlyQuestion 判断是否为只读问题。
func isReadOnlyQuestion(text string) bool {
	keys := []string{"多少", "统计", "总共", "合计", "月均", "平均", "还有多少", "余额"}
	for _, k := range keys {
		if strings.Contains(text, k) {
			return true
		}
	}
	return false
}

// readOnlyAnswer 生成带来源引用的只读回答。
func (s *Server) readOnlyAnswer(r *http.Request, c service.Context,
	text string) (string, *domain.AppError) {

	loc := c.Loc()
	now := store.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 1, 0)
	net, appErr := s.monthNetExpense(r, c, start, end)
	if appErr != nil {
		return "", appErr
	}
	// 来源引用：本月已入账流水
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT e.id, rv.amount_minor, rv.occurred_at
		   FROM entries e
		   JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
		                          AND rv.revision = e.current_version
		  WHERE e.book_id = ? AND e.status = 'posted' AND e.kind = 'expense'
		    AND rv.occurred_at >= ? AND rv.occurred_at < ?
		  ORDER BY rv.occurred_at DESC LIMIT 5`),
		c.BookID, start.UTC(), end.UTC())
	cites := []string{}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id string
			var amount int64
			var at time.Time
			if err := rows.Scan(&id, &amount, &at); err == nil {
				cites = append(cites, id)
			}
		}
	}
	var sb strings.Builder
	sb.WriteString("本月净消费 ")
	sb.WriteString(domain.MinorToYuanString(net))
	sb.WriteString(" 元（")
	sb.WriteString(store.FormatDate(start))
	sb.WriteString(" 起）。")
	if len(cites) > 0 {
		sb.WriteString("来源流水：")
		sb.WriteString(strings.Join(cites, "、"))
		sb.WriteString("。")
	}
	return sb.String(), nil
}

// s_currentSession 占位已移除。

func (s *Server) listMessages(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	convID := r.URL.Query().Get("conversation_id")
	if convID == "" {
		writeError(w, r, domain.ErrValidation("conversation_id 必填").
			WithField("conversation_id", "REQUIRED", "须指定会话"))
		return
	}
	// 会话按本人隔离，不向伴侣公开
	var owner string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id FROM conversations WHERE id = ? AND book_id = ?`),
		convID, c.BookID).Scan(&owner); err != nil {
		writeError(w, r, domain.ErrNotVisible("会话不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("会话不存在"))
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, role, content, draft_ids, created_at FROM messages
		  WHERE conversation_id = ? AND book_id = ?
		  ORDER BY created_at ASC, id ASC LIMIT ?`),
		convID, c.BookID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取消息失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, role, content, draftIDs string
		var createdAt time.Time
		if err := rows.Scan(&id, &role, &content, &draftIDs, &createdAt); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取消息失败"))
			return
		}
		m := map[string]any{
			"id": id, "conversation_id": convID, "role": role,
			"text": content, "created_at": store.FormatTime(createdAt),
		}
		ids := []string{}
		_ = unmarshalJSONInto(draftIDs, &ids)
		if len(ids) > 0 {
			drafts := []map[string]any{}
			for _, did := range ids {
				if dv, appErr := s.loadDraftView(r, c, sess.UserID, did); appErr == nil {
					drafts = append(drafts, dv)
				}
			}
			m["drafts"] = drafts
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

// eraseConversation 取消未提交的站内草稿，不影响已确认的流水。
func (s *Server) eraseConversation(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	convID := PathParam(r, "conversation_id")
	var owner string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id FROM conversations WHERE id = ? AND book_id = ?`),
		convID, c.BookID).Scan(&owner); err != nil {
		writeError(w, r, domain.ErrNotVisible("会话不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("会话不存在"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 取消未提交的草稿
	if _, err := tx.Exec(r.Context(),
		`UPDATE drafts SET state = 'cancelled', version = version + 1
		  WHERE book_id = ? AND owner_id = ?
		    AND state IN ('incomplete', 'pending_review', 'awaiting_approval')
		    AND id IN (SELECT id FROM drafts WHERE book_id = ? AND owner_id = ?)`,
		c.BookID, sess.UserID, c.BookID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "取消草稿失败"))
		return
	}
	// 删除会话与消息（已确认流水不受影响）
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM messages WHERE conversation_id = ? AND book_id = ?`,
		convID, c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "清除消息失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM conversations WHERE id = ? AND book_id = ? AND owner_id = ?`,
		convID, c.BookID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "清除会话失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(convID, "erased", 0))
}

// ---- 草稿 ----

// loadDraftView 装配草稿。
func (s *Server) loadDraftView(r *http.Request, c service.Context,
	userID, draftID string) (map[string]any, *domain.AppError) {

	var id, origin, state, input, warnings, missing string
	var version int64
	var expires time.Time
	var entryID, approvalID sql.NullString
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, origin, state, input, warnings, missing, version, expires_at,
		        posted_entry_id, approval_id
		   FROM drafts WHERE book_id = ? AND id = ? AND owner_id = ?`), c.BookID, draftID, userID).
		Scan(&id, &origin, &state, &input, &warnings, &missing, &version, &expires,
			&entryID, &approvalID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("草稿不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取草稿失败")
	}
	// 过期自动标记
	if store.Now().After(expires) &&
		(state == "incomplete" || state == "pending_review" || state == "awaiting_approval") {
		state = "expired"
	}
	warn := []string{}
	_ = unmarshalJSONInto(warnings, &warn)
	miss := []string{}
	_ = unmarshalJSONInto(missing, &miss)

	out := map[string]any{
		"id": id, "status": state, "version": version,
		"origin": origin, "missing": miss, "warnings": warn,
		"expires_at": store.FormatTime(expires),
	}
	// 不论是否缺项都返回已解析的 data：editDraft 要求整份 data，
	// 若缺项时隐藏 data，前端（以及用户）拿不到助手已识别的金额/时间，就永远补不齐缺项。
	// 缺什么由 missing 明示，confirmDraft 仍会因 missing 非空而拒绝入账。
	var data map[string]any
	if err := unmarshalJSONInto(input, &data); err == nil && data != nil {
		out["data"] = data
	}
	if entryID.Valid {
		out["entry_id"] = entryID.String
	}
	if approvalID.Valid {
		out["approval_id"] = approvalID.String
	}
	return out, nil
}

func (s *Server) listDrafts(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	q := r.URL.Query()
	query := `SELECT id FROM drafts WHERE book_id = ? AND owner_id = ?`
	args := []any{c.BookID, sess.UserID}
	if v := q.Get("origin"); v != "" {
		query += ` AND origin = ?`
		args = append(args, v)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取草稿失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取草稿失败"))
			return
		}
		ids = append(ids, id)
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	items := []map[string]any{}
	for _, id := range ids {
		if dv, appErr := s.loadDraftView(r, c, sess.UserID, id); appErr == nil {
			items = append(items, dv)
		}
	}
	out := map[string]any{"items": items}
	if hasMore && len(ids) > 0 {
		digest := hashFilter(joinFilter([]string{q.Get("origin")}))
		out["next_cursor"] = encodeCursor(c.BookID, digest, ids[len(ids)-1])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getDraft(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 登录后复核所有权：链接本身不授权
	draftID := PathParam(r, "draft_id")
	var owner string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id FROM drafts WHERE book_id = ? AND id = ?`),
		c.BookID, draftID).Scan(&owner); err != nil {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	dv, appErr := s.loadDraftView(r, c, sess.UserID, draftID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, dv)
}

// editDraft 重新解析分类、金额和分摊，更新预览及警告。
func (s *Server) editDraft(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Data service.EntryInput `json:"data"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	draftID := PathParam(r, "draft_id")
	var owner, state string
	var version int64
	var expires time.Time
	if err := tx.QueryRow(r.Context(),
		`SELECT owner_id, state, version, expires_at FROM drafts
		  WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, draftID).Scan(&owner, &state, &version, &expires); err != nil {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("草稿已变化，请核对后重试", version))
		return
	}
	if state == "posted" || state == "cancelled" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"草稿已入账或已取消，不可编辑").
			WithField("", "STATE", "草稿状态不可编辑"))
		return
	}
	if store.Now().After(expires) {
		writeError(w, r, domain.NewError(domain.CodeDraftExpired, "草稿已过期"))
		return
	}

	// 重新解析缺项与警告
	missing := []string{}
	warnings := []string{}
	if in.Data.Kind == "" {
		missing = append(missing, "kind")
	}
	if in.Data.AmountMinor <= 0 {
		missing = append(missing, "amount_minor")
	}
	if in.Data.OccurredAt == "" {
		missing = append(missing, "occurred_at")
	}
	switch in.Data.Kind {
	case "expense", "income":
		if in.Data.CategoryID == "" && in.Data.NewCategory == nil {
			missing = append(missing, "category_id")
		}
		if in.Data.AccountID == "" {
			missing = append(missing, "account_id")
		}
	case "transfer":
		if in.Data.FromAccountID == "" || in.Data.ToAccountID == "" {
			missing = append(missing, "from_account_id", "to_account_id")
		}
	}
	// 共同本必须给完整分摊
	if c.IsPair() && len(in.Data.Splits) == 0 &&
		(in.Data.Kind == "expense" || in.Data.Kind == "income") {
		missing = append(missing, "splits")
	}
	// 分摊合计校验
	if len(in.Data.Splits) > 0 {
		var paid, share int64
		for _, sp := range in.Data.Splits {
			paid += sp.PaidMinor
			share += sp.ShareMinor
		}
		if paid != in.Data.AmountMinor || share != in.Data.AmountMinor {
			warnings = append(warnings, "SPLIT_MISMATCH")
		}
	}
	if in.Data.AmountMinor > 0 && in.Data.AmountMinor > domain.MaxSafeMinor {
		warnings = append(warnings, "AMOUNT_OUT_OF_RANGE")
	}

	newState := "pending_review"
	if len(missing) > 0 {
		newState = "incomplete"
	}
	dataJSON, _ := json.Marshal(in.Data)
	if _, err := tx.Exec(r.Context(),
		`UPDATE drafts SET input = ?, state = ?, missing = ?, warnings = ?,
		        version = version + 1
		  WHERE book_id = ? AND id = ?`,
		string(dataJSON), newState, marshalJSONString(missing),
		marshalJSONString(warnings), c.BookID, draftID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新草稿失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	dv, appErr := s.loadDraftView(r, c, sess.UserID, draftID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, dv)
}

// cancelDraft 取消草稿，不改变余额。
func (s *Server) cancelDraft(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	draftID := PathParam(r, "draft_id")
	var owner, state string
	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT owner_id, state, version FROM drafts
		  WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, draftID).Scan(&owner, &state, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("草稿已变化，请核对后重试", version))
		return
	}
	if state == "posted" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"草稿已入账，取消请改用流水作废").
			WithField("", "STATE", "草稿已入账"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE drafts SET state = 'cancelled', version = version + 1
		  WHERE book_id = ? AND id = ?`, c.BookID, draftID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "取消草稿失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(draftID, "cancelled", version+1))
}

// confirmDraft 核对草稿、授权、时效、重复与成员规则后正式入账。
func (s *Server) confirmDraft(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	draftID := PathParam(r, "draft_id")
	var owner, state, input, origin, missing string
	var version int64
	var expires time.Time
	var clientID sql.NullString
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id, state, input, origin, missing, version, expires_at, client_id
		   FROM drafts WHERE book_id = ? AND id = ?`), c.BookID, draftID).
		Scan(&owner, &state, &input, &origin, &missing, &version, &expires, &clientID); err != nil {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("草稿不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("草稿已变化，请核对后重试", version))
		return
	}
	if state == "posted" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"草稿已入账").WithField("", "STATE", "草稿不可重复确认"))
		return
	}
	if state == "cancelled" || state == "expired" {
		writeError(w, r, domain.NewError(domain.CodeDraftExpired, "草稿已取消或过期"))
		return
	}
	if store.Now().After(expires) {
		writeError(w, r, domain.NewError(domain.CodeDraftExpired, "草稿已过期"))
		return
	}

	// 授权：来自 MCP 的草稿须连接仍有效且含 drafts:write
	if origin == "mcp" && clientID.Valid {
		var connState string
		var scopes string
		err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT c.state, g.scopes FROM connections c
			   JOIN grants g ON g.connection_id = c.id AND g.book_id = ?
			  WHERE c.id = ? AND c.user_id = ? AND g.state='active' AND (c.expires_at IS NULL OR c.expires_at>now()) AND (g.expires_at IS NULL OR g.expires_at>now())`), c.BookID, clientID.String, sess.UserID).
			Scan(&connState, &scopes)
		if err != nil {
			writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "授权连接不存在"))
			return
		}
		if connState != "active" {
			writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "授权连接已停用"))
			return
		}
		granted := []string{}
		_ = unmarshalJSONInto(scopes, &granted)
		if !containsString(granted, "drafts:write") {
			writeError(w, r, domain.NewError(domain.CodeScopeDenied, "授权不含 drafts:write"))
			return
		}
	}

	// 缺项不可提交
	miss := []string{}
	_ = unmarshalJSONInto(missing, &miss)
	if len(miss) > 0 {
		writeError(w, r, domain.ErrValidation("草稿仍有缺项").
			WithField("", "MISSING", "请先补齐缺项"))
		return
	}

	var entryIn service.EntryInput
	if err := unmarshalJSONInto(input, &entryIn); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "草稿内容无法解析"))
		return
	}

	entryIn.FromMCP = origin == "mcp"
	// 重复疑似：同金额同时间同商户
	if dup := s.suspectDuplicate(r, c, entryIn); dup != "" {
		writeError(w, r, domain.NewError(domain.CodeDuplicateSuspected,
			"疑似重复流水，请核对").
			WithField("", "DUPLICATE_SUSPECTED", "存在相似流水"))
		return
	}

	scope := store.IdempotencyScope{
		ActorID:    sess.UserID,
		BookID:     c.BookID,
		RequestKey: "confirm-draft-" + draftID,
	}
	digest := payloadDigest(r.Method, r.URL.Path, queryString(r)+"#draft"+draftID, []byte(input))
	receipt, appErr := s.Ledger.PostEntry(r.Context(), c, entryIn, scope,
		r.Method, r.URL.Path, queryString(r)+"#draft"+draftID, digest)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE drafts SET state = 'posted', posted_entry_id = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`), receipt.ID, c.BookID, draftID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新草稿状态失败"))
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

// suspectDuplicate 查找疑似重复流水。
func (s *Server) suspectDuplicate(r *http.Request, c service.Context,
	in service.EntryInput) string {

	if in.AmountMinor <= 0 || in.OccurredAt == "" {
		return ""
	}
	at, err := store.ParseTime(in.OccurredAt)
	if err != nil {
		return ""
	}
	var id string
	err = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT e.id FROM entries e
		   JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
		                         AND rv.revision = e.current_version
		  WHERE e.book_id = ? AND e.status = 'posted' AND e.kind = ?
		    AND rv.amount_minor = ? AND rv.occurred_at = ?
		    AND COALESCE(rv.merchant, '') = ?
		  LIMIT 1`),
		c.BookID, in.Kind, in.AmountMinor, at.UTC(), in.Merchant).Scan(&id)
	if err != nil {
		return ""
	}
	return id
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// ---- 连接与授权 ----

// loadConnectionView 装配连接与授权范围。
func (s *Server) loadConnectionView(r *http.Request, userID, connID string) (map[string]any, *domain.AppError) {
	var id, clientName, state string
	var version int64
	var expires sql.NullTime
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, client_name, state, version, expires_at FROM connections
		  WHERE id = ? AND user_id = ?`), connID, userID).
		Scan(&id, &clientName, &state, &version, &expires)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("连接不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取连接失败")
	}
	// 过期自动标记
	if expires.Valid && store.Now().After(expires.Time) && state == "active" {
		state = "expired"
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT book_id, scopes FROM grants WHERE connection_id = ? AND state = 'active'`),
		connID)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取授权失败")
	}
	defer rows.Close()
	bookIDs := []string{}
	scopeSet := map[string]bool{}
	for rows.Next() {
		var bookID, scopes string
		if err := rows.Scan(&bookID, &scopes); err != nil {
			continue
		}
		bookIDs = append(bookIDs, bookID)
		list := []string{}
		_ = unmarshalJSONInto(scopes, &list)
		for _, sc := range list {
			scopeSet[sc] = true
		}
	}
	scopes := make([]string, 0, len(scopeSet))
	for sc := range scopeSet {
		scopes = append(scopes, sc)
	}
	sort.Strings(scopes)
	out := map[string]any{
		"id": id, "client_name": clientName, "scopes": scopes,
		"book_ids": bookIDs, "state": state, "version": version,
	}
	if expires.Valid {
		out["expires_at"] = store.FormatTime(expires.Time)
	}
	return out, nil
}

func (s *Server) listConnections(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id FROM connections WHERE user_id = ?
		  ORDER BY created_at DESC, id DESC LIMIT ?`), sess.UserID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取连接失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取连接失败"))
			return
		}
		ids = append(ids, id)
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	items := []map[string]any{}
	for _, id := range ids {
		if cv, appErr := s.loadConnectionView(r, sess.UserID, id); appErr == nil {
			items = append(items, cv)
		}
	}
	out := map[string]any{"items": items}
	if hasMore && len(ids) > 0 {
		out["next_cursor"] = encodeCursor("", hashFilter("connections"), ids[len(ids)-1])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getConnection(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	cv, appErr := s.loadConnectionView(r, sess.UserID, PathParam(r, "connection_id"))
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, cv)
}

// allowedScopes 是契约列出的授权范围。
var allowedScopes = map[string]bool{
	"books:read": true, "drafts:write": true, "entries:read": true,
	"reports:read": true, "goals:read": true, "plans:simulate": true,
}

// setGrants 指定一个账本和权限替换该本授权。
//
// 契约：不能超过已同意的 OAuth 范围；共同本待双方同意。
func (s *Server) setGrants(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		BookID    string   `json:"book_id"`
		Scopes    []string `json:"scopes"`
		ExpiresAt string   `json:"expires_at"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.BookID == "" {
		writeError(w, r, domain.ErrValidation("book_id 必填").
			WithField("/book_id", "REQUIRED", "须指定账本"))
		return
	}
	for _, sc := range in.Scopes {
		if !allowedScopes[sc] {
			writeError(w, r, domain.ErrValidation("scope 取值不合法").
				WithField("/scopes", "ENUM", "scope 不在契约范围内"))
			return
		}
	}
	var expiresAt any
	if in.ExpiresAt != "" {
		t, err := store.ParseTime(in.ExpiresAt)
		if err != nil {
			writeError(w, r, domain.ErrValidation("expires_at 须为 RFC 3339 时间戳").
				WithField("/expires_at", "FORMAT", "时间格式错误"))
			return
		}
		expiresAt = t.UTC()
	}

	connID := PathParam(r, "connection_id")
	var version int64
	var connState, oauthScopes string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version, state, oauth_scopes FROM connections WHERE id = ? AND user_id = ? AND allowed_tools IS NULL`),
		connID, sess.UserID).Scan(&version, &connState, &oauthScopes); err != nil {
		writeError(w, r, domain.ErrNotVisible("连接不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("连接已变化，请核对后重试", version))
		return
	}
	if connState != "active" {
		writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "连接已停用或过期"))
		return
	}
	// 不能超过已同意的 OAuth 范围
	consented := []string{}
	_ = unmarshalJSONInto(oauthScopes, &consented)
	for _, sc := range in.Scopes {
		if !containsString(consented, sc) {
			writeError(w, r, domain.ErrScopeDenied("超出已同意的授权范围").
				WithField("/scopes", "EXCEEDS_CONSENT", "请求范围超出 OAuth 同意范围"))
			return
		}
	}

	// 校验账本权限
	c, appErr := s.Ledger.LoadMember(r.Context(), sess.UserID, in.BookID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), in.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 共同本待双方同意
	if c.IsPair() {
		grantID := store.NewID("grt")
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO grants (id, connection_id, book_id, scopes, state, expires_at,
			                     version, created_at)
			 VALUES (?, ?, ?, ?, 'pending', ?, 1, ?)
			 ON CONFLICT (connection_id, book_id)
			 DO UPDATE SET scopes = EXCLUDED.scopes, state = 'pending',
			               expires_at = EXCLUDED.expires_at, version = grants.version + 1`,
			grantID, connID, in.BookID, marshalJSONString(in.Scopes), expiresAt, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "保存授权失败"))
			return
		}
		aprID := store.NewID("apr")
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO approvals (id, book_id, kind, subject_id, subject_version,
			                        initiator_id, status, summary, version, created_at)
			 VALUES (?, ?, 'grant', ?, 1, ?, 'pending', ?, 1, ?)`,
			aprID, in.BookID, grantID, sess.UserID,
			"共享授权需要对方同意。", store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "创建审批失败"))
			return
		}
		if err := tx.Commit(); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"id": aprID, "kind": "grant", "subject_id": grantID,
			"subject_version": 1, "initiator_id": sess.UserID,
			"status": "pending", "summary": "共享授权需要对方同意。", "version": 1,
		})
		return
	}

	if _, err := tx.Exec(r.Context(),
		`INSERT INTO grants (id, connection_id, book_id, scopes, state, expires_at,
		                     version, created_at)
		 VALUES (?, ?, ?, ?, 'active', ?, 1, ?)
		 ON CONFLICT (connection_id, book_id)
		 DO UPDATE SET scopes = EXCLUDED.scopes, state = 'active',
		               expires_at = EXCLUDED.expires_at, revoked_at = NULL,
		               version = grants.version + 1`,
		store.NewID("grt"), connID, in.BookID, marshalJSONString(in.Scopes),
		expiresAt, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存授权失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE connections SET version = version + 1 WHERE id = ? AND user_id = ?`,
		connID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新连接版本失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "grant.set", connID, "ok",
		map[string]any{"book_id": in.BookID, "scopes": in.Scopes}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	cv, appErr := s.loadConnectionView(r, sess.UserID, connID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, cv)
}

// revokeConnection 停用授权、关联草稿和后续访问，不删除已入账记录。
func (s *Server) revokeConnection(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	connID := PathParam(r, "connection_id")
	var version int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM connections WHERE id = ? AND user_id = ?`),
		connID, sess.UserID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("连接不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("连接已变化，请核对后重试", version))
		return
	}
	tx, txErr := s.DB.BeginLedgerTx(r.Context(), "", sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(r.Context(),
		`UPDATE connections SET state = 'revoked', revoked_at = ?, version = version + 1
		  WHERE id = ? AND user_id = ?`, store.Now(), connID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "停用连接失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE grants SET state = 'revoked', revoked_at = ?, version = version + 1
		  WHERE connection_id = ?`, store.Now(), connID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "停用授权失败"))
		return
	}
	// 关联草稿作废，不删除已入账记录
	if _, err := tx.Exec(r.Context(),
		`UPDATE drafts SET state = 'cancelled', version = version + 1
		  WHERE client_id = ? AND owner_id = ?
		    AND state IN ('incomplete', 'pending_review', 'awaiting_approval')`,
		connID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "作废关联草稿失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(connID, "revoked", version+1))
}

// listSharedGrants 双方只见客户端名称、权限与状态。
func (s *Server) listSharedGrants(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if !c.IsPair() {
		writeError(w, r, domain.ErrScopeDenied("共享授权仅共同账本可见"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT g.id, cn.client_name, g.scopes, g.state, g.version
		   FROM grants g
		   JOIN connections cn ON cn.id = g.connection_id
		  WHERE g.book_id = ?
		  ORDER BY g.created_at DESC, g.id DESC LIMIT ?`), c.BookID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取共享授权失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, clientName, scopes, state string
		var version int64
		if err := rows.Scan(&id, &clientName, &scopes, &state, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取共享授权失败"))
			return
		}
		list := []string{}
		_ = unmarshalJSONInto(scopes, &list)
		// 不展示私人连接资料：只有客户端名、权限、状态
		items = append(items, map[string]any{
			"id": id, "client_name": clientName, "scopes": list,
			"state": state, "version": version,
		})
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

// revokeSharedGrant 任一共同成员均可立即撤回。
func (s *Server) revokeSharedGrant(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if !c.IsPair() {
		writeError(w, r, domain.ErrScopeDenied("共享授权仅共同账本可见"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	grantID := PathParam(r, "grant_id")
	var version int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM grants WHERE id = ? AND book_id = ?`), grantID, c.BookID).
		Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("共享授权不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("授权已变化，请核对后重试", version))
		return
	}
	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(r.Context(),
		`UPDATE grants SET state = 'revoked', revoked_at = ?, version = version + 1
		  WHERE id = ? AND book_id = ?`, store.Now(), grantID, c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "撤回授权失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "grant.revoke", grantID, "ok",
		map[string]any{"by": sess.UserID}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(grantID, "revoked", version+1))
}

// ---- 审计 ----

// listAudit 按可见范围裁剪，不返回原始令牌、指令或他人私账。
func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	q := r.URL.Query()
	query := `SELECT id, actor_id, action, subject, result, created_at FROM audit_logs
	           WHERE book_id = ?`
	args := []any{c.BookID}
	if v := q.Get("action"); v != "" {
		query += ` AND action = ?`
		args = append(args, v)
	}
	if v := q.Get("from"); v != "" {
		t, err := store.ParseDate(v)
		if err != nil {
			writeError(w, r, domain.ErrValidation("from 须为 YYYY-MM-DD").
				WithField("from", "FORMAT", "日期格式错误"))
			return
		}
		query += ` AND created_at >= ?`
		args = append(args, t.UTC())
	}
	if v := q.Get("to"); v != "" {
		t, err := store.ParseDate(v)
		if err != nil {
			writeError(w, r, domain.ErrValidation("to 须为 YYYY-MM-DD").
				WithField("to", "FORMAT", "日期格式错误"))
			return
		}
		query += ` AND created_at < ?`
		args = append(args, t.UTC())
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取审计失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, action, subject, result string
		var actorID sql.NullString
		var at time.Time
		if err := rows.Scan(&id, &actorID, &action, &subject, &result, &at); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取审计失败"))
			return
		}
		// 可见范围裁剪：他人记录只给脱敏标签
		label := "其他成员"
		if actorID.Valid && actorID.String == sess.UserID {
			label = "本人"
		}
		m := map[string]any{
			"id": id, "actor_label": label, "action": action,
			"occurred_at": store.FormatTime(at), "result": result,
		}
		if subject != "" {
			m["subject_id"] = subject
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}
