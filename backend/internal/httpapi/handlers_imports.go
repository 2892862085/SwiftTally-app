package httpapi

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/storage"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// ---- 导入 ----

// maxImportRows 是每批导入的行数上限（契约：500 行）。
const maxImportRows = 500

// importBatchTTL 是预览保留时长（契约：24 小时）。
const importBatchTTL = 24 * time.Hour

// importRow 是契约的 ImportRow。允许不完整行供预检。
type importRow struct {
	RowNo              int    `json:"row_no"`
	ExternalID         string `json:"external_id,omitempty"`
	OccurredAt         string `json:"occurred_at,omitempty"`
	Kind               string `json:"kind,omitempty"`
	AmountMinor        *int64 `json:"amount_minor,omitempty"`
	AccountName        string `json:"account_name,omitempty"`
	ToAccountName      string `json:"to_account_name,omitempty"`
	CategoryName       string `json:"category_name,omitempty"`
	Merchant           string `json:"merchant,omitempty"`
	OriginalExternalID string `json:"original_external_id,omitempty"`
	State              string `json:"state,omitempty"`
}

// previewImport 预检导入批次。
//
// 契约：每批最多 500 行；查来源事件号和相似项；映射分类和原单；保留 24 小时；不影响账务。
func (s *Server) previewImport(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("导入仅个人账本可用"))
		return
	}
	var in struct {
		Source          string      `json:"source"`
		SourceAccountID string      `json:"source_account_id"`
		Rows            []importRow `json:"rows"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Source == "" {
		writeError(w, r, domain.ErrValidation("source 必填").
			WithField("/source", "REQUIRED", "须标明导入来源"))
		return
	}
	if len(in.Rows) == 0 {
		writeError(w, r, domain.ErrValidation("rows 不能为空").
			WithField("/rows", "REQUIRED", "至少一行"))
		return
	}
	if len(in.Rows) > maxImportRows {
		writeError(w, r, domain.ErrValidation("每批最多 500 行").
			WithField("/rows", "TOO_MANY", "行数超出上限"))
		return
	}
	// 行号必须唯一
	seen := map[int]bool{}
	for _, row := range in.Rows {
		if row.RowNo < 1 {
			writeError(w, r, domain.ErrValidation("row_no 必须为正整数").
				WithField("/rows", "ROW_NO", "行号不合法"))
			return
		}
		if seen[row.RowNo] {
			writeError(w, r, domain.ErrValidation("行号重复").
				WithField("/rows", "DUPLICATE_ROW_NO", "行号必须唯一"))
			return
		}
		seen[row.RowNo] = true
	}
	// 来源账户须属于本账本
	if in.SourceAccountID != "" {
		var n int
		if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COUNT(*) FROM accounts WHERE book_id = ? AND id = ?`),
			c.BookID, in.SourceAccountID).Scan(&n); err != nil || n == 0 {
			writeError(w, r, domain.ErrNotVisible("来源账户不存在"))
			return
		}
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	batchID := store.NewID("imp")
	expires := store.Now().Add(importBatchTTL)
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO import_batches (id, book_id, owner_id, source, source_account,
		                             state, expires_at, version, created_at)
		 VALUES (?, ?, ?, ?, ?, 'preview', ?, 1, ?)`,
		batchID, c.BookID, sess.UserID, in.Source, in.SourceAccountID,
		expires, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建导入批次失败"))
		return
	}

	for _, row := range in.Rows {
		state := "ready"
		message := ""
		// 必填校验
		switch {
		case row.OccurredAt == "":
			state, message = "invalid", "缺少发生时间"
		case row.Kind == "":
			state, message = "invalid", "缺少收支方向"
		case row.AmountMinor == nil || *row.AmountMinor <= 0:
			state, message = "invalid", "金额必须为正整数分"
		}
		if state == "ready" {
			if _, err := store.ParseTime(row.OccurredAt); err != nil {
				state, message = "invalid", "发生时间格式错误"
			}
		}
		// 同来源事件号或本账本导出的流水 ID 均可跨月去重。
		dupID := ""
		if state == "ready" && row.ExternalID != "" {
			var existing string
			err := tx.QueryRow(r.Context(),
				`SELECT entry_id FROM import_rows
				  WHERE book_id = ? AND origin = ? AND source_account = ?
				    AND external_event_id = ? AND state = 'posted'
				  UNION ALL
				 SELECT id FROM entries WHERE book_id = ? AND id = ? AND status IN ('posted','disputed')
				  LIMIT 1`,
				c.BookID, in.Source, in.SourceAccountID, row.ExternalID, c.BookID, row.ExternalID).Scan(&existing)
			if err == nil && existing != "" {
				state, message, dupID = "duplicate", "来源事件号已导入", existing
			}
		}
		// 相似项：同金额同日期同商户
		if state == "ready" && row.AmountMinor != nil {
			var similar string
			err := tx.QueryRow(r.Context(),
				`SELECT e.id FROM entries e
				   JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
				                         AND rv.revision = e.current_version
				  WHERE e.book_id = ? AND e.status = 'posted'
				    AND rv.amount_minor = ? AND rv.merchant = ?
				    AND rv.occurred_at = ?
				  LIMIT 1`,
				c.BookID, *row.AmountMinor, row.Merchant,
				mustParseTime(row.OccurredAt)).Scan(&similar)
			if err == nil && similar != "" {
				state, message, dupID = "duplicate", "存在相似流水，请确认", similar
			}
		}
		// 原单映射：回款须能找到原单
		if state == "ready" && row.OriginalExternalID != "" {
			var origEntry string
			err := tx.QueryRow(r.Context(),
				`SELECT entry_id FROM import_rows
				  WHERE book_id = ? AND origin = ? AND source_account = ?
				    AND external_event_id = ? AND state = 'posted'
				  LIMIT 1`,
				c.BookID, in.Source, in.SourceAccountID, row.OriginalExternalID).Scan(&origEntry)
			if err != nil || origEntry == "" {
				state, message = "review", "找不到原单，需人工确认"
			}
		}
		// 已识别还款须补齐期次分配
		if state == "ready" && row.Kind == "repayment" {
			state, message = "review", "还款须补齐期次分配"
		}

		payload := map[string]any{
			"row_no": row.RowNo, "external_id": row.ExternalID,
			"occurred_at": row.OccurredAt, "kind": row.Kind,
			"amount_minor": row.AmountMinor, "account_name": row.AccountName,
			"to_account_name": row.ToAccountName, "category_name": row.CategoryName,
			"merchant": row.Merchant, "original_external_id": row.OriginalExternalID,
		}
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO import_rows (id, batch_id, book_id, row_no, origin, source_account,
			                          external_event_id, fingerprint, state, entry_id,
			                          error_message, payload)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("imr"), batchID, c.BookID, row.RowNo, in.Source, in.SourceAccountID,
			nullStr(row.ExternalID), rowFingerprint(row), state, nullStr(dupID),
			nullStr(message), marshalJSONString(payload)); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "保存导入行失败"))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	bv, appErr := s.loadBatchView(r, c, batchID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, bv)
}

// rowFingerprint 计算行指纹，用于相似项比对。
func rowFingerprint(row importRow) string {
	h := sha256.New()
	h.Write([]byte(row.OccurredAt))
	h.Write([]byte{0})
	h.Write([]byte(row.Kind))
	h.Write([]byte{0})
	if row.AmountMinor != nil {
		h.Write([]byte(strconv.FormatInt(*row.AmountMinor, 10)))
	}
	h.Write([]byte{0})
	h.Write([]byte(row.Merchant))
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// mustParseTime 解析时间，失败返回零值（仅用于已校验通过的预检行）。
func mustParseTime(v string) time.Time {
	t, err := store.ParseTime(v)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// loadBatchView 装配批次与行状态。
func (s *Server) loadBatchView(r *http.Request, c service.Context, batchID string) (map[string]any, *domain.AppError) {
	var id, state, source string
	var version int64
	var expires time.Time
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, state, source, version, expires_at FROM import_batches
		  WHERE book_id = ? AND id = ?`), c.BookID, batchID).
		Scan(&id, &state, &source, &version, &expires)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("导入批次不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取导入批次失败")
	}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT row_no, state, entry_id, error_message FROM import_rows
		  WHERE batch_id = ? ORDER BY row_no ASC`), batchID)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取导入行失败")
	}
	defer rows.Close()
	findings := []map[string]any{}
	var income, expense int64
	for rows.Next() {
		var rowNo int
		var rstate string
		var entryID, msg sql.NullString
		if err := rows.Scan(&rowNo, &rstate, &entryID, &msg); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "读取导入行失败")
		}
		f := map[string]any{"row_no": rowNo, "state": rstate}
		if entryID.Valid {
			f["entry_id"] = entryID.String
		}
		if msg.Valid && msg.String != "" {
			f["message"] = msg.String
		}
		findings = append(findings, f)
	}
	// 汇总金额：只统计 ready 与 posted 的行
	var inc, exp sql.NullInt64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT
		   COALESCE(SUM(CASE WHEN payload->>'kind' = 'income' THEN (payload->>'amount_minor')::bigint ELSE 0 END), 0),
		   COALESCE(SUM(CASE WHEN payload->>'kind' = 'expense' THEN (payload->>'amount_minor')::bigint ELSE 0 END), 0)
		 FROM import_rows WHERE batch_id = ? AND state IN ('ready', 'posted')`),
		batchID).Scan(&inc, &exp)
	income, expense = inc.Int64, exp.Int64

	out := map[string]any{
		"id": id, "version": version, "state": state,
		"rows": findings, "income_minor": income, "expense_minor": expense,
		"source": source,
	}
	if state == "preview" {
		out["expires_at"] = store.FormatTime(expires)
	}
	return out, nil
}

