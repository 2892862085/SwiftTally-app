package httpapi

import (
	"database/sql"
	"errors"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"net/http"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// getBalances 计算双方应收付。
//
// 契约：按有效净垫付减净应担，加转出结算减收款结算。未确认项不计。
// 两人净额相加恒为零。共同本的报表禁止从私有映射表推断余额。
func (s *Server) getBalances(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("往来仅共同本"))
		return
	}

	// 取成员（一并带上用户身份 id，前端据此判断哪一行是「我」）
	memberRows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT m.id, m.user_id, u.display_name FROM members m
		   JOIN users u ON u.id = m.user_id
		  WHERE m.book_id = ? AND m.state = 'active'
		  ORDER BY m.joined_at, m.id`), c.BookID)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取成员失败"))
		return
	}
	defer memberRows.Close()
	type memberInfo struct {
		id, userID, name string
	}
	members := []memberInfo{}
	for memberRows.Next() {
		var m memberInfo
		if err := memberRows.Scan(&m.id, &m.userID, &m.name); err == nil {
			members = append(members, m)
		}
	}
	if len(members) != 2 {
		writeError(w, r, domain.ErrScopeDenied("共同本须有两位有效成员"))
		return
	}

	// 净垫付与净应担：仅共同本当前有效分摊、退款
	paid := map[string]int64{}
	share := map[string]int64{}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT sp.member_id,
		        SUM(sp.paid_minor) AS paid,
		        SUM(sp.share_minor) AS share
		   FROM splits sp
		   JOIN entry_revisions r ON r.id = sp.revision_id
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		  WHERE sp.book_id = ? AND e.status = 'posted' AND e.disputed = false
		    AND r.revision = e.current_version
		    AND e.kind IN ('expense', 'refund')
		  GROUP BY sp.member_id`), c.BookID)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "计算往来失败"))
		return
	}
	defer rows.Close()
	for rows.Next() {
		var memberID string
		var p, sh int64
		if err := rows.Scan(&memberID, &p, &sh); err == nil {
			paid[memberID] += p
			share[memberID] += sh
		}
	}

	// 已确认结算：转出减收款
	sent := map[string]int64{}
	received := map[string]int64{}
	srows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT from_member, to_member, amount_minor FROM settlements
		  WHERE book_id = ? AND state = 'confirmed'`), c.BookID)
	if err == nil {
		defer srows.Close()
		for srows.Next() {
			var from, to string
			var amount int64
			if err := srows.Scan(&from, &to, &amount); err == nil {
				sent[from] += amount
				received[to] += amount
			}
		}
	}

	// 每人净额 = 净垫付 − 净应担 + 已确认转出 − 已确认收到
	// 转出结算减少我的净应收（把负数拉回 0），收款结算减少我的净应收（把正数拉回 0）。
	balances := []map[string]any{}
	var total int64
	for _, m := range members {
		net := paid[m.id] - share[m.id] + sent[m.id] - received[m.id]
		total += net
		balances = append(balances, map[string]any{
			"member_id":         m.id,
			"user_id":           m.userID,
			"member_name":       m.name,
			"paid_minor":        paid[m.id],
			"share_minor":       share[m.id],
			"settled_out_minor": sent[m.id],
			"settled_in_minor":  received[m.id],
			"net_minor":         net,
		})
	}

	var bookSeq int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT change_seq FROM books WHERE id = ?`), c.BookID).Scan(&bookSeq)

	writeJSON(w, http.StatusOK, map[string]any{
		"balances":  balances,
		"basis_seq": bookSeq,
		"sum_minor": total, // 恒为 0
	})
}

// ---- 异议 ----

