package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// CategoryView 是契约的 Category 结构。
type CategoryView struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	ParentID string `json:"parent_id,omitempty"`
	Icon     string `json:"icon,omitempty"`
	Pinned   bool   `json:"pinned"`
	Archived bool   `json:"archived"`
	Version  int64  `json:"version"`
}

func (s *Server) listCategories(w http.ResponseWriter, r *http.Request) {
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
	query := `SELECT id, kind, name, COALESCE(parent_id,''), icon, pinned,
	                 (archived_at IS NOT NULL), version
	            FROM category_catalog WHERE book_id = ?`
	args := []any{c.BookID}
	if v := q.Get("direction"); v != "" {
		if v != "income" && v != "expense" {
			writeError(w, r, domain.ErrValidation("direction 须为 income 或 expense").
				WithField("direction", "ENUM", "direction 取值不合法"))
			return
		}
		query += ` AND kind = ?`
		args = append(args, v)
	}
	if v := q.Get("parent_id"); v != "" {
		query += ` AND parent_id = ?`
		args = append(args, v)
	}
	if v := q.Get("q"); v != "" {
		query += ` AND (name ILIKE ? OR normalized_name LIKE ?)`
		like := "%" + v + "%"
		args = append(args, like, "%"+service.NormalizeCategoryName(v)+"%")
	}
	// 默认排除停用项
	if q.Get("include_archived") != "true" {
		query += ` AND archived_at IS NULL`
	}
	if cursor := q.Get("cursor"); cursor != "" {
		last, e := decodeCursor(cursor, c.BookID, "categories")
		if e != nil {
			writeError(w, r, e)
			return
		}
		query += " AND (pinned,COALESCE(last_used_at,created_at),id)<(SELECT pinned,COALESCE(last_used_at,created_at),id FROM categories WHERE id=? AND book_id=?)"
		args = append(args, last, c.BookID)
	}
	// 按置顶与最近使用排序
	query += ` ORDER BY pinned DESC, COALESCE(last_used_at, created_at) DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取分类失败"))
		return
	}
	defer rows.Close()
	items := []CategoryView{}
	for rows.Next() {
		var cv CategoryView
		if err := rows.Scan(&cv.ID, &cv.Kind, &cv.Name, &cv.ParentID, &cv.Icon,
			&cv.Pinned, &cv.Archived, &cv.Version); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取分类失败"))
			return
		}
		items = append(items, cv)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		items = items[:limit]
		out["items"] = items
		out["next_cursor"] = encodeCursor(c.BookID, "categories", items[len(items)-1].ID)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createCategory(w http.ResponseWriter, r *http.Request) {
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
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		ParentID string `json:"parent_id,omitempty"`
		Icon     string `json:"icon,omitempty"`
		Pinned   bool   `json:"pinned,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if e := validateIcon(in.Icon); e != nil {
		writeError(w, r, e)
		return
	}
	if !validName(strings.TrimSpace(in.Name)) {
		writeError(w, r, invalid("分类名称限 1 至 24 个字符"))
		return
	}
	if in.Icon == "" {
		in.Icon = "builtin:paw"
	}
	if in.Kind != "income" && in.Kind != "expense" {
		writeError(w, r, domain.ErrValidation("kind 须为 income 或 expense").
			WithField("/kind", "ENUM", "kind 取值不合法"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 同名有效项复用并返回已有 ID
	catID, created, appErr := s.Ledger.ResolveCategory(r.Context(), tx, c.BookID, in.Kind,
		"", &service.NewCategory{Name: in.Name, ParentID: in.ParentID}, sess.UserID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	{
		if _, err := tx.Exec(r.Context(),
			`UPDATE categories SET automatic=false,icon=CASE WHEN automatic OR ? THEN ? ELSE icon END, pinned = CASE WHEN ? THEN ? ELSE pinned END WHERE book_id = ? AND id = ?`,
			created, in.Icon, created, in.Pinned, c.BookID, catID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新分类失败"))
			return
		}
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	cv, appErr := s.loadCategoryView(r, c.BookID, catID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 契约：createCategory 成功返回 200 Category
	writeJSON(w, http.StatusOK, cv)
}

func (s *Server) loadCategoryView(r *http.Request, bookID, catID string) (*CategoryView, *domain.AppError) {
	var cv CategoryView
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, kind, name, COALESCE(parent_id,''), icon, pinned,
		        (archived_at IS NOT NULL), version
		   FROM categories WHERE book_id = ? AND id = ?`), bookID, catID).
		Scan(&cv.ID, &cv.Kind, &cv.Name, &cv.ParentID, &cv.Icon, &cv.Pinned,
			&cv.Archived, &cv.Version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("分类不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取分类失败")
	}
	return &cv, nil
}

func (s *Server) editCategory(w http.ResponseWriter, r *http.Request) {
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
		Name      *string `json:"name,omitempty"`
		ParentID  *string `json:"parent_id,omitempty"`
		Icon      *string `json:"icon,omitempty"`
		SortOrder *int    `json:"sort_order,omitempty"`
		Pinned    *bool   `json:"pinned,omitempty"`
		Archived  *bool   `json:"archived,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Icon != nil {
		if e := validateIcon(*in.Icon); e != nil {
			writeError(w, r, e)
			return
		}
	}
	if in.Name != nil && !validName(strings.TrimSpace(*in.Name)) {
		writeError(w, r, invalid("分类名称限 1 至 24 个字符"))
		return
	}
	// 至少修改一项
	if in.Name == nil && in.ParentID == nil && in.Icon == nil &&
		in.SortOrder == nil && in.Pinned == nil && in.Archived == nil {
		writeError(w, r, domain.ErrValidation("至少修改一项").
			WithField("", "EMPTY_PATCH", "PATCH 须提交至少一个字段"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	catID := PathParam(r, "category_id")
	var version int64
	var kind, curName, curParentKey string
	err := tx.QueryRow(r.Context(),
		`SELECT version, kind, name, parent_key FROM categories
		  WHERE book_id = ? AND id = ? FOR UPDATE`, c.BookID, catID).
		Scan(&version, &kind, &curName, &curParentKey)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("分类不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("分类已被更新，请核对后重试", version))
		return
	}

	// 不允许循环父级
	if in.ParentID != nil && *in.ParentID != "" {
		if *in.ParentID == catID {
			writeError(w, r, domain.ErrValidation("分类不能以自身为上级").
				WithField("/parent_id", "CYCLE", "不允许循环父级"))
			return
		}
		var parentBook string
		err := tx.QueryRow(r.Context(),
			`SELECT book_id FROM categories WHERE id = ?`, *in.ParentID).Scan(&parentBook)
		if err != nil || parentBook != c.BookID {
			writeError(w, r, domain.ErrNotVisible("上级分类不存在"))
			return
		}
	}

	// 改名保留 ID；规范化名参与唯一键
	if in.Name != nil {
		normalized := service.NormalizeCategoryName(*in.Name)
		parentKey := curParentKey
		if in.ParentID != nil {
			parentKey = *in.ParentID
		}
		var conflict string
		err := tx.QueryRow(r.Context(),
			`SELECT id FROM categories
			  WHERE book_id = ? AND kind = ? AND parent_key = ? AND normalized_name = ? AND id <> ?`,
			c.BookID, kind, parentKey, normalized, catID).Scan(&conflict)
		if err == nil {
			writeError(w, r, domain.NewError(domain.CodeValidationFailed,
				"同级同方向已存在同名分类").
				WithField("/name", "DUPLICATE", "规范化名称重复"))
			return
		}
		if _, err := tx.Exec(r.Context(),
			`UPDATE categories SET name = ?, normalized_name = ? WHERE book_id = ? AND id = ?`,
			*in.Name, normalized, c.BookID, catID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "改名失败"))
			return
		}
	}
	if in.ParentID != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE categories SET parent_id = ?, parent_key = ? WHERE book_id = ? AND id = ?`,
			nullStr(*in.ParentID), *in.ParentID, c.BookID, catID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "调整上级失败"))
			return
		}
	}
	if in.Icon != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE categories SET icon = ? WHERE book_id = ? AND id = ?`,
			*in.Icon, c.BookID, catID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新图标失败"))
			return
		}
	}
	if in.SortOrder != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE categories SET sort_order = ? WHERE book_id = ? AND id = ?`,
			*in.SortOrder, c.BookID, catID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新排序失败"))
			return
		}
	}
	if in.Pinned != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE categories SET pinned = ? WHERE book_id = ? AND id = ?`,
			*in.Pinned, c.BookID, catID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "更新置顶失败"))
			return
		}
	}
	if in.Archived != nil {
		if *in.Archived {
			if _, err := tx.Exec(r.Context(),
				`UPDATE categories SET archived_at = ? WHERE book_id = ? AND id = ?`,
				store.Now(), c.BookID, catID); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "停用分类失败"))
				return
			}
		} else {
			if _, err := tx.Exec(r.Context(),
				`UPDATE categories SET archived_at = NULL WHERE book_id = ? AND id = ?`,
				c.BookID, catID); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "恢复分类失败"))
				return
			}
		}
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE categories SET automatic=false,version = version + 1 WHERE book_id = ? AND id = ?`,
		c.BookID, catID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新版本失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	cv, appErr := s.loadCategoryView(r, c.BookID, catID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, cv)
}

func (s *Server) removeCategory(w http.ResponseWriter, r *http.Request) {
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
	catID := PathParam(r, "category_id")

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM categories WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, catID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("分类不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("分类已被更新，请核对后重试", version))
		return
	}
	// 仅允许无历史引用且无子分类的自建分类
	var refCount, childCount int
	if err := tx.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM entry_revisions WHERE book_id = ? AND category_id = ?`,
		c.BookID, catID).Scan(&refCount); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检查引用失败"))
		return
	}
	if err := tx.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM categories WHERE book_id = ? AND parent_id = ?`,
		c.BookID, catID).Scan(&childCount); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "检查子分类失败"))
		return
	}
	if refCount > 0 || childCount > 0 {
		writeError(w, r, domain.NewError(domain.CodeCategoryInUse,
			"分类有历史引用或子分类，不能删除，可改为停用").
			WithField("", "IN_USE", "已有流水引用或存在子分类"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM categories WHERE book_id = ? AND id = ?`, c.BookID, catID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "删除分类失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, ack(catID, "deleted", version+1))
}

