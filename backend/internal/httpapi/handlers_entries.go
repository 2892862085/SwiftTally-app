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

// EntryView 是契约的 Entry 结构。
type EntryView struct {
	ID                  string           `json:"id"`
	Kind                string           `json:"kind"`
	Status              string           `json:"status"`
	Version             int64            `json:"version"`
	Data                map[string]any   `json:"data"`
	Splits              []map[string]any `json:"splits,omitempty"`
	RefundableMinor     *int64           `json:"refundable_minor,omitempty"`
	ClaimRemainingMinor *int64           `json:"claim_remaining_minor,omitempty"`
	CreatedAt           string           `json:"created_at"`
}

func (s *Server) loadEntryView(r *http.Request, bookID, entryID string) (*EntryView, *domain.AppError) {
	var ev EntryView
	var occurredAt time.Time
	var amountMinor int64
	var currency, merchant, note string
	var categoryID, accountID, toAccountID, originID sql.NullString
	var createdAt time.Time
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT e.id, e.kind, e.status, e.current_version, e.created_at,
		        r.amount_minor, r.currency, r.occurred_at, r.category_id, r.account_id,
		        r.to_account_id, r.merchant, r.note, e.origin_id
		   FROM entries e
		   JOIN entry_revisions r ON r.entry_id = e.id AND r.book_id = e.book_id
		                        AND r.revision = e.current_version
		  WHERE e.book_id = ? AND e.id = ?`), bookID, entryID).
		Scan(&ev.ID, &ev.Kind, &ev.Status, &ev.Version, &createdAt,
			&amountMinor, &currency, &occurredAt, &categoryID, &accountID,
			&toAccountID, &merchant, &note, &originID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("流水不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取流水失败")
	}
	ev.CreatedAt = store.FormatTime(createdAt)
	data := map[string]any{
		"kind":         ev.Kind,
		"amount_minor": amountMinor,
		"currency":     currency,
		"occurred_at":  store.FormatTime(occurredAt),
	}
	if categoryID.Valid {
		data["category_id"] = categoryID.String
	}
	if accountID.Valid {
		data["account_id"] = accountID.String
	}
	if toAccountID.Valid {
		data["to_account_id"] = toAccountID.String
	}
	if merchant != "" {
		data["merchant"] = merchant
	}
	if note != "" {
		data["note"] = note
	}
	if originID.Valid {
		data["origin_id"] = originID.String
	}
	ev.Data = data

	// 分摊
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT sp.member_id, COALESCE(m.user_id, ''), sp.paid_minor, sp.share_minor
		   FROM splits sp
		   JOIN entry_revisions r ON r.id = sp.revision_id
		   LEFT JOIN members m ON m.book_id = sp.book_id AND m.id = sp.member_id
		  WHERE r.book_id = ? AND r.entry_id = ? AND r.revision = ?`),
		bookID, entryID, ev.Version)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var memberID string
			var memberUserID string
			var paid, share int64
			if err := rows.Scan(&memberID, &memberUserID, &paid, &share); err == nil {
				// member_id 是成员行 id（外键），member_user_id 供前端按登录用户匹配
				s := map[string]any{
					"member_id": memberID, "paid_minor": paid, "share_minor": share,
				}
				if memberUserID != "" {
					s["member_user_id"] = memberUserID
				}
				ev.Splits = append(ev.Splits, s)
			}
		}
	}

	// 可退余量：原单金额 − 累计退款 − 累计报销回款
	if ev.Kind == "expense" {
		var refunded int64
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(r.amount_minor), 0)
			   FROM entry_revisions r
			   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
			  WHERE r.book_id = ? AND e.origin_id = ? AND e.status = 'posted'
			    AND e.kind IN ('refund', 'reimbursement')
			    AND r.revision = e.current_version`),
			bookID, entryID).Scan(&refunded)
		rem := amountMinor - refunded
		if rem < 0 {
			rem = 0
		}
		ev.RefundableMinor = &rem
	}
	return &ev, nil
}

func (s *Server) listEntries(w http.ResponseWriter, r *http.Request) {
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
	loc := c.Loc()

	query := `SELECT e.id FROM entries e
	          JOIN entry_revisions r ON r.entry_id = e.id AND r.book_id = e.book_id
	                               AND r.revision = e.current_version
	          WHERE e.book_id = ?`
	args := []any{c.BookID}
	filterParts := []string{}

	// 默认有效流水
	if v := q.Get("status"); v != "" {
		query += ` AND e.status = ?`
		args = append(args, v)
		filterParts = append(filterParts, "status="+v)
	} else {
		query += ` AND e.status = 'posted'`
	}
	if v := q.Get("kind"); v != "" {
		query += ` AND e.kind = ?`
		args = append(args, v)
		filterParts = append(filterParts, "kind="+v)
	}
	if v := q.Get("account_id"); v != "" {
		query += ` AND (r.account_id = ? OR r.to_account_id = ?)`
		args = append(args, v, v)
		filterParts = append(filterParts, "account="+v)
	}
	if v := q.Get("category_id"); v != "" {
		query += ` AND r.category_id = ?`
		args = append(args, v)
		filterParts = append(filterParts, "category="+v)
	}
	if v := q.Get("creator_id"); v != "" {
		query += ` AND e.created_by = ?`
		args = append(args, v)
		filterParts = append(filterParts, "creator="+v)
	}
	if v := q.Get("source"); v != "" {
		query += ` AND e.source = ?`
		args = append(args, v)
		filterParts = append(filterParts, "source="+v)
	}
	if v := q.Get("q"); v != "" {
		query += ` AND (r.merchant ILIKE ? OR r.note ILIKE ?)`
		args = append(args, "%"+v+"%", "%"+v+"%")
		filterParts = append(filterParts, "q="+v)
	}
	if v := q.Get("tag"); v != "" {
		query += ` AND EXISTS (SELECT 1 FROM entry_tags t
		                      WHERE t.book_id = e.book_id AND t.entry_id = e.id AND t.tag = ?)`
		args = append(args, v)
		filterParts = append(filterParts, "tag="+v)
	}
	if v := q.Get("goal_id"); v != "" {
		query += ` AND EXISTS (SELECT 1 FROM allocations a
		                      WHERE a.book_id = e.book_id AND a.revision_id = r.id AND a.goal_id = ?)`
		args = append(args, v)
		filterParts = append(filterParts, "goal="+v)
	}
	// from 含当天，to 不含当天
	if v := q.Get("from"); v != "" {
		d, err := store.ParseDate(v)
		if err != nil {
			writeError(w, r, domain.ErrValidation("from 须为 YYYY-MM-DD").
				WithField("from", "FORMAT", "日期格式错误"))
			return
		}
		start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
		query += ` AND r.occurred_at >= ?`
		args = append(args, start.UTC())
		filterParts = append(filterParts, "from="+v)
	}
	if v := q.Get("to"); v != "" {
		d, err := store.ParseDate(v)
		if err != nil {
			writeError(w, r, domain.ErrValidation("to 须为 YYYY-MM-DD").
				WithField("to", "FORMAT", "日期格式错误"))
			return
		}
		end := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
		query += ` AND r.occurred_at < ?`
		args = append(args, end.UTC())
		filterParts = append(filterParts, "to="+v)
	}
	if v, ok := parseIntQuery(r, "min_minor"); ok {
		query += ` AND r.amount_minor >= ?`
		args = append(args, v)
		filterParts = append(filterParts, "min="+itoa64(v))
	}
	if v, ok := parseIntQuery(r, "max_minor"); ok {
		query += ` AND r.amount_minor <= ?`
		args = append(args, v)
		filterParts = append(filterParts, "max="+itoa64(v))
	}

	filterDigest := hashFilter(joinFilter(filterParts))

	// 游标：按 occurred_at、id 降序
	cursor := q.Get("cursor")
	if cursor != "" {
		lastKey, appErr := decodeCursor(cursor, c.BookID, filterDigest)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		// lastKey 形如 "2026-12-17T12:20:00Z|entry_10"
		parts := splitN(lastKey, "|", 2)
		if len(parts) == 2 {
			t, err := store.ParseTime(parts[0])
			if err == nil {
				query += ` AND (r.occurred_at < ? OR (r.occurred_at = ? AND e.id < ?))`
				args = append(args, t, t, parts[1])
			}
		}
	}

	query += ` ORDER BY r.occurred_at DESC, e.id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检索流水失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "检索流水失败"))
			return
		}
		ids = append(ids, id)
	}
	items := []*EntryView{}
	for _, id := range ids {
		ev, appErr := s.loadEntryView(r, c.BookID, id)
		if appErr != nil {
			continue
		}
		items = append(items, ev)
	}
	out := map[string]any{"items": items}
	if len(ids) > limit {
		items = items[:limit]
		out["items"] = items
		last := items[len(items)-1]
		out["next_cursor"] = encodeCursor(c.BookID, filterDigest,
			last.Data["occurred_at"].(string)+"|"+last.ID)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getEntry(w http.ResponseWriter, r *http.Request) {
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
	ev, appErr := s.loadEntryView(r, c.BookID, PathParam(r, "entry_id"))
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (s *Server) postEntry(w http.ResponseWriter, r *http.Request) {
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
	var in service.EntryInput
	raw, appErr := readBodyInto(r, &in)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	scope := idempotencyScope(sess, c.BookID, r)
	digest := payloadDigest(r.Method, r.URL.Path, queryString(r), raw)

	receipt, appErr := s.Ledger.PostEntry(r.Context(), c, in, scope,
		r.Method, r.URL.Path, queryString(r), digest)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusCreated, receipt)
}

func (s *Server) listEntryHistory(w http.ResponseWriter, r *http.Request) {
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
	entryID := PathParam(r, "entry_id")
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT revision, amount_minor, currency, occurred_at, category_id, account_id,
		        merchant, note, reason, created_at, created_by
		   FROM entry_revisions WHERE book_id = ? AND entry_id = ?
		  ORDER BY revision DESC LIMIT ?`),
		c.BookID, entryID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取版本历史失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var revision, amount int64
		var currency, merchant, note, reason string
		var occurredAt, createdAt time.Time
		var categoryID, accountID, createdBy sql.NullString
		if err := rows.Scan(&revision, &amount, &currency, &occurredAt, &categoryID,
			&accountID, &merchant, &note, &reason, &createdAt, &createdBy); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取版本历史失败"))
			return
		}
		m := map[string]any{
			"revision":     revision,
			"amount_minor": amount,
			"currency":     currency,
			"occurred_at":  store.FormatTime(occurredAt),
			"created_at":   store.FormatTime(createdAt),
		}
		if categoryID.Valid {
			m["category_id"] = categoryID.String
		}
		if accountID.Valid {
			m["account_id"] = accountID.String
		}
		if merchant != "" {
			m["merchant"] = merchant
		}
		if note != "" {
			m["note"] = note
		}
		if reason != "" {
			m["reason"] = reason
		}
		if createdBy.Valid {
			m["created_by"] = createdBy.String
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) reviseEntry(w http.ResponseWriter, r *http.Request) {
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
		AmountMinor int64                `json:"amount_minor"`
		Currency    string               `json:"currency"`
		OccurredAt  string               `json:"occurred_at"`
		CategoryID  string               `json:"category_id,omitempty"`
		NewCategory *service.NewCategory `json:"new_category,omitempty"`
		AccountID   string               `json:"account_id,omitempty"`
		Merchant    string               `json:"merchant,omitempty"`
		Note        string               `json:"note,omitempty"`
		Reason      string               `json:"reason"`
		Tags        []string             `json:"tags,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("金额必须为正整数分").
			WithField("/amount_minor", "POSITIVE", "单笔金额为正"))
		return
	}
	if in.Reason == "" {
		writeError(w, r, domain.ErrValidation("更正必须记录原因").
			WithField("/reason", "REQUIRED", "reason 必填"))
		return
	}
	occurredAt, err := store.ParseTime(in.OccurredAt)
	if err != nil {
		writeError(w, r, domain.ErrValidation("occurred_at 须为 RFC 3339 时间戳").
			WithField("/occurred_at", "FORMAT", "时间格式错误"))
		return
	}
	if in.Currency == "" {
		in.Currency = "CNY"
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	entryID := PathParam(r, "entry_id")
	var kind, status string
	var currentVersion int64
	err = tx.QueryRow(r.Context(),
		`SELECT kind, status, current_version FROM entries
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, entryID).
		Scan(&kind, &status, &currentVersion)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("流水不存在"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("流水已被更新，请核对后重试", currentVersion))
		return
	}
	if status == "voided" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict, "已作废的流水不能更正"))
		return
	}

	// 读旧版本以冲回旧影响
	var oldRevID string
	var oldAmount int64
	var oldAccountID, oldCategoryID sql.NullString
	var oldOccurredAt time.Time
	err = tx.QueryRow(r.Context(),
		`SELECT id, amount_minor, account_id, category_id, occurred_at
		   FROM entry_revisions WHERE book_id = ? AND entry_id = ? AND revision = ?`,
		c.BookID, entryID, currentVersion).
		Scan(&oldRevID, &oldAmount, &oldAccountID, &oldCategoryID, &oldOccurredAt)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取旧版本失败"))
		return
	}

	// 有未处理依赖则拒绝（退款、结算、目标分配）
	var depCount int
	if err := tx.QueryRow(r.Context(),
		`SELECT (SELECT COUNT(*) FROM entries WHERE book_id = ? AND origin_id = ? AND status = 'posted')
		      + (SELECT COUNT(*) FROM allocations a
		           JOIN entry_revisions r ON r.id = a.revision_id
		          WHERE a.book_id = ? AND r.entry_id = ?)`,
		c.BookID, entryID, c.BookID, entryID).Scan(&depCount); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检查依赖失败"))
		return
	}
	if depCount > 0 {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"流水存在退款或目标分配依赖，请先处理依赖").
			WithField("", "HAS_DEPENDENCY", "存在未处理依赖"))
		return
	}

	// 冲回旧变动：按旧生效日写反向记录
	oldDelta := -oldAmount
	if kind == "income" {
		oldDelta = oldAmount
	}
	if oldAccountID.Valid {
		reverseID := store.NewID("mov")
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
			                        effective_at, reverses_id, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			reverseID, c.BookID, oldRevID, oldAccountID.String, -oldDelta,
			oldOccurredAt, nil, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "冲回旧变动失败"))
			return
		}
	}

	// 写新版本
	newRevision := currentVersion + 1
	newRevID := store.NewID("rev")
	accountID := in.AccountID
	if accountID == "" && oldAccountID.Valid {
		accountID = oldAccountID.String
	}
	categoryID := in.CategoryID
	if (kind == "expense" || kind == "income") && (in.NewCategory != nil || categoryID != "") {
		id, created, e := s.Ledger.ResolveCategory(r.Context(), tx, c.BookID, kind, categoryID, in.NewCategory, sess.UserID)
		if e != nil {
			writeError(w, r, e)
			return
		}
		categoryID = id
		if created {
			if _, err = tx.Exec(r.Context(), "UPDATE categories SET automatic=true,icon='builtin:paw' WHERE id=?", id); err != nil {
				writeError(w, r, unavailable())
				return
			}
		}
	}
	if categoryID == "" && oldCategoryID.Valid {
		categoryID = oldCategoryID.String
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
		                              currency, occurred_at, category_id, account_id,
		                              merchant, note, reason, created_at, created_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		newRevID, c.BookID, entryID, newRevision, in.AmountMinor, in.Currency,
		occurredAt, nullStr(categoryID), nullStr(accountID), in.Merchant,
		in.Note, in.Reason, store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写新版本失败"))
		return
	}

	// 按新生效日写入新变动
	newDelta := -in.AmountMinor
	if kind == "income" {
		newDelta = in.AmountMinor
	}
	if accountID != "" {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
			                        effective_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("mov"), c.BookID, newRevID, accountID, newDelta,
			occurredAt, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写新变动失败"))
			return
		}
	}

	if _, err := tx.Exec(r.Context(),
		`UPDATE entries SET current_version = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		newRevision, c.BookID, entryID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新流水版本失败"))
		return
	}

	seq, err := tx.NextBookSeq(r.Context())
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "递增账本序号失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "entry.revise", entryID, "ok",
		map[string]any{"from_revision": currentVersion, "to_revision": newRevision}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.AppendChange(r.Context(), seq, "entry", entryID, "revised", nil); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写变更记录失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	expenseDelta := int64(0)
	if kind == "expense" {
		expenseDelta = in.AmountMinor - oldAmount
	}
	d := newDelta
	writeJSON(w, http.StatusOK, service.Receipt{
		ID: entryID, Status: "posted", Version: newRevision, BookSeq: seq,
		Impact: service.Impact{AccountDeltaMinor: &d, ExpenseDeltaMinor: expenseDelta},
	})
}