func (s *Server) raiseDispute(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("异议仅共同本"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Reason == "" {
		writeError(w, r, domain.ErrValidation("异议必须说明原因").
			WithField("/reason", "REQUIRED", "reason 必填"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	entryID := PathParam(r, "entry_id")
	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM entries WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, entryID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("流水不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("流水已被更新，请核对后重试", version))
		return
	}

	// 保留原金额和争议标记，暂停整本新结算
	disputeID := store.NewID("dsp")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO disputes (id, book_id, entry_id, raised_by, reason, state, raised_at, version)
		 VALUES (?, ?, ?, ?, ?, 'open', ?, 1)`,
		disputeID, c.BookID, entryID, sess.UserID, in.Reason, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提出异议失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE entries SET disputed = true, version = version + 1 WHERE book_id = ? AND id = ?`,
		c.BookID, entryID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "标记争议失败"))
		return
	}
	// 暂停整本新结算：作废在途提议
	if _, err := tx.Exec(r.Context(),
		`UPDATE settlements SET state = 'stale', version = version + 1
		  WHERE book_id = ? AND state IN ('proposed', 'sent')`, c.BookID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "暂停结算失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": disputeID, "entry_id": entryID, "raised_by": sess.UserID,
		"reason": in.Reason, "state": "open", "version": 1,
		"raised_at": store.FormatTime(store.Now()),
	})
}

func (s *Server) resolveDispute(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("异议仅共同本"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Reason string `json:"reason,omitempty"`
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

	disputeID := PathParam(r, "dispute_id")
	var raisedBy, entryID, state string
	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT raised_by, entry_id, state, version FROM disputes
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, disputeID).
		Scan(&raisedBy, &entryID, &state, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("异议不存在"))
		return
	}
	// 由提出者确认已解决
	if raisedBy != sess.UserID {
		writeError(w, r, domain.ErrScopeDenied("仅异议提出者可以关闭争议"))
		return
	}
	if state != "open" {
		writeError(w, r, domain.NewError(domain.CodeVersionConflict, "异议已处理"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("异议已被更新，请核对后重试", version))
		return
	}

	if _, err := tx.Exec(r.Context(),
		`UPDATE disputes SET state = 'resolved', resolved_at = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		store.Now(), c.BookID, disputeID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "关闭争议失败"))
		return
	}
	// 修改金额另走共同更正，这里只解除争议标记
	if _, err := tx.Exec(r.Context(),
		`UPDATE entries SET disputed = false WHERE book_id = ? AND id = ?`,
		c.BookID, entryID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "解除争议标记失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": disputeID, "entry_id": entryID, "state": "resolved",
		"version": version + 1,
	})
}

// ---- 结算 ----

func (s *Server) listSettlements(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("结算仅共同本"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, from_member, to_member, amount_minor, basis_seq, state, version
		   FROM settlements WHERE book_id = ?
		  ORDER BY proposed_at DESC, id DESC LIMIT ?`), c.BookID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取结算失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, from, to, state string
		var amount, basisSeq, version int64
		if err := rows.Scan(&id, &from, &to, &amount, &basisSeq, &state, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取结算失败"))
			return
		}
		items = append(items, map[string]any{
			"id": id, "from_member_id": from, "to_member_id": to,
			"amount_minor": amount, "basis_seq": basisSeq,
			"state": state, "version": version,
		})
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) proposeSettlement(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("结算仅共同本"))
		return
	}
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		BasisSeq    int64  `json:"basis_seq"`
		FromMember  string `json:"from_member_id,omitempty"`
		ToMember    string `json:"to_member_id,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("结算金额必须为正").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 有未解决争议时禁止新结算
	var openDisputes int
	if err := tx.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM disputes WHERE book_id = ? AND state = 'open'`,
		c.BookID).Scan(&openDisputes); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检查争议失败"))
		return
	}
	if openDisputes > 0 {
		writeError(w, r, domain.NewError(domain.CodeDisputed,
			"存在未解决争议，暂停新结算"))
		return
	}

	// 一个账本同时只留一张有效结算单
	var existing int
	if err := tx.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM settlements WHERE book_id = ? AND state IN ('proposed', 'sent')`,
		c.BookID).Scan(&existing); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检查在途结算失败"))
		return
	}
	if existing > 0 {
		writeError(w, r, domain.NewError(domain.CodeSettlementChanged,
			"已有在途结算提议，请先处理"))
		return
	}

	// 校验往来版本
	var bookSeq int64
	if err := tx.QueryRow(r.Context(),
		`SELECT change_seq FROM books WHERE id = ? FOR UPDATE`, c.BookID).Scan(&bookSeq); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "锁定账本失败"))
		return
	}
	if in.BasisSeq != bookSeq {
		writeError(w, r, domain.NewError(domain.CodeSettlementChanged,
			"往来已变化，请重新查询净额").WithCurrentVersion(bookSeq))
		return
	}

	// 计算当前应付方向与金额
	fromMember, toMember, payable, appErr := s.currentPayable(r, tx, c)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 客户端可能传用户身份 id（GET /books 的 members 就是这种），
	// 而结算存的是成员行 id；先归一，避免同一方向被误判为不一致。
	toMemberRowID := func(given string) string {
		if given == "" {
			return ""
		}
		var id string
		if err := tx.QueryRow(r.Context(),
			`SELECT id FROM members WHERE book_id = ? AND (id = ? OR user_id = ?)`,
			c.BookID, given, given).Scan(&id); err == nil {
			return id
		}
		return given
	}
	in.FromMember = toMemberRowID(in.FromMember)
	in.ToMember = toMemberRowID(in.ToMember)
	if in.FromMember != "" && in.FromMember != fromMember {
		writeError(w, r, domain.ErrValidation("付款方与当前应付方向不符").
			WithField("/from_member_id", "DIRECTION", "应付方向已变化"))
		return
	}
	if in.ToMember != "" && in.ToMember != toMember {
		writeError(w, r, domain.ErrValidation("收款方与当前应收方向不符").
			WithField("/to_member_id", "DIRECTION", "应收方向已变化"))
		return
	}
	// 不允许超过当下应付
	if in.AmountMinor > payable {
		writeError(w, r, domain.ErrValidation("结算金额超过当前应付").
			WithLimit("/amount_minor", "EXCEEDS", "超过当前应付金额", payable))
		return
	}
	// 操作人不能同时作为双方确认人
	if fromMember == c.MemberID {
		writeError(w, r, domain.ErrValidation("付款方不能发起结算提议").
			WithField("", "ROLE", "由收款方发起，付款方标记已转"))
		return
	}

	settlementID := store.NewID("stl")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO settlements (id, book_id, from_member, to_member, amount_minor,
		                          basis_seq, state, proposed_at, version)
		 VALUES (?, ?, ?, ?, ?, ?, 'proposed', ?, 1)`,
		settlementID, c.BookID, fromMember, toMember, in.AmountMinor,
		bookSeq, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建结算提议失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": settlementID, "from_member_id": fromMember, "to_member_id": toMember,
		"amount_minor": in.AmountMinor, "basis_seq": bookSeq,
		"state": "proposed", "version": 1,
	})
}