func (s *Server) previewCategoryMerge(w http.ResponseWriter, r *http.Request) {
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
		TargetID string `json:"target_id"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.TargetID == "" {
		writeError(w, r, domain.ErrValidation("target_id 必填").
			WithField("/target_id", "REQUIRED", "目标分类必填"))
		return
	}
	catID := PathParam(r, "category_id")

	// 只统计同方向同账本的受影响流水、预算与模板
	var srcKind, tgtKind string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT kind FROM categories WHERE book_id = ? AND id = ?`), c.BookID, catID).Scan(&srcKind); err != nil {
		writeError(w, r, domain.ErrNotVisible("原分类不存在"))
		return
	}
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT kind FROM categories WHERE book_id = ? AND id = ?`), c.BookID, in.TargetID).Scan(&tgtKind); err != nil {
		writeError(w, r, domain.ErrNotVisible("目标分类不存在"))
		return
	}
	if srcKind != tgtKind {
		writeError(w, r, domain.ErrValidation("只能合并同方向的分类").
			WithField("/target_id", "DIRECTION_MISMATCH", "目标分类方向不同"))
		return
	}

	var entryCount, templateCount, budgetCount int
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COUNT(*) FROM entry_revisions WHERE book_id = ? AND category_id = ?`),
		c.BookID, catID).Scan(&entryCount)
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COUNT(*) FROM templates WHERE book_id = ? AND category_id = ?`),
		c.BookID, catID).Scan(&templateCount)
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COUNT(*) FROM budget_lines bl
		   JOIN budgets b ON b.id = bl.budget_id
		  WHERE b.book_id = ? AND bl.category_id = ?`),
		c.BookID, catID).Scan(&budgetCount)

	writeJSON(w, http.StatusOK, map[string]any{
		"source_id":     catID,
		"target_id":     in.TargetID,
		"entries":       entryCount,
		"templates":     templateCount,
		"budget_lines":  budgetCount,
		"preview_token": store.NewID("mpv"),
		"has_conflicts": budgetCount > 0,
	})
}