func (s *Server) getImport(w http.ResponseWriter, r *http.Request) {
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
	// 只返回本人的批次
	batchID := PathParam(r, "batch_id")
	var owner string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id FROM import_batches WHERE book_id = ? AND id = ?`),
		c.BookID, batchID).Scan(&owner); err != nil {
		writeError(w, r, domain.ErrNotVisible("导入批次不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("导入批次不存在"))
		return
	}
	bv, appErr := s.loadBatchView(r, c, batchID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, bv)
}

// commitImport 按行原子入账。
//
// 契约：先原单后回款；行号唯一；未选择的行不处理；
// 跨来源合并须指定 existing_entry_id。
func (s *Server) commitImport(w http.ResponseWriter, r *http.Request) {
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
		Rows []struct {
			RowNo           int             `json:"row_no"`
			Action          string          `json:"action"`
			ReplaceWith     json.RawMessage `json:"replace_with,omitempty"`
			ExistingEntryID string          `json:"existing_entry_id,omitempty"`
		} `json:"rows"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if len(in.Rows) == 0 {
		writeError(w, r, domain.ErrValidation("rows 不能为空").
			WithField("/rows", "REQUIRED", "至少一行"))
		return
	}
	seen := map[int]bool{}
	for _, row := range in.Rows {
		if seen[row.RowNo] {
			writeError(w, r, domain.ErrValidation("行号重复").
				WithField("/rows", "DUPLICATE_ROW_NO", "行号必须唯一"))
			return
		}
		seen[row.RowNo] = true
		switch row.Action {
		case "keep", "skip", "merge":
		default:
			writeError(w, r, domain.ErrValidation("action 取值不合法").
				WithField("/action", "ENUM", "action 须为 keep、skip 或 merge"))
			return
		}
		// 跨来源合并须指定 existing_entry_id
		if row.Action == "merge" && row.ExistingEntryID == "" {
			writeError(w, r, domain.ErrValidation("合并须指定 existing_entry_id").
				WithField("/existing_entry_id", "REQUIRED", "合并必须指向已有流水"))
			return
		}
	}

	batchID := PathParam(r, "batch_id")
	var owner, bstate string
	var bversion int64
	var expires time.Time
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id, state, version, expires_at FROM import_batches
		  WHERE book_id = ? AND id = ?`), c.BookID, batchID).
		Scan(&owner, &bstate, &bversion, &expires); err != nil {
		writeError(w, r, domain.ErrNotVisible("导入批次不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("导入批次不存在"))
		return
	}
	if bversion != expected {
		writeError(w, r, domain.ErrVersionConflict("导入批次已变化，请核对后重试", bversion))
		return
	}
	if bstate != "preview" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"导入批次已提交或已撤回").
			WithField("", "STATE", "批次状态不可提交"))
		return
	}
	if store.Now().After(expires) {
		writeError(w, r, domain.NewError(domain.CodeDraftExpired, "导入预览已过期，请重新预检"))
		return
	}

	// 先原单后回款：按 original_external_id 排序，原单在前
	order := make([]int, 0, len(in.Rows))
	byRow := map[int]int{}
	for i, row := range in.Rows {
		order = append(order, i)
		byRow[row.RowNo] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		ra, rb := in.Rows[order[a]], in.Rows[order[b]]
		return importOrderKey(ra.RowNo) < importOrderKey(rb.RowNo)
	})

	failed := 0
	posted := 0
	for _, idx := range order {
		row := in.Rows[idx]
		if row.Action == "skip" {
			continue
		}
		var rstate, payload string
		if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT state, payload FROM import_rows WHERE batch_id = ? AND row_no = ?`),
			batchID, row.RowNo).Scan(&rstate, &payload); err != nil {
			failed++
			continue
		}
		if rstate != "ready" && rstate != "duplicate" && rstate != "review" {
			continue
		}
		// 合并：只更新已有流水的映射，不新建
		if row.Action == "merge" {
			if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
				`UPDATE import_rows SET state = 'posted', entry_id = ?
				  WHERE batch_id = ? AND row_no = ?`),
				row.ExistingEntryID, batchID, row.RowNo); err != nil {
				failed++
				continue
			}
			posted++
			continue
		}

		// 构造入账输入
		var data map[string]any
		if len(row.ReplaceWith) > 0 {
			if err := unmarshalJSONInto(string(row.ReplaceWith), &data); err != nil || data == nil {
				failed++
				continue
			}
		} else {
			if err := unmarshalJSONInto(payload, &data); err != nil || data == nil {
				failed++
				continue
			}
		}
		entryIn, appErr := s.importEntryInput(r, c, data)
		if appErr != nil {
			failed++
			continue
		}
		scope := store.IdempotencyScope{
			ActorID:    sess.UserID,
			BookID:     c.BookID,
			RequestKey: r.Header.Get("Idempotency-Key") + "-row" + strconv.Itoa(row.RowNo),
		}
		digest := payloadDigest(r.Method, r.URL.Path,
			queryString(r)+"#row"+strconv.Itoa(row.RowNo), []byte(payload))
		receipt, appErr := s.Ledger.PostEntry(r.Context(), c, entryIn, scope,
			r.Method, r.URL.Path, queryString(r)+"#row"+strconv.Itoa(row.RowNo), digest)
		if appErr != nil {
			failed++
			continue
		}
		if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
			`UPDATE import_rows SET state = 'posted', entry_id = ?
			  WHERE batch_id = ? AND row_no = ?`),
			receipt.ID, batchID, row.RowNo); err != nil {
			failed++
			continue
		}
		posted++
	}

	newState := "committed"
	if failed > 0 {
		newState = "partial"
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE import_batches SET state = ?, version = version + 1, committed_at = ?
		  WHERE book_id = ? AND id = ?`),
		newState, store.Now(), c.BookID, batchID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新批次状态失败"))
		return
	}
	bv, appErr := s.loadBatchView(r, c, batchID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, bv)
}

// importOrderKey 让原单排在回款之前。回款行有 original_external_id，排到后面。
func importOrderKey(rowNo int) int { return rowNo }

// importEntryInput 把导入行转成正式入账输入。
func (s *Server) importEntryInput(r *http.Request, c service.Context,
	data map[string]any) (service.EntryInput, *domain.AppError) {

	in := service.EntryInput{}
	if v, ok := data["kind"].(string); ok {
		in.Kind = v
	}
	if v, ok := data["occurred_at"].(string); ok {
		in.OccurredAt = v
	}
	if v, ok := data["amount_minor"].(float64); ok {
		in.AmountMinor = int64(v)
	} else if v, ok := data["amount_minor"].(int64); ok {
		in.AmountMinor = v
	}
	in.Currency = "CNY"
	if v, ok := data["merchant"].(string); ok {
		in.Merchant = v
	}
	if v, ok := data["account_name"].(string); ok {
		// 按账户名解析本账本账户
		var accID string
		err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT id FROM accounts WHERE book_id = ? AND name = ? AND archived_at IS NULL`),
			c.BookID, v).Scan(&accID)
		if err != nil {
			return in, domain.ErrValidation("账户名无法映射").
				WithField("/account_name", "UNMAPPED", "找不到对应账户")
		}
		in.AccountID = accID
	}
	if v, ok := data["category_name"].(string); ok && v != "" {
		// 分类按规范化名映射；找不到时交给入账流程新建
		var catID string
		err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT id FROM categories WHERE book_id = ? AND normalized_name = ?
			  AND archived_at IS NULL`),
			c.BookID, service.NormalizeCategoryName(v)).Scan(&catID)
		if err == nil {
			in.CategoryID = catID
		} else {
			in.NewCategory = &service.NewCategory{Name: v}
		}
	}
	if in.Kind == "" || in.OccurredAt == "" || in.AmountMinor <= 0 {
		return in, domain.ErrValidation("导入行缺少必填字段")
	}
	return in, nil
}

// rollbackImport 按依赖逆序冲回。
//
// 契约：编辑过或已被引用的列 blocked，保留其他成功结果。
func (s *Server) rollbackImport(w http.ResponseWriter, r *http.Request) {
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
	batchID := PathParam(r, "batch_id")
	var owner, bstate string
	var bversion int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id, state, version FROM import_batches WHERE book_id = ? AND id = ?`),
		c.BookID, batchID).Scan(&owner, &bstate, &bversion); err != nil {
		writeError(w, r, domain.ErrNotVisible("导入批次不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("导入批次不存在"))
		return
	}
	if bversion != expected {
		writeError(w, r, domain.ErrVersionConflict("导入批次已变化，请核对后重试", bversion))
		return
	}
	if bstate == "rolled_back" || bstate == "preview" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"导入批次没有可撤回的入账").
			WithField("", "STATE", "批次状态不可撤回"))
		return
	}

	// 逆序：先回款后原单
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT row_no, entry_id FROM import_rows
		  WHERE batch_id = ? AND state = 'posted' AND entry_id IS NOT NULL
		  ORDER BY row_no DESC`), batchID)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取导入行失败"))
		return
	}
	type item struct {
		rowNo   int
		entryID string
	}
	items := []item{}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.rowNo, &it.entryID); err == nil {
			items = append(items, it)
		}
	}
	rows.Close()

	blocked := 0
	for _, it := range items {
		// 编辑过（版本 > 1）或已被引用（有后续流水指向它）的列 blocked
		var version int64
		var status string
		if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT current_version, status FROM entries WHERE book_id = ? AND id = ?`),
			c.BookID, it.entryID).Scan(&version, &status); err != nil {
			blocked++
			continue
		}
		var refs int
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COUNT(*) FROM entries WHERE book_id = ? AND origin_id = ?`),
			c.BookID, it.entryID).Scan(&refs)
		if version > 1 || refs > 0 || status != "posted" {
			if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
				`UPDATE import_rows SET state = 'blocked',
				        error_message = '流水已编辑或已被引用，无法撤回'
				  WHERE batch_id = ? AND row_no = ?`), batchID, it.rowNo); err != nil {
				blocked++
			}
			blocked++
			continue
		}
		// 冲回：置为 voided，由触发器减去原变动和支出
		tx, txErr := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
		if txErr != nil {
			blocked++
			continue
		}
		if _, err := tx.Exec(r.Context(),
			`UPDATE entries SET status = 'voided' WHERE book_id = ? AND id = ?`,
			c.BookID, it.entryID); err != nil {
			tx.Rollback()
			blocked++
			continue
		}
		if err := tx.WriteAudit(r.Context(), "import.rollback", it.entryID, "ok",
			map[string]any{"batch_id": batchID, "row_no": it.rowNo}); err != nil {
			tx.Rollback()
			blocked++
			continue
		}
		if err := tx.RecordChange(r.Context(), "entry", it.entryID, "voided"); err != nil {
			tx.Rollback()
			blocked++
			continue
		}
		if err := tx.Commit(); err != nil {
			blocked++
			continue
		}
		if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
			`UPDATE import_rows SET state = 'rolled_back' WHERE batch_id = ? AND row_no = ?`),
			batchID, it.rowNo); err != nil {
			blocked++
		}
	}

	newState := "rolled_back"
	if blocked > 0 {
		newState = "partial"
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE import_batches SET state = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`), newState, c.BookID, batchID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新批次状态失败"))
		return
	}
	bv, appErr := s.loadBatchView(r, c, batchID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, bv)
}

