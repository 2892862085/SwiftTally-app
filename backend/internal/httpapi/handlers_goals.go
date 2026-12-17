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

// ---- 目标 ----

func (s *Server) listGoals(w http.ResponseWriter, r *http.Request) {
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
	query := `SELECT id FROM goals WHERE book_id = ?`
	args := []any{c.BookID}
	if v := r.URL.Query().Get("state"); v != "" {
		query += ` AND state = ?`
		args = append(args, v)
	}
	query += ` ORDER BY priority DESC, created_at DESC, id LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取目标失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取目标失败"))
			return
		}
		ids = append(ids, id)
	}
	items := []map[string]any{}
	for _, id := range ids {
		gv, appErr := s.loadGoalView(r, c, id)
		if appErr != nil {
			continue
		}
		items = append(items, gv)
	}
	out := map[string]any{"items": items}
	if len(ids) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

// loadGoalView 分别显示当前预留、专项净花费和剩余差额。
func (s *Server) loadGoalView(r *http.Request, c service.Context, goalID string) (map[string]any, *domain.AppError) {
	var id, name, mode, state string
	var target, cap, priority, version int64
	var deadline sql.NullTime
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, name, mode, target_minor, cap_minor, deadline, priority, state, version
		   FROM goals WHERE book_id = ? AND id = ?`), c.BookID, goalID).
		Scan(&id, &name, &mode, &target, &cap, &deadline, &priority, &state, &version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("目标不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取目标失败")
	}

	// 当前预留：reserve − release
	var reserved int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(CASE WHEN type IN ('reserve', 'declare') THEN delta_minor
		                          WHEN type IN ('release', 'move') THEN -delta_minor
		                          ELSE 0 END), 0)
		   FROM goal_events WHERE book_id = ? AND goal_id = ?`),
		c.BookID, goalID).Scan(&reserved)

	// 专项净花费
	var spent int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(a.amount_minor), 0) FROM allocations a
		   JOIN entry_revisions rv ON rv.id = a.revision_id
		   JOIN entries e ON e.id = rv.entry_id AND e.book_id = rv.book_id
		  WHERE a.book_id = ? AND a.goal_id = ? AND e.status = 'posted'`),
		c.BookID, goalID).Scan(&spent)

	m := map[string]any{
		"id": id, "name": name, "mode": mode,
		"target_minor": target, "cap_minor": cap,
		"priority": priority, "state": state, "version": version,
		"reserved_minor":  reserved,
		"spent_minor":     spent,
		"remaining_minor": target - reserved,
	}
	if deadline.Valid {
		m["deadline"] = store.FormatDate(deadline.Time)
	}
	// 共同视图隐去对方私有信息
	if c.IsPair() {
		var published int64
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(pledge_minor), 0) FROM goal_members
			  WHERE book_id = ? AND goal_id = ? AND published = true`),
			c.BookID, goalID).Scan(&published)
		m["published_pledge_minor"] = published
	}
	return m, nil
}

func (s *Server) createGoal(w http.ResponseWriter, r *http.Request) {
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
		Name          string `json:"name"`
		Mode          string `json:"mode"`
		TargetMinor   int64  `json:"target_minor"`
		CapMinor      int64  `json:"cap_minor,omitempty"`
		Deadline      string `json:"deadline,omitempty"`
		Priority      int    `json:"priority,omitempty"`
		PledgeMinor   int64  `json:"pledge_minor,omitempty"`
		PublishPledge bool   `json:"publish_pledge,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Name == "" {
		writeError(w, r, domain.ErrValidation("name 必填").
			WithField("/name", "REQUIRED", "名称必填"))
		return
	}
	if in.Mode != "saving" && in.Mode != "spending" && in.Mode != "combo" {
		writeError(w, r, domain.ErrValidation("mode 须为 saving、spending 或 combo").
			WithField("/mode", "ENUM", "mode 取值不合法"))
		return
	}
	if in.TargetMinor < 0 || in.CapMinor < 0 {
		writeError(w, r, domain.ErrValidation("金额不能为负").
			WithField("/target_minor", "NEGATIVE", "金额须为非负"))
		return
	}
	var deadline any
	if in.Deadline != "" {
		d, err := store.ParseDate(in.Deadline)
		if err != nil {
			writeError(w, r, domain.ErrValidation("deadline 须为 YYYY-MM-DD").
				WithField("/deadline", "FORMAT", "日期格式错误"))
			return
		}
		deadline = d
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	goalID := store.NewID("goal")
	// 共同承诺需另一方同意：共同本返回 202 Approval
	state := "active"
	if c.IsPair() && in.PledgeMinor > 0 {
		state = "pending"
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO goals (id, book_id, name, mode, target_minor, cap_minor,
		                    deadline, priority, state, version, created_at, created_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		goalID, c.BookID, in.Name, in.Mode, in.TargetMinor, in.CapMinor,
		deadline, in.Priority, state, store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建目标失败"))
		return
	}
	if in.PledgeMinor > 0 {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO goal_members (id, book_id, goal_id, member_id, pledge_minor,
			                           published, version)
			 VALUES (?, ?, ?, ?, ?, ?, 1)`,
			store.NewID("gmb"), c.BookID, goalID, c.MemberID, in.PledgeMinor,
			in.PublishPledge); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "保存承诺失败"))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	if state == "pending" {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"id":              store.NewID("apr"),
			"kind":            "goal",
			"subject_id":      goalID,
			"subject_version": 1,
			"initiator_id":    sess.UserID,
			"status":          "pending",
			"summary":         "共同目标承诺需要对方确认。",
			"version":         1,
		})
		return
	}
	gv, appErr := s.loadGoalView(r, c, goalID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusCreated, gv)
}

func (s *Server) getGoal(w http.ResponseWriter, r *http.Request) {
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
	gv, appErr := s.loadGoalView(r, c, PathParam(r, "goal_id"))
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, gv)
}

func (s *Server) updateGoal(w http.ResponseWriter, r *http.Request) {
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
		Name        *string `json:"name,omitempty"`
		TargetMinor *int64  `json:"target_minor,omitempty"`
		CapMinor    *int64  `json:"cap_minor,omitempty"`
		Deadline    *string `json:"deadline,omitempty"`
		Priority    *int    `json:"priority,omitempty"`
		State       *string `json:"state,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Name == nil && in.TargetMinor == nil && in.CapMinor == nil &&
		in.Deadline == nil && in.Priority == nil && in.State == nil {
		writeError(w, r, domain.ErrValidation("至少提供一项").
			WithField("", "EMPTY_PUT", "PUT 须提交完整替换值"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	goalID := PathParam(r, "goal_id")
	var version int64
	var state string
	if err := tx.QueryRow(r.Context(),
		`SELECT version, state FROM goals WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, goalID).Scan(&version, &state); err != nil {
		writeError(w, r, domain.ErrNotVisible("目标不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("目标已被更新，请核对后重试", version))
		return
	}

	if in.Name != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE goals SET name = ? WHERE book_id = ? AND id = ?`,
			*in.Name, c.BookID, goalID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新名称失败"))
			return
		}
	}
	if in.TargetMinor != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE goals SET target_minor = ? WHERE book_id = ? AND id = ?`,
			*in.TargetMinor, c.BookID, goalID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新目标额失败"))
			return
		}
	}
	if in.CapMinor != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE goals SET cap_minor = ? WHERE book_id = ? AND id = ?`,
			*in.CapMinor, c.BookID, goalID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新上限失败"))
			return
		}
	}
	if in.Deadline != nil {
		var d any
		if *in.Deadline != "" {
			t, err := store.ParseDate(*in.Deadline)
			if err != nil {
				writeError(w, r, domain.ErrValidation("deadline 须为 YYYY-MM-DD").
					WithField("/deadline", "FORMAT", "日期格式错误"))
				return
			}
			d = t
		}
		if _, err := tx.Exec(r.Context(),
			`UPDATE goals SET deadline = ? WHERE book_id = ? AND id = ?`,
			d, c.BookID, goalID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新期限失败"))
			return
		}
	}
	if in.Priority != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE goals SET priority = ? WHERE book_id = ? AND id = ?`,
			*in.Priority, c.BookID, goalID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新优先级失败"))
			return
		}
	}
	if in.State != nil {
		switch *in.State {
		case "pending", "active", "paused", "reached", "using", "archived":
		default:
			writeError(w, r, domain.ErrValidation("state 取值不合法").
				WithField("/state", "ENUM", "state 须为契约列出的取值"))
			return
		}
		// 归档前处理余额
		if *in.State == "archived" {
			var reserved int64
			if err := tx.QueryRow(r.Context(),
				`SELECT COALESCE(SUM(CASE WHEN type IN ('reserve', 'declare') THEN delta_minor
				                          ELSE -delta_minor END), 0)
				   FROM goal_events WHERE book_id = ? AND goal_id = ?`,
				c.BookID, goalID).Scan(&reserved); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "检查余额失败"))
				return
			}
			if reserved != 0 {
				writeError(w, r, domain.ErrValidation("归档前须先处理目标余额").
					WithLimit("/state", "BALANCE", "仍有未处理预留", reserved))
				return
			}
		}
		if _, err := tx.Exec(r.Context(),
			`UPDATE goals SET state = ? WHERE book_id = ? AND id = ?`,
			*in.State, c.BookID, goalID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新状态失败"))
			return
		}
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE goals SET version = version + 1 WHERE book_id = ? AND id = ?`,
		c.BookID, goalID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新版本失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	gv, appErr := s.loadGoalView(r, c, goalID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, gv)
}

func (s *Server) listGoalEvents(w http.ResponseWriter, r *http.Request) {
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
	goalID := PathParam(r, "goal_id")
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, member_id, type, delta_minor, source_ref, account_id, created_at, created_by
		   FROM goal_events WHERE book_id = ? AND goal_id = ?
		  ORDER BY created_at DESC, id DESC LIMIT ?`),
		c.BookID, goalID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取目标事件失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, evType string
		var memberID, sourceRef, accountID, createdBy sql.NullString
		var delta int64
		var createdAt time.Time
		if err := rows.Scan(&id, &memberID, &evType, &delta, &sourceRef,
			&accountID, &createdAt, &createdBy); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取目标事件失败"))
			return
		}
		m := map[string]any{
			"id": id, "goal_id": goalID, "type": evType,
			"delta_minor": delta, "created_at": store.FormatTime(createdAt),
		}
		if memberID.Valid {
			m["member_id"] = memberID.String
		}
		// 共同视图隐去私账账户、真实转账和私人来源引用
		if !c.IsPair() {
			if accountID.Valid {
				m["account_id"] = accountID.String
			}
			if sourceRef.Valid {
				m["source_ref"] = sourceRef.String
			}
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

// recordGoalEvent 存入、释放、转移或声明贡献。
//
// 契约：reserve 需本人账户或既有转账。move 须目标 ID 与对端版本。
// 共同本仅本人可公布自己的贡献。异常 422 RESERVE_SHORT。
func (s *Server) recordGoalEvent(w http.ResponseWriter, r *http.Request) {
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
		Type                 string `json:"type"`
		AmountMinor          int64  `json:"amount_minor"`
		OccurredAt           string `json:"occurred_at"`
		AccountID            string `json:"account_id,omitempty"`
		TransferID           string `json:"transfer_id,omitempty"`
		TargetGoalID         string `json:"target_goal_id,omitempty"`
		TargetVersion        int64  `json:"target_version,omitempty"`
		PrivateReservationID string `json:"private_reservation_id,omitempty"`
		RefundID             string `json:"refund_id,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	switch in.Type {
	case "reserve", "release", "move", "restore", "declare":
	default:
		writeError(w, r, domain.ErrValidation("type 取值不合法").
			WithField("/type", "ENUM", "type 须为 reserve、release、move、restore 或 declare"))
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("金额必须为正整数分").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}
	// reserve 需本人账户或既有转账
	if in.Type == "reserve" && in.AccountID == "" && in.TransferID == "" {
		writeError(w, r, domain.ErrValidation("预留须指定本人账户或既有转账").
			WithField("/account_id", "REQUIRED", "account_id 与 transfer_id 必传其一"))
		return
	}
	// move 须目标 ID 与对端版本
	if in.Type == "move" && (in.TargetGoalID == "" || in.TargetVersion <= 0) {
		writeError(w, r, domain.ErrValidation("转移须指定目标与对端版本").
			WithField("/target_goal_id", "REQUIRED", "target_goal_id 与 target_version 必填"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	goalID := PathParam(r, "goal_id")
	var version int64
	var state string
	if err := tx.QueryRow(r.Context(),
		`SELECT version, state FROM goals WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, goalID).Scan(&version, &state); err != nil {
		writeError(w, r, domain.ErrNotVisible("目标不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("目标已被更新，请核对后重试", version))
		return
	}
	// 已达成或归档目标不再分配
	if state == "archived" || state == "reached" {
		writeError(w, r, domain.ErrValidation("目标已达成或归档，不再接受预留").
			WithField("", "STATE", "目标状态不可预留"))
		return
	}

	// 预留：校验账户自由余额（验收 T10）
	if in.Type == "reserve" && in.AccountID != "" {
		var class string
		var baseline sql.NullInt64
		if err := tx.QueryRow(r.Context(),
			`SELECT class, baseline_minor FROM accounts
			  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, in.AccountID).
			Scan(&class, &baseline); err != nil {
			writeError(w, r, domain.ErrNotVisible("账户不存在"))
			return
		}
		var moves int64
		if err := tx.QueryRow(r.Context(),
			`SELECT COALESCE(SUM(m.delta_minor), 0) FROM movements m
			   JOIN entry_revisions rv ON rv.id = m.revision_id
			   JOIN entries e ON e.id = rv.entry_id AND e.book_id = rv.book_id
			  WHERE m.book_id = ? AND m.account_id = ? AND e.status <> 'voided'`,
			c.BookID, in.AccountID).Scan(&moves); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "计算余额失败"))
			return
		}
		balance := baseline.Int64 + moves
		var reserved int64
		if err := tx.QueryRow(r.Context(),
			`SELECT COALESCE(SUM(reserved_minor), 0) FROM reservations
			  WHERE book_id = ? AND account_id = ?`,
			c.BookID, in.AccountID).Scan(&reserved); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "计算预留失败"))
			return
		}
		free := balance - reserved
		if in.AmountMinor > free {
			writeError(w, r, domain.NewError(domain.CodeReserveShort,
				"账户自由余额不足").
				WithLimit("/amount_minor", "RESERVE_SHORT", "超过可用自由余额", free))
			return
		}
	}

	// 转移：校验对端版本
	if in.Type == "move" {
		var targetVersion int64
		if err := tx.QueryRow(r.Context(),
			`SELECT version FROM goals WHERE book_id = ? AND id = ? FOR UPDATE`,
			c.BookID, in.TargetGoalID).Scan(&targetVersion); err != nil {
			writeError(w, r, domain.ErrNotVisible("目标目标不存在"))
			return
		}
		if targetVersion != in.TargetVersion {
			writeError(w, r, domain.ErrVersionConflict("对端目标已变化，请核对后重试", targetVersion))
			return
		}
	}

	eventID := store.NewID("gev")
	delta := in.AmountMinor
	if in.Type == "release" {
		delta = -in.AmountMinor
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO goal_events (id, book_id, goal_id, member_id, type, delta_minor,
		                          source_ref, account_id, created_at, created_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		eventID, c.BookID, goalID, c.MemberID, in.Type, delta,
		nullStr(in.TransferID), nullStr(in.AccountID), store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "记录目标事件失败"))
		return
	}
	if in.Type == "reserve" && in.AccountID != "" {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO reservations (id, book_id, owner_id, account_id, goal_id,
			                           reserved_minor, event_id, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("rsv"), c.BookID, sess.UserID, in.AccountID, goalID,
			in.AmountMinor, eventID, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写预留明细失败"))
			return
		}
	}
	if in.Type == "move" {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO goal_events (id, book_id, goal_id, member_id, type, delta_minor,
			                          created_at, created_by)
			 VALUES (?, ?, ?, ?, 'reserve', ?, ?, ?)`,
			store.NewID("gev"), c.BookID, in.TargetGoalID, c.MemberID,
			in.AmountMinor, store.Now(), sess.UserID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写对端目标事件失败"))
			return
		}
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE goals SET version = version + 1 WHERE book_id = ? AND id = ?`,
		c.BookID, goalID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新目标版本失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "goal.event", goalID, "ok",
		map[string]any{"type": in.Type, "amount_minor": in.AmountMinor}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": eventID, "goal_id": goalID, "member_id": c.MemberID,
		"type": in.Type, "delta_minor": delta,
		"created_at": store.FormatTime(store.Now()),
	})
}

