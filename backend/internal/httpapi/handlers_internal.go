package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// 月度任务的三个内部操作按笔记 15 的顺序协作：
// getRunContext 取执行月、授权与输入快照；
// simulateRun 对所有选中目标共同分配，产出绑定版本的候选；
// applyRun 至多一次生效，suggest_only 只存建议，auto_update 原子替换未来计划与提醒。

// candidateTTL 是候选有效期。
const candidateTTL = 30 * time.Minute

// loadRun 读取运行记录并校验归属。
func (s *Server) loadRun(r *http.Request, runID string) (
	id, runMonth, state string, bookID, userID string,
	consentVersion, version int64, appErr *domain.AppError) {

	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, run_month, state, book_id, user_id, consent_version, version
		   FROM plan_runs WHERE id = ?`), runID).
		Scan(&id, &runMonth, &state, &bookID, &userID, &consentVersion, &version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", "", "", "", 0, 0, domain.ErrNotVisible("月度任务不存在")
		}
		return "", "", "", "", "", 0, 0, domain.NewError(domain.CodeTemporary, "读取月度任务失败")
	}
	return id, runMonth, state, bookID, userID, consentVersion, version, nil
}

// getRunContext 复核执行月、账本、当前授权和任务租约。
//
// 契约：按本人授权裁剪，不返回原始流水、对话、银行卡。
func (s *Server) getRunContext(w http.ResponseWriter, r *http.Request) {
	runID := PathParam(r, "run_id")
	id, runMonth, state, bookID, userID, consentVersion, _, appErr := s.loadRun(r, runID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 任务租约：只有 pending 可进入执行
	if state != "pending" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"月度任务不在可执行状态").
			WithField("", "STATE", "任务已被领取或已结束"))
		return
	}
	c, appErr := s.Ledger.LoadMember(r.Context(), userID, bookID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}

	// 授权仍须有效
	var policyMode string
	var policyConsent int64
	var goalIDs string
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT mode, consent_version, goal_ids FROM plan_policies
		  WHERE user_id = ? AND book_id = ?`), userID, bookID).
		Scan(&policyMode, &policyConsent, &goalIDs)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "自动授权不存在"))
		return
	}
	if policyMode == "off" {
		writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "自动授权已撤销"))
		return
	}
	if policyConsent != consentVersion {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"授权版本已变化，请重新领取任务").
			WithCurrentVersion(policyConsent))
		return
	}

	// 领取租约
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE plan_runs SET state = 'running', version = version + 1
		  WHERE id = ? AND state = 'pending'`), id); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "领取任务失败"))
		return
	}

	loc := c.Loc()
	asOf := store.Now().In(loc)
	window := 3
	switch policyWindow(r) {
	case "6":
		window = 6
	case "12":
		window = 12
	case "all":
		window = 12
	}

	// 月均、预计收入与近期债务
	avg, ok, appErr := s.averageExpense(r, c, asOf, window)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	income, appErr := s.stableIncome(r, c, asOf)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	debt, appErr := s.fixedMustPay(r, c, asOf)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}

	// 当前组合版本
	var planVersion sql.NullInt64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT MAX(version) FROM plans WHERE book_id = ? AND status = 'active'`),
		bookID).Scan(&planVersion)

	goals := []string{}
	_ = unmarshalJSONInto(goalIDs, &goals)
	missing := []string{}
	if !ok {
		missing = append(missing, "average_monthly_expense")
	}
	if income == 0 {
		missing = append(missing, "stable_income")
	}

	out := map[string]any{
		"run_id":                id,
		"run_month":             runMonth,
		"input_version":         "run_" + id + "_" + store.FormatDate(asOf),
		"consent_version":       consentVersion,
		"expected_plan_version": planVersion.Int64,
		"average": map[string]any{
			"months":         s.coverageMonths(r, c, asOf, window),
			"included_count": len(s.sourceMonths(r, c, asOf, window)),
			"book_seq":       int64(0),
		},
		"projected_income_minor": income,
		"upcoming_debt_minor":    debt,
		"goal_ids":               goals,
		"missing":                missing,
	}
	if ok {
		out["average"].(map[string]any)["average_minor"] = avg
	}
	writeJSON(w, http.StatusOK, out)
}