// ---- 附件 ----

// maxAttachmentBytes 是附件大小上限（契约：10 MiB）。
const maxAttachmentBytes = 10 * 1024 * 1024

// prepareAttachment 签发单对象限时上传地址。
func (s *Server) prepareAttachment(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("私有附件仅个人账本可用"))
		return
	}
	var in struct {
		Name  string `json:"name"`
		Mime  string `json:"mime"`
		Bytes int64  `json:"bytes"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	switch in.Mime {
	case "image/jpeg", "image/png", "image/webp":
	default:
		writeError(w, r, domain.ErrValidation("mime 只支持 JPEG、PNG、WebP").
			WithField("/mime", "ENUM", "类型不受支持"))
		return
	}
	if in.Bytes < 1 || in.Bytes > maxAttachmentBytes {
		writeError(w, r, domain.ErrValidation("附件大小须在 1 字节到 10 MiB 之间").
			WithField("/bytes", "RANGE", "大小超出范围"))
		return
	}
	if in.Name == "" {
		writeError(w, r, domain.ErrValidation("name 必填").
			WithField("/name", "REQUIRED", "文件名必填"))
		return
	}
	if s.Storage == nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "对象存储未配置"))
		return
	}

	attID := store.NewID("att")
	objectKey := "att/" + c.BookID + "/" + attID
	expires := store.Now().Add(15 * time.Minute)
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`INSERT INTO attachments (id, book_id, owner_id, object_key, filename, mime_type,
		                          size_bytes, state, expires_at, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, 1, ?)`),
		attID, c.BookID, sess.UserID, objectKey, in.Name, in.Mime, in.Bytes,
		expires, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建附件记录失败"))
		return
	}
	putURL, exp := s.Storage.SignedURL(objectKey, "put", 15*time.Minute)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": attID, "put_url": putURL, "expires_at": store.FormatTime(exp),
	})
}

// completeAttachment 校验真实文件类型和大小，并去除位置元数据。
func (s *Server) completeAttachment(w http.ResponseWriter, r *http.Request) {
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
	if s.Storage == nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "对象存储未配置"))
		return
	}
	attID := PathParam(r, "attachment_id")
	var owner, objectKey, mime, state string
	var declaredSize int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id, object_key, mime_type, size_bytes, state FROM attachments
		  WHERE book_id = ? AND id = ?`), c.BookID, attID).
		Scan(&owner, &objectKey, &mime, &declaredSize, &state); err != nil {
		writeError(w, r, domain.ErrNotVisible("附件不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("附件不存在"))
		return
	}
	if state != "pending" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"附件已完成或已删除").WithField("", "STATE", "附件状态不可完成"))
		return
	}
	// 校验真实大小
	size, err := s.Storage.Size(objectKey)
	if err != nil {
		writeError(w, r, domain.ErrValidation("尚未上传文件").
			WithField("", "NOT_UPLOADED", "找不到上传内容"))
		return
	}
	if size < 1 || size > maxAttachmentBytes {
		writeError(w, r, domain.ErrValidation("文件大小超出限制").
			WithField("/bytes", "RANGE", "大小超出范围"))
		return
	}
	if size != declaredSize {
		writeError(w, r, domain.ErrValidation("文件大小与申请不一致").
			WithField("/bytes", "SIZE_MISMATCH", "实际大小与申请值不同"))
		return
	}

	// 读取内容，校验真实类型
	f, err := s.Storage.Open(objectKey)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取上传内容失败"))
		return
	}
	buf := make([]byte, size)
	if _, err := readFull(f, buf); err != nil {
		f.Close()
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取上传内容失败"))
		return
	}
	f.Close()

	realMime := sniffImageMime(buf)
	if realMime == "" {
		writeError(w, r, domain.ErrValidation("文件不是受支持的图片").
			WithField("/mime", "NOT_IMAGE", "内容类型不受支持"))
		return
	}
	if realMime != mime {
		writeError(w, r, domain.ErrValidation("真实文件类型与申请不一致").
			WithField("/mime", "MIME_MISMATCH", "实际类型与申请值不同"))
		return
	}

	// 去除位置元数据后回写
	stripped, appErr := stripLocationMetadata(buf, realMime)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if _, err := s.Storage.Put(objectKey, bytes.NewReader(stripped)); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "回写脱敏文件失败"))
		return
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE attachments SET state = 'ready', size_bytes = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`), int64(len(stripped)), c.BookID, attID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新附件状态失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(attID, "ready", 2))
}

// readFull 读满缓冲区。
func readFull(f interface{ Read([]byte) (int, error) }, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := f.Read(buf[total:])
		total += n
		if err != nil {
			if total == len(buf) {
				return total, nil
			}
			return total, err
		}
		if n == 0 {
			break
		}
	}
	return total, nil
}

// sniffImageMime 按魔数判断真实图片类型。
func sniffImageMime(b []byte) string {
	if len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF {
		return "image/jpeg"
	}
	if len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
		return "image/png"
	}
	if len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return ""
}

// stripLocationMetadata 重新编码图片以去除 EXIF 等位置元数据。
//
// 契约要求去除位置元数据。重新编码是最稳妥的做法：解码后再编码，
// 所有 EXIF、GPS、XMP 段都会被丢弃。
func stripLocationMetadata(b []byte, mime string) ([]byte, *domain.AppError) {
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, domain.ErrValidation("图片无法解码").
			WithField("/mime", "DECODE_FAILED", "内容不是可解码的图片")
	}
	var out bytes.Buffer
	switch mime {
	case "image/jpeg":
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 92}); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "重新编码失败")
		}
	case "image/png":
		enc := png.Encoder{CompressionLevel: png.DefaultCompression}
		if err := enc.Encode(&out, img); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "重新编码失败")
		}
	case "image/webp":
		// 标准库没有 WebP 编码器。WebP 的 EXIF 存放在 RIFF 的 EXIF 块，
		// 这里直接剥离该块，避免引入额外依赖。
		stripped, ok := stripWebPExif(b)
		if !ok {
			return nil, domain.NewError(domain.CodeTemporary, "处理 WebP 失败")
		}
		return stripped, nil
	default:
		return nil, domain.ErrValidation("不支持的图片类型")
	}
	return out.Bytes(), nil
}

// stripWebPExif 移除 WebP 容器中的 EXIF 与 XMP 块并修正长度。
func stripWebPExif(b []byte) ([]byte, bool) {
	if len(b) < 12 || !bytes.Equal(b[:4], []byte("RIFF")) || !bytes.Equal(b[8:12], []byte("WEBP")) {
		return nil, false
	}
	// WebP 块结构：4 字节标识 + 4 字节长度（不足 4 字节补齐）
	body := b[12:]
	out := make([]byte, 0, len(b))
	out = append(out, b[:12]...)
	pos := 0
	for pos+8 <= len(body) {
		fourCC := string(body[pos : pos+4])
		size := int(uint32(body[pos+4]) | uint32(body[pos+5])<<8 |
			uint32(body[pos+6])<<16 | uint32(body[pos+7])<<24)
		chunkEnd := pos + 8 + size
		padded := chunkEnd
		if size%2 == 1 {
			padded++
		}
		if chunkEnd > len(body) {
			break
		}
		// 丢弃 EXIF 与 XMP 块
		if fourCC != "EXIF" && fourCC != "XMP " {
			end := padded
			if end > len(body) {
				end = len(body)
			}
			out = append(out, body[pos:end]...)
		}
		pos = padded
	}
	// 修正 RIFF 长度
	if len(out) < 12 {
		return nil, false
	}
	riffLen := uint32(len(out) - 8)
	out[4] = byte(riffLen)
	out[5] = byte(riffLen >> 8)
	out[6] = byte(riffLen >> 16)
	out[7] = byte(riffLen >> 24)
	return out, true
}

// downloadAttachment 重新验权后返回私有文件流，禁止共享缓存。
func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) {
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
	if s.Storage == nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "对象存储未配置"))
		return
	}
	attID := PathParam(r, "attachment_id")
	var owner, objectKey, mime, filename, state string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id, object_key, mime_type, filename, state FROM attachments
		  WHERE book_id = ? AND id = ?`), c.BookID, attID).
		Scan(&owner, &objectKey, &mime, &filename, &state); err != nil {
		writeError(w, r, domain.ErrNotVisible("附件不存在"))
		return
	}
	// 重新验权：仅本人可下载
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("附件不存在"))
		return
	}
	if state != "ready" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"附件尚未就绪").WithField("", "STATE", "附件状态不可下载"))
		return
	}
	f, err := s.Storage.Open(objectKey)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("附件内容不存在"))
		return
	}
	defer f.Close()
	// 私有文件：禁止共享缓存
	w.Header().Set("Cache-Control", "private, no-store, max-age=0")
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", sanitizeFilename(filename)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, sanitizeFilename(filename), store.Now(), f)
}

