package service

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// EntryInput 是正式记一笔的统一输入。
//
// 契约中 EntryInput 是 Spend | Earn | Transfer | Borrow | Repayment | PersonalDebt
// 的联合类型。此处用单一结构体承载并按 kind 分派，未声明字段在解码层拒绝。
type EntryInput struct {
	FromMCP     bool   `json:"-"`
	Kind        string `json:"kind"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	OccurredAt  string `json:"occurred_at"`

	Note          string   `json:"note,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	AttachmentIDs []string `json:"attachment_ids,omitempty"`
	Merchant      string   `json:"merchant,omitempty"`
	Channel       string   `json:"channel,omitempty"`

	// 分类：category_id 与 new_category 二选一
	CategoryID  string       `json:"category_id,omitempty"`
	NewCategory *NewCategory `json:"new_category,omitempty"`

	// 普通收支
	AccountID     string      `json:"account_id,omitempty"`
	ClaimMinor    int64       `json:"claim_minor,omitempty"`
	OutsideBudget bool        `json:"outside_budget,omitempty"`
	GoalUses      []GoalUse   `json:"goal_uses,omitempty"`
	Planner       *PlannerRef `json:"planner,omitempty"`

	// 转账
	FromAccountID string `json:"from_account_id,omitempty"`
	ToAccountID   string `json:"to_account_id,omitempty"`
	FeeMinor      int64  `json:"fee_minor,omitempty"`

	// 借贷
	DebtAccountID string        `json:"debt_account_id,omitempty"`
	Allocations   []PaymentPart `json:"allocations,omitempty"`
	ReleaseStatus string        `json:"release_status,omitempty"`

	// 私人往来
	Counterparty string `json:"counterparty,omitempty"`
	OriginID     string `json:"origin_id,omitempty"`

	// 共同本分摊
	Splits []SplitInput `json:"splits,omitempty"`
}

// GoalUse 是随流水声明的专项使用。
type GoalUse struct {
	GoalID      string `json:"goal_id"`
	AmountMinor int64  `json:"amount_minor"`
}

// SplitInput 是共同本的一行分摊。
type SplitInput struct {
	MemberID   string `json:"member_id"`
	PaidMinor  int64  `json:"paid_minor"`
	ShareMinor int64  `json:"share_minor"`
}

// PaymentPart 是还款的一期分配。
type PaymentPart struct {
	DueID           string `json:"due_id"`
	ExpectedVersion int64  `json:"expected_version"`
	PrincipalMinor  int64  `json:"principal_minor"`
	InterestMinor   int64  `json:"interest_minor"`
	FeeMinor        int64  `json:"fee_minor"`
}

// Receipt 是正式入账回执。
type Receipt struct {
	ID              string `json:"id"`
	Status          string `json:"status"`
	Version         int64  `json:"version"`
	BookSeq         int64  `json:"book_seq"`
	Impact          Impact `json:"impact"`
	CategoryID      string `json:"category_id,omitempty"`
	CategoryCreated bool   `json:"category_created,omitempty"`
}

// Impact 是本次入账的受影响范围。
type Impact struct {
	AccountDeltaMinor       *int64 `json:"account_delta_minor,omitempty"`
	CashDeltaMinor          *int64 `json:"cash_delta_minor,omitempty"`
	DebtPrincipalDeltaMinor *int64 `json:"debt_principal_delta_minor,omitempty"`
	ExpenseDeltaMinor       int64  `json:"expense_delta_minor"`
	BudgetRemainingMinor    *int64 `json:"budget_remaining_minor,omitempty"`
	AvailableLimitMinor     *int64 `json:"available_limit_minor,omitempty"`
	DueRemainingMinor       *int64 `json:"due_remaining_minor,omitempty"`
}