func (s *Server) listAllocations(w http.ResponseWriter, r *http.Request) {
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
	goalID := PathParam(r, "goal_id")
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT a.id, a.revision_id, a.amount_minor, a.version, rv.entry_id, rv.occurred_at
		   FROM allocations a
		   JOIN entry_revisions rv ON rv.id = a.revision_id
		  WHERE a.book_id = ? AND a.goal_id = ?
		  ORDER BY rv.occurred_at DESC LIMIT ?`),
		c.BookID, goalID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取专项消费失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, revID, entryID string
		var amount, version int64
		var occurredAt time.Time
		if err := rows.Scan(&id, &revID, &amount, &version, &entryID, &occurredAt); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取专项消费失败"))
			return
		}
		items = append(items, map[string]any{
			"id": id, "goal_id": goalID, "entry_id": entryID,
			"revision_id": revID, "amount_minor": amount,
			"occurred_at": store.FormatTime(occurredAt), "version": version,
		})
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

// allocateEntry 关联已有消费并动用预留。
//
// 契约：跨目标累计分配不超该笔净额。只释放本人确认的预留，退款恢复另确认。
// 异常 422 RESERVE_SHORT、422 ALLOCATION_EXCEEDED。
func (s *Server) allocateEntry(w http.ResponseWriter, r *http.Request) {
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
		EntryID     string `json:"entry_id"`
		AmountMinor int64  `json:"amount_minor"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.EntryID == "" {
		writeError(w, r, domain.ErrValidation("entry_id 必填").
			WithField("/entry_id", "REQUIRED", "须指定关联流水"))
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("分配金额必须为正").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	goalID := PathParam(r, "goal_id")
	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM goals WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, goalID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("目标不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("目标已被更新，请核对后重试", version))
		return
	}

	// 读流水净额与当前版本
	var revID string
	var amount int64
	var entryStatus string
	if err := tx.QueryRow(r.Context(),
		`SELECT rv.id, rv.amount_minor, e.status
		   FROM entries e
		   JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
		                          AND rv.revision = e.current_version
		  WHERE e.book_id = ? AND e.id = ? FOR UPDATE`,
		c.BookID, in.EntryID).Scan(&revID, &amount, &entryStatus); err != nil {
		writeError(w, r, domain.ErrNotVisible("流水不存在"))
		return
	}
	if entryStatus != "posted" {
		writeError(w, r, domain.ErrValidation("只能关联已入账流水").
			WithField("/entry_id", "NOT_POSTED", "流水状态不可关联"))
		return
	}

	// 跨目标累计分配不超该笔净额
	var allocated int64
	if err := tx.QueryRow(r.Context(),
		`SELECT COALESCE(SUM(a.amount_minor), 0) FROM allocations a
		  WHERE a.book_id = ? AND a.revision_id = ?`, c.BookID, revID).Scan(&allocated); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "计算已分配金额失败"))
		return
	}
	remaining := amount - allocated
	if in.AmountMinor > remaining {
		writeError(w, r, domain.NewError(domain.CodeAllocationExceeded,
			"分配金额超过该笔净额").
			WithLimit("/amount_minor", "ALLOCATION_EXCEEDED", "超过可分配净额", remaining))
		return
	}

	// 只释放本人确认的预留
	var reserved int64
	if err := tx.QueryRow(r.Context(),
		`SELECT COALESCE(SUM(CASE WHEN type IN ('reserve', 'declare') THEN delta_minor
		                          ELSE -delta_minor END), 0)
		   FROM goal_events WHERE book_id = ? AND goal_id = ?`,
		c.BookID, goalID).Scan(&reserved); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "计算预留失败"))
		return
	}
	var spent int64
	if err := tx.QueryRow(r.Context(),
		`SELECT COALESCE(SUM(a.amount_minor), 0) FROM allocations a
		  WHERE a.book_id = ? AND a.goal_id = ?`, c.BookID, goalID).Scan(&spent); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "计算已花失败"))
		return
	}
	available := reserved - spent
	if in.AmountMinor > available {
		writeError(w, r, domain.NewError(domain.CodeReserveShort,
			"目标预留不足").
			WithLimit("/amount_minor", "RESERVE_SHORT", "超过可用预留", available))
		return
	}

	allocID := store.NewID("alc")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO allocations (id, book_id, goal_id, revision_id, amount_minor,
		                          version, created_at)
		 VALUES (?, ?, ?, ?, ?, 1, ?)`,
		allocID, c.BookID, goalID, revID, in.AmountMinor, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建分配失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE goals SET version = version + 1 WHERE book_id = ? AND id = ?`,
		c.BookID, goalID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新目标版本失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": allocID, "goal_id": goalID, "entry_id": in.EntryID,
		"revision_id": revID, "amount_minor": in.AmountMinor, "version": 1,
	})
}

func (s *Server) removeAllocation(w http.ResponseWriter, r *http.Request) {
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

	goalID := PathParam(r, "goal_id")
	allocID := PathParam(r, "allocation_id")
	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM allocations WHERE book_id = ? AND goal_id = ? AND id = ? FOR UPDATE`,
		c.BookID, goalID, allocID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("分配不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("分配已被更新，请核对后重试", version))
		return
	}
	// 冲回目标影响，保留原消费
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM allocations WHERE book_id = ? AND goal_id = ? AND id = ?`,
		c.BookID, goalID, allocID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "解除分配失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(allocID, "removed", version))
}
