package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// BookView 是契约的 Book 结构。
type BookView struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Kind     string           `json:"kind"`
	Timezone string           `json:"timezone"`
	Currency string           `json:"currency"`
	State    string           `json:"state"`
	Members  []service.Person `json:"members"`
	BookSeq  int64            `json:"book_seq"`
	Version  int64            `json:"version"`
}

func (s *Server) loadBookView(r *http.Request, bookID string) (*BookView, *domain.AppError) {
	var b BookView
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, name, kind, timezone, currency, state, change_seq, version
		   FROM books WHERE id = ?`), bookID).
		Scan(&b.ID, &b.Name, &b.Kind, &b.Timezone, &b.Currency, &b.State, &b.BookSeq, &b.Version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("账本不存在或无权访问")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取账本失败")
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT u.id, u.display_name FROM members m
		   JOIN users u ON u.id = m.user_id
		  WHERE m.book_id = ? AND m.state = 'active'
		  ORDER BY m.joined_at`), bookID)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取成员失败")
	}
	defer rows.Close()
	b.Members = []service.Person{}
	for rows.Next() {
		var p service.Person
		if err := rows.Scan(&p.ID, &p.DisplayName); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "读取成员失败")
		}
		b.Members = append(b.Members, p)
	}
	return &b, nil
}

func (s *Server) listBooks(w http.ResponseWriter, r *http.Request) {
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
		`SELECT b.id FROM books b
		   JOIN members m ON m.book_id = b.id AND m.user_id = ?
		  WHERE m.state = 'active' AND b.state IN ('active', 'inviting')
		  ORDER BY b.created_at, b.id
		  LIMIT ?`), sess.UserID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账本列表失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账本列表失败"))
			return
		}
		ids = append(ids, id)
	}
	var nextCursor string
	if len(ids) > limit {
		ids = ids[:limit]
		nextCursor = encodeCursor("books", "list", ids[len(ids)-1])
	}
	items := make([]*BookView, 0, len(ids))
	for _, id := range ids {
		bv, appErr := s.loadBookView(r, id)
		if appErr != nil {
			continue
		}
		items = append(items, bv)
	}
	out := map[string]any{"items": items}
	if nextCursor != "" {
		out["next_cursor"] = nextCursor
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createBook(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		Currency string `json:"currency"`
		Timezone string `json:"timezone"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Name == "" || len(in.Name) > 48 {
		writeError(w, r, domain.ErrValidation("账本名称必填且不超过 48 字").
			WithField("/name", "REQUIRED", "名称必填"))
		return
	}
	if in.Kind != "personal" && in.Kind != "pair" {
		writeError(w, r, domain.ErrValidation("账本类型须为 personal 或 pair").
			WithField("/kind", "ENUM", "kind 取值不合法"))
		return
	}
	if in.Currency == "" {
		in.Currency = "CNY"
	}
	if in.Currency != "CNY" {
		writeError(w, r, domain.ErrValidation("首版仅支持 CNY").
			WithField("/currency", "ENUM", "currency 须为 CNY"))
		return
	}
	if in.Timezone == "" {
		in.Timezone = "Asia/Shanghai"
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), "", sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 个人本立即生效，情侣本进入待邀请
	state := "active"
	if in.Kind == "pair" {
		state = "inviting"
	}
	bookID := store.NewID("book")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO books (id, kind, name, currency, timezone, state, change_seq,
		                    version, owner_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 0, 1, ?, ?, ?)`,
		bookID, in.Kind, in.Name, in.Currency, in.Timezone, state,
		sess.UserID, store.Now(), store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建账本失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO members (id, book_id, user_id, role, state, joined_at)
		 VALUES (?, ?, ?, 'owner', 'active', ?)`,
		store.NewID("mem"), bookID, sess.UserID, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建成员失败"))
		return
	}
	if in.Kind == "personal" {
		if appErr := service.CreateDefaultAccounts(r.Context(), tx, bookID, sess.UserID); appErr != nil {
			writeError(w, r, appErr)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	bv, appErr := s.loadBookView(r, bookID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusCreated, bv)
}

func (s *Server) getBook(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if _, appErr := s.requireBook(r, sess); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	bv, appErr := s.loadBookView(r, PathParam(r, "book_id"))
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, bv)
}

func (s *Server) renameBook(w http.ResponseWriter, r *http.Request) {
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
		Name string `json:"name"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Name == "" || len(in.Name) > 48 {
		writeError(w, r, domain.ErrValidation("账本名称必填且不超过 48 字").
			WithField("/name", "REQUIRED", "名称必填"))
		return
	}

	var current int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM books WHERE id = ? FOR UPDATE`), c.BookID).Scan(&current)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账本失败"))
		return
	}
	if current != expected {
		writeError(w, r, domain.ErrVersionConflict("账本已被更新，请核对后重试", current))
		return
	}

	// 情侣本需对方确认：这里返回 202 Approval
	if c.IsPair() {
		writeError(w, r, domain.NewError(domain.CodeValidationFailed,
			"情侣本改名需要对方确认，当前版本尚未实现审批流程"))
		return
	}

	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE books SET name = ?, follows_owner_name=false, version = version + 1, updated_at = ? WHERE id = ?`),
		in.Name, store.Now(), c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "改名失败"))
		return
	}
	bv, appErr := s.loadBookView(r, c.BookID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, bv)
}

