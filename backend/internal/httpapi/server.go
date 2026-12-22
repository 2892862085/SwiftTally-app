package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/2892862085/SwiftTally-app/backend/internal/cache"
	"github.com/2892862085/SwiftTally-app/backend/internal/captcha"
	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/storage"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// Server 汇聚依赖并提供处理器。
type Server struct {
	Captcha captcha.Renderer
	Ledger  *service.Ledger
	Auth    *service.Auth
	DB      *store.DB
	// Storage 承载私有附件与导出文件。为空时附件与导出相关操作返回 503。
	Storage *storage.Store
	// Cache 承载可重建的短命数据（图形验证码、注册限流）。为空或不可用时回退主库。
	Cache *cache.Store
	// SecureCookie 决定是否给 Cookie 加 Secure。生产必须为 true。
	SecureCookie bool
}

// sessionCookieName 是会话 Cookie 名称（契约指定 st_session）。
const sessionCookieName = "st_session"

// NewServer 创建服务器。
func NewServer(ledger *service.Ledger, auth *service.Auth, db *store.DB, secure bool) *Server {
	return &Server{Ledger: ledger, Auth: auth, DB: db, SecureCookie: secure}
}

// Register 注册全部路由。
func (s *Server) Register(rt *Router) {
	s.settingsRoutes(rt)
	// ---- 登录与偏好 ----
	rt.Handle("POST", "/api/v1/auth/register", s.passwordAuth(true))
	rt.Handle("POST", "/api/v1/auth/login", s.passwordAuth(false))
	rt.Handle("GET", "/api/v1/session", s.getSession)
	rt.Handle("POST", "/api/v1/session/activity", s.recordActivity)
	rt.Handle("DELETE", "/api/v1/session", s.logout)
	rt.Handle("GET", "/api/v1/me/settings", s.getSettings)
	rt.Handle("PUT", "/api/v1/me/settings", s.saveSettings)
	rt.Handle("DELETE", "/api/v1/me", s.requestDeletion)

	// ---- 账本与成员（14）----
	rt.Handle("GET", "/api/v1/books", s.listBooks)
	rt.Handle("POST", "/api/v1/books", s.createBook)
	rt.Handle("GET", "/api/v1/books/{book_id}", s.getBook)
	rt.Handle("PATCH", "/api/v1/books/{book_id}", s.renameBook)
	rt.Handle("POST", "/api/v1/books/{book_id}/invites", s.invitePartner)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/invites/{invite_id}", s.revokeInvite)
	rt.Handle("POST", "/api/v1/invites/preview", s.previewInvite)
	rt.Handle("POST", "/api/v1/invites/accept", s.acceptInvite)
	rt.Handle("GET", "/api/v1/books/{book_id}/approvals", s.listApprovals)
	rt.Handle("GET", "/api/v1/books/{book_id}/approvals/{approval_id}", s.getApproval)
	rt.Handle("POST", "/api/v1/books/{book_id}/approvals/{approval_id}/decide", s.decideApproval)
	rt.Handle("POST", "/api/v1/books/{book_id}/leave", s.leaveBook)
	rt.Handle("GET", "/api/v1/archives", s.listArchives)
	rt.Handle("GET", "/api/v1/archives/{archive_id}/download", s.getArchive)

	// ---- 分类与账户（13）----
	rt.Handle("GET", "/api/v1/books/{book_id}/categories", s.listCategories)
	rt.Handle("POST", "/api/v1/books/{book_id}/categories", s.createCategory)
	rt.Handle("PATCH", "/api/v1/books/{book_id}/categories/{category_id}", s.editCategory)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/categories/{category_id}", s.removeCategory)
	rt.Handle("POST", "/api/v1/books/{book_id}/categories/{category_id}/merge-preview", s.previewCategoryMerge)
	rt.Handle("POST", "/api/v1/books/{book_id}/categories/{category_id}/merge", s.mergeCategory)
	rt.Handle("GET", "/api/v1/books/{book_id}/accounts", s.listAccounts)
	rt.Handle("POST", "/api/v1/books/{book_id}/accounts", s.createAccount)
	rt.Handle("GET", "/api/v1/books/{book_id}/accounts/{account_id}", s.getAccount)
	rt.Handle("PATCH", "/api/v1/books/{book_id}/accounts/{account_id}", s.updateAccount)
	rt.Handle("POST", "/api/v1/books/{book_id}/accounts/{account_id}/reconcile", s.reconcileAccount)
	rt.Handle("GET", "/api/v1/books/{book_id}/accounts/{account_id}/limit-events", s.listLimitEvents)
	rt.Handle("POST", "/api/v1/books/{book_id}/accounts/{account_id}/limit-events", s.confirmLimit)

	// ---- 流水与往来（13）----
	rt.Handle("GET", "/api/v1/books/{book_id}/entries", s.listEntries)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries", s.postEntry)
	rt.Handle("GET", "/api/v1/books/{book_id}/entries/{entry_id}", s.getEntry)
	rt.Handle("GET", "/api/v1/books/{book_id}/entries/{entry_id}/revisions", s.listEntryHistory)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries/{entry_id}/revisions", s.reviseEntry)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries/{entry_id}/void", s.voidEntry)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries/{entry_id}/restore", s.restoreEntry)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries/{entry_id}/refunds", s.refundEntry)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries/{entry_id}/reimbursements", s.postReimbursement)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries/{entry_id}/close-claim", s.closeClaim)
	rt.Handle("GET", "/api/v1/books/{book_id}/templates", s.listTemplates)
	rt.Handle("POST", "/api/v1/books/{book_id}/templates", s.createTemplate)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/templates/{template_id}", s.deleteTemplate)

	// ---- 账单、分期与贷款（19）----
	rt.Handle("GET", "/api/v1/books/{book_id}/accounts/{account_id}/billing-rule", s.getBillingRule)
	rt.Handle("POST", "/api/v1/books/{book_id}/accounts/{account_id}/billing-rule/preview", s.previewBillingRule)
	rt.Handle("PUT", "/api/v1/books/{book_id}/accounts/{account_id}/billing-rule", s.setBillingRule)
	rt.Handle("GET", "/api/v1/books/{book_id}/accounts/{account_id}/statements", s.listStatements)
	rt.Handle("GET", "/api/v1/books/{book_id}/statements/{statement_id}/entries", s.listStatementEntries)
	rt.Handle("POST", "/api/v1/books/{book_id}/statements/{statement_id}/reconcile", s.reconcileStatement)
	rt.Handle("GET", "/api/v1/books/{book_id}/debts/dues", s.listDues)
	rt.Handle("GET", "/api/v1/books/{book_id}/debts/dues/{due_id}", s.getDue)
	rt.Handle("GET", "/api/v1/books/{book_id}/debts/summary", s.getDebtTotals)
	rt.Handle("POST", "/api/v1/books/{book_id}/installments/preview", s.previewInstallment)
	rt.Handle("POST", "/api/v1/books/{book_id}/installments", s.activateInstallment)
	rt.Handle("GET", "/api/v1/books/{book_id}/installments", s.listInstallments)
	rt.Handle("POST", "/api/v1/books/{book_id}/installments/{installment_id}/reschedule", s.reviseInstallment)
	rt.Handle("POST", "/api/v1/books/{book_id}/loans/preview", s.previewLoan)
	rt.Handle("POST", "/api/v1/books/{book_id}/loans", s.openLoan)
	rt.Handle("GET", "/api/v1/books/{book_id}/loans", s.listLoans)
	rt.Handle("GET", "/api/v1/books/{book_id}/loans/{loan_id}", s.getLoan)
	rt.Handle("POST", "/api/v1/books/{book_id}/loans/{loan_id}/reschedule-preview", s.previewLoanChange)
	rt.Handle("POST", "/api/v1/books/{book_id}/loans/{loan_id}/reschedule", s.changeLoan)

	// ---- 生活规划：共同日历、约会心愿、个人薪资与消费冷静期 ----
	rt.Handle("GET", "/api/v1/books/{book_id}/planner", s.listPlanner)
	rt.Handle("PUT", "/api/v1/books/{book_id}/planner/{item_id}", s.changePlanner)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/planner/{item_id}", s.changePlanner)
	rt.Handle("PUT", "/api/v1/books/{book_id}/planner/{item_id}/like", s.changePlanner)

	// ---- 预算、日历与报表（12）----
	rt.Handle("GET", "/api/v1/books/{book_id}/budgets/{month}", s.getBudget)
	rt.Handle("PUT", "/api/v1/books/{book_id}/budgets/{month}", s.setBudget)
	rt.Handle("GET", "/api/v1/books/{book_id}/schedules", s.listSchedules)
	rt.Handle("POST", "/api/v1/books/{book_id}/schedules", s.createSchedule)
	rt.Handle("PUT", "/api/v1/books/{book_id}/schedules/{schedule_id}", s.replaceSchedule)
	rt.Handle("GET", "/api/v1/books/{book_id}/occurrences", s.listOccurrences)
	rt.Handle("POST", "/api/v1/books/{book_id}/occurrences/{occurrence_id}/match", s.matchOccurrence)
	rt.Handle("POST", "/api/v1/books/{book_id}/occurrences/{occurrence_id}/skip", s.skipOccurrence)
	rt.Handle("GET", "/api/v1/books/{book_id}/reports/summary", s.spendingReport)
	rt.Handle("GET", "/api/v1/books/{book_id}/reports/monthly-average", s.monthlyAverage)
	rt.Handle("PUT", "/api/v1/books/{book_id}/reports/coverage/{month}", s.setMonthCoverage)
	rt.Handle("GET", "/api/v1/books/{book_id}/reports/cashflow", s.cashForecast)

	// ---- 共同账本与结算（12）----
	rt.Handle("GET", "/api/v1/books/{book_id}/balances", s.getBalances)
	rt.Handle("POST", "/api/v1/books/{book_id}/entries/{entry_id}/disputes", s.raiseDispute)
	rt.Handle("POST", "/api/v1/books/{book_id}/disputes/{dispute_id}/resolve", s.resolveDispute)
	rt.Handle("GET", "/api/v1/books/{book_id}/settlements", s.listSettlements)
	rt.Handle("POST", "/api/v1/books/{book_id}/settlements", s.proposeSettlement)
	rt.Handle("POST", "/api/v1/books/{book_id}/settlements/{settlement_id}/sent", s.markSettlementSent)
	rt.Handle("POST", "/api/v1/books/{book_id}/settlements/{settlement_id}/confirm", s.confirmSettlement)
	rt.Handle("POST", "/api/v1/books/{book_id}/settlements/{settlement_id}/reject", s.rejectSettlement)
	rt.Handle("GET", "/api/v1/books/{book_id}/private-links", s.listPrivateLinks)
	rt.Handle("POST", "/api/v1/books/{book_id}/private-links", s.linkSharedEntry)
	rt.Handle("POST", "/api/v1/books/{book_id}/private-links/{link_id}/sync", s.refreshPrivateLink)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/private-links/{link_id}", s.unlinkSharedEntry)

	// ---- 目标与贡献（9）----
	rt.Handle("GET", "/api/v1/books/{book_id}/goals", s.listGoals)
	rt.Handle("POST", "/api/v1/books/{book_id}/goals", s.createGoal)
	rt.Handle("GET", "/api/v1/books/{book_id}/goals/{goal_id}", s.getGoal)
	rt.Handle("PUT", "/api/v1/books/{book_id}/goals/{goal_id}", s.updateGoal)
	rt.Handle("GET", "/api/v1/books/{book_id}/goals/{goal_id}/events", s.listGoalEvents)
	rt.Handle("POST", "/api/v1/books/{book_id}/goals/{goal_id}/events", s.recordGoalEvent)
	rt.Handle("GET", "/api/v1/books/{book_id}/goals/{goal_id}/allocations", s.listAllocations)
	rt.Handle("POST", "/api/v1/books/{book_id}/goals/{goal_id}/allocations", s.allocateEntry)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/goals/{goal_id}/allocations/{allocation_id}", s.removeAllocation)

	// ---- 存钱试算与自动计划（10）----
	// 静态路径优先于动态 /plans/{plan_id}
	rt.Handle("GET", "/api/v1/books/{book_id}/plans/automation", s.getPlanPolicy)
	rt.Handle("PUT", "/api/v1/books/{book_id}/plans/automation", s.configurePlanPolicy)
	rt.Handle("GET", "/api/v1/books/{book_id}/plans/runs", s.listPlanRuns)
	rt.Handle("GET", "/api/v1/books/{book_id}/plans/runs/{run_id}", s.getPlanRun)
	rt.Handle("POST", "/api/v1/books/{book_id}/plans/runs/{run_id}/restore", s.restorePlanRun)
	rt.Handle("POST", "/api/v1/books/{book_id}/plans/simulate", s.simulateSavings)
	rt.Handle("GET", "/api/v1/books/{book_id}/plans", s.listPlans)
	rt.Handle("GET", "/api/v1/books/{book_id}/plans/{plan_id}", s.getPlan)
	rt.Handle("POST", "/api/v1/books/{book_id}/plans/{plan_id}/adopt", s.adoptPlan)
	rt.Handle("POST", "/api/v1/books/{book_id}/plans/{plan_id}/steps/{step_id}/decide", s.decidePlanStep)

	// ---- 导入、附件与导出（11）----
	rt.Handle("POST", "/api/v1/books/{book_id}/imports/preview", s.previewImport)
	rt.Handle("GET", "/api/v1/books/{book_id}/imports/{batch_id}", s.getImport)
	rt.Handle("POST", "/api/v1/books/{book_id}/imports/{batch_id}/commit", s.commitImport)
	rt.Handle("POST", "/api/v1/books/{book_id}/imports/{batch_id}/rollback", s.rollbackImport)
	rt.Handle("POST", "/api/v1/books/{book_id}/attachments", s.prepareAttachment)
	rt.Handle("POST", "/api/v1/books/{book_id}/attachments/{attachment_id}/complete", s.completeAttachment)
	rt.Handle("GET", "/api/v1/books/{book_id}/attachments/{attachment_id}/download", s.downloadAttachment)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/attachments/{attachment_id}", s.deleteAttachment)
	rt.Handle("POST", "/api/v1/books/{book_id}/exports", s.requestExport)
	rt.Handle("GET", "/api/v1/books/{book_id}/exports/{export_id}", s.checkExport)
	rt.Handle("GET", "/api/v1/books/{book_id}/exports/{export_id}/download", s.downloadExport)

	// ---- 助手、草稿与授权（15）----
	rt.Handle("POST", "/api/v1/books/{book_id}/assistant/messages", s.chat)
	rt.Handle("GET", "/api/v1/books/{book_id}/assistant/messages", s.listMessages)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/assistant/conversations/{conversation_id}", s.eraseConversation)
	rt.Handle("GET", "/api/v1/books/{book_id}/drafts", s.listDrafts)
	rt.Handle("GET", "/api/v1/books/{book_id}/drafts/{draft_id}", s.getDraft)
	rt.Handle("PUT", "/api/v1/books/{book_id}/drafts/{draft_id}", s.editDraft)
	rt.Handle("POST", "/api/v1/books/{book_id}/drafts/{draft_id}/confirm", s.confirmDraft)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/drafts/{draft_id}", s.cancelDraft)
	rt.Handle("GET", "/api/v1/connections", s.listConnections)
	rt.Handle("GET", "/api/v1/connections/{connection_id}", s.getConnection)
	rt.Handle("PUT", "/api/v1/connections/{connection_id}/grants", s.setGrants)
	rt.Handle("DELETE", "/api/v1/connections/{connection_id}", s.revokeConnection)
	rt.Handle("GET", "/api/v1/books/{book_id}/grants", s.listSharedGrants)
	rt.Handle("DELETE", "/api/v1/books/{book_id}/grants/{grant_id}", s.revokeSharedGrant)
	rt.Handle("GET", "/api/v1/books/{book_id}/audit", s.listAudit)

	// ---- 通知与同步（4）----
	rt.Handle("GET", "/api/v1/notifications", s.listNotices)
	rt.Handle("POST", "/api/v1/notifications/{notice_id}/read", s.readNotice)
	rt.Handle("GET", "/api/v1/books/{book_id}/changes", s.pullChanges)
	rt.Handle("GET", "/api/v1/books/{book_id}/requests/{key}", s.queryRequest)

	// ---- 月度任务专用（3，x-internal: true，仅内网）----
	rt.HandleInternal("GET", "/internal/v1/plan-runs/{run_id}/context", s.getRunContext)
	rt.HandleInternal("POST", "/internal/v1/plan-runs/{run_id}/simulate", s.simulateRun)
	rt.HandleInternal("POST", "/internal/v1/plan-runs/{run_id}/apply", s.applyRun)

	// ---- 外部 MCP ----
	rt.Handle("POST", "/mcp", s.mcpPost)
	rt.Handle("GET", "/mcp", s.mcpGet)

	rt.NotFound = func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, domain.ErrNotVisible("路径不存在"))
	}
	rt.MethodNotAllowed = func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, domain.NewError(domain.CodeMalformed, "该路径不支持此 HTTP 方法"))
	}
}

