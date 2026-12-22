package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/lib/pq"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// ---- 账单规则 ----

// BillingRuleInput 是契约的 BillingRule。
type BillingRuleInput struct {
	CloseDay          int    `json:"close_day"`
	Inclusive         bool   `json:"inclusive"`
	DueMode           string `json:"due_mode"`
	MonthOffset       int    `json:"month_offset"`
	DueDay            *int   `json:"due_day,omitempty"`
	DaysAfterClose    *int   `json:"days_after_close,omitempty"`
	ValidFrom         string `json:"valid_from"`
	RemindBeforeClose int    `json:"remind_before_close,omitempty"`
	MonthEndLead      int    `json:"month_end_lead,omitempty"`
	RemindBeforeDue   []int  `json:"remind_before_due,omitempty"`
	NotifyAt          string `json:"notify_at,omitempty"`
}

func (in BillingRuleInput) toDomain(loc *time.Location) (domain.BillingRule, *domain.AppError) {
	validFrom, err := store.ParseDate(in.ValidFrom)
	if err != nil {
		return domain.BillingRule{}, domain.ErrValidation("valid_from 须为 YYYY-MM-DD").
			WithField("/valid_from", "FORMAT", "日期格式错误")
	}
	r := domain.BillingRule{
		CloseDay:          in.CloseDay,
		Inclusive:         in.Inclusive,
		DueMode:           in.DueMode,
		MonthOffset:       in.MonthOffset,
		ValidFrom:         validFrom,
		RemindBeforeClose: in.RemindBeforeClose,
		MonthEndLead:      in.MonthEndLead,
		RemindBeforeDue:   in.RemindBeforeDue,
		NotifyAt:          in.NotifyAt,
	}
	if in.DueDay != nil {
		r.DueDay = *in.DueDay
	}
	if in.DaysAfterClose != nil {
		r.DaysAfterClose = *in.DaysAfterClose
	}
	return r, nil
}

func periodView(p domain.Period) map[string]any {
	reminders := make([]string, 0, len(p.ReminderDates))
	for _, d := range p.ReminderDates {
		reminders = append(reminders, store.FormatDate(d))
	}
	return map[string]any{
		"start":          store.FormatDate(p.Start),
		"end_exclusive":  store.FormatDate(p.EndExclusive),
		"close_date":     store.FormatDate(p.CloseDate),
		"due_date":       store.FormatDate(p.DueDate),
		"reminder_dates": reminders,
	}
}

func (s *Server) previewBillingRule(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账单规则仅个人本"))
		return
	}
	var in BillingRuleInput
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	loc := c.Loc()
	rule, appErr := in.toDomain(loc)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 以新规则模拟三期，不改账单
	periods, err := rule.NextPeriods(store.Now().In(loc), 3, loc)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeInvalidBillCycle,
			"账单周期配置无法产生合法账期").
			WithField("", "INVALID_CYCLE", err.Error()))
		return
	}
	views := make([]map[string]any, 0, len(periods))
	for _, p := range periods {
		views = append(views, periodView(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"account_id": PathParam(r, "account_id"),
		"version":    0,
		"rule":       in,
		"periods":    views,
	})
}