func (s *Server) mergeCategory(w http.ResponseWriter, r *http.Request) {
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
		TargetID     string `json:"target_id"`
		PreviewToken string `json:"preview_token"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	catID := PathParam(r, "category_id")

	tx, txErr := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var version int64
	if err := tx.QueryRow(r.Context(),
		`SELECT version FROM categories WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, catID).Scan(&version); err != nil {
		writeError(w, r, domain.ErrNotVisible("分类不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.NewError(domain.CodeStalePreview,
			"预览后分类已变化，请重新预览"))
		return
	}

	// 迁移关联并停用原分类
	if _, err := tx.Exec(r.Context(),
		`UPDATE entry_revisions SET category_id = ? WHERE book_id = ? AND category_id = ?`,
		in.TargetID, c.BookID, catID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "迁移流水失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE templates SET category_id = ? WHERE book_id = ? AND category_id = ?`,
		in.TargetID, c.BookID, catID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "迁移模板失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE categories SET archived_at = ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		store.Now(), c.BookID, catID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "停用原分类失败"))
		return
	}
	if err := tx.RecordChange(r.Context(), "category", catID, "merged"); err != nil {
		writeError(w, r, unavailable())
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	cv, appErr := s.loadCategoryView(r, c.BookID, in.TargetID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, cv)
}

// ---- 账户 ----

