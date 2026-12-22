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

// ---- 预算 ----

func (s *Server) getBudget(w http.ResponseWriter, r *http.Request) {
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
	month := PathParam(r, "month")
	year, mon, err := store.ParseMonth(month)
	if err != nil {
		writeError(w, r, domain.ErrValidation("month 须为 YYYY-MM").
			WithField("month", "FORMAT", "月份格式错误"))
		return
	}
	loc := c.Loc()
	start := time.Date(year, mon, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 1, 0)

	var limitMinor, version int64
	err = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT limit_minor, version FROM budgets WHERE book_id = ? AND period_month = ?`),
		c.BookID, month).Scan(&limitMinor, &version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取预算失败"))
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		limitMinor, version = 0, 0
	}

	// 分类限额
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT bl.category_id, bl.limit_minor FROM budget_lines bl
		   JOIN budgets b ON b.id = bl.budget_id
		  WHERE b.book_id = ? AND b.period_month = ?`), c.BookID, month)
	lines := []map[string]any{}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var catID sql.NullString
			var lim int64
			if err := rows.Scan(&catID, &lim); err == nil {
				m := map[string]any{"limit_minor": lim}
				if catID.Valid {
					m["category_id"] = catID.String
				}
				lines = append(lines, m)
			}
		}
	}

	// 当月净消费：有效支出 + 首次发生的利费 − 退款 − 报销
	net, appErr := s.monthNetExpense(r, c, start, end)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}

	// 待缴：未核销的周期实例
	var pendingMinor int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(remaining_minor), 0) FROM occurrences
		  WHERE book_id = ? AND due_date >= ? AND due_date < ?
		    AND state IN ('pending', 'partial')`),
		c.BookID, start, end).Scan(&pendingMinor)

	remaining := limitMinor - net - pendingMinor

	// 日均可安排：按含今天的剩余天数向下分配
	now := store.Now().In(loc)
	var dailyMinor int64
	var remainingDays int
	if now.Year() == year && now.Month() == mon {
		lastDay := start.AddDate(0, 1, -1).Day()
		remainingDays = lastDay - now.Day() + 1 // 含今天
	} else if now.Before(start) {
		remainingDays = start.AddDate(0, 1, -1).Day()
	} else {
		remainingDays = 0 // 历史月返回实际日均
	}
	if remainingDays > 0 && remaining > 0 {
		dailyMinor = remaining / int64(remainingDays) // 向下分配
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"month":           month,
		"limit_minor":     limitMinor,
		"spent_minor":     net,
		"pending_minor":   pendingMinor,
		"remaining_minor": remaining,
		"daily_minor":     dailyMinor,
		"remaining_days":  remainingDays,
		"lines":           lines,
		"version":         version,
	})
}

func (s *Server) setBudget(w http.ResponseWriter, r *http.Request) {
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
	month := PathParam(r, "month")
	if _, _, err := store.ParseMonth(month); err != nil {
		writeError(w, r, domain.ErrValidation("month 须为 YYYY-MM").
			WithField("month", "FORMAT", "月份格式错误"))
		return
	}
	var in struct {
		LimitMinor int64 `json:"limit_minor"`
		Lines      []struct {
			CategoryID string `json:"category_id,omitempty"`
			LimitMinor int64  `json:"limit_minor"`
		} `json:"lines"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.LimitMinor < 0 {
		writeError(w, r, domain.ErrValidation("预算总额不能为负").
			WithField("/limit_minor", "NEGATIVE", "总额须为非负"))
		return
	}
	// 分类额度总和不能超过总额
	var lineSum int64
	for _, l := range in.Lines {
		if l.LimitMinor < 0 {
			writeError(w, r, domain.ErrValidation("分类额度不能为负").
				WithField("/lines", "NEGATIVE", "分类额度须为非负"))
			return
		}
		lineSum += l.LimitMinor
	}
	if lineSum > in.LimitMinor {
		writeError(w, r, domain.NewError(domain.CodeBudgetOverflow,
			"分类额度总和超过预算总额").
			WithLimit("/lines", "BUDGET_OVERFLOW", "分类合计须不超过总额", in.LimitMinor))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var current int64
	err := tx.QueryRow(r.Context(),
		`SELECT version FROM budgets WHERE book_id = ? AND period_month = ? FOR UPDATE`,
		c.BookID, month).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取预算失败"))
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		current = 0 // 首建版本 0
	}
	if current != expected {
		writeError(w, r, domain.ErrVersionConflict("预算已被更新，请核对后重试", current))
		return
	}

	newVersion := current + 1
	budgetID := store.NewID("bdg")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO budgets (id, book_id, period_month, limit_minor, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (book_id, period_month) DO UPDATE
		   SET limit_minor = EXCLUDED.limit_minor, version = EXCLUDED.version`,
		budgetID, c.BookID, month, in.LimitMinor, newVersion, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存预算失败"))
		return
	}
	// 取实际 budget_id（可能因冲突复用旧行）
	if err := tx.QueryRow(r.Context(),
		`SELECT id FROM budgets WHERE book_id = ? AND period_month = ?`,
		c.BookID, month).Scan(&budgetID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取预算失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM budget_lines WHERE budget_id = ?`, budgetID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "清理分类额度失败"))
		return
	}
	for _, l := range in.Lines {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO budget_lines (id, budget_id, category_id, limit_minor, version)
			 VALUES (?, ?, ?, ?, 1)`,
			store.NewID("bdl"), budgetID, nullStr(l.CategoryID), l.LimitMinor); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "保存分类额度失败"))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	lines := []map[string]any{}
	for _, l := range in.Lines {
		m := map[string]any{"limit_minor": l.LimitMinor}
		if l.CategoryID != "" {
			m["category_id"] = l.CategoryID
		}
		lines = append(lines, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"month": month, "limit_minor": in.LimitMinor,
		"lines": lines, "version": newVersion,
	})
}

// monthNetExpense 计算区间净消费。
//
// 契约：净消费为有效支出和首次发生的利费扣退款及报销，
// 排除借还本金、内部转账、结算和资金预留。
func (s *Server) monthNetExpense(r *http.Request, c service.Context,
	start, end time.Time) (int64, *domain.AppError) {

	var net int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(net_minor), 0) FROM daily_expenses
		 WHERE book_id = ? AND day >= ? AND day < ?`),
		c.BookID, store.FormatDate(start), store.FormatDate(end)).Scan(&net)
	if err != nil {
		return 0, domain.NewError(domain.CodeTemporary, "计算净消费失败")
	}
	return net, nil
}