// PostEntry 正式记一笔。
//
// 契约：创建收支、转账、借入、还款或私人往来。分类、期次核销、额度和账户变动
// 同一事务。共同非默认拆分或代填对方付款时先请求对方同意（返回 202 Approval）。
func (l *Ledger) PostEntry(ctx context.Context, c Context, in EntryInput,
	idempotencyScope store.IdempotencyScope, method, path, query, payloadHash string) (*Receipt, *domain.AppError) {

	// 校验基础字段
	if appErr := validateEntryInput(&in); appErr != nil {
		return nil, appErr
	}
	occurredAt, err := store.ParseTime(in.OccurredAt)
	if err != nil {
		return nil, domain.ErrValidation("occurred_at 须为 RFC 3339 带偏移的时间戳").
			WithField("/occurred_at", "FORMAT", "时间戳格式错误")
	}

	tx, txErr := l.db.BeginLedgerTx(ctx, c.BookID, c.UserID)
	if txErr != nil {
		return nil, domain.NewError(domain.CodeTemporary, "开启事务失败")
	}
	defer tx.Rollback()

	// 幂等键：先鉴权，再比较内容摘要；相同键同内容重放原回执
	rec, appErr := tx.LockIdempotency(ctx, idempotencyScope, method, path, query, payloadHash)
	if appErr != nil {
		return nil, appErr
	}
	if rec != nil && rec.Status == "succeeded" {
		// 重放原回执，不重复扣款
		var r Receipt
		if err := unmarshalJSON(rec.Response, &r); err == nil {
			return &r, nil
		}
	}

	// 锁账本并取序号基线
	var bookSeq int64
	if err := tx.QueryRow(ctx, `SELECT change_seq FROM books WHERE id = ? FOR UPDATE`,
		c.BookID).Scan(&bookSeq); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "锁定账本失败")
	}

	// 按 kind 分派
	var receipt *Receipt
	switch in.Kind {
	case "expense", "income":
		receipt, appErr = l.postSpendOrEarn(ctx, tx, c, in, occurredAt)
	case "transfer":
		receipt, appErr = l.postTransfer(ctx, tx, c, in, occurredAt)
	case "borrow":
		receipt, appErr = l.postBorrow(ctx, tx, c, in, occurredAt)
	case "repayment":
		receipt, appErr = l.postRepayment(ctx, tx, c, in, occurredAt)
	case "lend", "collect", "borrow_personal", "return_personal":
		receipt, appErr = l.postPersonalDebt(ctx, tx, c, in, occurredAt)
	default:
		return nil, domain.ErrValidation("不支持的流水类型").
			WithField("/kind", "ENUM", "kind 须为契约列出的取值")
	}
	if appErr != nil {
		_ = tx.FailIdempotency(ctx, idempotencyScope)
		return nil, appErr
	}
	if in.Planner != nil {
		if issue := linkPlanner(ctx, tx, c, in, receipt.ID, occurredAt); issue != nil {
			return nil, issue
		}
	}

	// 递增账本序号、写审计与变更
	seq, err := tx.NextBookSeq(ctx)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "递增账本序号失败")
	}
	receipt.BookSeq = seq

	if err := tx.WriteAudit(ctx, "entry.post", receipt.ID, "ok", map[string]any{
		"kind": in.Kind, "amount_minor": in.AmountMinor, "book_seq": seq,
	}); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写审计失败")
	}
	if err := tx.AppendChange(ctx, seq, "entry", receipt.ID, "created", nil); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写变更记录失败")
	}
	_ = tx.EnqueueOutbox(ctx, "entry.posted."+receipt.ID, "entry.posted", map[string]any{
		"book_id": c.BookID, "entry_id": receipt.ID, "book_seq": seq,
	})

	// 记录幂等结果
	respBytes, _ := marshalJSON(receipt)
	if err := tx.FinishIdempotency(ctx, idempotencyScope, 201, respBytes, receipt.ID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "记录幂等结果失败")
	}

	if err := tx.Commit(); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "提交事务失败")
	}
	return receipt, nil
}

// validateEntryInput 校验金额、币种与类型相关的必填字段。
func validateEntryInput(in *EntryInput) *domain.AppError {
	if in.Currency == "" {
		in.Currency = "CNY"
	}
	if in.Currency != "CNY" {
		return domain.ErrValidation("首版仅支持 CNY").
			WithField("/currency", "ENUM", "currency 须为 CNY")
	}
	// 验收 T01：0、负数都必须拒绝
	if err := domain.ValidatePositiveAmount(in.AmountMinor); err != nil {
		if errors.Is(err, domain.ErrAmountOutOfRange) {
			return domain.NewError(domain.CodeAmountOutOfRange, "金额超出安全范围").
				WithField("/amount_minor", "OUT_OF_RANGE", "金额须在安全整数范围内")
		}
		return domain.ErrValidation("金额必须为正整数分").
			WithField("/amount_minor", "POSITIVE", "单笔金额为正，方向由 kind 决定")
	}
	if in.OccurredAt == "" {
		return domain.ErrValidation("occurred_at 必填").
			WithField("/occurred_at", "REQUIRED", "发生时间必填")
	}
	return nil
}