// AccountView 是契约的 Account 结构。
// 未核对的余额与未知可用值省略。普通余额有符号，未还本金用正值表示。
type AccountView struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Class               string `json:"class"`
	Subtype             string `json:"subtype"`
	BaselineAt          string `json:"baseline_at,omitempty"`
	BaselineMinor       *int64 `json:"baseline_minor,omitempty"`
	LimitMinor          *int64 `json:"limit_minor,omitempty"`
	OutstandingMinor    *int64 `json:"outstanding_minor,omitempty"`
	FrozenMinor         *int64 `json:"frozen_minor,omitempty"`
	Revolving           *bool  `json:"revolving,omitempty"`
	RestoreRule         string `json:"restore_rule,omitempty"`
	IncludeInForecast   bool   `json:"include_in_forecast"`
	BalanceMinor        *int64 `json:"balance_minor,omitempty"`
	MovementMinor       int64  `json:"movement_minor"`
	AvailableLimitMinor *int64 `json:"available_limit_minor,omitempty"`
	FreeMinor           *int64 `json:"free_minor,omitempty"`
	Archived            bool   `json:"archived"`
	Version             int64  `json:"version"`
}

const accountSelect = `SELECT a.id,a.name,a.class,a.subtype,a.baseline_at,a.baseline_minor,a.limit_minor,
 a.used_principal_minor,a.frozen_minor,a.revolving,a.restore_rule,a.include_in_forecast,
 (a.archived_at IS NOT NULL),a.version,COALESCE(t.delta_minor,0),
 COALESCE((SELECT SUM(reserved_minor) FROM reservations WHERE book_id=a.book_id AND account_id=a.id),0)
 FROM accounts a LEFT JOIN account_totals t ON t.book_id=a.book_id AND t.account_id=a.id
 WHERE a.book_id=?`

func (s *Server) loadAccountView(r *http.Request, bookID, accountID string) (*AccountView, *domain.AppError) {
	return scanAccount(s.DB.QueryRowContext(r.Context(), s.DB.Rebind(accountSelect+" AND a.id=?"), bookID, accountID))
}