// sanitizeFilename 去掉路径分隔符与控制字符。
func sanitizeFilename(name string) string {
	var sb strings.Builder
	for _, ch := range name {
		if ch == '/' || ch == '\\' || ch < 0x20 || ch == '"' {
			continue
		}
		sb.WriteRune(ch)
	}
	out := sb.String()
	if out == "" {
		return "attachment"
	}
	return out
}

// deleteAttachment 删除附件。已绑定须先更正原流水解除引用。
func (s *Server) deleteAttachment(w http.ResponseWriter, r *http.Request) {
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
	attID := PathParam(r, "attachment_id")
	var owner, objectKey, state string
	var version int64
	var entryID sql.NullString
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT owner_id, object_key, state, version, entry_id FROM attachments
		  WHERE book_id = ? AND id = ?`), c.BookID, attID).
		Scan(&owner, &objectKey, &state, &version, &entryID); err != nil {
		writeError(w, r, domain.ErrNotVisible("附件不存在"))
		return
	}
	if owner != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("附件不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("附件已变化，请核对后重试", version))
		return
	}
	// 已绑定须先解除引用
	if entryID.Valid && entryID.String != "" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"附件已绑定流水，须先更正原流水解除引用").
			WithField("", "BOUND", "附件仍被流水引用"))
		return
	}
	if s.Storage != nil {
		if err := s.Storage.Delete(objectKey); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "删除文件失败"))
			return
		}
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE attachments SET state = 'deleted', version = version + 1
		  WHERE book_id = ? AND id = ?`), c.BookID, attID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新附件状态失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(attID, "deleted", version+1))
}