func (s *Server) getBillingRule(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账单规则仅个人本"))
		return
	}
	accountID := PathParam(r, "account_id")
	var closeDay int
	var inclusive bool
	var dueMode string
	var monthOffset int
	var dueDay, daysAfter sql.NullInt64
	var validFrom time.Time
	var remindBeforeClose, monthEndLead int
	var remindBeforeDue, notifyAt string
	var version int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT close_day, inclusive, due_mode, month_offset, due_day, days_after_close,
		        valid_from, remind_before_close, month_end_lead, remind_before_due,
		        notify_at, version
		   FROM billing_rules WHERE book_id = ? AND account_id = ?
		  ORDER BY valid_from DESC LIMIT 1`),
		c.BookID, accountID).
		Scan(&closeDay, &inclusive, &dueMode, &monthOffset, &dueDay, &daysAfter,
			&validFrom, &remindBeforeClose, &monthEndLead, &remindBeforeDue,
			&notifyAt, &version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// 尚未配置使用 404
			writeError(w, r, domain.ErrNotVisible("尚未配置账单规则"))
			return
		}
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账单规则失败"))
		return
	}

	loc := c.Loc()
	rule := domain.BillingRule{
		CloseDay: closeDay, Inclusive: inclusive, DueMode: dueMode,
		MonthOffset: monthOffset, ValidFrom: validFrom,
		RemindBeforeClose: remindBeforeClose, MonthEndLead: monthEndLead,
		NotifyAt: notifyAt,
	}
	if dueDay.Valid {
		rule.DueDay = int(dueDay.Int64)
	}
	if daysAfter.Valid {
		rule.DaysAfterClose = int(daysAfter.Int64)
	}
	_ = unmarshalJSONInto(remindBeforeDue, &rule.RemindBeforeDue)

	periods, err := rule.NextPeriods(store.Now().In(loc), 3, loc)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeInvalidBillCycle, "账单周期配置异常"))
		return
	}
	views := make([]map[string]any, 0, len(periods))
	for _, p := range periods {
		views = append(views, periodView(p))
	}
	ruleView := map[string]any{
		"close_day": closeDay, "inclusive": inclusive, "due_mode": dueMode,
		"month_offset": monthOffset, "valid_from": store.FormatDate(validFrom),
		"remind_before_close": remindBeforeClose, "month_end_lead": monthEndLead,
		"remind_before_due": rule.RemindBeforeDue, "notify_at": notifyAt,
	}
	if dueDay.Valid {
		ruleView["due_day"] = dueDay.Int64
	}
	if daysAfter.Valid {
		ruleView["days_after_close"] = daysAfter.Int64
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"account_id": accountID, "version": version,
		"rule": ruleView, "periods": views,
	})
}

func (s *Server) setBillingRule(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账单规则仅个人本"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in BillingRuleInput
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	loc := c.Loc()
	rule, appErr := in.toDomain(loc)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	periods, err := rule.NextPeriods(store.Now().In(loc), 3, loc)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeInvalidBillCycle,
			"账单周期配置无法产生合法账期").
			WithField("", "INVALID_CYCLE", err.Error()))
		return
	}

	accountID := PathParam(r, "account_id")

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 首建版本 0
	var current int64
	err = tx.QueryRow(r.Context(),
		`SELECT version FROM billing_rules WHERE book_id = ? AND account_id = ?
		  ORDER BY valid_from DESC LIMIT 1 FOR UPDATE`,
		c.BookID, accountID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账单规则失败"))
		return
	}
	if err != nil {
		current = 0
	}
	if current != expected {
		writeError(w, r, domain.ErrVersionConflict("账单规则已被更新，请核对后重试", current))
		return
	}

	// 按生效日替换未锁定账期和提醒
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM billing_rules WHERE book_id = ? AND account_id = ? AND valid_from >= ?`,
		c.BookID, accountID, rule.ValidFrom); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "替换旧规则失败"))
		return
	}
	newVersion := current + 1
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO billing_rules (id, book_id, account_id, close_day, inclusive, due_mode,
		                            month_offset, due_day, days_after_close,
		                            remind_before_close, month_end_lead, remind_before_due,
		                            notify_at, valid_from, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		store.NewID("bil"), c.BookID, accountID, rule.CloseDay, rule.Inclusive,
		rule.DueMode, rule.MonthOffset, nullInt(rule.DueDay), nullInt(rule.DaysAfterClose),
		rule.RemindBeforeClose, rule.MonthEndLead, marshalJSONString(rule.RemindBeforeDue),
		rule.NotifyAt, rule.ValidFrom, newVersion, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存账单规则失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	views := make([]map[string]any, 0, len(periods))
	for _, p := range periods {
		views = append(views, periodView(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"account_id": accountID, "version": newVersion,
		"rule": in, "periods": views,
	})
}

// ---- 账单与期次 ----

func (s *Server) listStatements(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账单仅个人本"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	accountID := PathParam(r, "account_id")
	q := r.URL.Query()
	query := `SELECT id, period_start, period_end, close_date, due_date, total_minor,
	                 minimum_minor, paid_minor, financed_minor, state, version
	            FROM statements WHERE book_id = ? AND account_id = ?`
	args := []any{c.BookID, accountID}
	// 月份按出账月过滤
	if v := q.Get("month"); v != "" {
		if _, _, err := store.ParseMonth(v); err != nil {
			writeError(w, r, domain.ErrValidation("month 须为 YYYY-MM").
				WithField("month", "FORMAT", "月份格式错误"))
			return
		}
		query += ` AND to_char(close_date, 'YYYY-MM') = ?`
		args = append(args, v)
	}
	if v := q.Get("state"); v != "" {
		query += ` AND state = ?`
		args = append(args, v)
	}
	query += ` ORDER BY close_date DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账单失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, state string
		var periodStart, periodEnd, closeDate, dueDate time.Time
		var total, minimum, paid, financed, version int64
		if err := rows.Scan(&id, &periodStart, &periodEnd, &closeDate, &dueDate,
			&total, &minimum, &paid, &financed, &state, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账单失败"))
			return
		}
		items = append(items, map[string]any{
			"id": id, "account_id": accountID,
			"period_start": store.FormatDate(periodStart),
			"period_end":   store.FormatDate(periodEnd),
			"close_date":   store.FormatDate(closeDate),
			"due_date":     store.FormatDate(dueDate),
			"total_minor":  total, "minimum_minor": minimum,
			"paid_minor": paid, "financed_minor": financed,
			"state": state, "version": version,
		})
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listStatementEntries(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账单仅个人本"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	statementID := PathParam(r, "statement_id")
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT si.revision_id, si.amount_minor, r.entry_id
		   FROM statement_items si
		   JOIN entry_revisions r ON r.id = si.revision_id
		  WHERE si.book_id = ? AND si.statement_id = ?
		  ORDER BY r.occurred_at DESC LIMIT ?`),
		c.BookID, statementID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账单项目失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var revID, entryID string
		var amount int64
		if err := rows.Scan(&revID, &amount, &entryID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取账单项目失败"))
			return
		}
		ids = append(ids, entryID)
	}
	if rows.Err() != nil {
		writeError(w, r, unavailable())
		return
	}
	items, err := s.entryViews(r, entrySelect+` AND e.id=ANY(?::text[])`, c.BookID, pq.Array(ids))
	if err != nil {
		writeError(w, r, unavailable())
		return
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) reconcileStatement(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账单仅个人本"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		DueDate        string `json:"due_date"`
		StatementMinor int64  `json:"statement_minor"`
		MinimumMinor   *int64 `json:"minimum_minor,omitempty"`
		Reason         string `json:"reason"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Reason == "" {
		writeError(w, r, domain.ErrValidation("账单核对必须记录原因").
			WithField("/reason", "REQUIRED", "reason 必填"))
		return
	}
	dueDate, err := store.ParseDate(in.DueDate)
	if err != nil {
		writeError(w, r, domain.ErrValidation("due_date 须为 YYYY-MM-DD").
			WithField("/due_date", "FORMAT", "日期格式错误"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	statementID := PathParam(r, "statement_id")
	var version, totalMinor int64
	var accountID string
	if err := tx.QueryRow(r.Context(),
		`SELECT version, total_minor, account_id FROM statements
		  WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, statementID).Scan(&version, &totalMinor, &accountID); err != nil {
		writeError(w, r, domain.ErrNotVisible("账单不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("账单已被更新，请核对后重试", version))
		return
	}

	// 修正已出账金额、日期和最低额；未解释的差额进入待核对，不能凭空生成消费
	diff := in.StatementMinor - totalMinor
	if _, err := tx.Exec(r.Context(),
		`UPDATE statements SET due_date = ?, total_minor = ?, minimum_minor = ?,
		        version = version + 1
		  WHERE book_id = ? AND id = ?`,
		dueDate, in.StatementMinor, in.MinimumMinor, c.BookID, statementID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新账单失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "statement.reconcile", statementID, "ok",
		map[string]any{"difference_minor": diff, "reason": in.Reason}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	state := "matched"
	if diff != 0 {
		state = "pending_review"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": statementID, "account_id": accountID,
		"due_date": store.FormatDate(dueDate),
		"total_minor": in.StatementMinor, "minimum_minor": in.MinimumMinor,
		"state": state, "version": version + 1,
		"unexplained_minor": diff,
	})
}

func (s *Server) listDues(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("期次仅个人本"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	q := r.URL.Query()
	query := `SELECT id, account_id, source_type, source_id, sequence, due_on,
	                 principal_minor, interest_minor, fee_minor,
	                 paid_principal_minor, paid_interest_minor, paid_fee_minor,
	                 state, version
	            FROM debt_dues WHERE book_id = ? AND state <> 'voided'`
	args := []any{c.BookID}
	if v := q.Get("account_id"); v != "" {
		query += ` AND account_id = ?`
		args = append(args, v)
	}
	if v := q.Get("source_id"); v != "" {
		query += ` AND source_id = ?`
		args = append(args, v)
	}
	if v := q.Get("state"); v != "" {
		query += ` AND state = ?`
		args = append(args, v)
	}
	if v := q.Get("from"); v != "" {
		d, err := store.ParseDate(v)
		if err != nil {
			writeError(w, r, domain.ErrValidation("from 须为 YYYY-MM-DD").
				WithField("from", "FORMAT", "日期格式错误"))
			return
		}
		query += ` AND due_on >= ?`
		args = append(args, d)
	}
	if v := q.Get("to"); v != "" {
		d, err := store.ParseDate(v)
		if err != nil {
			writeError(w, r, domain.ErrValidation("to 须为 YYYY-MM-DD").
				WithField("to", "FORMAT", "日期格式错误"))
			return
		}
		query += ` AND due_on < ?`
		args = append(args, d)
	}
	query += ` ORDER BY due_on, id LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取期次失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, accountID, sourceType, sourceID, state string
		var sequence, principal, interest, fee, paidP, paidI, paidF, version int64
		var dueOn time.Time
		if err := rows.Scan(&id, &accountID, &sourceType, &sourceID, &sequence, &dueOn,
			&principal, &interest, &fee, &paidP, &paidI, &paidF, &state, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取期次失败"))
			return
		}
		items = append(items, dueView(id, accountID, sourceType, sourceID, sequence,
			dueOn, principal, interest, fee, paidP, paidI, paidF, state, version))
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func dueView(id, accountID, sourceType, sourceID string, sequence int64, dueOn time.Time,
	principal, interest, fee, paidP, paidI, paidF int64, state string, version int64) map[string]any {
	total := principal + interest + fee
	paid := paidP + paidI + paidF
	return map[string]any{
		"id": id, "account_id": accountID,
		"source_type": sourceType, "source_id": sourceID, "sequence": sequence,
		"due_on":            store.FormatDate(dueOn),
		"principal_minor":   principal,
		"interest_minor":    interest,
		"fee_minor":         fee,
		"total_minor":       total,
		"paid_minor":        paid,
		"remaining_minor":   total - paid,
		"state":             state,
		"version":           version,
	}
}

func (s *Server) getDue(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("期次仅个人本"))
		return
	}
	dueID := PathParam(r, "due_id")
	var id, accountID, sourceType, sourceID, state string
	var sequence, principal, interest, fee, paidP, paidI, paidF, version int64
	var dueOn time.Time
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, account_id, source_type, source_id, sequence, due_on,
		        principal_minor, interest_minor, fee_minor,
		        paid_principal_minor, paid_interest_minor, paid_fee_minor, state, version
		   FROM debt_dues WHERE book_id = ? AND id = ?`), c.BookID, dueID).
		Scan(&id, &accountID, &sourceType, &sourceID, &sequence, &dueOn,
			&principal, &interest, &fee, &paidP, &paidI, &paidF, &state, &version)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("期次不存在"))
		return
	}
	writeJSON(w, http.StatusOK, dueView(id, accountID, sourceType, sourceID, sequence,
		dueOn, principal, interest, fee, paidP, paidI, paidF, state, version))
}