// ---- 邀请与配对 ----

func (s *Server) invitePartner(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrValidation("仅情侣本可以邀请伴侣").
			WithField("/book_id", "NOT_PAIR", "当前账本不是情侣本"))
		return
	}
	if c.Role != service.RoleOwner {
		writeError(w, r, domain.ErrScopeDenied("仅发起人可以邀请"))
		return
	}

	// 仅未配对的发起人可操作
	var activeMembers int
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COUNT(*) FROM members WHERE book_id = ? AND state = 'active'`),
		c.BookID).Scan(&activeMembers); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取成员失败"))
		return
	}
	if activeMembers >= 2 {
		writeError(w, r, domain.NewError(domain.CodeBookFull, "账本已配对，不能再邀请"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 换新作废原链接
	if _, err := tx.Exec(r.Context(),
		`UPDATE invites SET revoked_at = ? WHERE book_id = ? AND consumed_at IS NULL AND revoked_at IS NULL`,
		store.Now(), c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "作废旧邀请失败"))
		return
	}

	// 服务端只保留邀请码摘要
	code := randomCode(32)
	inviteID := store.NewID("inv")
	expiresAt := store.Now().Add(24 * time.Hour)
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO invites (id, book_id, inviter_id, digest, created_at, expires_at, version)
		 VALUES (?, ?, ?, ?, ?, ?, 1)`,
		inviteID, c.BookID, sess.UserID, hashInviteCode(code), store.Now(), expiresAt); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建邀请失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         inviteID,
		"book_id":    c.BookID,
		"code":       code, // 明文仅此一次返回
		"expires_at": store.FormatTime(expiresAt),
		"version":    1,
	})
}

func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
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
	if c.Role != service.RoleOwner {
		writeError(w, r, domain.ErrScopeDenied("仅邀请人可以撤销邀请"))
		return
	}
	inviteID := PathParam(r, "invite_id")
	var version int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM invites WHERE id = ? AND book_id = ? FOR UPDATE`),
		inviteID, c.BookID).Scan(&version)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("邀请不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("邀请已被更新，请核对后重试", version))
		return
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE invites SET revoked_at = ?, version = version + 1 WHERE id = ? AND book_id = ?`),
		store.Now(), inviteID, c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "撤销邀请失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(inviteID, "revoked", version+1))
}