func scanAccount(row interface{ Scan(...any) error }) (*AccountView, *domain.AppError) {
	var av AccountView
	var baselineAt sql.NullTime
	var baselineMinor, limitMinor, usedPrincipal, frozenMinor sql.NullInt64
	var revolving sql.NullBool
	var reserved int64
	err := row.Scan(&av.ID, &av.Name, &av.Class, &av.Subtype, &baselineAt, &baselineMinor,
		&limitMinor, &usedPrincipal, &frozenMinor, &revolving, &av.RestoreRule, &av.IncludeInForecast,
		&av.Archived, &av.Version, &av.MovementMinor, &reserved)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("账户不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取账户失败")
	}
	if baselineAt.Valid {
		av.BaselineAt = store.FormatTime(baselineAt.Time)
	}
	if baselineMinor.Valid {
		v := baselineMinor.Int64
		av.BaselineMinor = &v
	}

	if av.Class == "ordinary" {
		// 未核对前只能知道变动额，不能推算账户余额和自由余额。
		if av.BaselineMinor == nil {
			return &av, nil
		}
		bal := *av.BaselineMinor + av.MovementMinor
		av.BalanceMinor = &bal
		free := bal - reserved
		av.FreeMinor = &free
	} else {
		// 负债账户：未还本金用正值表示
		if usedPrincipal.Valid {
			v := usedPrincipal.Int64
			av.OutstandingMinor = &v
		}
		if limitMinor.Valid {
			v := limitMinor.Int64
			av.LimitMinor = &v
			used := int64(0)
			if usedPrincipal.Valid {
				used = usedPrincipal.Int64
			}
			frozen := int64(0)
			if frozenMinor.Valid {
				frozen = frozenMinor.Int64
				av.FrozenMinor = &frozen
			}
			// 可用额度 = 授信 − 占用本金 − 冻结，最低 0
			avail := v - used - frozen
			if avail < 0 {
				avail = 0
			}
			av.AvailableLimitMinor = &avail
		}
		if revolving.Valid {
			v := revolving.Bool
			av.Revolving = &v
		}
	}
	return &av, nil
}

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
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
	// 账户只在本人的个人本管理
	if !c.IsPersonal() {
		writeError(w, r, domain.ErrScopeDenied("账户仅在个人本管理"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	q := r.URL.Query()
	query := accountSelect
	args := []any{c.BookID}
	if v := q.Get("class"); v != "" {
		if v != "ordinary" && v != "credit" && v != "long_term" {
			writeError(w, r, domain.ErrValidation("class 取值不合法").
				WithField("class", "ENUM", "class 须为 ordinary、credit 或 long_term"))
			return
		}
		query += ` AND class = ?`
		args = append(args, v)
	}
	if q.Get("archived") != "true" {
		query += ` AND archived_at IS NULL`
	}
	if cursor := q.Get("cursor"); cursor != "" {
		last, appErr := decodeCursor(cursor, c.BookID, "accounts")
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		query += ` AND (a.created_at,a.id)>(SELECT created_at,id FROM accounts WHERE book_id=? AND id=?)`
		args = append(args, c.BookID, last)
	}
	query += ` ORDER BY a.created_at,a.id LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, unavailable())
		return
	}
	defer rows.Close()
	items := []*AccountView{}
	for rows.Next() {
		av, appErr := scanAccount(rows)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		items = append(items, av)
	}
	if rows.Err() != nil {
		writeError(w, r, unavailable())
		return
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
		out["next_cursor"] = encodeCursor(c.BookID, "accounts", items[limit-1].ID)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账户仅在个人本管理"))
		return
	}
	var in struct {
		Name              string `json:"name"`
		Class             string `json:"class"`
		Subtype           string `json:"subtype"`
		BaselineAt        string `json:"baseline_at,omitempty"`
		BaselineMinor     *int64 `json:"baseline_minor,omitempty"`
		LimitMinor        *int64 `json:"limit_minor,omitempty"`
		OutstandingMinor  *int64 `json:"outstanding_minor,omitempty"`
		FrozenMinor       *int64 `json:"frozen_minor,omitempty"`
		Revolving         *bool  `json:"revolving,omitempty"`
		RestoreRule       string `json:"restore_rule,omitempty"`
		IncludeInForecast bool   `json:"include_in_forecast"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Name == "" || len(in.Name) > 48 {
		writeError(w, r, domain.ErrValidation("账户名称必填且不超过 48 字").
			WithField("/name", "REQUIRED", "名称必填"))
		return
	}
	if in.Class == "" {
		in.Class = "ordinary"
	}
	switch in.Class {
	case "ordinary", "credit", "long_term":
	default:
		writeError(w, r, domain.ErrValidation("class 取值不合法").
			WithField("/class", "ENUM", "class 须为 ordinary、credit 或 long_term"))
		return
	}
	// 两类负债须有额度和循环设置
	if in.Class != "ordinary" {
		if in.LimitMinor == nil {
			writeError(w, r, domain.ErrValidation("负债账户必须设置额度").
				WithField("/limit_minor", "REQUIRED", "授信或合同额度必填"))
			return
		}
		if in.Revolving == nil {
			writeError(w, r, domain.ErrValidation("负债账户必须设置循环开关").
				WithField("/revolving", "REQUIRED", "revolving 必填"))
			return
		}
	}
	// 普通账户可缺基准余额，未知不能写零：省略即未知

	var baselineAt any
	if in.BaselineAt != "" {
		t, err := store.ParseTime(in.BaselineAt)
		if err != nil {
			writeError(w, r, domain.ErrValidation("baseline_at 须为 RFC 3339 时间戳").
				WithField("/baseline_at", "FORMAT", "时间格式错误"))
			return
		}
		baselineAt = t
	}

	accountID := store.NewID("acc")
	// limit_minor、used_principal_minor、frozen_minor、revolving 是 NOT NULL 列，
	// 省略时取表默认值；baseline_minor 可空，缺省表示余额未知。
	limitMinor := int64(0)
	if in.LimitMinor != nil {
		limitMinor = *in.LimitMinor
	}
	usedPrincipal := int64(0)
	if in.OutstandingMinor != nil {
		usedPrincipal = *in.OutstandingMinor
	}
	frozenMinor := int64(0)
	if in.FrozenMinor != nil {
		frozenMinor = *in.FrozenMinor
	}
	revolving := false
	if in.Revolving != nil {
		revolving = *in.Revolving
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`INSERT INTO accounts (id, book_id, owner_id, name, class, subtype, currency,
		                       baseline_at, baseline_minor, limit_minor,
		                       used_principal_minor, frozen_minor, revolving, restore_rule,
		                       include_in_forecast, version, created_at, created_by)
		 VALUES (?, ?, ?, ?, ?, ?, 'CNY', ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`),
		accountID, c.BookID, sess.UserID, in.Name, in.Class, in.Subtype,
		baselineAt, in.BaselineMinor, limitMinor, usedPrincipal,
		frozenMinor, revolving, in.RestoreRule, in.IncludeInForecast,
		store.Now(), sess.UserID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "创建账户失败"))
		return
	}
	av, appErr := s.loadAccountView(r, c.BookID, accountID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusCreated, av)
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账户仅在个人本管理"))
		return
	}
	av, appErr := s.loadAccountView(r, c.BookID, PathParam(r, "account_id"))
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if raw := r.URL.Query().Get("at"); raw != "" {
		at, err := store.ParseTime(raw)
		if err != nil {
			writeError(w, r, invalid("at 须为 RFC 3339 时间戳"))
			return
		}
		if err := s.accountAt(r, c.BookID, av, at); err != nil {
			writeError(w, r, unavailable())
			return
		}
	}
	writeJSON(w, http.StatusOK, av)
}