// postSpendOrEarn 处理普通收支。
//
// 账户变化（笔记 02「金额到底记在哪里」）：
//   - 支出：账户 −amount，净消费 +amount；
//   - 收入：账户 +amount，收入 +amount。
//
// 信用卡支出：账户余额以负余额表示借款本金，同时占用额度。
func (l *Ledger) postSpendOrEarn(ctx context.Context, tx *store.Tx, c Context,
	in EntryInput, occurredAt time.Time) (*Receipt, *domain.AppError) {

	direction := "expense"
	if in.Kind == "income" {
		direction = "income"
	}

	// 分类：同一事务内解析
	catID, created, appErr := l.ResolveCategory(ctx, tx, c.BookID, direction,
		in.CategoryID, in.NewCategory, c.UserID)
	if appErr != nil {
		return nil, appErr
	}

	// 报销额不能超出总额
	if in.ClaimMinor < 0 {
		return nil, domain.ErrValidation("报销额不能为负").
			WithField("/claim_minor", "NEGATIVE", "报销额须为非负")
	}
	if in.ClaimMinor > in.AmountMinor {
		return nil, domain.ErrValidation("报销额不能超出总额").
			WithField("/claim_minor", "EXCEEDS", "报销额不得超过本笔金额")
	}

	// 个人本必须有扣款账户；共同本只传完整分摊
	var accountID string
	var accountClass string
	if c.IsPersonal() {
		if in.AccountID == "" {
			return nil, domain.ErrValidation("个人本收支必须指定账户").
				WithField("/account_id", "REQUIRED", "个人本须传扣款账户")
		}
		accountID = in.AccountID
	} else {
		if in.AccountID != "" {
			return nil, domain.ErrValidation("共同本不允许附私人账户").
				WithField("/account_id", "NOT_ALLOWED", "共同本只传完整分摊")
		}
	}
	if accountID != "" {
		var archivedAt sql.NullTime
		err := tx.QueryRow(ctx,
			`SELECT class, archived_at FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
			c.BookID, accountID).Scan(&accountClass, &archivedAt)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, domain.ErrNotVisible("账户不存在")
			}
			return nil, domain.NewError(domain.CodeTemporary, "锁定账户失败")
		}
		if archivedAt.Valid {
			return nil, domain.ErrValidation("账户已归档，不能记账").
				WithField("/account_id", "ARCHIVED", "账户已归档")
		}
	}

	if created {
		if _, err := tx.Exec(ctx, "UPDATE categories SET automatic=true,icon='builtin:paw' WHERE id=?", catID); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "设置分类失败")
		}
	}
	source := "web"
	if in.FromMCP {
		source = "mcp"
	}
	// 写流水与版本
	entryID := store.NewID("ent")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entries (id, book_id, kind, status, current_version, source,
		                      created_at, created_by, version)
		 VALUES (?, ?, ?, 'posted', 1, ?, ?, ?, 1)`,
		entryID, c.BookID, in.Kind, source, store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水失败")
	}

	revID := store.NewID("rev")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
		                              currency, occurred_at, category_id, account_id,
		                              merchant, note, reimbursable_minor, created_at, created_by)
		 VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		revID, c.BookID, entryID, in.AmountMinor, in.Currency, occurredAt,
		nullStr(catID), nullStr(accountID), in.Merchant, in.Note,
		in.ClaimMinor, store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水版本失败")
	}

	// 标签
	for _, tag := range in.Tags {
		if tag == "" {
			continue
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO entry_tags (book_id, entry_id, tag) VALUES (?, ?, ?)
			 ON CONFLICT DO NOTHING`,
			c.BookID, entryID, tag); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "写标签失败")
		}
	}

	// 账户变动与影响
	impact := Impact{}
	delta := -in.AmountMinor
	if in.Kind == "income" {
		delta = in.AmountMinor
	}
	if accountID != "" {
		if err := insertMovement(ctx, tx, c.BookID, revID, accountID, delta, occurredAt); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "写账户变动失败")
		}
		d := delta
		impact.AccountDeltaMinor = &d

		// 信用账户：占用额度
		if accountClass == "credit" && in.Kind == "expense" {
			if err := occupyLimit(ctx, tx, c.BookID, accountID, revID, in.AmountMinor); err != nil {
				return nil, domain.NewError(domain.CodeTemporary, "占用额度失败")
			}
			if avail, err := availableLimit(ctx, tx, c.BookID, accountID); err == nil {
				impact.AvailableLimitMinor = &avail
			}
		}
	}

	// 分摊
	if issue := WriteSplits(ctx, tx, c, revID, in); issue != nil {
		return nil, issue
	}

	// 净消费：支出 +amount，收入不计消费
	if in.Kind == "expense" {
		impact.ExpenseDeltaMinor = in.AmountMinor
	} else {
		impact.ExpenseDeltaMinor = 0
	}

	// 预算剩余
	if in.Kind == "expense" && !in.OutsideBudget {
		if rem, err := budgetRemaining(ctx, tx, c, occurredAt); err == nil {
			impact.BudgetRemainingMinor = &rem
		}
	}

	return &Receipt{
		ID: entryID, Status: "posted", Version: 1,
		Impact: impact, CategoryID: catID, CategoryCreated: created,
	}, nil
}

// WriteSplits 在新增和更正时写入同一套分摊，避免更正计划支出后丢失应担。
func WriteSplits(ctx context.Context, tx *store.Tx, c Context, revID string, in EntryInput) *domain.AppError {
	// 共同收入只计收支，不影响结算。旧客户端附带的分摊仍可保存。
	if !c.IsPair() || (in.Kind != "expense" && len(in.Splits) == 0) {
		return nil
	}
	splits, issue := validateSplits(c, in)
	if issue != nil {
		return issue
	}
	bookID := c.BookID
	var first string
	for _, s := range splits {
		memberID, appErr := resolveMemberID(ctx, tx, bookID, s.MemberID)
		if appErr != nil {
			return domain.ErrValidation("分摊成员不在本账本中").
				WithField("/splits", "MEMBER_UNKNOWN", "member_id 不属于该账本")
		}
		if memberID == first {
			return domain.ErrValidation("分摊成员不能重复")
		}
		first = memberID
		if _, err := tx.Exec(ctx,
			`INSERT INTO splits (id, book_id, revision_id, member_id, paid_minor, share_minor)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			store.NewID("spl"), bookID, revID, memberID, s.PaidMinor, s.ShareMinor); err != nil {
			log.Printf("[entry] 写分摊失败 book=%s rev=%s member=%s: %v", bookID, revID, s.MemberID, err)
			return domain.NewError(domain.CodeTemporary, "写分摊失败")
		}
	}
	return nil
}