func (s *Server) voidEntry(w http.ResponseWriter, r *http.Request) {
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
	if in.Reason == "" {
		writeError(w, r, domain.ErrValidation("作废必须记录原因").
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
	var kind, status string
	var currentVersion int64
	err := tx.QueryRow(r.Context(),
		`SELECT kind, status, current_version FROM entries
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, entryID).
		Scan(&kind, &status, &currentVersion)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("流水不存在"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("流水已被更新，请核对后重试", currentVersion))
		return
	}
	if status == "voided" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict, "流水已作废"))
		return
	}

	// 有未处理依赖则拒绝
	var depCount int
	if err := tx.QueryRow(r.Context(),
		`SELECT (SELECT COUNT(*) FROM entries WHERE book_id = ? AND origin_id = ? AND status = 'posted')
		      + (SELECT COUNT(*) FROM allocations a
		           JOIN entry_revisions r ON r.id = a.revision_id
		          WHERE a.book_id = ? AND r.entry_id = ?)`,
		c.BookID, entryID, c.BookID, entryID).Scan(&depCount); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检查依赖失败"))
		return
	}
	if depCount > 0 {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"存在未处理依赖，请先处理退款、结算或目标分配").
			WithField("", "HAS_DEPENDENCY", "存在未处理依赖"))
		return
	}

	// 还原扣款：冲回全部变动
	var revID string
	var amount int64
	var accountID sql.NullString
	var occurredAt time.Time
	if err := tx.QueryRow(r.Context(),
		`SELECT r.id, r.amount_minor, r.account_id, r.occurred_at
		   FROM entry_revisions r WHERE r.book_id = ? AND r.entry_id = ? AND r.revision = ?`,
		c.BookID, entryID, currentVersion).
		Scan(&revID, &amount, &accountID, &occurredAt); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取版本失败"))
		return
	}

	rows, err := tx.Query(r.Context(),
		`SELECT id, account_id, delta_minor, effective_at FROM movements
		  WHERE book_id = ? AND revision_id = ? AND reverses_id IS NULL`,
		c.BookID, revID)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取变动失败"))
		return
	}
	type mv struct {
		id, accountID string
		delta         int64
		at            time.Time
	}
	var mvs []mv
	for rows.Next() {
		var m mv
		if err := rows.Scan(&m.id, &m.accountID, &m.delta, &m.at); err != nil {
			rows.Close()
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取变动失败"))
			return
		}
		mvs = append(mvs, m)
	}
	rows.Close()

	for _, m := range mvs {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
			                        effective_at, reverses_id, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("mov"), c.BookID, revID, m.accountID, -m.delta,
			m.at, m.id, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "冲回变动失败"))
			return
		}
	}

	// 还原额度占用
	if _, err := tx.Exec(r.Context(),
		`UPDATE accounts SET used_principal_minor = used_principal_minor - ?
		  WHERE book_id = ? AND id IN (
		      SELECT account_id FROM movements WHERE book_id = ? AND revision_id = ? AND reverses_id IS NULL
		  )`, amount, c.BookID, c.BookID, revID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "还原额度失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE limit_events SET kind = 'reverse' WHERE book_id = ? AND revision_id = ? AND kind = 'occupy'`,
		c.BookID, revID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "还原额度事件失败"))
		return
	}

	if _, err := tx.Exec(r.Context(),
		`UPDATE entries SET status = 'voided', voided_at = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		store.Now(), c.BookID, entryID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "作废失败"))
		return
	}
	seq, err := tx.NextBookSeq(r.Context())
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "递增账本序号失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "entry.void", entryID, "ok",
		map[string]any{"reason": in.Reason}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.AppendChange(r.Context(), seq, "entry", entryID, "voided", nil); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写变更记录失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, service.Receipt{
		ID: entryID, Status: "voided", Version: currentVersion, BookSeq: seq,
		Impact: service.Impact{ExpenseDeltaMinor: 0},
	})
}

func (s *Server) restoreEntry(w http.ResponseWriter, r *http.Request) {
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
		Revision int64  `json:"revision"`
		Reason   string `json:"reason,omitempty"`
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

	entryID := PathParam(r, "entry_id")
	var currentVersion int64
	if err := tx.QueryRow(r.Context(),
		`SELECT current_version FROM entries WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, entryID).Scan(&currentVersion); err != nil {
		writeError(w, r, domain.ErrNotVisible("流水不存在"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("流水已被更新，请核对后重试", currentVersion))
		return
	}

	// 指定历史版本，追加新版本
	var amount int64
	var currency, merchant, note string
	var occurredAt time.Time
	var categoryID, accountID sql.NullString
	err := tx.QueryRow(r.Context(),
		`SELECT amount_minor, currency, occurred_at, category_id, account_id, merchant, note
		   FROM entry_revisions WHERE book_id = ? AND entry_id = ? AND revision = ?`,
		c.BookID, entryID, in.Revision).
		Scan(&amount, &currency, &occurredAt, &categoryID, &accountID, &merchant, &note)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("指定的历史版本不存在"))
		return
	}

	newRevision := currentVersion + 1
	newRevID := store.NewID("rev")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
		                              currency, occurred_at, category_id, account_id,
		                              merchant, note, reason, created_at, created_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		newRevID, c.BookID, entryID, newRevision, amount, currency, occurredAt,
		categoryID, accountID, merchant, note,
		"恢复到版本 "+itoa64(in.Revision), store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "恢复失败"))
		return
	}

	var kind string
	if err := tx.QueryRow(r.Context(),
		`SELECT kind FROM entries WHERE book_id = ? AND id = ?`, c.BookID, entryID).Scan(&kind); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取流水失败"))
		return
	}
	delta := -amount
	if kind == "income" {
		delta = amount
	}
	if accountID.Valid {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
			                        effective_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("mov"), c.BookID, newRevID, accountID.String, delta,
			occurredAt, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写变动失败"))
			return
		}
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE entries SET status = 'posted', voided_at = NULL,
		        current_version = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		newRevision, c.BookID, entryID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新流水失败"))
		return
	}
	seq, err := tx.NextBookSeq(r.Context())
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "递增账本序号失败"))
		return
	}
	if err := tx.AppendChange(r.Context(), seq, "entry", entryID, "restored", nil); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写变更记录失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	d := delta
	writeJSON(w, http.StatusOK, service.Receipt{
		ID: entryID, Status: "restored", Version: newRevision, BookSeq: seq,
		Impact: service.Impact{AccountDeltaMinor: &d, ExpenseDeltaMinor: 0},
	})
}