func (s *Server) previewInvite(w http.ResponseWriter, r *http.Request) {
	if _, appErr := s.requireMutation(r); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Code == "" {
		writeError(w, r, domain.ErrValidation("邀请码必填").
			WithField("/code", "REQUIRED", "邀请码必填"))
		return
	}
	// 只返回公开邀请信息，不加入、不消费邀请码
	var bookID, bookName, inviterName string
	var expiresAt time.Time
	var consumedAt, revokedAt sql.NullTime
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT i.book_id, b.name, u.display_name, i.expires_at, i.consumed_at, i.revoked_at
		   FROM invites i
		   JOIN books b ON b.id = i.book_id
		   JOIN users u ON u.id = i.inviter_id
		  WHERE i.digest = ?`), hashInviteCode(in.Code)).
		Scan(&bookID, &bookName, &inviterName, &expiresAt, &consumedAt, &revokedAt)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("邀请不存在或已失效"))
		return
	}
	if consumedAt.Valid || revokedAt.Valid || store.Now().After(expiresAt) {
		writeError(w, r, domain.NewError(domain.CodeInviteExpired, "邀请已失效"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"book_id":       bookID,
		"book_name":     bookName,
		"inviter_name":  inviterName,
		"expires_at":    store.FormatTime(expiresAt),
		"shared_fields": []string{"occurred_at", "category", "amount_minor", "payer", "share", "public_note"},
	})
}

func (s *Server) acceptInvite(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireMutation(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), "", sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var inviteID, bookID, inviterID string
	var expiresAt time.Time
	var consumedAt, revokedAt sql.NullTime
	err := tx.QueryRow(r.Context(),
		`SELECT id, book_id, inviter_id, expires_at, consumed_at, revoked_at
		   FROM invites WHERE digest = ? FOR UPDATE`,
		hashInviteCode(in.Code)).Scan(&inviteID, &bookID, &inviterID, &expiresAt, &consumedAt, &revokedAt)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("邀请不存在"))
		return
	}
	if consumedAt.Valid || revokedAt.Valid || store.Now().After(expiresAt) {
		writeError(w, r, domain.NewError(domain.CodeInviteExpired, "邀请已过期或已失效"))
		return
	}
	// 拒绝本人加入
	if inviterID == sess.UserID {
		writeError(w, r, domain.ErrValidation("不能接受自己发出的邀请").
			WithField("/code", "SELF_INVITE", "邀请人与接受人不能相同"))
		return
	}

	// 拒绝第三名成员
	var activeMembers int
	if err := tx.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM members WHERE book_id = ? AND state = 'active'`,
		bookID).Scan(&activeMembers); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取成员失败"))
		return
	}
	if activeMembers >= 2 {
		writeError(w, r, domain.NewError(domain.CodeBookFull, "账本已满员"))
		return
	}

	// 锁定席位并请求发起人确认。尚不开放共同流水。
	memberID := store.NewID("mem")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO members (id, book_id, user_id, role, state, joined_at)
		 VALUES (?, ?, ?, 'partner', 'pending', ?)`,
		memberID, bookID, sess.UserID, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "锁定席位失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE invites SET consumed_at = ?, version = version + 1 WHERE id = ?`,
		store.Now(), inviteID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "消费邀请失败"))
		return
	}

	approvalID := store.NewID("apr")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO approvals (id, book_id, kind, subject_id, subject_version,
		                       initiator_id, reviewer_id, status, summary, payload,
		                       expires_at, version, created_at)
		 VALUES (?, ?, 'pairing', ?, 1, ?, ?, 'pending', ?, ?, ?, 1, ?)`,
		approvalID, bookID, memberID, sess.UserID, inviterID,
		"对方申请加入共同账本，请核对昵称后确认。",
		`{"member_id":"`+memberID+`"}`,
		store.Now().Add(7*24*time.Hour), store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建审批失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"id":              approvalID,
		"kind":            "pairing",
		"subject_id":      memberID,
		"subject_version": 1,
		"initiator_id":    sess.UserID,
		"reviewer_id":     inviterID,
		"status":          "pending",
		"summary":         "对方申请加入共同账本，请核对昵称后确认。",
		"expires_at":      store.FormatTime(store.Now().Add(7 * 24 * time.Hour)),
		"version":         1,
	})
}

// ---- 审批 ----

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) {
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
	status := r.URL.Query().Get("status")
	query := `SELECT id, kind, subject_id, subject_version, initiator_id, reviewer_id,
	                 status, summary, expires_at, version
	            FROM approvals WHERE book_id = ?`
	args := []any{c.BookID}
	if status != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取审批失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, kind, subjectID, initiatorID, reviewerID, st, summary string
		var subjectVersion, version int64
		var expiresAt time.Time
		if err := rows.Scan(&id, &kind, &subjectID, &subjectVersion, &initiatorID,
			&reviewerID, &st, &summary, &expiresAt, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取审批失败"))
			return
		}
		items = append(items, map[string]any{
			"id": id, "kind": kind, "subject_id": subjectID,
			"subject_version": subjectVersion, "initiator_id": initiatorID,
			"reviewer_id": reviewerID, "status": st, "summary": summary,
			"expires_at": store.FormatTime(expiresAt), "version": version,
		})
	}
	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		nextCursor = encodeCursor(c.BookID, "approvals", items[len(items)-1]["id"].(string))
	}
	out := map[string]any{"items": items}
	if nextCursor != "" {
		out["next_cursor"] = nextCursor
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getApproval(w http.ResponseWriter, r *http.Request) {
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
	approvalID := PathParam(r, "approval_id")
	var kind, subjectID, initiatorID, reviewerID, st, summary string
	var subjectVersion, version int64
	var expiresAt time.Time
	var payload string
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT kind, subject_id, subject_version, initiator_id, reviewer_id, status,
		        summary, expires_at, version, payload
		   FROM approvals WHERE book_id = ? AND id = ?`),
		c.BookID, approvalID).
		Scan(&kind, &subjectID, &subjectVersion, &initiatorID, &reviewerID,
			&st, &summary, &expiresAt, &version, &payload)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("审批不存在"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": approvalID, "kind": kind, "subject_id": subjectID,
		"subject_version": subjectVersion, "initiator_id": initiatorID,
		"reviewer_id": reviewerID, "status": st, "summary": summary,
		"expires_at": store.FormatTime(expiresAt), "version": version,
		"changes": []any{},
	})
}