// currentPayable 返回当前应付方、应收方与应付金额。
func (s *Server) currentPayable(r *http.Request, tx *store.Tx, c service.Context) (string, string, int64, *domain.AppError) {
	rows, err := tx.Query(r.Context(),
		`SELECT sp.member_id, SUM(sp.paid_minor) - SUM(sp.share_minor)
		   FROM splits sp
		   JOIN entry_revisions rv ON rv.id = sp.revision_id
		   JOIN entries e ON e.id = rv.entry_id AND e.book_id = rv.book_id
		  WHERE sp.book_id = ? AND e.status = 'posted' AND e.disputed = false
		    AND rv.revision = e.current_version
		    AND e.kind IN ('expense', 'refund')
		  GROUP BY sp.member_id`, c.BookID)
	if err != nil {
		return "", "", 0, domain.NewError(domain.CodeTemporary, "计算往来失败")
	}
	defer rows.Close()
	net := map[string]int64{}
	for rows.Next() {
		var memberID string
		var v int64
		if err := rows.Scan(&memberID, &v); err == nil {
			net[memberID] += v
		}
	}
	// 已确认结算：付款方净欠款向 0 回升，收款方净应收向 0 回落
	srows, err := tx.Query(r.Context(),
		`SELECT from_member, to_member, amount_minor FROM settlements
		  WHERE book_id = ? AND state = 'confirmed'`, c.BookID)
	if err == nil {
		defer srows.Close()
		for srows.Next() {
			var from, to string
			var amount int64
			if err := srows.Scan(&from, &to, &amount); err == nil {
				net[from] += amount
				net[to] -= amount
			}
		}
	}

	var creditor, debtor string
	var maxNet, minNet int64
	first := true
	for memberID, v := range net {
		if first {
			creditor, debtor = memberID, memberID
			maxNet, minNet = v, v
			first = false
			continue
		}
		if v > maxNet {
			maxNet, creditor = v, memberID
		}
		if v < minNet {
			minNet, debtor = v, memberID
		}
	}
	payable := maxNet
	if payable < 0 {
		payable = -payable
	}
	return debtor, creditor, payable, nil
}