// getDebtTotals 按月、年或全期统计负债。
//
// 契约：month 必传 YYYY-MM，year 必传 YYYY，all 不传 at。
// 分别汇总期间应还、实还分配和剩余。以前逾期及截至 as_of 的剩余本金不累加。
func (s *Server) getDebtTotals(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("负债统计仅个人本"))
		return
	}
	q := r.URL.Query()
	scope := q.Get("scope")
	if scope != "month" && scope != "year" && scope != "all" {
		writeError(w, r, domain.ErrValidation("scope 须为 month、year 或 all").
			WithField("scope", "ENUM", "scope 取值不合法"))
		return
	}
	at := q.Get("at")
	loc := c.Loc()

	var start, end time.Time
	switch scope {
	case "month":
		if at == "" {
			writeError(w, r, domain.ErrValidation("scope=month 时 at 必传 YYYY-MM").
				WithField("at", "REQUIRED", "月份必填"))
			return
		}
		y, m, err := store.ParseMonth(at)
		if err != nil {
			writeError(w, r, domain.ErrValidation("at 须为 YYYY-MM").
				WithField("at", "FORMAT", "月份格式错误"))
			return
		}
		start = time.Date(y, m, 1, 0, 0, 0, 0, loc)
		end = start.AddDate(0, 1, 0)
	case "year":
		if at == "" {
			writeError(w, r, domain.ErrValidation("scope=year 时 at 必传 YYYY").
				WithField("at", "REQUIRED", "年份必填"))
			return
		}
		y, err := parseYear(at)
		if err != nil {
			writeError(w, r, domain.ErrValidation("at 须为 YYYY").
				WithField("at", "FORMAT", "年份格式错误"))
			return
		}
		start = time.Date(y, time.January, 1, 0, 0, 0, 0, loc)
		end = start.AddDate(1, 0, 0)
	case "all":
		if at != "" {
			writeError(w, r, domain.ErrValidation("scope=all 时不传 at").
				WithField("at", "NOT_ALLOWED", "全期统计不传 at"))
			return
		}
		// 全期：不限定区间
		start = time.Date(1970, time.January, 1, 0, 0, 0, 0, loc)
		end = time.Date(9999, time.December, 31, 0, 0, 0, 0, loc)
	}

	query := `SELECT COALESCE(SUM(principal_minor + interest_minor + fee_minor), 0),
	                 COALESCE(SUM(principal_minor), 0),
	                 COALESCE(SUM(interest_minor), 0),
	                 COALESCE(SUM(fee_minor), 0),
	                 COALESCE(SUM(paid_principal_minor + paid_interest_minor + paid_fee_minor), 0)
	            FROM debt_dues
	           WHERE book_id = ? AND state <> 'voided'`
	args := []any{c.BookID}
	if scope != "all" {
		query += ` AND due_on >= ? AND due_on < ?`
		args = append(args, start, end)
	}
	if v := q.Get("account_id"); v != "" {
		query += ` AND account_id = ?`
		args = append(args, v)
	}

	var dueTotal, duePrincipal, dueInterest, dueFee, paidTotal int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(query), args...).
		Scan(&dueTotal, &duePrincipal, &dueInterest, &dueFee, &paidTotal); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "统计负债失败"))
		return
	}

	// 以前逾期：到期日在区间之前且未结清，单列不累加
	var overdueMinor int64
	overdueQuery := `SELECT COALESCE(SUM(principal_minor + interest_minor + fee_minor
	                                    - paid_principal_minor - paid_interest_minor - paid_fee_minor), 0)
	                   FROM debt_dues
	                  WHERE book_id = ? AND state <> 'voided' AND due_on < ?`
	overdueArgs := []any{c.BookID, start}
	if scope == "all" {
		overdueQuery = `SELECT 0`
		overdueArgs = nil
	}
	if v := q.Get("account_id"); v != "" && scope != "all" {
		overdueQuery += ` AND account_id = ?`
		overdueArgs = append(overdueArgs, v)
	}
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(overdueQuery), overdueArgs...).Scan(&overdueMinor)

	// 截至 as_of 的剩余本金：时点余额，单列不累加
	asOf := q.Get("as_of")
	var remainingPrincipal int64
	if asOf != "" {
		d, err := store.ParseDate(asOf)
		if err != nil {
			writeError(w, r, domain.ErrValidation("as_of 须为 YYYY-MM-DD").
				WithField("as_of", "FORMAT", "日期格式错误"))
			return
		}
		rpQuery := `SELECT COALESCE(SUM(principal_minor), 0) FROM debt_dues
		             WHERE book_id = ? AND state <> 'voided' AND due_on > ?`
		rpArgs := []any{c.BookID, d}
		if v := q.Get("account_id"); v != "" {
			rpQuery += ` AND account_id = ?`
			rpArgs = append(rpArgs, v)
		}
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(rpQuery), rpArgs...).Scan(&remainingPrincipal)
	}

	out := map[string]any{
		"scope":            scope,
		"due_minor":        dueTotal,
		"principal_minor":  duePrincipal,
		"interest_minor":   dueInterest,
		"fee_minor":        dueFee,
		"paid_minor":       paidTotal,
		"remaining_minor":  dueTotal - paidTotal,
		"overdue_minor":    overdueMinor,
	}
	if at != "" {
		out["at"] = at
	}
	if asOf != "" {
		out["as_of"] = asOf
		out["remaining_principal_minor"] = remainingPrincipal
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- 分期 ----

func (s *Server) previewInstallment(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("分期仅个人本"))
		return
	}
	var in struct {
		AccountID    string `json:"account_id"`
		SourceEntryID string `json:"source_entry_id,omitempty"`
		SourceStatementID string `json:"source_statement_id,omitempty"`
		FinancedMinor int64  `json:"financed_minor"`
		Terms         int64  `json:"terms"`
		FirstDueOn    string `json:"first_due_on"`
		FeeMode       string `json:"fee_mode,omitempty"`
		FeeMinor      int64  `json:"fee_minor,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.AccountID == "" {
		writeError(w, r, domain.ErrValidation("account_id 必填").
			WithField("/account_id", "REQUIRED", "账户必填"))
		return
	}
	if in.Terms <= 0 || in.Terms > 120 {
		writeError(w, r, domain.ErrValidation("terms 须在 1–120 之间").
			WithField("/terms", "RANGE", "期数不合法"))
		return
	}
	if err := domain.ValidatePositiveAmount(in.FinancedMinor); err != nil {
		writeError(w, r, domain.ErrValidation("分期本金必须为正").
			WithField("/financed_minor", "POSITIVE", "金额必须为正"))
		return
	}
	firstDueOn, err := store.ParseDate(in.FirstDueOn)
	if err != nil {
		writeError(w, r, domain.ErrValidation("first_due_on 须为 YYYY-MM-DD").
			WithField("/first_due_on", "FORMAT", "日期格式错误"))
		return
	}

	// 核对可分期本金与原单
	var available int64
	if in.SourceEntryID != "" {
		var amount int64
		if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT r.amount_minor FROM entry_revisions r
			   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
			  WHERE r.book_id = ? AND e.id = ? AND r.revision = e.current_version`),
			c.BookID, in.SourceEntryID).Scan(&amount); err != nil {
			writeError(w, r, domain.ErrNotVisible("来源流水不存在"))
			return
		}
		available = amount
	} else if in.SourceStatementID != "" {
		var total, financed int64
		if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT total_minor, financed_minor FROM statements WHERE book_id = ? AND id = ?`),
			c.BookID, in.SourceStatementID).Scan(&total, &financed); err != nil {
			writeError(w, r, domain.ErrNotVisible("来源账单不存在"))
			return
		}
		available = total - financed
	} else {
		// 手工期初：可分期本金不超过当前占用
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(used_principal_minor, 0) FROM accounts WHERE book_id = ? AND id = ?`),
			c.BookID, in.AccountID).Scan(&available)
	}
	if in.FinancedMinor > available {
		writeError(w, r, domain.NewError(domain.CodeFinancedTooLarge,
			"分期本金超过可分期金额").
			WithLimit("/financed_minor", "FINANCED_TOO_LARGE", "超过可分期本金", available))
		return
	}

	// 试算每期本金与费用（笔记 13：分期本身不会再生成消费）
	basePrincipal := in.FinancedMinor / in.Terms
	extra := in.FinancedMinor - basePrincipal*in.Terms
	feePerTerm := in.FeeMinor / in.Terms
	feeExtra := in.FeeMinor - feePerTerm*in.Terms

	rows := []map[string]any{}
	for i := int64(1); i <= in.Terms; i++ {
		prin := basePrincipal
		if i <= extra {
			prin++
		}
		fee := feePerTerm
		if i <= feeExtra {
			fee++
		}
		due := addMonthsDate(firstDueOn, int(i-1))
		rows = append(rows, map[string]any{
			"sequence":        i,
			"due_on":          store.FormatDate(due),
			"principal_minor": prin,
			"fee_minor":       fee,
			"total_minor":     prin + fee,
		})
	}

	previewID := store.NewID("ipv")
	// source_version 是激活时的快照版本：客户端要原样回传 expected_version，
	// 这里必须给账户当前真实版本，否则激活一定 409 STALE_PREVIEW。
	var accountVersion int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM accounts WHERE book_id = ? AND id = ?`),
		c.BookID, in.AccountID).Scan(&accountVersion); err != nil {
		writeError(w, r, domain.ErrNotVisible("账户不存在"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"preview_id":      previewID,
		"account_id":      in.AccountID,
		"financed_minor":  in.FinancedMinor,
		"terms":           in.Terms,
		"first_due_on":    store.FormatDate(firstDueOn),
		"fee_minor":       in.FeeMinor,
		"total_minor":     in.FinancedMinor + in.FeeMinor,
		"rows":            rows,
		"source_version":  accountVersion,
	})
}

func (s *Server) activateInstallment(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("分期仅个人本"))
		return
	}
	var in struct {
		PreviewID       string `json:"preview_id"`
		ExpectedVersion int64  `json:"expected_version"`
		AccountID       string `json:"account_id"`
		SourceEntryID   string `json:"source_entry_id,omitempty"`
		SourceStatementID string `json:"source_statement_id,omitempty"`
		FinancedMinor   int64  `json:"financed_minor"`
		Terms           int64  `json:"terms"`
		FirstDueOn      string `json:"first_due_on"`
		FeeMinor        int64  `json:"fee_minor,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.PreviewID == "" {
		writeError(w, r, domain.ErrValidation("preview_id 必填").
			WithField("/preview_id", "REQUIRED", "须先试算"))
		return
	}
	firstDueOn, err := store.ParseDate(in.FirstDueOn)
	if err != nil {
		writeError(w, r, domain.ErrValidation("first_due_on 须为 YYYY-MM-DD").
			WithField("/first_due_on", "FORMAT", "日期格式错误"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 锁账户并核对版本
	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, in.AccountID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("账户不存在"))
		return
	}
	if version != in.ExpectedVersion {
		writeError(w, r, domain.NewError(domain.CodeStalePreview,
			"预览后账户已变化，请重新试算").WithCurrentVersion(version))
		return
	}

	planID := store.NewID("ins")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO installment_plans (id, book_id, account_id, source_entry_id,
		                                source_statement_id, financed_minor, terms,
		                                first_due_on, fee_mode, state, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'per_term', 'active', 1, ?)`,
		planID, c.BookID, in.AccountID, nullStr(in.SourceEntryID),
		nullStr(in.SourceStatementID), in.FinancedMinor, in.Terms,
		firstDueOn, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建分期失败"))
		return
	}

	// 生成期次；原账单被转出的本金在原到期项中扣除
	basePrincipal := in.FinancedMinor / in.Terms
	extra := in.FinancedMinor - basePrincipal*in.Terms
	feePerTerm := in.FeeMinor / in.Terms
	feeExtra := in.FeeMinor - feePerTerm*in.Terms
	for i := int64(1); i <= in.Terms; i++ {
		prin := basePrincipal
		if i <= extra {
			prin++
		}
		fee := feePerTerm
		if i <= feeExtra {
			fee++
		}
		due := addMonthsDate(firstDueOn, int(i-1))
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO debt_dues (id, book_id, account_id, source_type, source_id,
			                        schedule_version, sequence, due_on, principal_minor,
			                        interest_minor, fee_minor, state, version, created_at)
			 VALUES (?, ?, ?, 'installment', ?, 1, ?, ?, ?, 0, ?, 'future', 1, ?)`,
			store.NewID("due"), c.BookID, in.AccountID, planID, i, due,
			prin, fee, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "生成期次失败"))
			return
		}
	}
	// 原账单转出部分扣除，避免重复到期
	if in.SourceStatementID != "" {
		if _, err := tx.Exec(r.Context(),
			`UPDATE statements SET financed_minor = financed_minor + ?
			  WHERE book_id = ? AND id = ?`,
			in.FinancedMinor, c.BookID, in.SourceStatementID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新账单失败"))
			return
		}
	}

	if err := tx.WriteAudit(r.Context(), "installment.activate", planID, "ok",
		map[string]any{"financed_minor": in.FinancedMinor, "terms": in.Terms}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": planID, "account_id": in.AccountID,
		"financed_minor": in.FinancedMinor, "terms": in.Terms,
		"first_due_on": store.FormatDate(firstDueOn),
		"fee_minor": in.FeeMinor, "state": "active", "version": 1,
	})
}

