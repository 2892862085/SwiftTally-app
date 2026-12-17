package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// postRepayment 处理普通账户还本付息。
//
// 契约（笔记 13「还款操作四步」与 API 文档）：
//   - 所有分配合计须等于实付总额，金额不能超过未清数；
//   - 任何一期冲突时整体拒绝（409 DUE_CHANGED）；
//   - 分配不平返回 422 REPAYMENT_MISMATCH，不允许部分写入；
//   - 还本不计消费；已确认过的应付利费只清偿，首次发生的利费计入当期费用；
//   - 循环账户按归还本金恢复可用额度，非循环贷款偿还降低欠款但不增加可借资金。
func (l *Ledger) postRepayment(ctx context.Context, tx *store.Tx, c Context,
	in EntryInput, occurredAt time.Time) (*Receipt, *domain.AppError) {

	if in.FromAccountID == "" || in.DebtAccountID == "" {
		return nil, domain.ErrValidation("还款必须指定付款账户与负债账户").
			WithField("/from_account_id", "REQUIRED", "付款账户与负债账户均必填")
	}
	if in.FromAccountID == in.DebtAccountID {
		return nil, domain.ErrValidation("付款账户与负债账户不能相同").
			WithField("/debt_account_id", "SAME_ACCOUNT", "两端须为不同账户")
	}
	if len(in.Allocations) == 0 {
		return nil, domain.ErrValidation("还款必须指定期次分配").
			WithField("/allocations", "REQUIRED", "至少一期分配")
	}
	if len(in.Allocations) > 500 {
		return nil, domain.ErrValidation("分配行数超出上限").
			WithField("/allocations", "MAX_ITEMS", "数组默认不超过 500 项")
	}

	// 锁付款账户（普通账户）
	var fromClass string
	err := tx.QueryRow(ctx,
		`SELECT class FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, in.FromAccountID).Scan(&fromClass)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("付款账户不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "锁定付款账户失败")
	}
	if fromClass != "ordinary" {
		return nil, domain.ErrValidation("付款账户必须是普通账户").
			WithField("/from_account_id", "CLASS", "账户类型不符")
	}

	// 锁负债账户
	var debtClass string
	var revolving bool
	err = tx.QueryRow(ctx,
		`SELECT class, revolving FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, in.DebtAccountID).Scan(&debtClass, &revolving)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("负债账户不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "锁定负债账户失败")
	}
	if debtClass == "ordinary" {
		return nil, domain.ErrValidation("负债账户必须是借贷或长期借贷类").
			WithField("/debt_account_id", "CLASS", "账户类型不符")
	}

	// 按固定次序锁期次，核对版本、剩余与本金上限
	var principalSum, interestSum, feeSum int64
	type dueState struct {
		id            string
		remainingP    int64
		remainingI    int64
		remainingF    int64
		paidP         int64
		paidI         int64
		paidF         int64
		alreadyPaid   bool // 应付利费是否已确认过
	}
	dues := make([]dueState, 0, len(in.Allocations))

	for _, part := range in.Allocations {
		if part.DueID == "" {
			return nil, domain.ErrValidation("分配必须指定期次").
				WithField("/allocations", "DUE_ID", "due_id 必填")
		}
		if part.PrincipalMinor < 0 || part.InterestMinor < 0 || part.FeeMinor < 0 {
			return nil, domain.ErrValidation("分配金额不能为负").
				WithField("/allocations", "NEGATIVE", "本金、利息与费用须为非负")
		}

		var ds dueState
		var version int64
		var state string
		var accountID string
		err := tx.QueryRow(ctx,
			`SELECT account_id, principal_minor, interest_minor, fee_minor,
			        paid_principal_minor, paid_interest_minor, paid_fee_minor,
			        state, version
			   FROM debt_dues WHERE book_id = ? AND id = ? FOR UPDATE`,
			c.BookID, part.DueID).
			Scan(&accountID, &ds.remainingP, &ds.remainingI, &ds.remainingF,
				&ds.paidP, &ds.paidI, &ds.paidF, &state, &version)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, domain.ErrNotVisible("期次不存在")
			}
			return nil, domain.NewError(domain.CodeTemporary, "锁定期次失败")
		}
		ds.id = part.DueID

		// 跨本或跨账户的期次不可核销
		if accountID != in.DebtAccountID {
			return nil, domain.ErrNotVisible("期次不属于该负债账户")
		}
		// 已作废版本不可核销
		if state == "voided" {
			return nil, domain.NewError(domain.CodeDueChanged, "期次已作废，请重新选择").
				WithField("/allocations", "VOIDED", "已作废版本不可核销")
		}
		// 版本不符 → 409 DUE_CHANGED
		if version != part.ExpectedVersion {
			return nil, domain.NewError(domain.CodeDueChanged,
				"期次已变化，请重新选择。").WithCurrentVersion(version).
				WithField("/allocations", "VERSION_CHANGED", "期次版本与预期不符")
		}

		// 剩余未清
		remP := ds.remainingP - ds.paidP
		remI := ds.remainingI - ds.paidI
		remF := ds.remainingF - ds.paidF
		if remP < 0 || remI < 0 || remF < 0 {
			return nil, domain.NewError(domain.CodeDueChanged, "期次剩余金额异常，请核对").
				WithField("/allocations", "REMAINING", "剩余金额异常")
		}
		// 金额不能超过未清数
		if part.PrincipalMinor > remP {
			return nil, domain.NewError(domain.CodeRepaymentMismatch,
				"分配本金超过该期未清本金").
				WithLimit("/allocations", "PRINCIPAL_EXCEEDS", "超过该期未清本金", remP)
		}
		if part.InterestMinor > remI {
			return nil, domain.NewError(domain.CodeRepaymentMismatch,
				"分配利息超过该期未清利息").
				WithLimit("/allocations", "INTEREST_EXCEEDS", "超过该期未清利息", remI)
		}
		if part.FeeMinor > remF {
			return nil, domain.NewError(domain.CodeRepaymentMismatch,
				"分配费用超过该期未清费用").
				WithLimit("/allocations", "FEE_EXCEEDS", "超过该期未清费用", remF)
		}
		// 应付利费是否已确认过：已确认的只清偿，首次发生的计费用
		ds.alreadyPaid = ds.paidI > 0 || ds.paidF > 0

		principalSum += part.PrincipalMinor
		interestSum += part.InterestMinor
		feeSum += part.FeeMinor
		dues = append(dues, ds)
	}

	// 实付必须等于逐期分配之和
	total := principalSum + interestSum + feeSum
	if total != in.AmountMinor {
		return nil, domain.NewError(domain.CodeRepaymentMismatch,
			"实付与分期分配合计不一致").
			WithField("/allocations", "SUM_MISMATCH", "请核对各期本金与费用。").
			WithLimit("/amount_minor", "SUM_MISMATCH", "实付须等于各期分配合计", total)
	}

	// 写流水与版本
	entryID := store.NewID("ent")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entries (id, book_id, kind, status, current_version, source,
		                      created_at, created_by, version)
		 VALUES (?, ?, 'repayment', 'posted', 1, 'web', ?, ?, 1)`,
		entryID, c.BookID, store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水失败")
	}

	revID := store.NewID("rev")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
		                              currency, occurred_at, account_id, to_account_id,
		                              note, created_at, created_by)
		 VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?)`,
		revID, c.BookID, entryID, in.AmountMinor, in.Currency, occurredAt,
		in.FromAccountID, in.DebtAccountID, in.Note, store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水版本失败")
	}

	// 现金按实际支付日扣款；负债本金按分配减少
	if err := insertMovement(ctx, tx, c.BookID, revID, in.FromAccountID, -in.AmountMinor, occurredAt); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写付款账户变动失败")
	}
	if principalSum > 0 {
		if err := insertMovement(ctx, tx, c.BookID, revID, in.DebtAccountID, principalSum, occurredAt); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "写负债本金变动失败")
		}
	}

	// 逐期写分配并更新期次状态
	var dueRemaining int64
	for i, part := range in.Allocations {
		ds := dues[i]
		if _, err := tx.Exec(ctx,
			`INSERT INTO repayment_allocations (id, book_id, revision_id, due_id,
			                                    principal_minor, interest_minor, fee_minor, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("ral"), c.BookID, revID, part.DueID,
			part.PrincipalMinor, part.InterestMinor, part.FeeMinor, store.Now()); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "写还款分配失败")
		}

		newPaidP := ds.paidP + part.PrincipalMinor
		newPaidI := ds.paidI + part.InterestMinor
		newPaidF := ds.paidF + part.FeeMinor

		// 计算期次新状态
		remP := ds.remainingP - newPaidP
		remI := ds.remainingI - newPaidI
		remF := ds.remainingF - newPaidF
		newState := "partial"
		if remP <= 0 && remI <= 0 && remF <= 0 {
			newState = "settled"
		}
		dueRemaining += remP + remI + remF

		if _, err := tx.Exec(ctx,
			`UPDATE debt_dues
			    SET paid_principal_minor = ?, paid_interest_minor = ?, paid_fee_minor = ?,
			        state = ?, version = version + 1
			  WHERE book_id = ? AND id = ?`,
			newPaidP, newPaidI, newPaidF, newState, c.BookID, part.DueID); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "更新期次失败")
		}
	}

	// 额度恢复：仅循环账户按归还本金释放；非循环贷款偿还降低欠款但不增加可借资金
	// （验收 T29）
	if principalSum > 0 {
		if _, err := tx.Exec(ctx,
			`UPDATE accounts SET used_principal_minor = used_principal_minor - ?
			  WHERE book_id = ? AND id = ?`,
			principalSum, c.BookID, in.DebtAccountID); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "更新占用本金失败")
		}
		if revolving {
			if _, err := tx.Exec(ctx,
				`INSERT INTO limit_events (id, book_id, account_id, revision_id, kind,
				                           delta_minor, confirmed_at, created_at)
				 VALUES (?, ?, ?, ?, 'restore', ?, ?, ?)
				 ON CONFLICT (book_id, revision_id, kind) DO NOTHING`,
				store.NewID("lmt"), c.BookID, in.DebtAccountID, revID,
				principalSum, store.Now(), store.Now()); err != nil {
				return nil, domain.NewError(domain.CodeTemporary, "写额度恢复失败")
			}
		}
	}

	// 首次发生的利费计入当期费用；已确认过的只清偿不重复计费
	expenseDelta := int64(0)
	for i, part := range in.Allocations {
		if !dues[i].alreadyPaid {
			expenseDelta += part.InterestMinor + part.FeeMinor
		}
	}

	impact := Impact{ExpenseDeltaMinor: expenseDelta}
	cash := -in.AmountMinor
	impact.CashDeltaMinor = &cash
	debtDelta := -principalSum
	impact.DebtPrincipalDeltaMinor = &debtDelta
	if avail, err := availableLimit(ctx, tx, c.BookID, in.DebtAccountID); err == nil {
		impact.AvailableLimitMinor = &avail
	}
	impact.DueRemainingMinor = &dueRemaining

	return &Receipt{ID: entryID, Status: "posted", Version: 1, Impact: impact}, nil
}

// budgetRemaining 计算当月预算剩余。
//
// 契约：预算剩余额度扣必付项后按含今天的剩余天数向下分配。
// 这里返回扣待缴前的剩余，供 Impact.budget_remaining_minor 使用。
func budgetRemaining(ctx context.Context, tx *store.Tx, c Context, at time.Time) (int64, error) {
	loc := c.Loc()
	local := at.In(loc)
	month := local.Format("2006-01")

	var limit int64
	err := tx.QueryRow(ctx,
		`SELECT limit_minor FROM budgets WHERE book_id = ? AND period_month = ?`,
		c.BookID, month).Scan(&limit)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, sql.ErrNoRows
		}
		return 0, err
	}

	// 当月已入账净支出
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 1, 0)
	var net int64
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(SUM(r.amount_minor), 0)
		   FROM entry_revisions r
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		  WHERE r.book_id = ? AND e.status = 'posted' AND e.kind = 'expense'
		    AND r.occurred_at >= ? AND r.occurred_at < ?
		    AND r.revision = e.current_version`,
		c.BookID, start.UTC(), end.UTC()).Scan(&net)
	if err != nil {
		return 0, err
	}

	// 减去当月退款
	var refunded int64
	err = tx.QueryRow(ctx,
		`SELECT COALESCE(SUM(r.amount_minor), 0)
		   FROM entry_revisions r
		   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		  WHERE r.book_id = ? AND e.status = 'posted' AND e.kind = 'refund'
		    AND r.occurred_at >= ? AND r.occurred_at < ?
		    AND r.revision = e.current_version`,
		c.BookID, start.UTC(), end.UTC()).Scan(&refunded)
	if err != nil {
		return 0, err
	}

	return limit - net + refunded, nil
}