func (s *Server) markSettlementSent(w http.ResponseWriter, r *http.Request) {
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

	settlementID := PathParam(r, "settlement_id")
	var fromMember, toMember, state string
	var amount, version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT from_member, to_member, amount_minor, state, version FROM settlements
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, settlementID).
		Scan(&fromMember, &toMember, &amount, &state, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("结算不存在"))
		return
	}
	// 只有付款方可标记
	if fromMember != c.MemberID {
		writeError(w, r, domain.ErrScopeDenied("仅付款方可以标记已转出"))
		return
	}
	if state != "proposed" {
		writeError(w, r, domain.NewError(domain.CodeSettlementChanged, "结算状态不可标记"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("结算已被更新，请核对后重试", version))
		return
	}
	// 仍不改变双方净额
	if _, err := tx.Exec(r.Context(),
		`UPDATE settlements SET state = 'sent', sent_at = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		store.Now(), c.BookID, settlementID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "标记失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": settlementID, "from_member_id": fromMember, "to_member_id": toMember,
		"amount_minor": amount, "state": "sent", "version": version + 1,
	})
}

func (s *Server) confirmSettlement(w http.ResponseWriter, r *http.Request) {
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

	settlementID := PathParam(r, "settlement_id")
	var fromMember, toMember, state string
	var amount, basisSeq, version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT from_member, to_member, amount_minor, basis_seq, state, version
		   FROM settlements WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, settlementID).
		Scan(&fromMember, &toMember, &amount, &basisSeq, &state, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("结算不存在"))
		return
	}
	// 仅收款方可确认 sent 记录
	if toMember != c.MemberID {
		writeError(w, r, domain.ErrScopeDenied("仅收款方可以确认到账"))
		return
	}
	if state != "sent" {
		writeError(w, r, domain.NewError(domain.CodeSettlementChanged,
			"仅已标记转出的记录可以确认"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("结算已被更新，请核对后重试", version))
		return
	}

	// 复核应付未变
	var bookSeq int64
	if err := tx.QueryRow(r.Context(),
		`SELECT change_seq FROM books WHERE id = ?`, c.BookID).Scan(&bookSeq); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账本失败"))
		return
	}
	if bookSeq != basisSeq {
		writeError(w, r, domain.NewError(domain.CodeSettlementChanged,
			"期间往来已变化，请重新确认最新净额").WithCurrentVersion(bookSeq))
		return
	}
	_, _, payable, appErr := s.currentPayable(r, tx, c)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if amount > payable {
		writeError(w, r, domain.NewError(domain.CodeSettlementChanged,
			"当前应付小于结算金额，请重新提议").
			WithLimit("/amount_minor", "EXCEEDS", "超过当前应付", payable))
		return
	}

	if _, err := tx.Exec(r.Context(),
		`UPDATE settlements SET state = 'confirmed', confirmed_at = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		store.Now(), c.BookID, settlementID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "确认失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": settlementID, "from_member_id": fromMember, "to_member_id": toMember,
		"amount_minor": amount, "basis_seq": basisSeq,
		"state": "confirmed", "version": version + 1,
	})
}

