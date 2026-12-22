package httpapi

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/lib/pq"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// EntryView 是契约的 Entry 结构。
type EntryView struct {
	ID                  string          `json:"id"`
	Kind                string          `json:"kind"`
	Status              string          `json:"status"`
	Version             int64           `json:"version"`
	Data                map[string]any  `json:"data"`
	Source              string          `json:"source"`
	Disputed            bool            `json:"disputed,omitempty"`
	Splits              json.RawMessage `json:"splits,omitempty"`
	RefundableMinor     *int64          `json:"refundable_minor,omitempty"`
	ClaimRemainingMinor *int64          `json:"claim_remaining_minor,omitempty"`
	CreatedAt           string          `json:"created_at"`
}

// 先按时间索引选出一页当前版本，再补充分摊、标签和跨月退款。
// 关联子查询各自聚合，避免多对多连接把同一笔金额重复计算。
const entrySelect = `SELECT e.book_id,e.id,e.kind,e.status,e.current_version,e.created_at,
 e.origin_id,e.source,e.disputed,r.id AS revision_id,r.amount_minor,r.currency,
 r.occurred_at,r.category_id,r.account_id,r.to_account_id,r.merchant,r.note,r.reimbursable_minor
 FROM entry_revisions r JOIN entries e ON e.book_id=r.book_id AND e.id=r.entry_id
 AND e.current_version=r.revision WHERE r.book_id=?`

func (s *Server) entryViews(r *http.Request, selection string, args ...any) ([]*EntryView, error) {
	query := `WITH page AS MATERIALIZED (` + selection + `)
 SELECT p.id,p.kind,p.status,p.current_version,p.created_at,p.origin_id,p.source,p.disputed,
 p.amount_minor,p.currency,p.occurred_at,p.category_id,p.account_id,p.to_account_id,
 p.merchant,p.note,p.reimbursable_minor,
 (SELECT json_agg(json_build_object('member_id',sp.member_id,'member_user_id',m.user_id,
          'paid_minor',abs(sp.paid_minor),'share_minor',abs(sp.share_minor)) ORDER BY sp.member_id)
    FROM splits sp JOIN members m ON m.book_id=sp.book_id AND m.id=sp.member_id
   WHERE sp.book_id=p.book_id AND sp.revision_id=p.revision_id),
 ARRAY(SELECT t.tag FROM entry_tags t WHERE t.entry_id=p.id AND t.book_id=p.book_id ORDER BY t.tag),
 CASE WHEN p.kind='expense' THEN COALESCE((
    SELECT SUM(rv.amount_minor) FROM entries child JOIN entry_revisions rv
    ON rv.book_id=child.book_id AND rv.entry_id=child.id AND rv.revision=child.current_version
    WHERE child.book_id=p.book_id AND child.origin_id=p.id AND child.status='posted'
    AND child.kind IN ('refund','reimbursement')),0) ELSE 0 END
 FROM page p ORDER BY p.occurred_at DESC,p.id DESC`
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*EntryView{}
	for rows.Next() {
		var ev EntryView
		var occurredAt, createdAt time.Time
		var amount, claim, refunded int64
		var currency, merchant, note string
		var categoryID, accountID, toAccountID, originID sql.NullString
		var splits []byte
		var tags pq.StringArray
		if err := rows.Scan(&ev.ID, &ev.Kind, &ev.Status, &ev.Version, &createdAt, &originID, &ev.Source, &ev.Disputed,
			&amount, &currency, &occurredAt, &categoryID, &accountID, &toAccountID, &merchant, &note, &claim, &splits, &tags, &refunded); err != nil {
			return nil, err
		}
		ev.CreatedAt = store.FormatTime(createdAt)
		ev.Data = map[string]any{"kind": ev.Kind, "amount_minor": amount, "currency": currency,
			"occurred_at": occurredAt.UTC().Format(time.RFC3339Nano)}
		for key, value := range map[string]string{"category_id": categoryID.String, "account_id": accountID.String,
			"to_account_id": toAccountID.String, "origin_id": originID.String, "merchant": merchant, "note": note} {
			if value != "" {
				ev.Data[key] = value
			}
		}
		if len(tags) > 0 {
			ev.Data["tags"] = tags
		}
		if len(splits) > 0 {
			ev.Splits = splits
		}
		if ev.Kind == "expense" {
			remaining := max(0, amount-refunded)
			ev.RefundableMinor = &remaining
			if claim > 0 {
				ev.Data["claim_minor"] = claim
				left := min(remaining, max(0, claim-refunded))
				ev.ClaimRemainingMinor = &left
			}
		}
		items = append(items, &ev)
	}
	return items, rows.Err()
}

