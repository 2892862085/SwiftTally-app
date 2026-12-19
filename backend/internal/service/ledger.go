// Package service 承载事务、授权、幂等与账务规则。
// 所有财务计算在 Go 后端完成，前端预览不作为入账依据。
package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// Ledger 是账务服务。
type Ledger struct {
	db *store.DB
}

// NewLedger 创建账务服务。
func NewLedger(db *store.DB) *Ledger { return &Ledger{db: db} }

// DB 返回底层数据库句柄。
func (l *Ledger) DB() *store.DB { return l.db }

// MemberRole 是成员角色。
const (
	RoleOwner   = "owner"
	RolePartner = "partner"
)

// Context 是请求的授权上下文。
type Context struct {
	UserID    string
	SessionID string
	BookID    string
	MemberID  string
	Role      string
	BookKind  string // personal 或 pair
	Timezone  string
}

// IsPair 判断当前账本是否为共同本。
func (c Context) IsPair() bool { return c.BookKind == "pair" }

// IsPersonal 判断当前账本是否为个人本。
func (c Context) IsPersonal() bool { return c.BookKind == "personal" }

// LoadMember 校验当前用户是账本的有效成员，并返回授权上下文。
//
// 契约：成员权限要求当前账本有效成员且资源属于该本；
// 跨本资源不得泄露是否存在，统一返回 NOT_VISIBLE。
func (l *Ledger) LoadMember(ctx context.Context, userID, bookID string) (Context, *domain.AppError) {
	if bookID == "" {
		return Context{}, domain.ErrNotVisible("账本不存在或无权访问")
	}
	var c Context
	c.UserID = userID
	c.BookID = bookID
	var bookState, memberState string
	var tz, kind string
	err := l.db.QueryRowContext(ctx, l.db.Rebind(
		`SELECT b.kind, b.timezone, b.state, m.id, m.role, m.state
		   FROM books b
		   JOIN members m ON m.book_id = b.id AND m.user_id = ?
		  WHERE b.id = ?`),
		userID, bookID).Scan(&kind, &tz, &bookState, &c.MemberID, &c.Role, &memberState)
	if err != nil {
		// 统一返回 NOT_VISIBLE，不区分「不存在」与「无权限」
		return Context{}, domain.ErrNotVisible("账本不存在或无权访问")
	}
	if bookState != "active" && bookState != "inviting" {
		return Context{}, domain.ErrScopeDenied("账本已冻结，无法操作")
	}
	if memberState != "active" {
		return Context{}, domain.ErrScopeDenied("当前成员状态不可操作该账本")
	}
	c.BookKind = kind
	c.Timezone = tz
	return c, nil
}

// MemberState 返回成员状态，供上层判断。
func (l *Ledger) MemberState(ctx context.Context, bookID, memberID string) (string, *domain.AppError) {
	var state string
	err := l.db.QueryRowContext(ctx, l.db.Rebind(
		`SELECT state FROM members WHERE book_id = ? AND id = ?`),
		bookID, memberID).Scan(&state)
	if err != nil {
		return "", domain.ErrNotVisible("成员不存在")
	}
	return state, nil
}

// RequireActiveMember 校验成员处于有效状态。
func (l *Ledger) RequireActiveMember(ctx context.Context, bookID, memberID string) *domain.AppError {
	state, appErr := l.MemberState(ctx, bookID, memberID)
	if appErr != nil {
		return appErr
	}
	if state != "active" {
		return domain.ErrScopeDenied("当前成员状态不可操作该账本")
	}
	return nil
}