// ---- 授权辅助 ----

// requireSession 校验站内会话。
func (s *Server) requireSession(r *http.Request) (*service.ActiveSession, *domain.AppError) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, domain.NewError(domain.CodeSessionExpired, "未登录或会话已失效")
	}
	return s.Auth.LoadSession(r.Context(), c.Value)
}

// requireMutation 校验变更请求：会话 + CSRF + 幂等键。
//
// 契约：站内请求携带会话，变更附 X-CSRF-Token；
// 所有非 GET 的 HTTP 操作都带 Idempotency-Key。
func (s *Server) requireMutation(r *http.Request) (*service.ActiveSession, *domain.AppError) {
	sess, appErr := s.requireSession(r)
	if appErr != nil {
		return nil, appErr
	}
	if appErr := checkCSRF(r, sess.CSRFToken); appErr != nil {
		return nil, appErr
	}
	if appErr := validateIdempotencyKey(r); appErr != nil {
		return nil, appErr
	}
	return sess, nil
}

// checkCSRF 校验防伪令牌与来源。
func checkCSRF(r *http.Request, expected string) *domain.AppError {
	got := r.Header.Get("X-CSRF-Token")
	if got == "" {
		return domain.NewError(domain.CodeSessionExpired, "缺少 X-CSRF-Token").
			WithField("X-CSRF-Token", "REQUIRED", "变更请求须携带防伪令牌")
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return domain.NewError(domain.CodeSessionExpired, "防伪令牌无效，请刷新页面")
	}
	return checkOrigin(r)
}