func (s *Server) rejectSettlement(w http.ResponseWriter, r *http.Request) {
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
		Reason string `json:"reason"`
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

	settlementID := PathParam(r, "settlement_id")
	var fromMember, toMember, state string
	var amount, version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT from_member, to_member, amount_minor, state, version FROM settlements
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, settlementID).
		Scan(&fromMember, &toMember, &amount, &state, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("结算不存在"))
		return
	}
	// 不可直接撤销已确认结算
	if state == "confirmed" {
		writeError(w, r, domain.NewError(domain.CodeSettlementChanged,
			"已确认的结算不能撤销"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("结算已被更新，请核对后重试", version))
		return
	}
	// 保留原因与原始往来
	if _, err := tx.Exec(r.Context(),
		`UPDATE settlements SET state = 'rejected', reason = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		in.Reason, c.BookID, settlementID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "拒绝失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": settlementID, "from_member_id": fromMember, "to_member_id": toMember,
		"amount_minor": amount, "state": "rejected", "version": version + 1,
	})
}

// ---- 私账关联 ----

func (s *Server) listPrivateLinks(w http.ResponseWriter, r *http.Request) {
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
	// 路径使用个人本，仅列本人关联
	if !c.IsPersonal() {
		writeError(w, r, domain.ErrScopeDenied("私账关联路径使用个人本"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, shared_entry_id, private_entry_id, share_minor, shared_version,
		        stale, version
		   FROM private_links WHERE owner_id = ? AND personal_book_id = ?
		  ORDER BY created_at DESC LIMIT ?`), sess.UserID, c.BookID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取关联失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, sharedEntryID string
		var privateEntryID sql.NullString
		var share, sharedVersion, version int64
		var stale bool
		if err := rows.Scan(&id, &sharedEntryID, &privateEntryID, &share,
			&sharedVersion, &stale, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取关联失败"))
			return
		}
		m := map[string]any{
			"id": id, "shared_entry_id": sharedEntryID,
			"share_minor": share, "shared_version": sharedVersion,
			"stale": stale, "version": version,
		}
		if privateEntryID.Valid {
			m["private_entry_id"] = privateEntryID.String
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) linkSharedEntry(w http.ResponseWriter, r *http.Request) {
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
	if !c.IsPersonal() {
		writeError(w, r, domain.ErrScopeDenied("私账关联路径使用个人本"))
		return
	}
	var in struct {
		SharedBookID   string `json:"shared_book_id"`
		SharedEntryID  string `json:"shared_entry_id"`
		PrivateEntryID string `json:"private_entry_id,omitempty"`
		AccountID      string `json:"account_id,omitempty"`
		ShareMinor     int64  `json:"share_minor,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.SharedEntryID == "" || in.SharedBookID == "" {
		writeError(w, r, domain.ErrValidation("shared_book_id 与 shared_entry_id 必填").
			WithField("/shared_entry_id", "REQUIRED", "共同流水必填"))
		return
	}

	// 同时验证两本权限
	sharedCtx, appErr := s.Ledger.LoadMember(r.Context(), sess.UserID, in.SharedBookID)
	if appErr != nil {
		writeError(w, r, domain.ErrNotVisible("共同账本不存在或无权访问"))
		return
	}
	if !sharedCtx.IsPair() {
		writeError(w, r, domain.ErrValidation("shared_book_id 须为共同本").
			WithField("/shared_book_id", "NOT_PAIR", "不是共同本"))
		return
	}

	// 读共同流水的本人应担
	var shareMinor int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(sp.share_minor, 0)
		   FROM entry_revisions r
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		   LEFT JOIN splits sp ON sp.revision_id = r.id AND sp.member_id = ?
		  WHERE r.book_id = ? AND e.id = ? AND r.revision = e.current_version`),
		sharedCtx.MemberID, in.SharedBookID, in.SharedEntryID).Scan(&shareMinor)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("共同流水不存在"))
		return
	}
	if in.ShareMinor > 0 && in.ShareMinor <= shareMinor {
		shareMinor = in.ShareMinor
	}

	// 关联按「用户＋共同事件」唯一
	var existing string
	err = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id FROM private_links WHERE owner_id = ? AND shared_entry_id = ?`),
		sess.UserID, in.SharedEntryID).Scan(&existing)
	if err == nil {
		writeError(w, r, domain.ErrValidation("该共同支出已关联").
			WithField("/shared_entry_id", "ALREADY_LINKED", "关联已存在"))
		return
	}

	linkID := store.NewID("plk")
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`INSERT INTO private_links (id, owner_id, personal_book_id, shared_entry_id,
		                            private_entry_id, share_minor, shared_version,
		                            synced_at, stale, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, 1, ?, false, 1, ?)`),
		linkID, sess.UserID, c.BookID, in.SharedEntryID,
		nullStr(in.PrivateEntryID), shareMinor, store.Now(), store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建关联失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": linkID, "shared_entry_id": in.SharedEntryID,
		"share_minor": shareMinor, "shared_version": 1,
		"stale": false, "version": 1,
	})
}

func (s *Server) refreshPrivateLink(w http.ResponseWriter, r *http.Request) {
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
		SharedVersion   int64  `json:"shared_version"`
		RefundAccountID string `json:"refund_account_id,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}

	linkID := PathParam(r, "link_id")
	var sharedEntryID, sharedBookID string
	var version int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT pl.shared_entry_id, pl.version, b.id
		   FROM private_links pl
		   JOIN books b ON b.id = pl.personal_book_id
		  WHERE pl.id = ? AND pl.owner_id = ? AND pl.personal_book_id = ?`),
		linkID, sess.UserID, c.BookID).Scan(&sharedEntryID, &version, &sharedBookID)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("关联不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("关联已被更新，请核对后重试", version))
		return
	}

	// 核验共同版本并重新计算本人应担
	var currentSharedVersion int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM entries WHERE id = ?`), sharedEntryID).Scan(&currentSharedVersion); err != nil {
		writeError(w, r, domain.ErrNotVisible("共同流水不存在"))
		return
	}
	if currentSharedVersion != in.SharedVersion {
		writeError(w, r, domain.ErrVersionConflict("共同流水已变化，请重新核对", currentSharedVersion))
		return
	}

	var shareMinor int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(sp.share_minor), 0)
		   FROM splits sp
		   JOIN entry_revisions r ON r.id = sp.revision_id
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		  WHERE e.id = ? AND r.revision = e.current_version
		    AND e.kind IN ('expense', 'refund')`), sharedEntryID).Scan(&shareMinor)

	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE private_links SET share_minor = ?, shared_version = ?, synced_at = ?,
		        stale = false, version = version + 1
		  WHERE id = ? AND owner_id = ?`),
		shareMinor, currentSharedVersion, store.Now(), linkID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "同步失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": linkID, "shared_entry_id": sharedEntryID,
		"share_minor": shareMinor, "shared_version": currentSharedVersion,
		"stale": false, "version": version + 1,
	})
}

func (s *Server) unlinkSharedEntry(w http.ResponseWriter, r *http.Request) {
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
	linkID := PathParam(r, "link_id")
	var version int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM private_links WHERE id = ? AND owner_id = ? AND personal_book_id = ?`),
		linkID, sess.UserID, c.BookID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("关联不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("关联已被更新，请核对后重试", version))
		return
	}
	// 恢复原分类并取消应担投影，保留真实扣款
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`DELETE FROM private_links WHERE id = ? AND owner_id = ?`), linkID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "解除关联失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(linkID, "unlinked", version))
}

// 抑制未使用导入的编译错误。
var _ = errors.Is
var _ = time.Now