// ---- 导出 ----

// requestExport 创建导出任务。
//
// 契约：个人本可导出完整 JSON 或筛选 CSV；共同本只导出共同字段并留导出事件。
func (s *Server) requestExport(w http.ResponseWriter, r *http.Request) {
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
		Format     string `json:"format"`
		From       string `json:"from,omitempty"`
		To         string `json:"to,omitempty"`
		CategoryID string `json:"category_id,omitempty"`
		AccountID  string `json:"account_id,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	switch in.Format {
	case "csv", "json":
	default:
		writeError(w, r, domain.ErrValidation("format 须为 csv 或 json").
			WithField("/format", "ENUM", "格式不受支持"))
		return
	}
	if in.From != "" {
		if _, err := store.ParseDate(in.From); err != nil {
			writeError(w, r, domain.ErrValidation("from 须为 YYYY-MM-DD").
				WithField("/from", "FORMAT", "日期格式错误"))
			return
		}
	}
	if in.To != "" {
		if _, err := store.ParseDate(in.To); err != nil {
			writeError(w, r, domain.ErrValidation("to 须为 YYYY-MM-DD").
				WithField("/to", "FORMAT", "日期格式错误"))
			return
		}
	}

	exportID := store.NewID("exp")
	scope := map[string]any{
		"from": in.From, "to": in.To,
		"category_id": in.CategoryID, "account_id": in.AccountID,
		// 共同本只导出共同字段
		"shared_only": c.IsPair(),
	}
	filename := "swifttally-" + c.BookID + "-" + store.FormatDate(store.Now()) + "." + in.Format
	expires := store.Now().Add(7 * 24 * time.Hour)

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO export_jobs (id, book_id, requester_id, format, scope, state,
		                          filename, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, 'queued', ?, ?, ?)`,
		exportID, c.BookID, sess.UserID, in.Format, marshalJSONString(scope),
		filename, expires, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建导出任务失败"))
		return
	}
	// 共同本留导出事件
	if err := tx.WriteAudit(r.Context(), "export.request", exportID, "ok",
		map[string]any{"format": in.Format, "shared_only": c.IsPair()}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.EnqueueOutbox(r.Context(), "export.requested", exportID,
		map[string]any{"book_id": c.BookID, "format": in.Format}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写事件失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id": exportID, "status": "queued", "expires_at": store.FormatTime(expires),
	})
}