func (s *Server) listInstallments(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("分期仅个人本"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	query := `SELECT id, account_id, financed_minor, terms, first_due_on, fee_mode,
	                 state, version
	            FROM installment_plans WHERE book_id = ?`
	args := []any{c.BookID}
	if v := r.URL.Query().Get("account_id"); v != "" {
		query += ` AND account_id = ?`
		args = append(args, v)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取分期失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, accountID, feeMode, state string
		var financed, terms, version int64
		var firstDueOn time.Time
		if err := rows.Scan(&id, &accountID, &financed, &terms, &firstDueOn,
			&feeMode, &state, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取分期失败"))
			return
		}
		// 剩余本金
		var remaining int64
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(principal_minor - paid_principal_minor), 0)
			   FROM debt_dues WHERE book_id = ? AND source_type = 'installment'
			    AND source_id = ? AND state <> 'voided'`),
			c.BookID, id).Scan(&remaining)
		items = append(items, map[string]any{
			"id": id, "account_id": accountID,
			"financed_minor": financed, "terms": terms,
			"first_due_on": store.FormatDate(firstDueOn),
			"fee_mode": feeMode, "state": state, "version": version,
			"remaining_principal_minor": remaining,
		})
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) reviseInstallment(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("分期仅个人本"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Rows []struct {
			Sequence       int64  `json:"sequence"`
			DueOn          string `json:"due_on"`
			PrincipalMinor int64  `json:"principal_minor"`
			FeeMinor       int64  `json:"fee_minor"`
			InterestMinor  int64  `json:"interest_minor"`
		} `json:"rows"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if len(in.Rows) == 0 {
		writeError(w, r, domain.ErrValidation("rows 必填").
			WithField("/rows", "REQUIRED", "须提供机构确认的新未还表"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	planID := PathParam(r, "installment_id")
	var version, financed int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version, financed_minor FROM installment_plans
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, planID).
		Scan(&version, &financed); err != nil {
		writeError(w, r, domain.ErrNotVisible("分期不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("分期已被更新，请核对后重试", version))
		return
	}

	// 使用机构确认的新未还表替换老版本，保留已分配金额
	if _, err := tx.Exec(r.Context(),
		`UPDATE debt_dues SET state = 'voided', version = version + 1
		  WHERE book_id = ? AND source_type = 'installment' AND source_id = ?
		    AND paid_principal_minor = 0 AND paid_interest_minor = 0 AND paid_fee_minor = 0`,
		c.BookID, planID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "作废旧期次失败"))
		return
	}
	newSchedule := version + 1
	for _, row := range in.Rows {
		due, err := store.ParseDate(row.DueOn)
		if err != nil {
			writeError(w, r, domain.ErrValidation("rows[].due_on 须为 YYYY-MM-DD").
				WithField("/rows", "FORMAT", "日期格式错误"))
			return
		}
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO debt_dues (id, book_id, account_id, source_type, source_id,
			                        schedule_version, sequence, due_on, principal_minor,
			                        interest_minor, fee_minor, state, version, created_at)
			 SELECT ?, book_id, account_id, 'installment', ?, ?, ?, ?, ?, ?, ?, 'future', 1, ?
			   FROM installment_plans WHERE book_id = ? AND id = ?`,
			store.NewID("due"), planID, newSchedule, row.Sequence, due,
			row.PrincipalMinor, row.InterestMinor, row.FeeMinor, store.Now(),
			c.BookID, planID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写新期次失败"))
			return
		}
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE installment_plans SET version = ? WHERE book_id = ? AND id = ?`,
		newSchedule, c.BookID, planID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新分期版本失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": planID, "financed_minor": financed,
		"state": "active", "version": newSchedule,
	})
}

// ---- 贷款 ----

func (s *Server) previewLoan(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("贷款仅个人本"))
		return
	}
	var in struct {
		AccountID     string `json:"account_id,omitempty"`
		PrincipalMinor int64 `json:"principal_minor"`
		AnnualRate    string `json:"annual_rate"`
		TermMonths    int64  `json:"term_months"`
		Method        string `json:"method"`
		FirstDueOn    string `json:"first_due_on"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.AccountID == "" {
		writeError(w, r, domain.ErrValidation("account_id 必填").
			WithField("/account_id", "REQUIRED", "贷款需要挂账账户"))
		return
	}
	rate, err := domain.ParseRate(in.AnnualRate)
	if err != nil {
		writeError(w, r, domain.ErrValidation("annual_rate 须为十进制小数文本，例如 0.06").
			WithField("/annual_rate", "FORMAT", "利率格式错误"))
		return
	}
	firstDueOn, err := store.ParseDate(in.FirstDueOn)
	if err != nil {
		writeError(w, r, domain.ErrValidation("first_due_on 须为 YYYY-MM-DD").
			WithField("/first_due_on", "FORMAT", "日期格式错误"))
		return
	}

	sched, err := domain.BuildLoanSchedule(domain.LoanInput{
		PrincipalMinor: in.PrincipalMinor,
		AnnualRate:     rate,
		TermMonths:     in.TermMonths,
		Method:         in.Method,
		FirstDueOn:     firstDueOn,
	})
	if err != nil {
		writeError(w, r, domain.ErrValidation("无法生成还款表: "+err.Error()).
			WithField("", "SCHEDULE", err.Error()))
		return
	}

	rows := make([]map[string]any, 0, len(sched.Rows))
	for _, row := range sched.Rows {
		rows = append(rows, map[string]any{
			"sequence":        row.Sequence,
			"due_on":          store.FormatDate(row.DueOn),
			"principal_minor": row.PrincipalMinor,
			"interest_minor":  row.InterestMinor,
			"fee_minor":       row.FeeMinor,
			"total_minor":     row.TotalMinor,
			"balance_after":   row.BalanceAfter,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"preview_id":       store.NewID("lpv"),
		"principal_minor":  in.PrincipalMinor,
		"annual_rate":      in.AnnualRate,
		"term_months":      in.TermMonths,
		"method":           in.Method,
		"first_due_on":     store.FormatDate(firstDueOn),
		"total_interest_minor": sched.TotalInterest,
		"total_payment_minor":  sched.TotalPayment,
		"first_payment_minor":  sched.FirstPayment,
		"final_payment_minor":  sched.FinalPayment,
		"final_balance_minor":  sched.FinalBalance,
		"rows":                 rows,
		"source_version":       s.accountVersion(r, c.BookID, in.AccountID),
	})
}

// accountVersion 读账户当前版本号；账户不存在时返回 0。
// 贷款/分期试算把它作为 source_version 返回，激活时据此做乐观校验。
func (s *Server) accountVersion(r *http.Request, bookID, accountID string) int64 {
	var v int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM accounts WHERE book_id = ? AND id = ?`),
		bookID, accountID).Scan(&v)
	return v
}