// ---- 周期账单与日历 ----

func (s *Server) listSchedules(w http.ResponseWriter, r *http.Request) {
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
	query := `SELECT id, name, kind, frequency, anchor_day, amount_minor,
	                 account_id, category_id, active, version
	            FROM schedules WHERE book_id = ?`
	args := []any{c.BookID}
	if v := r.URL.Query().Get("active"); v == "true" {
		query += ` AND active = true`
	} else if v == "false" {
		query += ` AND active = false`
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取周期规则失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, kind, frequency string
		var anchorDay sql.NullInt64
		var amount, version int64
		var accountID, categoryID sql.NullString
		var active bool
		if err := rows.Scan(&id, &name, &kind, &frequency, &anchorDay, &amount,
			&accountID, &categoryID, &active, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取周期规则失败"))
			return
		}
		m := map[string]any{
			"id": id, "name": name, "kind": kind, "frequency": frequency,
			"amount_minor": amount, "active": active, "version": version,
		}
		if anchorDay.Valid {
			m["anchor_day"] = anchorDay.Int64
		}
		if accountID.Valid {
			m["account_id"] = accountID.String
		}
		if categoryID.Valid {
			m["category_id"] = categoryID.String
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createSchedule(w http.ResponseWriter, r *http.Request) {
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
		Name        string `json:"name"`
		Kind        string `json:"kind,omitempty"`
		Frequency   string `json:"frequency"`
		AnchorDay   int    `json:"anchor_day,omitempty"`
		AmountMinor int64  `json:"amount_minor"`
		AccountID   string `json:"account_id,omitempty"`
		CategoryID  string `json:"category_id,omitempty"`
		StartOn     string `json:"start_on,omitempty"`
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
	if in.Frequency != "monthly" && in.Frequency != "weekly" &&
		in.Frequency != "yearly" && in.Frequency != "once" {
		writeError(w, r, domain.ErrValidation("frequency 取值不合法").
			WithField("/frequency", "ENUM", "frequency 须为 monthly、weekly、yearly 或 once"))
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("金额必须为正整数分").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}
	if in.Kind == "" {
		in.Kind = "expense"
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	ruleID := store.NewID("sch")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO schedules (id, book_id, name, kind, frequency, anchor_day,
		                        amount_minor, account_id, category_id, active, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, true, 1, ?)`,
		ruleID, c.BookID, in.Name, in.Kind, in.Frequency, nullInt(in.AnchorDay),
		in.AmountMinor, nullStr(in.AccountID), nullStr(in.CategoryID), store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建周期规则失败"))
		return
	}

	// 保存规则并生成待办，不提前入账
	// 验收 T12：31 日周期账单跨 2 月和 3 月，2 月取实际月末，3 月回到 31 日
	loc := c.Loc()
	startOn := store.Now().In(loc)
	if in.StartOn != "" {
		if d, err := store.ParseDate(in.StartOn); err == nil {
			startOn = d
		}
	}
	anchor := in.AnchorDay
	if anchor == 0 {
		anchor = startOn.Day()
	}
	generated := 0
	for i := 0; i < 3; i++ {
		var due time.Time
		switch in.Frequency {
		case "monthly":
			due = addMonthsDate(time.Date(startOn.Year(), startOn.Month(), anchor, 0, 0, 0, 0, loc), i)
		case "weekly":
			due = startOn.AddDate(0, 0, 7*i)
		case "yearly":
			due = startOn.AddDate(i, 0, 0)
		case "once":
			if i > 0 {
				continue
			}
			due = startOn
		}
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO occurrences (id, book_id, rule_id, due_date, amount_minor,
			                          remaining_minor, state, version, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, 'pending', 1, ?)
			 ON CONFLICT (book_id, rule_id, due_date) DO NOTHING`,
			store.NewID("occ"), c.BookID, ruleID, due, in.AmountMinor,
			in.AmountMinor, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "生成待办失败"))
			return
		}
		generated++
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": ruleID, "name": in.Name, "kind": in.Kind,
		"frequency": in.Frequency, "anchor_day": anchor,
		"amount_minor": in.AmountMinor, "active": true, "version": 1,
		"generated_occurrences": generated,
	})
}

