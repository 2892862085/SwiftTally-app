package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

type PlannerRef struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

// linkPlanner 在 PostEntry 的账本锁内完成。关联失败时流水、分类、余额和分摊一起回滚。
// 工资单/待购项只能记一笔，日历计划可分次付费。仅 Web 端的显式确认能做此关联。
func linkPlanner(ctx context.Context, tx *store.Tx, c Context, in EntryInput, entryID string, occurred time.Time) *domain.AppError {
	unavailable := domain.NewError(domain.CodeTemporary, "关联规划失败")
	if in.FromMCP || (c.IsPersonal() && c.Role != RoleOwner) {
		return domain.ErrScopeDenied("请从当前账本的规划页确认记账")
	}
	var kind, day, until string
	var version int64
	var dismissed bool
	ref := in.Planner
	err := tx.QueryRow(ctx, `SELECT kind,version,COALESCE(data->>'day',''),COALESCE(data->>'until',''),
        COALESCE((data->>'dismissed')::boolean,false) FROM planner_items WHERE book_id=? AND id=? FOR UPDATE`,
		c.BookID, ref.ID).Scan(&kind, &version, &day, &until, &dismissed)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotVisible("规划不存在或已删除")
	}
	if err != nil {
		return unavailable
	}
	if version != ref.Version {
		return domain.ErrVersionConflict("规划已更新，请返回重新核对", version)
	}
	if occurred.After(store.Now()) {
		return domain.ErrValidation("尚未发生，请到账或付款后再记账")
	}
	switch {
	case kind == "date" && c.IsPair() && day != "" && in.Kind == "expense":
	case kind == "salary" && c.IsPersonal() && in.Kind == "income":
		if ref.ID > "salary-"+store.Now().In(c.Loc()).Format("2006-01") {
			return domain.ErrValidation("未来月份请先保存试算，到账后再记收入")
		}
	case kind == "cool" && c.IsPersonal() && in.Kind == "expense" && !dismissed:
		if until > store.Now().In(c.Loc()).Format("2006-01-02") {
			return domain.ErrValidation("冷静期尚未结束")
		}
	default:
		return domain.ErrValidation("当前规划与流水类型不匹配")
	}
	if kind != "date" {
		// 作废后可重新记入；解除失效关联，避免恢复旧流水时同一项出现两份关联。
		if _, err := tx.Exec(ctx, `DELETE FROM planner_links l USING entries e
          WHERE l.book_id=? AND l.item_id=? AND (e.book_id,e.id)=(l.book_id,l.entry_id) AND e.status='voided'`, c.BookID, ref.ID); err != nil {
			return unavailable
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM planner_links WHERE book_id=? AND item_id=?)`, c.BookID, ref.ID).Scan(&exists); err != nil {
			return unavailable
		}
		if exists {
			return domain.NewError(domain.CodeDependencyConflict, "已关联流水，请勿重复记账")
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO planner_links(book_id,item_id,entry_id) VALUES(?,?,?)`, c.BookID, ref.ID, entryID); err != nil {
		return unavailable
	}
	return nil
}