func (s *Server) openLoan(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("贷款仅个人本"))
		return
	}
	var in struct {
		PreviewID      string `json:"preview_id"`
		AccountID      string `json:"account_id"`
		PrincipalMinor int64  `json:"principal_minor"`
		AnnualRate     string `json:"annual_rate"`
		TermMonths     int64  `json:"term_months"`
		Method         string `json:"method"`
		FirstDueOn     string `json:"first_due_on"`
		ExpectedVersion int64 `json:"expected_version"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.PreviewID == "" {
		writeError(w, r, domain.ErrValidation("preview_id 必填").
			WithField("/preview_id", "REQUIRED", "须先试算"))
		return
	}
	rate, err := domain.ParseRate(in.AnnualRate)
	if err != nil {
		writeError(w, r, domain.ErrValidation("annual_rate 格式错误").
			WithField("/annual_rate", "FORMAT", "利率格式错误"))
		return
	}
	firstDueOn, err := store.ParseDate(in.FirstDueOn)
	if err != nil {
		writeError(w, r, domain.ErrValidation("first_due_on 须为 YYYY-MM-DD").
			WithField("/first_due_on", "FORMAT", "日期格式错误"))
		return
	}
	sched, err := domain.BuildLoanSchedule(domain.LoanInput{
		PrincipalMinor: in.PrincipalMinor, AnnualRate: rate,
		TermMonths: in.TermMonths, Method: in.Method, FirstDueOn: firstDueOn,
	})
	if err != nil {
		writeError(w, r, domain.ErrValidation("无法生成还款表: "+err.Error()))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, in.AccountID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("账户不存在"))
		return
	}
	if version != in.ExpectedVersion {
		writeError(w, r, domain.NewError(domain.CodeStalePreview,
			"预览后账户已变化，请重新试算").WithCurrentVersion(version))
		return
	}

	contractID := store.NewID("loan")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO loan_contracts (id, book_id, account_id, principal_minor, method,
		                             term_months, first_due_on, annual_rate, version,
		                             state, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, 'active', ?)`,
		contractID, c.BookID, in.AccountID, in.PrincipalMinor, in.Method,
		in.TermMonths, firstDueOn, in.AnnualRate, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建贷款合同失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO rate_periods (id, book_id, contract_id, effective_on, annual_rate, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		store.NewID("rat"), c.BookID, contractID, firstDueOn, in.AnnualRate, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写利率段失败"))
		return
	}
	for _, row := range sched.Rows {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO debt_dues (id, book_id, account_id, source_type, source_id,
			                        schedule_version, sequence, due_on, principal_minor,
			                        interest_minor, fee_minor, state, version, created_at)
			 VALUES (?, ?, ?, 'loan', ?, 1, ?, ?, ?, ?, ?, 'future', 1, ?)`,
			store.NewID("due"), c.BookID, in.AccountID, contractID, row.Sequence,
			row.DueOn, row.PrincipalMinor, row.InterestMinor, row.FeeMinor,
			store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "生成还款表失败"))
			return
		}
	}
	// 建立合同不重复入账放款：占用本金仅建基线
	if _, err := tx.Exec(r.Context(),
		`UPDATE accounts SET used_principal_minor = used_principal_minor + ?
		  WHERE book_id = ? AND id = ?`,
		in.PrincipalMinor, c.BookID, in.AccountID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "建立本金基线失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "loan.open", contractID, "ok",
		map[string]any{"principal_minor": in.PrincipalMinor, "term_months": in.TermMonths}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": contractID, "account_id": in.AccountID,
		"principal_minor": in.PrincipalMinor, "method": in.Method,
		"term_months": in.TermMonths, "annual_rate": in.AnnualRate,
		"first_due_on": store.FormatDate(firstDueOn),
		"total_interest_minor": sched.TotalInterest,
		"total_payment_minor":  sched.TotalPayment,
		"state":                "active", "version": 1,
	})
}

func (s *Server) listLoans(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("贷款仅个人本"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	query := `SELECT id, account_id, principal_minor, method, term_months,
	                 first_due_on, annual_rate, state, version
	            FROM loan_contracts WHERE book_id = ?`
	args := []any{c.BookID}
	if v := r.URL.Query().Get("account_id"); v != "" {
		query += ` AND account_id = ?`
		args = append(args, v)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取贷款失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, accountID, method, annualRate, state string
		var principal, termMonths, version int64
		var firstDueOn time.Time
		if err := rows.Scan(&id, &accountID, &principal, &method, &termMonths,
			&firstDueOn, &annualRate, &state, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取贷款失败"))
			return
		}
		// 下次到期日
		var nextDue sql.NullTime
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT MIN(due_on) FROM debt_dues
			  WHERE book_id = ? AND source_type = 'loan' AND source_id = ?
			    AND state IN ('future', 'open', 'partial', 'overdue')`),
			c.BookID, id).Scan(&nextDue)
		m := map[string]any{
			"id": id, "account_id": accountID, "principal_minor": principal,
			"method": method, "term_months": termMonths,
			"first_due_on": store.FormatDate(firstDueOn),
			"annual_rate": annualRate, "state": state, "version": version,
		}
		if nextDue.Valid {
			m["next_due_on"] = store.FormatDate(nextDue.Time)
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getLoan(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("贷款仅个人本"))
		return
	}
	loanID := PathParam(r, "loan_id")
	var id, accountID, method, annualRate, state string
	var principal, termMonths, version int64
	var firstDueOn time.Time
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, account_id, principal_minor, method, term_months, first_due_on,
		        annual_rate, state, version
		   FROM loan_contracts WHERE book_id = ? AND id = ?`), c.BookID, loanID).
		Scan(&id, &accountID, &principal, &method, &termMonths, &firstDueOn,
			&annualRate, &state, &version)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("贷款不存在"))
		return
	}
	// 逐期行按 source_id 另查
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, sequence, due_on, principal_minor, interest_minor, fee_minor,
		        paid_principal_minor, paid_interest_minor, paid_fee_minor, state, version
		   FROM debt_dues WHERE book_id = ? AND source_type = 'loan' AND source_id = ?
		  ORDER BY sequence`), c.BookID, loanID)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取还款表失败"))
		return
	}
	defer rows.Close()
	schedule := []map[string]any{}
	for rows.Next() {
		var dueID, dueState string
		var sequence, prin, interest, fee, paidP, paidI, paidF, dueVersion int64
		var dueOn time.Time
		if err := rows.Scan(&dueID, &sequence, &dueOn, &prin, &interest, &fee,
			&paidP, &paidI, &paidF, &dueState, &dueVersion); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取还款表失败"))
			return
		}
		schedule = append(schedule, dueView(dueID, accountID, "loan", loanID, sequence,
			dueOn, prin, interest, fee, paidP, paidI, paidF, dueState, dueVersion))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "account_id": accountID, "principal_minor": principal,
		"method": method, "term_months": termMonths,
		"first_due_on": store.FormatDate(firstDueOn),
		"annual_rate": annualRate, "state": state, "version": version,
		"schedule": schedule,
	})
}