// WriteRefundSplits 按原单累计应担冲回，避免连续退几分钱时的舍入误差。
// member_totals 按有符号的实付、应担汇总，退款写负数；展示给客户端时仍为正数。
func WriteRefundSplits(ctx context.Context, tx *store.Tx, bookID, entryID, revID, receiver string, amount, refunded int64) *domain.AppError {
	member, issue := resolveMemberID(ctx, tx, bookID, receiver)
	if issue != nil {
		return domain.ErrValidation("请选择共同退款的收款人")
	}
	// PostgreSQL numeric 避免大额分摊时两个分值相乘溢出。尾差优先给原付款人。
	var first, second string
	var share int64
	err := tx.QueryRow(ctx, `SELECT a.member_id, b.member_id,
        div(2 * ?::numeric * a.share_minor + v.amount_minor, 2 * v.amount_minor)::bigint + COALESCE((
            SELECT sum(s.share_minor) FROM entries child
            JOIN entry_revisions r ON (r.book_id,r.entry_id,r.revision)=(child.book_id,child.id,child.current_version)
            JOIN splits s ON s.book_id=r.book_id AND s.revision_id=r.id AND s.member_id=a.member_id
            WHERE child.book_id=e.book_id AND child.origin_id=e.id AND child.status='posted' AND child.kind='refund'
        ),0)
        FROM entries e JOIN entry_revisions v ON (v.book_id,v.entry_id,v.revision)=(e.book_id,e.id,e.current_version)
        JOIN splits a ON a.book_id=e.book_id AND a.revision_id=v.id
        JOIN splits b ON b.book_id=e.book_id AND b.revision_id=v.id AND b.member_id<>a.member_id
        WHERE e.book_id=? AND e.id=? ORDER BY a.paid_minor DESC,a.member_id LIMIT 1`,
		amount+refunded, bookID, entryID).Scan(&first, &second, &share)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && member != first && member != second) {
		return domain.ErrValidation("请核对原单分摊和收款人")
	}
	if err != nil {
		return domain.NewError(domain.CodeTemporary, "读取原单分摊失败")
	}
	share = min(amount, max(0, share))
	paid := int64(0)
	if member == first {
		paid = amount
	}
	if _, err := tx.Exec(ctx, `INSERT INTO splits (id,book_id,revision_id,member_id,paid_minor,share_minor)
        VALUES (?,?,?,?,?,?), (?,?,?,?,?,?)`,
		store.NewID("spl"), bookID, revID, first, -paid, -share,
		store.NewID("spl"), bookID, revID, second, paid-amount, share-amount); err != nil {
		return domain.NewError(domain.CodeTemporary, "写入退款分摊失败")
	}
	return nil
}