func checkOrigin(r *http.Request) *domain.AppError {
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Header.Get("Referer")
	}
	if origin != "" && !sameOrigin(origin, requestHost(r)) {
		return domain.NewError(domain.CodeScopeDenied, "请求来源不被允许")
	}
	return nil
}

// requestHost 返回用于来源校验的主机名。
//
// 契约要求前后端同域反向代理（「同域反向代理简化站内 Cookie」），
// 此时 r.Host 是代理自己的地址，必须按转发后的主机名比较，否则所有变更请求都会被判来源不符。
// 只信任来自本机回环的代理，避免客户端伪造该头绕过来源校验。
func requestHost(r *http.Request) string {
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" && isLoopback(r.RemoteAddr) {
		if i := strings.IndexByte(fwd, ','); i >= 0 {
			fwd = fwd[:i]
		}
		if fwd = strings.TrimSpace(fwd); fwd != "" {
			return fwd
		}
	}
	return r.Host
}

// isLoopback 判断直连方是否为本机回环地址。
func isLoopback(addr string) bool {
	host := addr
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

func sameOrigin(origin, host string) bool {
	// 去掉协议前缀后比较主机
	i := strings.Index(origin, "://")
	if i >= 0 {
		origin = origin[i+3:]
	}
	if j := strings.IndexByte(origin, '/'); j >= 0 {
		origin = origin[:j]
	}
	return strings.EqualFold(origin, host)
}

// requireBook 校验成员权限并返回账本上下文。
func (s *Server) requireBook(r *http.Request, sess *service.ActiveSession) (service.Context, *domain.AppError) {
	bookID := PathParam(r, "book_id")
	return s.Ledger.LoadMember(r.Context(), sess.UserID, bookID)
}

// bodyBytes 读取请求体用于幂等摘要。
func bodyBytes(r *http.Request) []byte {
	if r.Body == nil {
		return nil
	}
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err != nil {
		return nil
	}
	return b
}

// readBodyInto 读取并解码请求体，同时返回原始字节用于幂等摘要。
func readBodyInto(r *http.Request, dst any) ([]byte, *domain.AppError) {
	b := bodyBytes(r)
	if len(b) == 0 {
		return nil, domain.NewError(domain.CodeMalformed, "请求体不能为空")
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return nil, domain.NewError(domain.CodeMalformed, "请求体不是合法 JSON 或含未声明字段").
			WithField("", "DECODE_FAILED", err.Error())
	}
	return b, nil
}

// idempotencyScope 构造幂等键隔离范围。
func idempotencyScope(sess *service.ActiveSession, bookID string, r *http.Request) store.IdempotencyScope {
	return store.IdempotencyScope{
		ActorID:    sess.UserID,
		BookID:     bookID,
		RequestKey: r.Header.Get("Idempotency-Key"),
	}
}

// beginVersionedChange 供规划修改及关联退款共用。先校验幂等重放，再锁账本和具体对象，
// 与正式入账保持相同锁序。返回 nil 表示已响应；否则调用方负责提交或回滚。
func (s *Server) beginVersionedChange(w http.ResponseWriter, r *http.Request, sess *service.ActiveSession, c service.Context, raw []byte) (*store.Tx, store.IdempotencyScope) {
	ctx := r.Context()
	scope := idempotencyScope(sess, c.BookID, r)
	tx, err := s.DB.BeginLedgerTx(ctx, c.BookID, sess.UserID)
	if err != nil {
		writeError(w, r, unavailable())
		return nil, scope
	}
	hash := payloadDigest(r.Method, r.URL.Path, queryString(r)+"|"+r.Header.Get("If-Match"), raw)
	replay, issue := tx.LockIdempotency(ctx, scope, r.Method, r.URL.Path, queryString(r), hash)
	if issue != nil {
		tx.Rollback()
		writeError(w, r, issue)
		return nil, scope
	}
	if replay != nil && replay.Status == "succeeded" {
		tx.Rollback()
		writeJSON(w, replay.StatusCode, json.RawMessage(replay.Response))
		return nil, scope
	}
	var active bool
	err = tx.QueryRow(ctx, `SELECT b.state IN ('active','inviting') AND m.state='active'
        FROM books b JOIN members m ON b.id=m.book_id WHERE b.id=? AND m.id=? FOR UPDATE OF b`, c.BookID, c.MemberID).Scan(&active)
	if err != nil || !active {
		tx.Rollback()
		if err != nil {
			writeError(w, r, unavailable())
		} else {
			writeError(w, r, domain.ErrNotVisible("当前账本不可写"))
		}
		return nil, scope
	}
	return tx, scope
}