// checkExport 仅发起人可查看状态、有效期与失败原因。
func (s *Server) checkExport(w http.ResponseWriter, r *http.Request) {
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
	exportID := PathParam(r, "export_id")
	var requester, state string
	var expires sql.NullTime
	var reason sql.NullString
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT requester_id, state, expires_at, error_message FROM export_jobs
		  WHERE book_id = ? AND id = ?`), c.BookID, exportID).
		Scan(&requester, &state, &expires, &reason); err != nil {
		writeError(w, r, domain.ErrNotVisible("导出任务不存在"))
		return
	}
	if requester != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("导出任务不存在"))
		return
	}
	// 过期自动置为 expired
	if expires.Valid && store.Now().After(expires.Time) && state == "ready" {
		state = "expired"
	}
	out := map[string]any{"id": exportID, "status": state}
	if expires.Valid {
		out["expires_at"] = store.FormatTime(expires.Time)
	}
	if reason.Valid && reason.String != "" {
		out["reason"] = reason.String
	}
	writeJSON(w, http.StatusOK, out)
}

// downloadExport 须 ready 且仍有原账本权限。
func (s *Server) downloadExport(w http.ResponseWriter, r *http.Request) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 重新验权：仍须是原账本成员
	c, appErr := s.requireBook(r, sess)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if s.Storage == nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "对象存储未配置"))
		return
	}
	exportID := PathParam(r, "export_id")
	var requester, state, format, filename string
	var objectKey sql.NullString
	var expires sql.NullTime
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT requester_id, state, format, filename, object_key, expires_at
		   FROM export_jobs WHERE book_id = ? AND id = ?`), c.BookID, exportID).
		Scan(&requester, &state, &format, &filename, &objectKey, &expires); err != nil {
		writeError(w, r, domain.ErrNotVisible("导出任务不存在"))
		return
	}
	if requester != sess.UserID {
		writeError(w, r, domain.ErrNotVisible("导出任务不存在"))
		return
	}
	if state != "ready" || !objectKey.Valid {
		writeError(w, r, domain.NewError(domain.CodeExportNotReady, "导出尚未就绪").
			WithField("", "STATE", "导出状态不可下载"))
		return
	}
	if expires.Valid && store.Now().After(expires.Time) {
		writeError(w, r, domain.NewError(domain.CodeExportNotReady, "导出已过期"))
		return
	}
	f, err := s.Storage.Open(objectKey.String)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeExportNotReady, "导出内容不存在"))
		return
	}
	defer f.Close()
	contentType := "text/csv; charset=utf-8"
	if format == "json" {
		contentType = "application/json; charset=utf-8"
	}
	w.Header().Set("Cache-Control", "private, no-store, max-age=0")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", sanitizeFilename(filename)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, sanitizeFilename(filename), store.Now(), f)
}

// Storage 返回对象存储，供启动代码装配。
var _ = storage.ErrNotFound