func (s *Server) replaceSchedule(w http.ResponseWriter, r *http.Request) {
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
		AmountMinor *int64  `json:"amount_minor,omitempty"`
		AnchorDay   *int    `json:"anchor_day,omitempty"`
		Active      *bool   `json:"active,omitempty"`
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

	ruleID := PathParam(r, "schedule_id")
	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM schedules WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, ruleID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("周期规则不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("周期规则已被更新，请核对后重试", version))
		return
	}

	if in.Name != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE schedules SET name = ? WHERE book_id = ? AND id = ?`,
			*in.Name, c.BookID, ruleID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新名称失败"))
			return
		}
	}
	if in.AmountMinor != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE schedules SET amount_minor = ? WHERE book_id = ? AND id = ?`,
			*in.AmountMinor, c.BookID, ruleID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新金额失败"))
			return
		}
	}
	if in.AnchorDay != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE schedules SET anchor_day = ? WHERE book_id = ? AND id = ?`,
			*in.AnchorDay, c.BookID, ruleID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新锚点日失败"))
			return
		}
	}
	if in.Active != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE schedules SET active = ? WHERE book_id = ? AND id = ?`,
			*in.Active, c.BookID, ruleID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新启用状态失败"))
			return
		}
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE schedules SET version = version + 1 WHERE book_id = ? AND id = ?`,
		c.BookID, ruleID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新版本失败"))
		return
	}
	// 只调整未核销的未来项目
	if in.Active != nil && !*in.Active {
		if _, err := tx.Exec(r.Context(),
			`UPDATE occurrences SET state = 'skipped', version = version + 1
			  WHERE book_id = ? AND rule_id = ? AND state = 'pending' AND due_date > ?`,
			c.BookID, ruleID, store.Now().In(c.Loc())); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "停止生成失败"))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": ruleID, "version": version + 1,
	})
}

func (s *Server) listOccurrences(w http.ResponseWriter, r *http.Request) {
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
	from, err := store.ParseDate(q.Get("from"))
	if err != nil {
		writeError(w, r, domain.ErrValidation("from 必填且须为 YYYY-MM-DD").
			WithField("from", "REQUIRED", "from 必填"))
		return
	}
	to, err := store.ParseDate(q.Get("to"))
	if err != nil {
		writeError(w, r, domain.ErrValidation("to 必填且须为 YYYY-MM-DD").
			WithField("to", "REQUIRED", "to 必填"))
		return
	}

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, rule_id, debt_due_id, due_date, amount_minor, remaining_minor,
		        state, version
		   FROM occurrences WHERE book_id = ? AND due_date >= ? AND due_date < ?
		  ORDER BY due_date, id LIMIT ?`),
		c.BookID, from, to, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取日历失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, state string
		var ruleID, debtDueID sql.NullString
		var dueDate time.Time
		var amount, remaining, version int64
		if err := rows.Scan(&id, &ruleID, &debtDueID, &dueDate, &amount,
			&remaining, &state, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取日历失败"))
			return
		}
		m := map[string]any{
			"id": id, "due_date": store.FormatDate(dueDate),
			"amount_minor": amount, "remaining_minor": remaining,
			"state": state, "version": version,
		}
		if ruleID.Valid {
			m["rule_id"] = ruleID.String
		}
		// due_id 非空时只能用还款流水核销
		if debtDueID.Valid {
			m["debt_due_id"] = debtDueID.String
			m["repayment_only"] = true
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) matchOccurrence(w http.ResponseWriter, r *http.Request) {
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
			WithField("/entry_id", "REQUIRED", "须指定核销流水"))
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("核销金额必须为正").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	occID := PathParam(r, "occurrence_id")
	var amount, remaining, version int64
	var debtDueID sql.NullString
	var state string
	if err := tx.QueryRow(r.Context(),
		`SELECT amount_minor, remaining_minor, debt_due_id, state, version
		   FROM occurrences WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, occID).Scan(&amount, &remaining, &debtDueID, &state, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("待办不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("待办已被更新，请核对后重试", version))
		return
	}
	// 核销金额不超过实例未分配额，允许部分履行
	if in.AmountMinor > remaining {
		writeError(w, r, domain.ErrValidation("核销金额超过待办剩余金额").
			WithLimit("/amount_minor", "EXCEEDS", "超过剩余金额", remaining))
		return
	}

	// due_id 非空时只能用还款流水核销
	var entryKind string
	if err := tx.QueryRow(r.Context(),
		`SELECT kind FROM entries WHERE book_id = ? AND id = ?`,
		c.BookID, in.EntryID).Scan(&entryKind); err != nil {
		writeError(w, r, domain.ErrNotVisible("核销流水不存在"))
		return
	}
	if debtDueID.Valid && entryKind != "repayment" {
		writeError(w, r, domain.ErrValidation("真实债务只能用还款流水核销").
			WithField("/entry_id", "REPAYMENT_ONLY", "该待办关联债务期次"))
		return
	}

	newRemaining := remaining - in.AmountMinor
	newState := "partial"
	if newRemaining <= 0 {
		newState = "matched"
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE occurrences SET remaining_minor = ?, state = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		newRemaining, newState, c.BookID, occID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "核销失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": occID, "amount_minor": amount, "remaining_minor": newRemaining,
		"state": newState, "version": version + 1,
	})
}

func (s *Server) skipOccurrence(w http.ResponseWriter, r *http.Request) {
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

	occID := PathParam(r, "occurrence_id")
	var version int64
	var debtDueID sql.NullString
	var state string
	if err := tx.QueryRow(r.Context(),
		`SELECT debt_due_id, state, version FROM occurrences
		  WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, occID).Scan(&debtDueID, &state, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("待办不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("待办已被更新，请核对后重试", version))
		return
	}
	// 不得跳过真实债务
	if debtDueID.Valid {
		writeError(w, r, domain.ErrValidation("真实债务不能跳过").
			WithField("", "REAL_DEBT", "关联债务期次的待办不可跳过"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE occurrences SET state = 'skipped', version = version + 1
		  WHERE book_id = ? AND id = ?`, c.BookID, occID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "跳过失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": occID, "state": "skipped", "version": version + 1,
	})
}

// ---- 报表 ----

func (s *Server) spendingReport(w http.ResponseWriter, r *http.Request) {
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
	q := r.URL.Query()
	loc := c.Loc()
	from, err := store.ParseDate(q.Get("from"))
	if err != nil {
		writeError(w, r, domain.ErrValidation("from 必填且须为 YYYY-MM-DD").
			WithField("from", "REQUIRED", "from 必填"))
		return
	}
	to, err := store.ParseDate(q.Get("to"))
	if err != nil {
		writeError(w, r, domain.ErrValidation("to 必填且须为 YYYY-MM-DD").
			WithField("to", "REQUIRED", "to 必填"))
		return
	}
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc)
	groupBy := q.Get("group_by")
	if groupBy == "" {
		groupBy = "category"
	}
	switch groupBy {
	case "category", "merchant", "tag", "day", "month", "member":
	default:
		writeError(w, r, domain.ErrValidation("group_by 取值不合法").
			WithField("group_by", "ENUM", "group_by 须为 category、merchant、tag、day、month 或 member"))
		return
	}

	net, appErr := s.monthNetExpense(r, c, start, end)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var income int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(r.amount_minor), 0)
		   FROM entry_revisions r
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		  WHERE r.book_id = ? AND e.status = 'posted' AND e.kind = 'income'
		    AND r.occurred_at >= ? AND r.occurred_at < ?
		    AND r.revision = e.current_version`),
		c.BookID, start.UTC(), end.UTC()).Scan(&income)

	// 分组：先各自聚合，避免多条关联把一笔流水乘多次
	groups := []map[string]any{}
	groupQuery := ""
	switch groupBy {
	case "category":
		groupQuery = `SELECT COALESCE(r.category_id, ''), COALESCE(cat.name, '未分类'),
		                     SUM(CASE WHEN e.kind = 'expense' THEN r.amount_minor
		                              ELSE -r.amount_minor END)
		                FROM entry_revisions r
		                JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		                LEFT JOIN categories cat ON cat.id = r.category_id AND cat.book_id = r.book_id
		               WHERE r.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense', 'refund', 'reimbursement')
		                 AND r.occurred_at >= ? AND r.occurred_at < ?
		                 AND r.revision = e.current_version
		               GROUP BY r.category_id, cat.name
		               ORDER BY 3 DESC`
	case "merchant":
		groupQuery = `SELECT r.merchant, r.merchant,
		                     SUM(CASE WHEN e.kind = 'expense' THEN r.amount_minor
		                              ELSE -r.amount_minor END)
		                FROM entry_revisions r
		                JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		               WHERE r.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense', 'refund', 'reimbursement')
		                 AND r.occurred_at >= ? AND r.occurred_at < ?
		                 AND r.revision = e.current_version
		               GROUP BY r.merchant ORDER BY 3 DESC`
	case "day":
		groupQuery = `SELECT to_char(r.occurred_at, 'YYYY-MM-DD'), to_char(r.occurred_at, 'YYYY-MM-DD'),
		                     SUM(CASE WHEN e.kind = 'expense' THEN r.amount_minor
		                              ELSE -r.amount_minor END)
		                FROM entry_revisions r
		                JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		               WHERE r.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense', 'refund', 'reimbursement')
		                 AND r.occurred_at >= ? AND r.occurred_at < ?
		                 AND r.revision = e.current_version
		               GROUP BY 1 ORDER BY 1 DESC`
	case "month":
		groupQuery = `SELECT to_char(r.occurred_at, 'YYYY-MM'), to_char(r.occurred_at, 'YYYY-MM'),
		                     SUM(CASE WHEN e.kind = 'expense' THEN r.amount_minor
		                              ELSE -r.amount_minor END)
		                FROM entry_revisions r
		                JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		               WHERE r.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense', 'refund', 'reimbursement')
		                 AND r.occurred_at >= ? AND r.occurred_at < ?
		                 AND r.revision = e.current_version
		               GROUP BY 1 ORDER BY 1 DESC`
	case "member":
		groupQuery = `SELECT COALESCE(sp.member_id, ''), COALESCE(u.display_name, ''),
		                     SUM(sp.share_minor)
		                FROM splits sp
		                JOIN entry_revisions r ON r.id = sp.revision_id
		                JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		                LEFT JOIN members m ON m.id = sp.member_id AND m.book_id = sp.book_id
		                LEFT JOIN users u ON u.id = m.user_id
		               WHERE sp.book_id = ? AND e.status = 'posted'
		                 AND r.occurred_at >= ? AND r.occurred_at < ?
		                 AND r.revision = e.current_version
		               GROUP BY sp.member_id, u.display_name ORDER BY 3 DESC`
	case "tag":
		groupQuery = `SELECT t.tag, t.tag, SUM(r.amount_minor)
		                FROM entry_tags t
		                JOIN entry_revisions r ON r.entry_id = t.entry_id AND r.book_id = t.book_id
		                JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		               WHERE t.book_id = ? AND e.status = 'posted'
		                 AND e.kind IN ('expense', 'refund', 'reimbursement')
		                 AND r.occurred_at >= ? AND r.occurred_at < ?
		                 AND r.revision = e.current_version
		               GROUP BY t.tag ORDER BY 3 DESC`
	}

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(groupQuery),
		c.BookID, start.UTC(), end.UTC())
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var key, label string
			var amount int64
			if err := rows.Scan(&key, &label, &amount); err == nil {
				groups = append(groups, map[string]any{
					"key": key, "label": label, "net_expense_minor": amount,
					// 分组返回明细筛选键
					"filter": map[string]any{"group_by": groupBy, "key": key},
				})
			}
		}
	}

	out := map[string]any{
		"from": q.Get("from"), "to": q.Get("to"),
		"net_expense_minor": net,
		"income_minor":      income,
		"group_by":          groupBy,
		"groups":            groups,
		"report_id":         store.NewID("rpt"),
	}
	// 可同比较等长时间段
	if q.Get("compare") == "true" {
		span := end.Sub(start)
		prevStart := start.Add(-span)
		prevEnd := start
		prevNet, appErr := s.monthNetExpense(r, c, prevStart, prevEnd)
		if appErr == nil {
			out["compare"] = map[string]any{
				"from":              store.FormatDate(prevStart),
				"to":                store.FormatDate(prevEnd),
				"net_expense_minor": prevNet,
				"change_minor":      net - prevNet,
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// monthlyAverage 计算月均总消费。
//
// 契约：仅完整自然月的月净消费算术平均，最后按分四舍五入。排除当月。
// 没有完整月省略均值，未知月不按零计。
func (s *Server) monthlyAverage(w http.ResponseWriter, r *http.Request) {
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
	q := r.URL.Query()
	window := 3
	if v := q.Get("window"); v != "" {
		n := 0
		for _, ch := range v {
			if ch < '0' || ch > '9' {
				writeError(w, r, domain.ErrValidation("window 须为正整数").
					WithField("window", "FORMAT", "window 须为整数"))
				return
			}
			n = n*10 + int(ch-'0')
		}
		if n < 1 || n > 120 {
			writeError(w, r, domain.ErrValidation("window 须在 1–120 之间").
				WithField("window", "RANGE", "window 超出范围"))
			return
		}
		window = n
	}
	loc := c.Loc()
	asOf := store.Now().In(loc)
	if v := q.Get("as_of"); v != "" {
		d, err := store.ParseDate(v)
		if err != nil {
			writeError(w, r, domain.ErrValidation("as_of 须为 YYYY-MM-DD").
				WithField("as_of", "FORMAT", "日期格式错误"))
			return
		}
		asOf = d
	}

	// 当前未结束的月份单列，不混入均值
	currentMonthStart := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, loc)

	months := []map[string]any{}
	var sum int64
	included := 0
	excluded := []map[string]any{}

	// 一次读取窗口内的日汇总和覆盖状态，空月也须返回。
	rows, err := s.DB.QueryContext(r.Context(), `WITH periods AS (
	    SELECT to_char($2::date - n * interval '1 month', 'YYYY-MM') AS month
	    FROM generate_series(1, $3::int) n
	), totals AS (
	    SELECT to_char(day,'YYYY-MM') AS month, sum(net_minor) AS net
	    FROM daily_expenses WHERE book_id=$1 AND day >= $4 AND day < $2 GROUP BY 1
	)
	SELECT p.month, COALESCE(s.coverage,''), COALESCE(t.net,0)
	FROM periods p LEFT JOIN totals t ON t.month=p.month
	LEFT JOIN month_stats s ON s.month=p.month AND s.book_id=$1 AND s.owner_scope=''
	ORDER BY p.month DESC`, c.BookID, store.FormatDate(currentMonthStart), window, store.FormatDate(currentMonthStart.AddDate(0, -window, 0)))
	if err != nil {
		writeError(w, r, unavailable())
		return
	}
	defer rows.Close()
	for rows.Next() {
		var monthKey, coverage string
		var net int64
		if err := rows.Scan(&monthKey, &coverage, &net); err != nil {
			writeError(w, r, unavailable())
			return
		}

		// 空白未知月份不放入分母
		if coverage == "missing" {
			excluded = append(excluded, map[string]any{
				"month": monthKey, "reason": "MISSING",
			})
			months = append(months, map[string]any{
				"month": monthKey, "net_expense_minor": net, "included": false,
			})
			continue
		}
		// 确认实际为零的月份计 0，纳入分母
		if net == 0 && coverage != "confirmed_zero" && coverage != "complete" {
			excluded = append(excluded, map[string]any{
				"month": monthKey, "reason": "UNKNOWN_ZERO",
			})
			months = append(months, map[string]any{
				"month": monthKey, "net_expense_minor": net, "included": false,
			})
			continue
		}
		sum += net
		included++
		months = append(months, map[string]any{
			"month": monthKey, "net_expense_minor": net, "included": true,
		})
	}

	if rows.Err() != nil {
		writeError(w, r, unavailable())
		return
	}
	out := map[string]any{
		"window":         window,
		"as_of":          store.FormatDate(asOf),
		"months":         months,
		"included_count": included,
		"excluded":       excluded,
		"input_version":  "book_" + c.BookID,
	}
	if included > 0 {
		// 分值累加后最后四舍五入到分
		out["average_minor"] = domain.RoundHalfUpDiv(sum, int64(included))
		out["sum_minor"] = sum
	}
	// 没有完整月时省略均值
	switch {
	case included == 0:
		out["note"] = "暂缺完整月份"
	case included == 1:
		out["note"] = "单月参考"
	case included == 2:
		out["note"] = "初步估算"
	default:
		out["note"] = "趋势"
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) setMonthCoverage(w http.ResponseWriter, r *http.Request) {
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
	month := PathParam(r, "month")
	y, m, err := store.ParseMonth(month)
	if err != nil {
		writeError(w, r, domain.ErrValidation("month 须为 YYYY-MM").
			WithField("month", "FORMAT", "月份格式错误"))
		return
	}
	var in struct {
		State  string `json:"state"`
		Reason string `json:"reason"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 契约枚举：complete|missing|review
	var coverage string
	switch in.State {
	case "complete":
		coverage = "complete"
	case "missing":
		coverage = "missing"
	case "review":
		coverage = "pending_review"
	default:
		writeError(w, r, domain.ErrValidation("state 须为 complete、missing 或 review").
			WithField("/state", "ENUM", "state 取值不合法"))
		return
	}

	loc := c.Loc()
	start := time.Date(y, m, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 1, 0)
	net, appErr := s.monthNetExpense(r, c, start, end)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 零消费须本人确认
	if net == 0 && coverage == "complete" && in.Reason == "" {
		writeError(w, r, domain.ErrValidation("确认整月零消费必须填写原因").
			WithField("/reason", "REQUIRED", "零消费须本人确认"))
		return
	}

	var current int64
	err = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM month_stats WHERE book_id = ? AND owner_scope = '' AND month = ? FOR UPDATE`),
		c.BookID, month).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取覆盖情况失败"))
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		current = 0
	}
	if current != expected {
		writeError(w, r, domain.ErrVersionConflict("覆盖情况已被更新，请核对后重试", current))
		return
	}
	newVersion := current + 1
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`INSERT INTO month_stats (id, book_id, owner_scope, month, net_expense_minor,
		                          coverage, input_version, updated_at)
		 VALUES (?, ?, '', ?, ?, ?, ?, ?)
		 ON CONFLICT (book_id, owner_scope, month) DO UPDATE
		   SET coverage = EXCLUDED.coverage, net_expense_minor = EXCLUDED.net_expense_minor,
		       version = month_stats.version + 1, updated_at = EXCLUDED.updated_at`),
		store.NewID("mst"), c.BookID, month, net, coverage, "book_"+c.BookID, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存覆盖情况失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"month": month, "state": in.State, "net_expense_minor": net,
		"reason": in.Reason, "version": newVersion,
	})
}