// 对账才按截止时间查询。用全账本合计减去截止之后的变动，近期对账只涉及少量明细。
func (s *Server) accountAt(r *http.Request, bookID string, av *AccountView, at time.Time) error {
	err := s.DB.QueryRowContext(r.Context(), `SELECT COALESCE((SELECT delta_minor FROM account_totals
  WHERE book_id=$1 AND account_id=$2),0)-COALESCE(SUM(m.delta_minor),0)
  FROM movements m JOIN entry_revisions rv ON rv.id=m.revision_id AND rv.book_id=m.book_id
  JOIN entries e ON e.id=rv.entry_id AND e.book_id=rv.book_id
  WHERE m.book_id=$1 AND m.account_id=$2 AND m.effective_at>$3 AND e.status<>'voided'`, bookID, av.ID, at).Scan(&av.MovementMinor)
	if err == nil && av.BalanceMinor != nil {
		delta := *av.BaselineMinor + av.MovementMinor - *av.BalanceMinor
		*av.BalanceMinor += delta
		*av.FreeMinor += delta
	}
	return err
}

func (s *Server) updateAccount(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账户仅在个人本管理"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		Name              *string `json:"name,omitempty"`
		LimitMinor        *int64  `json:"limit_minor,omitempty"`
		FrozenMinor       *int64  `json:"frozen_minor,omitempty"`
		Revolving         *bool   `json:"revolving,omitempty"`
		RestoreRule       *string `json:"restore_rule,omitempty"`
		IncludeInForecast *bool   `json:"include_in_forecast,omitempty"`
		Archived          *bool   `json:"archived,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Name == nil && in.LimitMinor == nil && in.FrozenMinor == nil &&
		in.Revolving == nil && in.RestoreRule == nil &&
		in.IncludeInForecast == nil && in.Archived == nil {
		writeError(w, r, domain.ErrValidation("至少提供一项").
			WithField("", "EMPTY_PATCH", "PATCH 须提交至少一个字段"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	accountID := PathParam(r, "account_id")
	var version int64
	var class string
	var usedPrincipal, frozen sql.NullInt64
	err := tx.QueryRow(r.Context(),
		`SELECT version, class, used_principal_minor, frozen_minor
		   FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, accountID).Scan(&version, &class, &usedPrincipal, &frozen)
	if err != nil {
		writeError(w, r, domain.ErrNotVisible("账户不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("账户已被更新，请核对后重试", version))
		return
	}

	// 未结清、未解除预留时禁止归档
	if in.Archived != nil && *in.Archived {
		if class != "ordinary" && usedPrincipal.Valid && usedPrincipal.Int64 > 0 {
			writeError(w, r, domain.ErrValidation("账户仍有未结清欠款，不能归档").
				WithField("/archived", "OUTSTANDING", "须先结清欠款"))
			return
		}
		var reserved int64
		if err := tx.QueryRow(r.Context(),
			`SELECT COALESCE(SUM(reserved_minor), 0) FROM reservations
			  WHERE book_id = ? AND account_id = ?`, c.BookID, accountID).Scan(&reserved); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "检查预留失败"))
			return
		}
		if reserved > 0 {
			writeError(w, r, domain.ErrValidation("账户仍有未解除预留，不能归档").
				WithField("/archived", "RESERVED", "须先解除目标预留"))
			return
		}
	}

	if in.Name != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE accounts SET name = ? WHERE book_id = ? AND id = ?`,
			*in.Name, c.BookID, accountID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "改名失败"))
			return
		}
	}
	if in.LimitMinor != nil {
		// 额度下调不抹掉欠款
		if _, err := tx.Exec(r.Context(),
			`UPDATE accounts SET limit_minor = ? WHERE book_id = ? AND id = ?`,
			*in.LimitMinor, c.BookID, accountID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "调整额度失败"))
			return
		}
	}
	if in.FrozenMinor != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE accounts SET frozen_minor = ? WHERE book_id = ? AND id = ?`,
			*in.FrozenMinor, c.BookID, accountID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "调整冻结失败"))
			return
		}
	}
	if in.Revolving != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE accounts SET revolving = ? WHERE book_id = ? AND id = ?`,
			*in.Revolving, c.BookID, accountID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "调整循环失败"))
			return
		}
	}
	if in.RestoreRule != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE accounts SET restore_rule = ? WHERE book_id = ? AND id = ?`,
			*in.RestoreRule, c.BookID, accountID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "调整恢复规则失败"))
			return
		}
	}
	if in.IncludeInForecast != nil {
		if _, err := tx.Exec(r.Context(),
			`UPDATE accounts SET include_in_forecast = ? WHERE book_id = ? AND id = ?`,
			*in.IncludeInForecast, c.BookID, accountID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "调整预测开关失败"))
			return
		}
	}
	if in.Archived != nil {
		if *in.Archived {
			if _, err := tx.Exec(r.Context(),
				`UPDATE accounts SET archived_at = ? WHERE book_id = ? AND id = ?`,
				store.Now(), c.BookID, accountID); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "归档失败"))
				return
			}
		} else {
			if _, err := tx.Exec(r.Context(),
				`UPDATE accounts SET archived_at = NULL WHERE book_id = ? AND id = ?`,
				c.BookID, accountID); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "取消归档失败"))
				return
			}
		}
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE accounts SET version = version + 1 WHERE book_id = ? AND id = ?`,
		c.BookID, accountID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新版本失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	av, appErr := s.loadAccountView(r, c.BookID, accountID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, av)
}

func (s *Server) reconcileAccount(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账户仅在个人本管理"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		At          string `json:"at"`
		ActualMinor int64  `json:"actual_minor"`
		Mode        string `json:"mode"`
		Reason      string `json:"reason,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.Mode != "check" && in.Mode != "adjust" && in.Mode != "baseline" {
		writeError(w, r, domain.ErrValidation("mode 须为 check、adjust 或 baseline").
			WithField("/mode", "ENUM", "mode 取值不合法"))
		return
	}
	at, err := store.ParseTime(in.At)
	if err != nil {
		writeError(w, r, domain.ErrValidation("at 须为 RFC 3339 时间戳").
			WithField("/at", "FORMAT", "时间格式错误"))
		return
	}
	// adjust 须记录原因
	if in.Mode == "adjust" && strings.TrimSpace(in.Reason) == "" {
		writeError(w, r, domain.ErrValidation("调整差额必须记录原因").
			WithField("/reason", "REQUIRED", "adjust 模式须填原因"))
		return
	}

	accountID := PathParam(r, "account_id")
	av, appErr := s.loadAccountView(r, c.BookID, accountID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if av.Version != expected {
		writeError(w, r, domain.ErrVersionConflict("账户已被更新，请核对后重试", av.Version))
		return
	}

	if av.Class == "ordinary" && av.BaselineMinor == nil {
		if in.Mode == "check" {
			writeError(w, r, domain.ErrValidation("请先补录账户余额"))
			return
		}
		// 兼容旧客户端首次补录提交的 adjust，避免把初始余额记成一笔流水。
		in.Mode = "baseline"
	}
	if av.BalanceMinor != nil && in.Mode != "baseline" {
		if err := s.accountAt(r, c.BookID, av, at); err != nil {
			writeError(w, r, unavailable())
			return
		}
	}
	calculated := int64(0)
	if av.BalanceMinor != nil {
		calculated = *av.BalanceMinor
	}
	diff := in.ActualMinor - calculated

	switch in.Mode {
	case "check":
		// check 仅试算差额
		state := "different"
		if diff == 0 {
			state = "matched"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"account":          av,
			"calculated_minor": calculated,
			"difference_minor": diff,
			"state":            state,
		})
		return

	case "baseline":
		// 补录的是截止时刻的实际余额。扣除此前的变动，避免重复计算已有流水。
		res, err := s.DB.ExecContext(r.Context(),
			`UPDATE accounts a SET baseline_at = $1, baseline_minor = $2::bigint
			    - COALESCE((SELECT delta_minor FROM account_totals WHERE book_id=a.book_id AND account_id=a.id),0)
			    + (SELECT COALESCE(SUM(m.delta_minor), 0) FROM movements m
			    JOIN entry_revisions rv ON rv.id = m.revision_id
			    JOIN entries e ON e.id = rv.entry_id AND e.book_id = rv.book_id
			    WHERE m.book_id = a.book_id AND m.account_id = a.id
			      AND m.effective_at > $1 AND e.status <> 'voided'
			  ), version = version + 1
			  WHERE a.book_id = $3 AND a.id = $4 AND a.version = $5`,
			at, in.ActualMinor, c.BookID, accountID, expected)
		if err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "建立基线失败"))
			return
		}
		newAv, appErr := s.loadAccountView(r, c.BookID, accountID)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeError(w, r, domain.ErrVersionConflict("账户已被更新，请核对后重试", newAv.Version))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"account": newAv, "state": "baseline_set",
		})
		return

	case "adjust":
		// adjust 写调整流水，不伪装成消费
		tx, txErr := s.DB.BeginEntryTx(r.Context(), c.BookID, sess.UserID)
		if txErr != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
			return
		}
		defer tx.Rollback()

		adjID := store.NewID("ent")
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO entries (id, book_id, kind, status, current_version, source,
			                      created_at, created_by, version)
			 VALUES (?, ?, 'adjustment', 'posted', 1, 'web', ?, ?, 1)`,
			adjID, c.BookID, store.Now(), sess.UserID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写调整流水失败"))
			return
		}
		revID := store.NewID("rev")
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
			                              currency, occurred_at, account_id, note,
			                              reason, created_at, created_by)
			 VALUES (?, ?, ?, 1, ?, 'CNY', ?, ?, ?, ?, ?, ?)`,
			revID, c.BookID, adjID, absInt64(diff), at, accountID,
			"对账调整", in.Reason, store.Now(), sess.UserID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写调整版本失败"))
			return
		}
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
			                        effective_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("mov"), c.BookID, revID, accountID, diff, at, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写调整变动失败"))
			return
		}
		if err := tx.WriteAudit(r.Context(), "account.reconcile", accountID, "adjusted",
			map[string]any{"difference_minor": diff, "reason": in.Reason}); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
			return
		}
		if err := tx.RecordChange(r.Context(), "entry", adjID, "created"); err != nil {
			writeError(w, r, unavailable())
			return
		}
		if err := tx.Commit(); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
			return
		}
		newAv, appErr := s.loadAccountView(r, c.BookID, accountID)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"account":          newAv,
			"calculated_minor": calculated,
			"difference_minor": diff,
			"adjustment_id":    adjID,
			"state":            "adjusted",
		})
		return
	}
}