func (s *Server) refundEntry(w http.ResponseWriter, r *http.Request) {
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
		AmountMinor    int64    `json:"amount_minor"`
		Currency       string   `json:"currency"`
		OccurredAt     string   `json:"occurred_at"`
		Note           string   `json:"note,omitempty"`
		Tags           []string `json:"tags,omitempty"`
		AttachmentIDs  []string `json:"attachment_ids,omitempty"`
		AccountID      string   `json:"account_id,omitempty"`
		RefundMemberID string   `json:"refund_member_id,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("退款金额必须为正整数分").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}
	occurredAt, err := store.ParseTime(in.OccurredAt)
	if err != nil {
		writeError(w, r, domain.ErrValidation("occurred_at 须为 RFC 3339 时间戳").
			WithField("/occurred_at", "FORMAT", "时间格式错误"))
		return
	}
	if in.Currency == "" {
		in.Currency = "CNY"
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 锁原消费单
	entryID := PathParam(r, "entry_id")
	var kind, status string
	var currentVersion int64
	if err := tx.QueryRow(r.Context(),
		`SELECT kind, status, current_version FROM entries
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, entryID).
		Scan(&kind, &status, &currentVersion); err != nil {
		writeError(w, r, domain.ErrNotVisible("原单不存在"))
		return
	}
	if kind != "expense" {
		writeError(w, r, domain.ErrValidation("只有支出流水可以退款").
			WithField("", "NOT_EXPENSE", "原单不是支出"))
		return
	}
	if status != "posted" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict, "原单状态不可退款"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("原单已被更新，请核对后重试", currentVersion))
		return
	}

	var origAmount int64
	var origCategoryID, origAccountID sql.NullString
	if err := tx.QueryRow(r.Context(),
		`SELECT amount_minor, category_id, account_id FROM entry_revisions
		  WHERE book_id = ? AND entry_id = ? AND revision = ?`,
		c.BookID, entryID, currentVersion).
		Scan(&origAmount, &origCategoryID, &origAccountID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取原单失败"))
		return
	}

	// 可退上限 = 原金额 − 累计退款 − 累计报销回款（事务内锁定后计算）
	var refunded int64
	if err := tx.QueryRow(r.Context(),
		`SELECT COALESCE(SUM(r.amount_minor), 0)
		   FROM entry_revisions r
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		  WHERE r.book_id = ? AND e.origin_id = ? AND e.status = 'posted'
		    AND e.kind IN ('refund', 'reimbursement')
		    AND r.revision = e.current_version`,
		c.BookID, entryID).Scan(&refunded); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "计算可退余量失败"))
		return
	}
	refundable := origAmount - refunded
	if refundable < 0 {
		refundable = 0
	}
	// 验收 T04：可退 249，同时提交两个退款 150，仅一个成功
	if in.AmountMinor > refundable {
		writeError(w, r, domain.NewError(domain.CodeRefundTooLarge,
			"退款超过可退上限").
			WithLimit("/amount_minor", "REFUND_TOO_LARGE", "超过可退余量", refundable))
		return
	}

	// 写退款流水：按到账日冲回原分类
	refundID := store.NewID("ent")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO entries (id, book_id, kind, status, current_version, source,
		                      origin_id, created_at, created_by, version)
		 VALUES (?, ?, 'refund', 'posted', 1, 'web', ?, ?, ?, 1)`,
		refundID, c.BookID, entryID, store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写退款流水失败"))
		return
	}
	revID := store.NewID("rev")
	accountID := in.AccountID
	if accountID == "" && origAccountID.Valid {
		accountID = origAccountID.String
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
		                              currency, occurred_at, category_id, account_id,
		                              note, created_at, created_by)
		 VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?)`,
		revID, c.BookID, refundID, in.AmountMinor, in.Currency, occurredAt,
		origCategoryID, nullStr(accountID), in.Note, store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写退款版本失败"))
		return
	}
	if accountID != "" {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
			                        effective_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("mov"), c.BookID, revID, accountID, in.AmountMinor,
			occurredAt, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写退款变动失败"))
			return
		}
		// 退回借贷账户时按实际抵扣本金恢复额度
		var class string
		if err := tx.QueryRow(r.Context(),
			`SELECT class FROM accounts WHERE book_id = ? AND id = ?`,
			c.BookID, accountID).Scan(&class); err == nil && class != "ordinary" {
			if _, err := tx.Exec(r.Context(),
				`UPDATE accounts SET used_principal_minor = used_principal_minor - ?
				  WHERE book_id = ? AND id = ?`,
				in.AmountMinor, c.BookID, accountID); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "恢复额度失败"))
				return
			}
		}
	}

	seq, err := tx.NextBookSeq(r.Context())
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "递增账本序号失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "entry.refund", refundID, "ok",
		map[string]any{"origin_id": entryID, "amount_minor": in.AmountMinor}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.AppendChange(r.Context(), seq, "entry", refundID, "created", nil); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写变更记录失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	// 退款冲减消费，净支出减少
	d := in.AmountMinor
	writeJSON(w, http.StatusCreated, service.Receipt{
		ID: refundID, Status: "posted", Version: 1, BookSeq: seq,
		Impact: service.Impact{
			AccountDeltaMinor: &d,
			ExpenseDeltaMinor: -in.AmountMinor,
		},
	})
}