func (s *Server) decideApproval(w http.ResponseWriter, r *http.Request) {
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
		Decision string `json:"decision"`
		Reason   string `json:"reason,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Decision != "approve" && in.Decision != "reject" {
		writeError(w, r, domain.ErrValidation("decision 须为 approve 或 reject").
			WithField("/decision", "ENUM", "decision 取值不合法"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	approvalID := PathParam(r, "approval_id")
	var kind, subjectID, initiatorID, reviewerID, st string
	var subjectVersion, version int64
	var expiresAt time.Time
	err := tx.QueryRow(r.Context(),
		`SELECT kind, subject_id, subject_version, initiator_id, reviewer_id, status,
		        expires_at, version
		   FROM approvals WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, approvalID).
		Scan(&kind, &subjectID, &subjectVersion, &initiatorID, &reviewerID,
			&st, &expiresAt, &version)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("审批不存在"))
		return
	}
	// 仅指定审核人可决策，禁止代签
	if reviewerID != sess.UserID {
		writeError(w, r, domain.ErrScopeDenied("仅指定审核人可以决策"))
		return
	}
	// 禁止自批
	if initiatorID == sess.UserID {
		writeError(w, r, domain.NewError(domain.CodeSelfApproval, "不能审批自己发起的提案"))
		return
	}
	if st != "pending" {
		writeError(w, r, domain.NewError(domain.CodeStaleApproval, "审批已处理或已失效"))
		return
	}
	if store.Now().After(expiresAt) {
		writeError(w, r, domain.NewError(domain.CodeStaleApproval, "审批已过期"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("审批已被更新，请核对后重试", version))
		return
	}

	newStatus := "rejected"
	if in.Decision == "approve" {
		newStatus = "approved"
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE approvals SET status = ?, decided_at = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		newStatus, store.Now(), c.BookID, approvalID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新审批失败"))
		return
	}

	if kind == "grant" {
		state := "revoked"
		if newStatus == "approved" {
			state = "active"
		}
		q, e := tx.Exec(r.Context(), "UPDATE grants SET state=?,version=version+1 WHERE id=? AND book_id=? AND state='pending' AND expires_at>now()", state, subjectID, c.BookID)
		if e != nil {
			writeError(w, r, unavailable())
			return
		}
		if n, _ := q.RowsAffected(); n != 1 {
			writeError(w, r, invalid("授权已失效"))
			return
		}
	}
	// 批准后原子执行一次：配对审批激活成员
	if newStatus == "approved" && kind == "pairing" {
		if _, err := tx.Exec(r.Context(),
			`UPDATE members SET state = 'active' WHERE book_id = ? AND id = ?`,
			c.BookID, subjectID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "激活成员失败"))
			return
		}
		if _, err := tx.Exec(r.Context(),
			`UPDATE books SET state = 'active', updated_at = ? WHERE id = ? AND state = 'inviting'`,
			store.Now(), c.BookID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "激活账本失败"))
			return
		}
	}

	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id": approvalID, "kind": kind, "subject_id": subjectID,
		"subject_version": subjectVersion, "initiator_id": initiatorID,
		"reviewer_id": reviewerID, "status": newStatus,
		"expires_at": store.FormatTime(expiresAt), "version": version + 1,
	})
}