func (s *Server) listLimitEvents(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账户仅在个人本管理"))
		return
	}
	limit, appErr := parseLimit(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	accountID := PathParam(r, "account_id")
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, kind, delta_minor, confirmed_at, created_at
		   FROM limit_events WHERE book_id = ? AND account_id = ?
		  ORDER BY created_at DESC, id DESC LIMIT ?`),
		c.BookID, accountID, limit+1)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取额度变动失败"))
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, kind string
		var delta int64
		var confirmedAt sql.NullTime
		var createdAt = ""
		var ca = newNullTime()
		if err := rows.Scan(&id, &kind, &delta, &confirmedAt, &ca.t); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取额度变动失败"))
			return
		}
		if ca.t.Valid {
			createdAt = store.FormatTime(ca.t.Time)
		}
		m := map[string]any{
			"id": id, "account_id": accountID, "kind": kind,
			"delta_minor": delta, "created_at": createdAt,
		}
		if confirmedAt.Valid {
			m["confirmed_at"] = store.FormatTime(confirmedAt.Time)
		}
		items = append(items, m)
	}
	out := map[string]any{"items": items}
	if len(items) > limit {
		out["items"] = items[:limit]
		out["next_cursor"] = encodeCursor(c.BookID, "limit-events", items[limit-1]["id"].(string))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) confirmLimit(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, r, domain.ErrScopeDenied("账户仅在个人本管理"))
		return
	}
	expected, appErr := requireIfMatch(r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		ActualMinor int64  `json:"actual_minor"`
		Reason      string `json:"reason"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	accountID := PathParam(r, "account_id")

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var version int64
	var limitMinor, usedPrincipal, frozen sql.NullInt64
	if err := tx.QueryRow(r.Context(),
		`SELECT version, limit_minor, used_principal_minor, frozen_minor
		   FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, accountID).Scan(&version, &limitMinor, &usedPrincipal, &frozen); err != nil {
		writeError(w, r, domain.ErrNotVisible("账户不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("账户已被更新，请核对后重试", version))
		return
	}

	// 根据当前实数记录差额，禁止重复释放
	current := int64(0)
	if limitMinor.Valid {
		current = limitMinor.Int64
	}
	if usedPrincipal.Valid {
		current -= usedPrincipal.Int64
	}
	if frozen.Valid {
		current -= frozen.Int64
	}
	diff := in.ActualMinor - current

	eventID := store.NewID("lmt")
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO limit_events (id, book_id, account_id, kind, delta_minor,
		                           confirmed_at, created_at)
		 VALUES (?, ?, ?, 'confirm', ?, ?, ?)`,
		eventID, c.BookID, accountID, diff, store.Now(), store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写额度核对失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE accounts SET frozen_minor = frozen_minor - ?, version = version + 1
		  WHERE book_id = ? AND id = ?`,
		diff, c.BookID, accountID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新账户失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "account.confirm_limit", accountID, "ok",
		map[string]any{"difference_minor": diff, "reason": in.Reason}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": eventID, "account_id": accountID, "kind": "confirm",
		"delta_minor": diff, "confirmed_at": store.FormatTime(store.Now()),
	})
}

// 辅助。

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

type nullTime struct{ t sql.NullTime }

func newNullTime() *nullTime { return &nullTime{} }

func parseIntQuery(r *http.Request, name string) (int64, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