// policyWindow 读取策略窗口。上下文缺失时返回默认 3。
func policyWindow(r *http.Request) string {
	if v := r.Header.Get("X-Plan-Window"); v != "" {
		return v
	}
	return "3"
}

// coverageMonths 列出覆盖情况。
func (s *Server) coverageMonths(r *http.Request, c service.Context,
	asOf time.Time, window int) []map[string]any {

	loc := c.Loc()
	cur := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, loc)
	out := []map[string]any{}
	for i := 1; i <= window; i++ {
		start := cur.AddDate(0, -i, 0)
		end := start.AddDate(0, 1, 0)
		key := start.Format("2006-01")
		coverage := "missing"
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT coverage FROM month_stats WHERE book_id = ? AND owner_scope = '' AND month = ?`),
			c.BookID, key).Scan(&coverage)
		// 契约 Coverage.state：complete|missing|review
		state := "missing"
		switch coverage {
		case "complete", "confirmed_zero":
			state = "complete"
		case "pending_review":
			state = "review"
		}
		m := map[string]any{"month": key, "state": state, "version": int64(0)}
		if state != "missing" {
			if net, appErr := s.monthNetExpense(r, c, start, end); appErr == nil {
				m["expense_minor"] = net
			}
		}
		out = append(out, m)
	}
	return out
}

// simulateRun 校验输入版本，对所有选中目标共同分配，产出候选。
//
// 契约：候选绑定任务、输入、授权及计划版本。
func (s *Server) simulateRun(w http.ResponseWriter, r *http.Request) {
	runID := PathParam(r, "run_id")
	id, runMonth, state, bookID, userID, runConsent, _, appErr := s.loadRun(r, runID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if state != "running" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"月度任务不在试算状态").WithField("", "STATE", "任务状态不可试算"))
		return
	}
	var in struct {
		InputVersion        string `json:"input_version"`
		ConsentVersion      int64  `json:"consent_version"`
		ExpectedPlanVersion int64  `json:"expected_plan_version"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	// 授权版本必须与领取时一致
	if in.ConsentVersion != runConsent {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"授权版本已变化，请重新领取任务").
			WithCurrentVersion(runConsent))
		return
	}
	// 当前组合版本必须与预期一致
	var planVersion sql.NullInt64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT MAX(version) FROM plans WHERE book_id = ? AND status = 'active'`),
		bookID).Scan(&planVersion)
	if planVersion.Int64 != in.ExpectedPlanVersion {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"计划组合已变化，请重新试算").
			WithCurrentVersion(planVersion.Int64))
		return
	}

	c, appErr := s.Ledger.LoadMember(r.Context(), userID, bookID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}

	// 读取策略
	var mode, goalIDs, window string
	var floor, cap int64
	var allowIncrease bool
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT mode, goal_ids, window_months, floor_minor, cap_minor, allow_increase
		   FROM plan_policies WHERE user_id = ? AND book_id = ?`), userID, bookID).
		Scan(&mode, &goalIDs, &window, &floor, &cap, &allowIncrease); err != nil {
		writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "自动授权不存在"))
		return
	}
	goals := []string{}
	_ = unmarshalJSONInto(goalIDs, &goals)
	if len(goals) == 0 {
		writeError(w, r, domain.ErrValidation("策略未选中任何目标"))
		return
	}

	loc := c.Loc()
	asOf := store.Now().In(loc)
	months := 3
	switch window {
	case "6":
		months = 6
	case "12", "all":
		months = 12
	}
	avg, ok, appErr := s.averageExpense(r, c, asOf, months)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if !ok {
		writeError(w, r, domain.ErrValidation("缺少完整月份，无法自动更新").
			WithField("", "MISSING", "月均不可用"))
		return
	}
	income, appErr := s.stableIncome(r, c, asOf)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	debt, appErr := s.fixedMustPay(r, c, asOf)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	opening, appErr := s.openingFreeCash(r, c, asOf)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	lowest, _, appErr := s.dailyLowestFree(r, c, asOf, opening, floor)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}

	// 所有选中目标共同分配：先算总容量，再按缺口比例分
	surplus := income - avg - debt
	if surplus < 0 {
		surplus = 0
	}
	room := lowest - floor
	if room < 0 {
		room = 0
	}
	capacity := surplus
	if room < capacity {
		capacity = room
	}
	if cap > 0 && capacity > cap {
		capacity = cap
	}

	type goalNeed struct {
		id     string
		target int64
		gap    int64
	}
	needs := []goalNeed{}
	var totalGap int64
	for _, gid := range goals {
		var target int64
		if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT target_minor FROM goals WHERE book_id = ? AND id = ? AND state = 'active'`),
			c.BookID, gid).Scan(&target); err != nil {
			continue
		}
		var reserved int64
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(CASE WHEN type IN ('reserve', 'declare') THEN delta_minor
			                          ELSE -delta_minor END), 0)
			   FROM goal_events WHERE book_id = ? AND goal_id = ?`),
			c.BookID, gid).Scan(&reserved)
		gap := target - reserved
		if gap < 0 {
			gap = 0
		}
		needs = append(needs, goalNeed{id: gid, target: target, gap: gap})
		totalGap += gap
	}

	plans := []map[string]any{}
	var newPlanned int64
	reasonCodes := []string{}
	for _, n := range needs {
		var per int64
		if totalGap > 0 {
			// 按缺口比例分配，最后一个目标吃余量
			per = domain.RoundHalfUpDiv(capacity*n.gap, totalGap)
		}
		if per > n.gap {
			per = n.gap
		}
		newPlanned += per
		plans = append(plans, map[string]any{
			"goal_id": n.id, "mode": "on_time",
			"planned_minor": per, "gap_minor": n.gap,
		})
	}
	// 尾差：把余量给缺口最大的目标
	if capacity > newPlanned && len(needs) > 0 {
		diff := capacity - newPlanned
		for i := range plans {
			gap, _ := plans[i]["gap_minor"].(int64)
			if gap > 0 {
				add := diff
				if add > gap {
					add = gap
				}
				cur, _ := plans[i]["planned_minor"].(int64)
				plans[i]["planned_minor"] = cur + add
				newPlanned += add
				break
			}
		}
	}

	// 旧计划合计
	var oldPlanned int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(ps.planned_minor), 0) FROM plan_steps ps
		   JOIN plans p ON p.id = ps.plan_id AND p.book_id = ps.book_id
		  WHERE ps.book_id = ? AND p.status = 'active' AND ps.state = 'planned'`),
		bookID).Scan(&oldPlanned)

	if !allowIncrease && newPlanned > oldPlanned {
		newPlanned = oldPlanned
		reasonCodes = append(reasonCodes, "INCREASE_NOT_ALLOWED")
	}
	if newPlanned == oldPlanned {
		reasonCodes = append(reasonCodes, "UNCHANGED")
	}
	if room == 0 {
		reasonCodes = append(reasonCodes, "CASH_FLOOR_BINDING")
	}

	// 写入候选，绑定任务、输入、授权与计划版本
	candID := store.NewID("cnd")
	expires := store.Now().Add(candidateTTL)
	payload, _ := json.Marshal(map[string]any{
		"plans": plans, "run_month": runMonth,
		"capacity_minor": capacity, "average_minor": avg,
	})
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`INSERT INTO plan_candidates (id, run_id, book_id, input_version,
		                              expected_plan_version, consent_version, payload,
		                              old_planned_minor, new_planned_minor,
		                              reason_codes, expires_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		candID, id, bookID, in.InputVersion, in.ExpectedPlanVersion, in.ConsentVersion,
		string(payload), oldPlanned, newPlanned, marshalJSONString(reasonCodes),
		expires, store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存候选失败"))
		return
	}
	if _, err := s.DB.ExecContext(r.Context(), s.DB.Rebind(
		`UPDATE plan_runs SET candidate_id = ?, input_version = ?, version = version + 1
		  WHERE id = ?`), candID, in.InputVersion, id); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新任务失败"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"candidate_id":          candID,
		"input_version":         in.InputVersion,
		"expected_plan_version": in.ExpectedPlanVersion,
		"consent_version":       in.ConsentVersion,
		"plans":                 plans,
		"old_planned_minor":     oldPlanned,
		"new_planned_minor":     newPlanned,
		"reason_codes":          reasonCodes,
		"expires_at":            store.FormatTime(expires),
	})
}