func (s *Server) postReimbursement(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("报销回款仅个人本"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		Currency    string `json:"currency"`
		OccurredAt  string `json:"occurred_at"`
		AccountID   string `json:"account_id"`
		Note        string `json:"note,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("报销回款金额必须为正整数分").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}
	if in.AccountID == "" {
		writeError(w, r, domain.ErrValidation("报销回款必须指定到账账户").
			WithField("/account_id", "REQUIRED", "account_id 必填"))
		return
	}
	occurredAt, err := store.ParseTime(in.OccurredAt)
	if err != nil {
		writeError(w, r, domain.ErrValidation("occurred_at 须为 RFC 3339 时间戳").
			WithField("/occurred_at", "FORMAT", "时间格式错误"))
		return
	}
	if in.Currency == "" {
		in.Currency = "CNY"
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	entryID := PathParam(r, "entry_id")
	var currentVersion int64
	var claimMinor sql.NullInt64
	if err := tx.QueryRow(r.Context(),
		`SELECT e.current_version, r.reimbursable_minor
		   FROM entries e
		   JOIN entry_revisions r ON r.entry_id = e.id AND r.book_id = e.book_id
		                        AND r.revision = e.current_version
		  WHERE e.book_id = ? AND e.id = ? FOR UPDATE`,
		c.BookID, entryID).Scan(&currentVersion, &claimMinor); err != nil {
		writeError(w, r, domain.ErrNotVisible("原单不存在"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("原单已被更新，请核对后重试", currentVersion))
		return
	}

	// 报销与商家退款共享未收回上限
	var received int64
	if err := tx.QueryRow(r.Context(),
		`SELECT COALESCE(SUM(r.amount_minor), 0)
		   FROM entry_revisions r
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		  WHERE r.book_id = ? AND e.origin_id = ? AND e.status = 'posted'
		    AND e.kind IN ('refund', 'reimbursement')
		    AND r.revision = e.current_version`,
		c.BookID, entryID).Scan(&received); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "计算已收金额失败"))
		return
	}
	claim := int64(0)
	if claimMinor.Valid {
		claim = claimMinor.Int64
	}
	remaining := claim - received
	if remaining < 0 {
		remaining = 0
	}
	if in.AmountMinor > remaining {
		writeError(w, r, domain.NewError(domain.CodeRefundTooLarge,
			"报销回款超过待报销余额").
			WithLimit("/amount_minor", "REFUND_TOO_LARGE", "超过待报销余额", remaining))
		return
	}

	rbID := store.NewID("ent")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO entries (id, book_id, kind, status, current_version, source,
		                      origin_id, created_at, created_by, version)
		 VALUES (?, ?, 'reimbursement', 'posted', 1, 'web', ?, ?, ?, 1)`,
		rbID, c.BookID, entryID, store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写报销回款失败"))
		return
	}
	revID := store.NewID("rev")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
		                              currency, occurred_at, account_id, note,
		                              created_at, created_by)
		 VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)`,
		revID, c.BookID, rbID, in.AmountMinor, in.Currency, occurredAt,
		in.AccountID, in.Note, store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写报销版本失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
		                        effective_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		store.NewID("mov"), c.BookID, revID, in.AccountID, in.AmountMinor,
		occurredAt, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写账户变动失败"))
		return
	}
	seq, err := tx.NextBookSeq(r.Context())
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "递增账本序号失败"))
		return
	}
	if err := tx.AppendChange(r.Context(), seq, "entry", rbID, "created", nil); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写变更记录失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	d := in.AmountMinor
	// 到账减少待报销与净支出，不计收入
	writeJSON(w, http.StatusCreated, service.Receipt{
		ID: rbID, Status: "posted", Version: 1, BookSeq: seq,
		Impact: service.Impact{AccountDeltaMinor: &d, ExpenseDeltaMinor: -in.AmountMinor},
	})
}

func (s *Server) closeClaim(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("关闭报销待收仅个人本"))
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

	entryID := PathParam(r, "entry_id")
	var currentVersion int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT current_version FROM entries WHERE book_id = ? AND id = ? FOR UPDATE`),
		c.BookID, entryID).Scan(&currentVersion); err != nil {
		writeError(w, r, domain.ErrNotVisible("原单不存在"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("原单已被更新，请核对后重试", currentVersion))
		return
	}
	// 保留实际支出和已到账回款，仅关闭未收回部分
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE entry_revisions SET reimbursable_minor = 0, reason = ?
		  WHERE book_id = ? AND entry_id = ? AND revision = ?`),
		in.Reason, c.BookID, entryID, currentVersion); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "关闭待收失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(entryID, "claim_closed", currentVersion))
}

// ---- 模板 ----

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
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
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, name, kind, account_id, category_id, amount_minor, version
		   FROM templates WHERE book_id = ? AND owner_id = ?
		  ORDER BY created_at DESC LIMIT ?`),
		c.BookID, sess.UserID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取模板失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, kind string
		var accountID, categoryID sql.NullString
		var amount sql.NullInt64
		var version int64
		if err := rows.Scan(&id, &name, &kind, &accountID, &categoryID, &amount, &version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取模板失败"))
			return
		}
		m := map[string]any{"id": id, "name": name, "kind": kind, "version": version}
		if accountID.Valid {
			m["account_id"] = accountID.String
		}
		if categoryID.Valid {
			m["category_id"] = categoryID.String
		}
		if amount.Valid {
			m["amount_minor"] = amount.Int64
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createTemplate(w http.ResponseWriter, r *http.Request) {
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
		Name        string `json:"name,omitempty"`
		Kind        string `json:"kind"`
		AccountID   string `json:"account_id,omitempty"`
		CategoryID  string `json:"category_id,omitempty"`
		AmountMinor *int64 `json:"amount_minor,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Kind == "" {
		in.Kind = "expense"
	}
	// 仅记住分类、账户和默认额，不复制附件和审批
	tplID := store.NewID("tpl")
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`INSERT INTO templates (id, book_id, owner_id, name, kind, account_id,
		                        category_id, amount_minor, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`),
		tplID, c.BookID, sess.UserID, in.Name, in.Kind,
		nullStr(in.AccountID), nullStr(in.CategoryID), in.AmountMinor, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存模板失败"))
		return
	}
	m := map[string]any{"id": tplID, "name": in.Name, "kind": in.Kind, "version": 1}
	if in.AccountID != "" {
		m["account_id"] = in.AccountID
	}
	if in.CategoryID != "" {
		m["category_id"] = in.CategoryID
	}
	if in.AmountMinor != nil {
		m["amount_minor"] = *in.AmountMinor
	}
	writeJSON(w, http.StatusCreated, m)
}

func (s *Server) deleteTemplate(w http.ResponseWriter, r *http.Request) {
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
	tplID := PathParam(r, "template_id")
	var version int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT version FROM templates WHERE id = ? AND book_id = ? AND owner_id = ? FOR UPDATE`),
		tplID, c.BookID, sess.UserID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("模板不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("模板已被更新，请核对后重试", version))
		return
	}
	// 不改变历史流水
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`DELETE FROM templates WHERE id = ? AND book_id = ? AND owner_id = ?`),
		tplID, c.BookID, sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "删除模板失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(tplID, "deleted", version))
}