// postTransfer 处理普通账户间转账。
//
// 契约：限不同普通账户。手续费另列支出，主金额不含手续费。
// 转账不计消费（笔记 02：卡转零钱 600，手续费 1 → 转账 0，手续费支出 1）。
func (l *Ledger) postTransfer(ctx context.Context, tx *store.Tx, c Context,
	in EntryInput, occurredAt time.Time) (*Receipt, *domain.AppError) {

	if in.FromAccountID == "" || in.ToAccountID == "" {
		return nil, domain.ErrValidation("转账必须指定转出与转入账户").
			WithField("/from_account_id", "REQUIRED", "转出与转入账户均必填")
	}
	if in.FromAccountID == in.ToAccountID {
		return nil, domain.ErrValidation("转账两端账户不能相同").
			WithField("/to_account_id", "SAME_ACCOUNT", "转账两端须为不同账户")
	}
	if in.FeeMinor < 0 {
		return nil, domain.ErrValidation("手续费不能为负").
			WithField("/fee_minor", "NEGATIVE", "手续费须为非负")
	}

	// 锁两端账户并校验为普通账户
	for _, id := range []string{in.FromAccountID, in.ToAccountID} {
		var class string
		var archivedAt sql.NullTime
		err := tx.QueryRow(ctx,
			`SELECT class, archived_at FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
			c.BookID, id).Scan(&class, &archivedAt)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, domain.ErrNotVisible("账户不存在")
			}
			return nil, domain.NewError(domain.CodeTemporary, "锁定账户失败")
		}
		if archivedAt.Valid {
			return nil, domain.ErrValidation("账户已归档").
				WithField("/from_account_id", "ARCHIVED", "账户已归档")
		}
		if class != "ordinary" {
			return nil, domain.ErrValidation("转账限普通账户").
				WithField("/from_account_id", "CLASS", "借贷账户不能作为转账端")
		}
	}

	entryID := store.NewID("ent")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entries (id, book_id, kind, status, current_version, source,
		                      created_at, created_by, version)
		 VALUES (?, ?, 'transfer', 'posted', 1, 'web', ?, ?, 1)`,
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
		in.FromAccountID, in.ToAccountID, in.Note, store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水版本失败")
	}

	// 两端变动
	if err := insertMovement(ctx, tx, c.BookID, revID, in.FromAccountID, -in.AmountMinor, occurredAt); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写转出变动失败")
	}
	if err := insertMovement(ctx, tx, c.BookID, revID, in.ToAccountID, in.AmountMinor, occurredAt); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写转入变动失败")
	}

	// 手续费：另记一笔支出，关联同一操作组
	expenseDelta := int64(0)
	if in.FeeMinor > 0 {
		groupID := entryID
		feeEntryID := store.NewID("ent")
		if _, err := tx.Exec(ctx,
			`INSERT INTO entries (id, book_id, kind, status, current_version, source,
			                      group_id, created_at, created_by, version)
			 VALUES (?, ?, 'expense', 'posted', 1, 'web', ?, ?, ?, 1)`,
			feeEntryID, c.BookID, groupID, store.Now(), c.UserID); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "写手续费流水失败")
		}
		feeRevID := store.NewID("rev")
		if _, err := tx.Exec(ctx,
			`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
			                              currency, occurred_at, account_id, note,
			                              created_at, created_by)
			 VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)`,
			feeRevID, c.BookID, feeEntryID, in.FeeMinor, in.Currency, occurredAt,
			in.FromAccountID, "转账手续费", store.Now(), c.UserID); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "写手续费版本失败")
		}
		if err := insertMovement(ctx, tx, c.BookID, feeRevID, in.FromAccountID, -in.FeeMinor, occurredAt); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "写手续费变动失败")
		}
		expenseDelta = in.FeeMinor
	}

	d := -in.AmountMinor
	return &Receipt{
		ID: entryID, Status: "posted", Version: 1,
		Impact: Impact{
			AccountDeltaMinor: &d,
			ExpenseDeltaMinor: expenseDelta, // 转账本身不计消费
		},
	}, nil
}