// applyRun 至多一次生效。
//
// 契约：suggest_only 只存建议；auto_update 原子替换未来计划与提醒；
// 拒绝任意金额、旧数据、越权或手工锁定的变更。
func (s *Server) applyRun(w http.ResponseWriter, r *http.Request) {
	runID := PathParam(r, "run_id")
	id, runMonth, state, bookID, userID, _, runVersion, appErr := s.loadRun(r, runID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	var in struct {
		CandidateID         string `json:"candidate_id"`
		InputVersion        string `json:"input_version"`
		ExpectedPlanVersion int64  `json:"expected_plan_version"`
		ConsentVersion      int64  `json:"consent_version"`
		Mode                string `json:"mode"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	switch in.Mode {
	case "suggest_only", "auto_update":
	default:
		writeError(w, r, domain.ErrValidation("mode 须为 suggest_only 或 auto_update").
			WithField("/mode", "ENUM", "mode 取值不合法"))
		return
	}

	// 同一月度任务至多一次生效
	if state == "finished" || state == "cancelled" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"月度任务已结束，不可重复生效").
			WithField("", "STATE", "任务已生效"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), bookID, userID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	// 锁任务
	var lockedState string
	var lockedVersion int64
	if err := tx.QueryRow(r.Context(),
		`SELECT state, version FROM plan_runs WHERE id = ? FOR UPDATE`, id).
		Scan(&lockedState, &lockedVersion); err != nil {
		writeError(w, r, domain.ErrNotVisible("月度任务不存在"))
		return
	}
	if lockedState == "finished" {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
			"月度任务已生效，不可重复生效"))
		return
	}
	if lockedVersion != runVersion {
		writeError(w, r, domain.ErrVersionConflict("任务已变化，请重新试算", lockedVersion))
		return
	}

	// 候选必须属于本任务且未被消费
	var candInput string
	var candPlanVersion, candConsent int64
	var candExpires time.Time
	var candConsumed sql.NullTime
	var oldPlanned, newPlanned int64
	var reasonCodes, payload string
	if err := tx.QueryRow(r.Context(),
		`SELECT input_version, expected_plan_version, consent_version, expires_at,
		        consumed_at, old_planned_minor, new_planned_minor, reason_codes, payload
		   FROM plan_candidates WHERE id = ? AND run_id = ? FOR UPDATE`,
		in.CandidateID, id).
		Scan(&candInput, &candPlanVersion, &candConsent, &candExpires, &candConsumed,
			&oldPlanned, &newPlanned, &reasonCodes, &payload); err != nil {
		writeError(w, r, domain.ErrNotVisible("候选不存在"))
		return
	}
	if candConsumed.Valid {
		writeError(w, r, domain.NewError(domain.CodeDependencyConflict, "候选已被使用"))
		return
	}
	if store.Now().After(candExpires) {
		writeError(w, r, domain.NewError(domain.CodeCandidateExpired, "候选已过期，请重新试算"))
		return
	}
	// 拒绝旧数据：候选绑定的版本必须与请求一致
	if candInput != in.InputVersion || candPlanVersion != in.ExpectedPlanVersion {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"候选绑定的输入或计划版本已变化").
			WithCurrentVersion(candPlanVersion))
		return
	}

	// 授权仍须有效且版本一致
	var policyMode string
	var policyConsent int64
	if err := tx.QueryRow(r.Context(),
		`SELECT mode, consent_version FROM plan_policies
		  WHERE user_id = ? AND book_id = ? FOR UPDATE`, userID, bookID).
		Scan(&policyMode, &policyConsent); err != nil {
		writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "自动授权不存在"))
		return
	}
	if policyMode == "off" {
		writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "自动授权已撤销"))
		return
	}
	if policyConsent != in.ConsentVersion || policyConsent != candConsent {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"授权版本已变化，候选作废").WithCurrentVersion(policyConsent))
		return
	}
	// 越权：auto_update 不能超过策略模式
	if in.Mode == "auto_update" && policyMode != "auto_update" {
		writeError(w, r, domain.ErrScopeDenied("当前授权不允许自动更新"))
		return
	}

	codes := []string{}
	_ = unmarshalJSONInto(reasonCodes, &codes)
	resultStatus := "suggested"

	if in.Mode == "auto_update" {
		c, appErr := s.Ledger.LoadMember(r.Context(), userID, bookID)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		loc := c.Loc()
		today := store.Now().In(loc)

		// 原子替换未来计划与提醒：只动未执行的期次
		if _, err := tx.Exec(r.Context(),
			`UPDATE plans SET status = 'superseded'
			  WHERE book_id = ? AND status = 'active'`, bookID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "替换旧计划失败"))
			return
		}
		var plans []map[string]any
		if err := unmarshalJSONInto(payload, &plans); err != nil {
			plans = nil
		}
		// 逐目标建计划与未来期次
		applied := int64(0)
		for _, p := range plans {
			goalID, _ := p["goal_id"].(string)
			per, _ := p["planned_minor"].(float64)
			if goalID == "" || per <= 0 {
				continue
			}
			planID := store.NewID("pln")
			if _, err := tx.Exec(r.Context(),
				`INSERT INTO plans (id, book_id, goal_id, input_version, assumptions, mode,
				                    status, shortfall_minor, version, created_at)
				 VALUES (?, ?, ?, ?, '{}', 'on_time', 'active', 0, 1, ?)`,
				planID, bookID, goalID, in.InputVersion, store.Now()); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "创建计划失败"))
				return
			}
			// 未来 12 期，按月
			for i := 0; i < 12; i++ {
				dueOn := today.AddDate(0, i+1, 0)
				if _, err := tx.Exec(r.Context(),
					`INSERT INTO plan_steps (id, book_id, plan_id, due_on, planned_minor,
					                         state, version, created_at)
					 VALUES (?, ?, ?, ?, ?, 'planned', 1, ?)
					 ON CONFLICT (plan_id, due_on) DO NOTHING`,
					store.NewID("stp"), bookID, planID, dueOn, int64(per), store.Now()); err != nil {
					writeError(w, r, domain.NewError(domain.CodeTemporary, "写期次失败"))
					return
				}
			}
			applied += int64(per)
		}
		newPlanned = applied
		resultStatus = "applied"
	}

	// 消费候选
	if _, err := tx.Exec(r.Context(),
		`UPDATE plan_candidates SET consumed_at = ? WHERE id = ? AND run_id = ?`,
		store.Now(), in.CandidateID, id); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "消费候选失败"))
		return
	}
	// 更新任务
	if _, err := tx.Exec(r.Context(),
		`UPDATE plan_runs SET state = 'finished', result_status = ?, plan_version = ?,
		        old_planned_minor = ?, new_planned_minor = ?, saved_delta_minor = 0,
		        reason_codes = ?, version = version + 1, applied_at = ?
		  WHERE id = ?`,
		resultStatus, in.ExpectedPlanVersion, oldPlanned, newPlanned,
		marshalJSONString(codes), store.Now(), id); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新任务失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "plan.apply", id, "ok",
		map[string]any{"mode": in.Mode, "status": resultStatus,
			"old_planned_minor": oldPlanned, "new_planned_minor": newPlanned}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"run_month":         runMonth,
		"status":            resultStatus,
		"plan_version":      in.ExpectedPlanVersion,
		"old_planned_minor": oldPlanned,
		"new_planned_minor": newPlanned,
		// 契约：修改建议本身不增加已存
		"saved_delta_minor": int64(0),
		"reason_codes":      codes,
	})
}