// Loc 返回账本时区。
func (c Context) Loc() *time.Location {
	if c.Timezone == "" {
		return time.FixedZone("CST", 8*3600)
	}
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

// 分类规范化。

// NormalizeCategoryName 规范化分类名。
//
// 规则（笔记 02）：去前后空白、合并重复空格、统一全半角及英文字母大小写。
// 例「 猫砂 」与「猫砂」只保留一项。
func NormalizeCategoryName(s string) string {
	s = strings.TrimSpace(s)
	// 全角空格转半角
	s = strings.ReplaceAll(s, "\u3000", " ")
	// 全角 ASCII 转半角（U+FF01–U+FF5E）
	var sb strings.Builder
	for _, r := range s {
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		sb.WriteRune(r)
	}
	s = sb.String()
	// 合并重复空格
	fields := strings.Fields(s)
	s = strings.Join(fields, " ")
	// 英文小写
	return strings.ToLower(s)
}

// ResolveCategory 在同一事务内解析分类：已存在则复用，否则创建。
//
// 契约：收支传 category_id 或 new_category 二选一，响应含最终分类和是否新建。
// 唯一键为账本＋收支方向＋父级键＋规范化名。
func (l *Ledger) ResolveCategory(ctx context.Context, tx *store.Tx,
	bookID, direction, categoryID string, newCategory *NewCategory, actor string) (string, bool, *domain.AppError) {

	if categoryID != "" && newCategory != nil {
		return "", false, domain.ErrValidation("category_id 与 new_category 只能传一个").
			WithField("/category_id", "MUTUALLY_EXCLUSIVE", "已有分类与新分类二选一")
	}
	if categoryID == "" && newCategory == nil {
		return "", false, domain.ErrValidation("收支必须指定分类").
			WithField("/category_id", "REQUIRED", "category_id 与 new_category 必传其一")
	}

	if categoryID != "" {
		// 校验分类属于本账本且方向一致、未停用
		var kind string
		var archivedAt sql.NullTime
		err := tx.QueryRow(ctx,
			`SELECT kind, archived_at FROM categories WHERE book_id = ? AND id = ?`,
			bookID, categoryID).Scan(&kind, &archivedAt)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", false, domain.ErrNotVisible("分类不存在")
			}
			return "", false, domain.NewError(domain.CodeTemporary, "读取分类失败")
		}
		if kind != direction {
			return "", false, domain.ErrValidation("分类方向与流水类型不符").
				WithField("/category_id", "DIRECTION_MISMATCH", "分类方向应为 "+direction)
		}
		if archivedAt.Valid {
			return "", false, domain.NewError(domain.CodeCategoryArchived,
				"该分类已停用，请先恢复或改用其他分类").
				WithField("/category_id", "ARCHIVED", "分类已停用")
		}
		return categoryID, false, nil
	}

	// 新分类：按唯一键查找复用
	name := strings.TrimSpace(newCategory.Name)
	if len([]rune(name)) > 24 {
		return "", false, domain.ErrValidation("分类名最多 24 个字符")
	}
	if name == "" {
		return "", false, domain.ErrValidation("新分类名称不能为空").
			WithField("/new_category/name", "REQUIRED", "名称必填")
	}
	normalized := NormalizeCategoryName(name)
	parentKey := ""
	var parentID any
	if newCategory.ParentID != "" {
		parentID = newCategory.ParentID
		// 校验父分类存在且同方向
		var pkind string
		err := tx.QueryRow(ctx,
			`SELECT kind FROM categories WHERE book_id = ? AND id = ?`,
			bookID, newCategory.ParentID).Scan(&pkind)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", false, domain.ErrNotVisible("上级分类不存在")
			}
			return "", false, domain.NewError(domain.CodeTemporary, "读取上级分类失败")
		}
		if pkind != direction {
			return "", false, domain.ErrValidation("上级分类方向不符").
				WithField("/new_category/parent_id", "DIRECTION_MISMATCH", "上级分类方向应为 "+direction)
		}
		parentKey = newCategory.ParentID
	}

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext(?))", bookID+":"+direction+":"+parentKey+":"+normalized); err != nil {
		return "", false, domain.NewError(domain.CodeTemporary, "锁定分类失败")
	}
	var existingID string
	var archivedAt sql.NullTime
	err := tx.QueryRow(ctx,
		`SELECT id, archived_at FROM categories
		  WHERE book_id = ? AND kind = ? AND parent_key = ? AND normalized_name = ?`,
		bookID, direction, parentKey, normalized).Scan(&existingID, &archivedAt)
	if err == nil {
		// 已存在：停用项须显式恢复（契约 409 CATEGORY_ARCHIVED）
		if archivedAt.Valid {
			return "", false, domain.NewError(domain.CodeCategoryArchived,
				"同名分类已停用，请先恢复该分类").
				WithField("/new_category/name", "ARCHIVED", "存在已停用的同名分类")
		}
		return existingID, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, domain.NewError(domain.CodeTemporary, "查询分类失败")
	}

	// 创建新分类
	newID := store.NewID("cat")
	_, err = tx.Exec(ctx,
		`INSERT INTO categories (id, book_id, kind, parent_id, parent_key, name,
		                        normalized_name, sort_order, version, created_at, created_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?)`,
		newID, bookID, direction, parentID, parentKey, name, normalized, store.Now(), actor)
	if err != nil {
		// 并发创建时唯一约束兜底：两个设备同时输入「 猫砂 」和「猫砂」只保留一个
		var retryID string
		rerr := tx.QueryRow(ctx,
			`SELECT id FROM categories
			  WHERE book_id = ? AND kind = ? AND parent_key = ? AND normalized_name = ?`,
			bookID, direction, parentKey, normalized).Scan(&retryID)
		if rerr == nil {
			return retryID, false, nil
		}
		return "", false, domain.NewError(domain.CodeTemporary, "创建分类失败")
	}
	return newID, true, nil
}

// NewCategory 是随流水提交的新分类。
type NewCategory struct {
	Name     string `json:"name"`
	ParentID string `json:"parent_id,omitempty"`
}