func (s *Server) loadEntryView(r *http.Request, bookID, entryID string) (*EntryView, *domain.AppError) {
	items, err := s.entryViews(r, entrySelect+` AND e.id=?`, bookID, entryID)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取流水失败")
	}
	if len(items) == 0 {
		return nil, domain.ErrNotVisible("流水不存在")
	}
	return items[0], nil
}

// 日志中同一流水可能出现多次。转账手续费与主单共用一个变更序号，退款也需更新原单余量。
// 日志已清理、批量分类合并或跨度太大时，客户端只重读正在看的月份。
func (s *Server) changedEntries(r *http.Request, bookID string, after int64) ([]string, *domain.AppError) {
	var seq, count int64
	var ids pq.StringArray
	err := s.DB.QueryRowContext(r.Context(), `WITH changes AS MATERIALIZED (
    SELECT subject_id,subject FROM change_log WHERE book_id=$1 AND seq>$2 ORDER BY seq LIMIT 501
 ), changed AS (
    SELECT subject_id AS id FROM changes
    UNION SELECT origin_id FROM entries WHERE book_id=$1 AND id IN (SELECT subject_id FROM changes) AND origin_id IS NOT NULL
    UNION SELECT id FROM entries WHERE book_id=$1 AND group_id IN (SELECT subject_id FROM changes)
 )
 SELECT change_seq,(SELECT count(*) FROM changes WHERE subject='entry'),ARRAY(SELECT id FROM changed)
 FROM books WHERE id=$1`, bookID, after).Scan(&seq, &count, &ids)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取流水变更失败")
	}
	if count > 500 || seq-after != count {
		return nil, domain.NewError(domain.CodeCursorExpired, "请重新读取当月流水")
	}
	return ids, nil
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
	limit, appErr := parsePageLimit(r, 500)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	q := r.URL.Query()
	loc := c.Loc()

	query := entrySelect
	args := []any{c.BookID}
	filterParts := []string{}

	// 默认有效流水
	if v := q.Get("status"); v == "all" {
		query += ` AND e.status IN ('posted','voided','disputed')`
		filterParts = append(filterParts, "status=all")
	} else if v != "" {
		query += ` AND e.status = ?`
		args = append(args, v)
		filterParts = append(filterParts, "status="+v)
	} else {
		query += ` AND e.status = 'posted'`
	}
	if v := q.Get("changed_after"); v != "" {
		after, err := strconv.ParseInt(v, 10, 64)
		if err != nil || after < 0 {
			writeError(w, r, invalid("changed_after 须为非负整数"))
			return
		}
		ids, appErr := s.changedEntries(r, c.BookID, after)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		query += ` AND e.id=ANY(?::text[])`
		args = append(args, pq.Array(ids))
		filterParts = append(filterParts, "changed_after="+v)
	}
	if v := q.Get("related_to"); v != "" {
		query += ` AND (e.id=? OR e.origin_id=? OR e.id=(SELECT origin_id FROM entries WHERE book_id=? AND id=?))`
		args = append(args, v, v, c.BookID, v)
		filterParts = append(filterParts, "related_to="+v)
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
		t, err := store.ParseTime(parts[0])
		if len(parts) != 2 || parts[1] == "" || err != nil {
			writeError(w, r, domain.NewError(domain.CodeCursorExpired, "流水游标无效"))
			return
		}
		query += ` AND (r.occurred_at,r.entry_id) < (?,?)`
		args = append(args, t, parts[1])
	}

	query += ` ORDER BY r.occurred_at DESC, r.entry_id DESC LIMIT ?`
	args = append(args, limit+1)

	items, err := s.entryViews(r, query, args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检索流水失败"))
		return
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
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
		Splits      []service.SplitInput `json:"splits,omitempty"`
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

	tx, txErr := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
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
	if c.IsPair() && in.AccountID != "" {
		writeError(w, r, domain.ErrValidation("共同本不允许附私人账户"))
		return
	}
	if c.IsPair() && kind == "refund" {
		writeError(w, r, domain.ErrValidation("请作废原退款后重新记录共同退款"))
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

	if c.IsPair() && kind == "expense" {
		if len(in.Splits) == 0 && oldAmount == in.AmountMinor {
			if _, err := tx.Exec(r.Context(), `INSERT INTO splits (id,book_id,revision_id,member_id,paid_minor,share_minor)
 SELECT 'spl_' || replace(gen_random_uuid()::text,'-',''),book_id,?,member_id,paid_minor,share_minor
 FROM splits WHERE book_id=? AND revision_id=?`, newRevID, c.BookID, oldRevID); err != nil {
				writeError(w, r, unavailable())
				return
			}
		} else if issue := service.WriteSplits(r.Context(), tx, c, newRevID, service.EntryInput{
			Kind: kind, AmountMinor: in.AmountMinor, Splits: in.Splits,
		}); issue != nil {
			writeError(w, r, issue)
			return
		}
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

// 作废与恢复共用冲回逻辑。保留每个账户的原生效日，跳过已经冲回的变动。
func reverseMovements(r *http.Request, tx *store.Tx, bookID, revisionID string) error {
	_, err := tx.Exec(r.Context(), `INSERT INTO movements
    (id, book_id, revision_id, account_id, delta_minor, effective_at, reverses_id)
 SELECT 'mov_' || replace(gen_random_uuid()::text,'-',''), m.book_id, m.revision_id,
        m.account_id, -m.delta_minor, m.effective_at, m.id
 FROM movements m WHERE m.book_id=? AND m.revision_id=? AND m.reverses_id IS NULL
   AND NOT EXISTS (SELECT 1 FROM movements rev WHERE rev.reverses_id=m.id)`, bookID, revisionID)
	return err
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

	tx, txErr := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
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
	if err := tx.QueryRow(r.Context(),
		`SELECT id, amount_minor FROM entry_revisions WHERE book_id = ? AND entry_id = ? AND revision = ?`,
		c.BookID, entryID, currentVersion).Scan(&revID, &amount); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取版本失败"))
		return
	}
	if err := reverseMovements(r, tx, c.BookID, revID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "冲回变动失败"))
		return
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

	tx, txErr := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	entryID := PathParam(r, "entry_id")
	var currentVersion int64
	var currentRevisionID string
	if err := tx.QueryRow(r.Context(),
		`SELECT e.current_version, rv.id FROM entries e JOIN entry_revisions rv
		 ON (rv.book_id,rv.entry_id,rv.revision)=(e.book_id,e.id,e.current_version)
		 WHERE e.book_id = ? AND e.id = ? FOR UPDATE OF e`,
		c.BookID, entryID).Scan(&currentVersion, &currentRevisionID); err != nil {
		writeError(w, r, domain.ErrNotVisible("流水不存在"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("流水已被更新，请核对后重试", currentVersion))
		return
	}

	// 先冲回当前版本，避免恢复时在账户汇总里同时保留新旧两笔。
	if err := reverseMovements(r, tx, c.BookID, currentRevisionID); err != nil {
		writeError(w, r, unavailable())
		return
	}
	newRevision := currentVersion + 1
	newRevID := store.NewID("rev")
	var sourceID string
	var accountID sql.NullString
	err := tx.QueryRow(r.Context(), `WITH source AS (
    SELECT * FROM entry_revisions WHERE book_id=? AND entry_id=? AND revision=?
 )
 INSERT INTO entry_revisions (id,book_id,entry_id,revision,amount_minor,currency,occurred_at,
    category_id,account_id,to_account_id,merchant,note,reason,tags,reimbursable_minor,created_by)
 SELECT ?,book_id,entry_id,?,amount_minor,currency,occurred_at,category_id,account_id,
    to_account_id,merchant,note,?,tags,reimbursable_minor,? FROM source
 RETURNING (SELECT id FROM source),account_id`,
		c.BookID, entryID, in.Revision, newRevID, newRevision, "恢复到版本 "+itoa64(in.Revision), sess.UserID).Scan(&sourceID, &accountID)
	if err == sql.ErrNoRows {
		writeError(w, r, domain.ErrNotVisible("指定的历史版本不存在"))
		return
	}
	if err != nil {
		writeError(w, r, unavailable())
		return
	}

	// 按原收付方向恢复，包括转账两端。旧版更正的冲回行没有标记，取各账户最早的变动。
	var delta int64
	err = tx.QueryRow(r.Context(), `WITH original AS (
    SELECT DISTINCT ON (account_id) book_id, account_id, delta_minor, effective_at
    FROM movements WHERE book_id=? AND revision_id=? AND reverses_id IS NULL
    ORDER BY account_id, created_at, id
 ), restored AS (
    INSERT INTO movements (id,book_id,revision_id,account_id,delta_minor,effective_at)
    SELECT 'mov_' || replace(gen_random_uuid()::text,'-',''),book_id,?,account_id,delta_minor,effective_at
    FROM original RETURNING account_id,delta_minor
 )
 SELECT COALESCE(SUM(delta_minor),0) FROM restored WHERE account_id=?`,
		c.BookID, sourceID, newRevID, accountID).Scan(&delta)
	if err != nil {
		writeError(w, r, unavailable())
		return
	}
	if c.IsPair() {
		if _, err := tx.Exec(r.Context(), `INSERT INTO splits (id,book_id,revision_id,member_id,paid_minor,share_minor)
 SELECT 'spl_' || replace(gen_random_uuid()::text,'-',''),book_id,?,member_id,paid_minor,share_minor
 FROM splits WHERE book_id=? AND revision_id=?`, newRevID, c.BookID, sourceID); err != nil {
			writeError(w, r, unavailable())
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
	raw, appErr := readBodyInto(r, &in)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		writeError(w, r, domain.ErrValidation("退款金额必须为正整数分").
			WithField("/amount_minor", "POSITIVE", "金额必须为正"))
		return
	}
	if c.IsPair() && (in.AccountID != "" || in.RefundMemberID == "") {
		writeError(w, r, domain.ErrValidation("共同退款请指定收款人，不可关联私人账户"))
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

	tx, scope := s.beginVersionedChange(w, r, sess, c, raw)
	if tx == nil {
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
	if c.IsPair() {
		if issue := service.WriteRefundSplits(r.Context(), tx, c.BookID, entryID, revID, in.RefundMemberID, in.AmountMinor, refunded); issue != nil {
			writeError(w, r, issue)
			return
		}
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
	receipt := service.Receipt{
		ID: refundID, Status: "posted", Version: 1, BookSeq: seq,
		Impact: service.Impact{ExpenseDeltaMinor: -in.AmountMinor},
	}
	if accountID != "" {
		receipt.Impact.AccountDeltaMinor = &in.AmountMinor
	}
	response, err := json.Marshal(receipt)
	if err != nil || tx.FinishIdempotency(r.Context(), scope, http.StatusCreated, response, refundID) != nil || tx.Commit() != nil {
		writeError(w, r, unavailable())
		return
	}
	writeJSON(w, http.StatusCreated, receipt)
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

	tx, txErr := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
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
	tx, err := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
	if err != nil {
		writeError(w, r, unavailable())
		return
	}
	defer tx.Rollback()
	var currentVersion int64
	if err := tx.QueryRow(r.Context(), `SELECT current_version FROM entries WHERE book_id=? AND id=? FOR UPDATE`, c.BookID, entryID).Scan(&currentVersion); err != nil {
		writeError(w, r, domain.ErrNotVisible("原单不存在"))
		return
	}
	if currentVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("原单已被更新，请核对后重试", currentVersion))
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE entry_revisions SET reimbursable_minor=0,reason=? WHERE book_id=? AND entry_id=? AND revision=?`, in.Reason, c.BookID, entryID, currentVersion); err != nil {
		writeError(w, r, unavailable())
		return
	}
	if err := tx.RecordChange(r.Context(), "entry", entryID, "claim_closed"); err != nil {
		writeError(w, r, unavailable())
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, unavailable())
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