func (s *Server) cashForecast(w http.ResponseWriter, r *http.Request) {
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
	if !c.IsPersonal() {
		writeError(w, r, domain.ErrScopeDenied("现金预测仅个人本"))
		return
	}
	q := r.URL.Query()
	loc := c.Loc()
	from, err := store.ParseDate(q.Get("from"))
	if err != nil {
		writeError(w, r, domain.ErrValidation("from 必填且须为 YYYY-MM-DD").
			WithField("from", "REQUIRED", "from 必填"))
		return
	}
	to, err := store.ParseDate(q.Get("to"))
	if err != nil {
		writeError(w, r, domain.ErrValidation("to 必填且须为 YYYY-MM-DD").
			WithField("to", "REQUIRED", "to 必填"))
		return
	}
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc)
	// 最多 366 天
	if end.Sub(start) > 366*24*time.Hour {
		writeError(w, r, domain.ErrValidation("预测区间最多 366 天").
			WithField("to", "RANGE", "区间超出上限"))
		return
	}

	// 期初自由现金：勾选账户余额 − 已绑定预留
	var balance int64
	missing := []string{}
	err = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(COALESCE(a.baseline_minor, 0) + COALESCE(mv.total, 0)), 0),
		        COUNT(*) FILTER (WHERE a.baseline_minor IS NULL)
		   FROM accounts a
		   LEFT JOIN (
		       SELECT m.account_id, SUM(m.delta_minor) AS total
		         FROM movements m
		         JOIN entry_revisions r ON r.id = m.revision_id
		         JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		        WHERE m.book_id = ? AND e.status <> 'voided'
		         AND m.effective_at <= ?
		        GROUP BY m.account_id
		   ) mv ON mv.account_id = a.id
		  WHERE a.book_id = ? AND a.class = 'ordinary'
		    AND a.include_in_forecast = true AND a.archived_at IS NULL`),
		c.BookID, start.UTC(), c.BookID).Scan(&balance, new(int))
	if err != nil {
		balance = 0
	}
	// 缺少余额时列缺项
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, name FROM accounts
		  WHERE book_id = ? AND class = 'ordinary' AND include_in_forecast = true
		    AND archived_at IS NULL AND baseline_minor IS NULL`),
		c.BookID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err == nil {
				missing = append(missing, id)
			}
		}
	}

	var reserved int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(reserved_minor), 0) FROM reservations WHERE book_id = ?`),
		c.BookID).Scan(&reserved)
	free := balance - reserved

	// 未来真实扣款：未清期次与待缴实例去重
	type dueItem struct {
		date   time.Time
		amount int64
	}
	dueMap := map[string]dueItem{}
	dues, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT due_on, SUM(principal_minor + interest_minor + fee_minor
		                    - paid_principal_minor - paid_interest_minor - paid_fee_minor)
		   FROM debt_dues
		  WHERE book_id = ? AND due_on >= ? AND due_on < ?
		    AND state IN ('future', 'open', 'partial', 'overdue')
		  GROUP BY due_on`), c.BookID, start, end)
	if err == nil {
		defer dues.Close()
		for dues.Next() {
			var d time.Time
			var amt int64
			if err := dues.Scan(&d, &amt); err == nil && amt > 0 {
				dueMap["due:"+store.FormatDate(d)] = dueItem{date: d, amount: amt}
			}
		}
	}
	occs, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT due_date, SUM(remaining_minor) FROM occurrences
		  WHERE book_id = ? AND due_date >= ? AND due_date < ?
		    AND state IN ('pending', 'partial') AND debt_due_id IS NULL
		  GROUP BY due_date`), c.BookID, start, end)
	if err == nil {
		defer occs.Close()
		for occs.Next() {
			var d time.Time
			var amt int64
			if err := occs.Scan(&d, &amt); err == nil && amt > 0 {
				key := "occ:" + store.FormatDate(d)
				if existing, ok := dueMap[key]; ok {
					existing.amount += amt
					dueMap[key] = existing
				} else {
					dueMap[key] = dueItem{date: d, amount: amt}
				}
			}
		}
	}

	days := []map[string]any{}
	running := free
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		key := store.FormatDate(d)
		var out int64
		for k, v := range dueMap {
			if store.FormatDate(v.date) == key {
				out += v.amount
				delete(dueMap, k)
			}
		}
		running -= out
		days = append(days, map[string]any{
			"date": key, "outflow_minor": out, "balance_minor": running,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"from": q.Get("from"), "to": q.Get("to"),
		"opening_free_minor": free,
		"days":               days,
		"missing":            missing,
	})
}