func (s *Server) previewLoanChange(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("贷款仅个人本"))
		return
	}
	var in struct {
		NewAnnualRate   string `json:"new_annual_rate,omitempty"`
		PrepayMinor     int64  `json:"prepay_minor,omitempty"`
		ChangeType      string `json:"change_type,omitempty"`
		EffectiveOn     string `json:"effective_on"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	loanID := PathParam(r, "loan_id")

	var loanVersion int64
	var method, annualRate string
	var principal, termMonths int64
	var firstDueOn time.Time
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version, method, principal_minor, term_months, first_due_on, annual_rate
		   FROM loan_contracts WHERE book_id = ? AND id = ?`),
		c.BookID, loanID).Scan(&loanVersion, &method, &principal, &termMonths, &firstDueOn, &annualRate); err != nil {
		writeError(w, r, domain.ErrNotVisible("贷款不存在"))
		return
	}

	// 剩余本金
	var remainingPrincipal int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(principal_minor - paid_principal_minor), 0)
		   FROM debt_dues WHERE book_id = ? AND source_type = 'loan' AND source_id = ?
		    AND state <> 'voided'`), c.BookID, loanID).Scan(&remainingPrincipal)

	// 提前还本需金额与新方案类型
	newPrincipal := remainingPrincipal - in.PrepayMinor
	if newPrincipal < 0 {
		writeError(w, r, domain.ErrValidation("提前还本金额超过剩余本金").
			WithLimit("/prepay_minor", "EXCEEDS", "超过剩余本金", remainingPrincipal))
		return
	}

	rateText := annualRate
	if in.NewAnnualRate != "" {
		rateText = in.NewAnnualRate
	}
	rate, err := domain.ParseRate(rateText)
	if err != nil {
		writeError(w, r, domain.ErrValidation("new_annual_rate 格式错误").
			WithField("/new_annual_rate", "FORMAT", "利率格式错误"))
		return
	}

	// 剩余期数
	var remainingTerms int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COUNT(*) FROM debt_dues WHERE book_id = ? AND source_type = 'loan'
		    AND source_id = ? AND state IN ('future', 'open', 'partial')`),
		c.BookID, loanID).Scan(&remainingTerms)
	if remainingTerms <= 0 {
		writeError(w, r, domain.ErrValidation("没有可重排的未来期次"))
		return
	}

	sched, err := domain.BuildLoanSchedule(domain.LoanInput{
		PrincipalMinor: newPrincipal, AnnualRate: rate,
		TermMonths: remainingTerms, Method: method, FirstDueOn: firstDueOn,
	})
	if err != nil {
		writeError(w, r, domain.ErrValidation("无法生成新还款表: "+err.Error()))
		return
	}
	rows := make([]map[string]any, 0, len(sched.Rows))
	for _, row := range sched.Rows {
		rows = append(rows, map[string]any{
			"sequence": row.Sequence, "due_on": store.FormatDate(row.DueOn),
			"principal_minor": row.PrincipalMinor, "interest_minor": row.InterestMinor,
			"total_minor": row.TotalMinor, "balance_after": row.BalanceAfter,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"preview_id":              store.NewID("lpv"),
		"loan_id":                 loanID,
		"remaining_principal_minor": remainingPrincipal,
		"prepay_minor":            in.PrepayMinor,
		"new_principal_minor":     newPrincipal,
		"new_annual_rate":         rateText,
		"remaining_terms":         remainingTerms,
		"first_payment_minor":     sched.FirstPayment,
		"total_interest_minor":    sched.TotalInterest,
		"total_payment_minor":     sched.TotalPayment,
		"rows":                    rows,
		"source_version":          loanVersion,
	})
}