// ---- 退出与归档 ----

func (s *Server) leaveBook(w http.ResponseWriter, r *http.Request) {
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
	if !c.IsPair() {
		writeError(w, r, domain.ErrValidation("仅共同本可以退出").
			WithField("/book_id", "NOT_PAIR", "当前账本不是共同本"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var current int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM books WHERE id = ? FOR UPDATE`, c.BookID).Scan(&current); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账本失败"))
		return
	}
	if current != expected {
		writeError(w, r, domain.ErrVersionConflict("账本已被更新，请核对后重试", current))
		return
	}

	// 冻结旧本、撤销授权、生成只读副本，未结款保留
	if _, err := tx.Exec(r.Context(),
		`UPDATE books SET state = 'frozen', updated_at = ? WHERE id = ?`,
		store.Now(), c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "冻结账本失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE members SET state = 'left', left_at = ? WHERE book_id = ? AND user_id = ?`,
		store.Now(), c.BookID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新成员状态失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE grants SET state = 'revoked', revoked_at = ?
		  WHERE book_id = ? AND state = 'active'`,
		store.Now(), c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "撤销授权失败"))
		return
	}
	archiveID := store.NewID("arc")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO archives (id, book_id, owner_id, object_key, summary, created_at)
		 VALUES (?, ?, ?, '', ?, ?)`,
		archiveID, c.BookID, sess.UserID,
		`{"frozen_at":"`+store.FormatTime(store.Now())+`"}`, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "生成归档失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(c.BookID, "left", current+1))
}

func (s *Server) listArchives(w http.ResponseWriter, r *http.Request) {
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
		`SELECT id, book_id, created_at FROM archives WHERE owner_id = ?
		  ORDER BY created_at DESC LIMIT ?`), sess.UserID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取归档失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, bookID string
		var createdAt time.Time
		if err := rows.Scan(&id, &bookID, &createdAt); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取归档失败"))
			return
		}
		items = append(items, map[string]any{
			"id": id, "book_id": bookID, "created_at": store.FormatTime(createdAt),
		})
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		items = items[:limit]
		out["next_cursor"] = encodeCursor("archives", "list", items[len(items)-1]["id"].(string))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getArchive(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	archiveID := PathParam(r, "archive_id")
	var bookID, summary string
	var createdAt time.Time
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT book_id, summary, created_at FROM archives WHERE id = ? AND owner_id = ?`),
		archiveID, sess.UserID).Scan(&bookID, &summary, &createdAt)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("归档不存在"))
		return
	}
	// 只含退出时可见的共同字段，以 JSON 文件返回
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="swifttally-archive-`+archiveID+`.json"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	body := map[string]any{
		"format_version": 1,
		"archive_id":     archiveID,
		"book_id":        bookID,
		"created_at":     store.FormatTime(createdAt),
		"shared_fields":  []string{"occurred_at", "category", "amount_minor", "payer", "share", "public_note"},
		"entries":        []any{},
	}
	enc := newJSONEncoder(w)
	_ = enc.Encode(body)
}