// postBorrow 处理借贷账户放款到普通账户。
//
// 契约：借贷账户放款到普通账户。按规则占用额度，不计收入。
func (l *Ledger) postBorrow(ctx context.Context, tx *store.Tx, c Context,
	in EntryInput, occurredAt time.Time) (*Receipt, *domain.AppError) {

	if in.DebtAccountID == "" || in.ToAccountID == "" {
		return nil, domain.ErrValidation("借入必须指定负债账户与到账账户").
			WithField("/debt_account_id", "REQUIRED", "负债账户与到账账户均必填")
	}
	if in.DebtAccountID == in.ToAccountID {
		return nil, domain.ErrValidation("负债账户与到账账户不能相同").
			WithField("/to_account_id", "SAME_ACCOUNT", "两端须为不同账户")
	}

	// 锁负债账户
	var debtClass string
	var revolving bool
	var archivedAt sql.NullTime
	err := tx.QueryRow(ctx,
		`SELECT class, revolving, archived_at FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, in.DebtAccountID).Scan(&debtClass, &revolving, &archivedAt)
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
	if archivedAt.Valid {
		return nil, domain.ErrValidation("账户已归档").
			WithField("/debt_account_id", "ARCHIVED", "账户已归档")
	}

	// 锁到账账户
	var toClass string
	err = tx.QueryRow(ctx,
		`SELECT class FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, in.ToAccountID).Scan(&toClass)
	if err != nil {
		return nil, domain.ErrNotVisible("到账账户不存在")
	}
	if toClass != "ordinary" {
		return nil, domain.ErrValidation("到账账户必须是普通账户").
			WithField("/to_account_id", "CLASS", "账户类型不符")
	}

	entryID := store.NewID("ent")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entries (id, book_id, kind, status, current_version, source,
		                      created_at, created_by, version)
		 VALUES (?, ?, 'borrow', 'posted', 1, 'web', ?, ?, 1)`,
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
		in.DebtAccountID, in.ToAccountID, in.Note, store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水版本失败")
	}

	// 负债账户 −amount（负余额表示借款本金），到账账户 +amount
	if err := insertMovement(ctx, tx, c.BookID, revID, in.DebtAccountID, -in.AmountMinor, occurredAt); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写负债变动失败")
	}
	if err := insertMovement(ctx, tx, c.BookID, revID, in.ToAccountID, in.AmountMinor, occurredAt); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写到账变动失败")
	}

	// 占用额度
	if err := occupyLimit(ctx, tx, c.BookID, in.DebtAccountID, revID, in.AmountMinor); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "占用额度失败")
	}

	impact := Impact{ExpenseDeltaMinor: 0} // 借入本金不计收入也不计消费
	cash := in.AmountMinor
	impact.CashDeltaMinor = &cash
	debtDelta := -in.AmountMinor
	impact.DebtPrincipalDeltaMinor = &debtDelta
	if avail, err := availableLimit(ctx, tx, c.BookID, in.DebtAccountID); err == nil {
		impact.AvailableLimitMinor = &avail
	}

	return &Receipt{ID: entryID, Status: "posted", Version: 1, Impact: impact}, nil
}

// postPersonalDebt 处理私人借出、收回、借入与归还。
//
// 契约：私人借出、收回、借入与归还。收回和归还必传原单。
// 往来本金不记收入或消费，利息另记收支（笔记 02「借还款」）。
func (l *Ledger) postPersonalDebt(ctx context.Context, tx *store.Tx, c Context,
	in EntryInput, occurredAt time.Time) (*Receipt, *domain.AppError) {

	if in.AccountID == "" {
		return nil, domain.ErrValidation("私人往来必须指定账户").
			WithField("/account_id", "REQUIRED", "账户必填")
	}
	if in.Counterparty == "" {
		return nil, domain.ErrValidation("私人往来必须指定对方").
			WithField("/counterparty", "REQUIRED", "对方名称必填")
	}
	// 收回和归还必传原单
	if (in.Kind == "collect" || in.Kind == "return_personal") && in.OriginID == "" {
		return nil, domain.ErrValidation("收回与归还必须指定原单").
			WithField("/origin_id", "REQUIRED", "须传原流水 ID")
	}

	var class string
	var archivedAt sql.NullTime
	err := tx.QueryRow(ctx,
		`SELECT class, archived_at FROM accounts WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, in.AccountID).Scan(&class, &archivedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("账户不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "锁定账户失败")
	}
	if archivedAt.Valid {
		return nil, domain.ErrValidation("账户已归档").
			WithField("/account_id", "ARCHIVED", "账户已归档")
	}

	// 校验原单存在且属于本账本
	if in.OriginID != "" {
		var originKind string
		err := tx.QueryRow(ctx,
			`SELECT kind FROM entries WHERE book_id = ? AND id = ?`,
			c.BookID, in.OriginID).Scan(&originKind)
		if err != nil {
			return nil, domain.ErrNotVisible("原单不存在")
		}
	}

	entryID := store.NewID("ent")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entries (id, book_id, kind, status, current_version, source,
		                      origin_id, created_at, created_by, version)
		 VALUES (?, ?, ?, 'posted', 1, 'web', ?, ?, ?, 1)`,
		entryID, c.BookID, in.Kind, nullStr(in.OriginID), store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水失败")
	}

	revID := store.NewID("rev")
	if _, err := tx.Exec(ctx,
		`INSERT INTO entry_revisions (id, book_id, entry_id, revision, amount_minor,
		                              currency, occurred_at, account_id, note,
		                              created_at, created_by)
		 VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?)`,
		revID, c.BookID, entryID, in.AmountMinor, in.Currency, occurredAt,
		in.AccountID, in.Note, store.Now(), c.UserID); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写流水版本失败")
	}

	// 借出/借出归还：钱包减少；收回/归还：钱包增加
	delta := -in.AmountMinor
	if in.Kind == "collect" || in.Kind == "borrow_personal" {
		delta = in.AmountMinor
	}
	if err := insertMovement(ctx, tx, c.BookID, revID, in.AccountID, delta, occurredAt); err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "写账户变动失败")
	}

	d := delta
	// 验收 T05：借出 500，收回 200 → 应收 300，消费和收入均未新增
	return &Receipt{
		ID: entryID, Status: "posted", Version: 1,
		Impact: Impact{AccountDeltaMinor: &d, ExpenseDeltaMinor: 0},
	}, nil
}

// resolveMemberID 把客户端给的成员标识归一成 members 表行 id。
//
// GET /books 的 members 返回的是成员的用户身份 id，而 splits、settlements 存的是
// 成员行 id（外键约束在此）。两种写法都接受，客户端不必再为记一笔分账多查一次成员表；
// 已退出的成员仍可写历史分账，因此第二次查询不再限制 state。
func resolveMemberID(ctx context.Context, tx *store.Tx, bookID, given string) (string, *domain.AppError) {
	var id string
	err := tx.QueryRow(ctx,
		`SELECT id FROM members WHERE book_id = ? AND (id = ? OR user_id = ?) AND state = 'active'`,
		bookID, given, given).Scan(&id)
	if err == nil {
		return id, nil
	}
	err = tx.QueryRow(ctx,
		`SELECT id FROM members WHERE book_id = ? AND (id = ? OR user_id = ?)`,
		bookID, given, given).Scan(&id)
	if err != nil {
		return "", domain.ErrValidation("分摊成员不属于该账本").
			WithField("/splits", "MEMBER_UNKNOWN", "member_id 须为账本成员")
	}
	return id, nil
}

// validateSplits 校验共同本分摊。
//
// 契约：两人 paid_minor 与 share_minor 合计分别等于总额。
// 均分有余数时按小数余量分配，平局优先付款人，再按稳定成员次序。
func validateSplits(c Context, in EntryInput) ([]SplitInput, *domain.AppError) {
	if len(in.Splits) == 0 {
		return nil, domain.ErrValidation("共同本必须提供分摊").
			WithField("/splits", "REQUIRED", "共同本支出须传完整分摊")
	}
	if len(in.Splits) != 2 {
		return nil, domain.NewError(domain.CodeSplitMismatch, "共同本恰有两位成员").
			WithField("/splits", "MEMBER_COUNT", "分摊行数须等于成员数")
	}
	var paidSum, shareSum int64
	for _, s := range in.Splits {
		if s.MemberID == "" {
			return nil, domain.ErrValidation("分摊必须指定成员").
				WithField("/splits", "MEMBER_ID", "member_id 必填")
		}
		if s.PaidMinor < 0 || s.ShareMinor < 0 {
			return nil, domain.NewError(domain.CodeSplitMismatch, "分摊金额不能为负").
				WithField("/splits", "NEGATIVE", "实付与应担须为非负")
		}
		if s.PaidMinor > in.AmountMinor || s.ShareMinor > in.AmountMinor {
			return nil, domain.NewError(domain.CodeSplitMismatch, "个人实付或应担超过总额")
		}
		paidSum += s.PaidMinor
		shareSum += s.ShareMinor
	}
	if paidSum != in.AmountMinor {
		return nil, domain.NewError(domain.CodeSplitMismatch,
			"实付合计与总额不一致").
			WithField("/splits", "PAID_SUM", "实付合计须等于总额")
	}
	if shareSum != in.AmountMinor {
		return nil, domain.NewError(domain.CodeSplitMismatch,
			"应担合计与总额不一致").
			WithField("/splits", "SHARE_SUM", "应担合计须等于总额")
	}
	return in.Splits, nil
}

// insertMovement 写一条账户变动。
func insertMovement(ctx context.Context, tx *store.Tx, bookID, revID, accountID string,
	delta int64, effectiveAt time.Time) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO movements (id, book_id, revision_id, account_id, delta_minor,
		                        effective_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		store.NewID("mov"), bookID, revID, accountID, delta, effectiveAt, store.Now())
	return err
}

// occupyLimit 占用循环额度。消费与借入都按实际本金占用。
func occupyLimit(ctx context.Context, tx *store.Tx, bookID, accountID, revID string, amount int64) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO limit_events (id, book_id, account_id, revision_id, kind,
		                           delta_minor, confirmed_at, created_at)
		 VALUES (?, ?, ?, ?, 'occupy', ?, ?, ?)
		 ON CONFLICT (book_id, revision_id, kind) DO NOTHING`,
		store.NewID("lmt"), bookID, accountID, revID, amount, store.Now(), store.Now())
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`UPDATE accounts SET used_principal_minor = used_principal_minor + ?
		  WHERE book_id = ? AND id = ?`,
		amount, bookID, accountID)
	return err
}

// availableLimit 计算可用额度 = 授信 − 占用本金 − 冻结，最低 0。
//
// 笔记 13：额度预览按「额度上限 − 尚占用的本金 − 额外冻结」计算，
// 未出账和分期本金已在占用中，不能再扣一遍。
func availableLimit(ctx context.Context, tx *store.Tx, bookID, accountID string) (int64, error) {
	var limit, used, frozen int64
	err := tx.QueryRow(ctx,
		`SELECT COALESCE(limit_minor,0), COALESCE(used_principal_minor,0), COALESCE(frozen_minor,0)
		   FROM accounts WHERE book_id = ? AND id = ?`,
		bookID, accountID).Scan(&limit, &used, &frozen)
	if err != nil {
		return 0, err
	}
	avail := limit - used - frozen
	if avail < 0 {
		avail = 0
	}
	return avail, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