func (s *Server) changeLoan(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("贷款仅个人本"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		PreviewID      string `json:"preview_id"`
		NewAnnualRate  string `json:"new_annual_rate,omitempty"`
		PrepayMinor    int64  `json:"prepay_minor,omitempty"`
		EffectiveOn    string `json:"effective_on"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.PreviewID == "" {
		writeError(w, r, domain.ErrValidation("preview_id 必填").
			WithField("/preview_id", "REQUIRED", "须先预览"))
		return
	}
	effectiveOn, err := store.ParseDate(in.EffectiveOn)
	if err != nil {
		writeError(w, r, domain.ErrValidation("effective_on 须为 YYYY-MM-DD").
			WithField("/effective_on", "FORMAT", "日期格式错误"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	loanID := PathParam(r, "loan_id")
	var method, annualRate, accountID string
	var principal, termMonths, version int64
	var firstDueOn time.Time
	if err := tx.QueryRow(r.Context(),
		`SELECT method, principal_minor, term_months, first_due_on, annual_rate,
		        account_id, version
		   FROM loan_contracts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, loanID).Scan(&method, &principal, &termMonths, &firstDueOn,
		&annualRate, &accountID, &version); err != nil {
		writeError(w, r, domain.ErrNotVisible("贷款不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.NewError(domain.CodeStalePreview,
			"预览后贷款已变化，请重新预览").WithCurrentVersion(version))
		return
	}

	var remainingPrincipal int64
	if err := tx.QueryRow(r.Context(),
		`SELECT COALESCE(SUM(principal_minor - paid_principal_minor), 0)
		   FROM debt_dues WHERE book_id = ? AND source_type = 'loan' AND source_id = ?
		    AND state <> 'voided'`, c.BookID, loanID).Scan(&remainingPrincipal); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "计算剩余本金失败"))
		return
	}
	newPrincipal := remainingPrincipal - in.PrepayMinor
	if newPrincipal < 0 {
		writeError(w, r, domain.ErrValidation("提前还本金额超过剩余本金").
			WithLimit("/prepay_minor", "EXCEEDS", "超过剩余本金", remainingPrincipal))
		return
	}

	rateText := annualRate
	if in.NewAnnualRate != "" {
		rateText = in.NewAnnualRate
	}
	rate, err := domain.ParseRate(rateText)
	if err != nil {
		writeError(w, r, domain.ErrValidation("new_annual_rate 格式错误"))
		return
	}

	// 原子替换未来有效版本；已核销期次不改
	if _, err := tx.Exec(r.Context(),
		`UPDATE debt_dues SET state = 'voided', version = version + 1
		  WHERE book_id = ? AND source_type = 'loan' AND source_id = ?
		    AND due_on >= ? AND state = 'future'
		    AND paid_principal_minor = 0 AND paid_interest_minor = 0 AND paid_fee_minor = 0`,
		c.BookID, loanID, effectiveOn); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "作废未来期次失败"))
		return
	}

	var remainingTerms int64
	if err := tx.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM debt_dues WHERE book_id = ? AND source_type = 'loan'
		    AND source_id = ? AND state = 'future' AND due_on >= ?`,
		c.BookID, loanID, effectiveOn).Scan(&remainingTerms); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "统计剩余期数失败"))
		return
	}
	if remainingTerms <= 0 {
		remainingTerms = termMonths
	}

	sched, err := domain.BuildLoanSchedule(domain.LoanInput{
		PrincipalMinor: newPrincipal, AnnualRate: rate,
		TermMonths: remainingTerms, Method: method, FirstDueOn: effectiveOn,
	})
	if err != nil {
		writeError(w, r, domain.ErrValidation("无法生成新还款表: "+err.Error()))
		return
	}
	newSchedule := version + 1
	for _, row := range sched.Rows {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO debt_dues (id, book_id, account_id, source_type, source_id,
			                        schedule_version, sequence, due_on, principal_minor,
			                        interest_minor, fee_minor, state, version, created_at)
			 VALUES (?, ?, ?, 'loan', ?, ?, ?, ?, ?, ?, ?, 'future', 1, ?)`,
			store.NewID("due"), c.BookID, accountID, loanID, newSchedule,
			row.Sequence, row.DueOn, row.PrincipalMinor, row.InterestMinor,
			row.FeeMinor, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写新期次失败"))
			return
		}
	}

	// 提前还本新建一次性应还项并保留未清本金至实际还款
	if in.PrepayMinor > 0 {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO debt_dues (id, book_id, account_id, source_type, source_id,
			                        schedule_version, sequence, due_on, principal_minor,
			                        interest_minor, fee_minor, state, version, created_at)
			 VALUES (?, ?, ?, 'manual', ?, ?, 0, ?, ?, 0, 0, 'open', 1, ?)`,
			store.NewID("due"), c.BookID, accountID, loanID, newSchedule,
			effectiveOn, in.PrepayMinor, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写提前还本项失败"))
			return
		}
	}

	if _, err := tx.Exec(r.Context(),
		`UPDATE loan_contracts SET annual_rate = ?, version = ? WHERE book_id = ? AND id = ?`,
		rateText, newSchedule, c.BookID, loanID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新合同失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO rate_periods (id, book_id, contract_id, effective_on, annual_rate, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		store.NewID("rat"), c.BookID, loanID, effectiveOn, rateText, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写利率段失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "loan.change", loanID, "ok",
		map[string]any{"prepay_minor": in.PrepayMinor, "new_annual_rate": rateText}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": loanID, "account_id": accountID,
		"principal_minor": newPrincipal, "method": method,
		"term_months": remainingTerms, "annual_rate": rateText,
		"first_due_on": store.FormatDate(effectiveOn),
		"state":       "active", "version": newSchedule,
	})
}

// 辅助。

func nullInt(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func parseYear(s string) (int, error) {
	if len(s) != 4 {
		return 0, errors.New("year format")
	}
	y := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, errors.New("year format")
		}
		y = y*10 + int(c-'0')
	}
	return y, nil
}

// addMonthsDate 按月推进本地日期，短月取月末，次月恢复原锚点。
func addMonthsDate(base time.Time, months int) time.Time {
	year, month, day := base.Date()
	target := time.Month(int(month) + months)
	for target > time.December {
		year++
		target -= 12
	}
	for target < time.January {
		year--
		target += 12
	}
	last := time.Date(year, target+1, 0, 0, 0, 0, 0, base.Location()).Day()
	if day > last {
		day = last
	}
	return time.Date(year, target, day, 0, 0, 0, 0, base.Location())
}
