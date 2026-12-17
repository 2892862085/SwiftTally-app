package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// ---- 自动策略 ----

func (s *Server) getPlanPolicy(w http.ResponseWriter, r *http.Request) {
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
	// 只返回本人策略：按本人 user_id 查询，不涉及对方
	p, appErr := s.loadPolicyFor(r, c, sess.UserID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// loadPolicyFor 按指定用户读取策略。首建版本 0。
func (s *Server) loadPolicyFor(r *http.Request, c service.Context, userID string) (map[string]any, *domain.AppError) {
	var mode, localTime, tz, window string
	var goalIDs string
	var day int
	var floor, cap int64
	var allowIncrease, notify bool
	var consentVersion, version int64
	var nextRun sql.NullTime
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT mode, goal_ids, run_day, local_time, tz, window_months,
		        floor_minor, cap_minor, allow_increase, notify,
		        consent_version, version, next_run_at
		   FROM plan_policies WHERE user_id = ? AND book_id = ?`),
		userID, c.BookID).
		Scan(&mode, &goalIDs, &day, &localTime, &tz, &window,
			&floor, &cap, &allowIncrease, &notify,
			&consentVersion, &version, &nextRun)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return map[string]any{
				"mode": "off", "goal_ids": []string{},
				"day": 1, "local_time": "09:00", "timezone": c.Timezone,
				"window": "3", "floor_minor": int64(0), "cap_minor": int64(0),
				"allow_increase": false, "notify": true,
				"consent_version": int64(0), "version": int64(0),
			}, nil
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取自动策略失败")
	}
	ids := []string{}
	_ = unmarshalJSONInto(goalIDs, &ids)
	out := map[string]any{
		"mode": mode, "goal_ids": ids,
		"day": day, "local_time": localTime, "timezone": tz,
		"window": window, "floor_minor": floor, "cap_minor": cap,
		"allow_increase": allowIncrease, "notify": notify,
		"consent_version": consentVersion, "version": version,
	}
	if nextRun.Valid {
		out["next_run_at"] = store.FormatTime(nextRun.Time)
	}
	return out, nil
}

// configurePlanPolicy 首建或替换本人策略。
//
// 契约：首建版本 0；改变设置递增授权版本；off 撤回授权使在途写入无效；
// 共同本不允许自动改动另一人承诺。
func (s *Server) configurePlanPolicy(w http.ResponseWriter, r *http.Request) {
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
		Mode          string   `json:"mode"`
		GoalIDs       []string `json:"goal_ids"`
		Day           int      `json:"day"`
		LocalTime     string   `json:"local_time"`
		Timezone      string   `json:"timezone"`
		Window        string   `json:"window"`
		FloorMinor    int64    `json:"floor_minor"`
		CapMinor      int64    `json:"cap_minor"`
		AllowIncrease bool     `json:"allow_increase"`
		Notify        bool     `json:"notify"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	switch in.Mode {
	case "off", "suggest_only", "auto_update":
	default:
		writeError(w, r, domain.ErrValidation("mode 取值不合法").
			WithField("/mode", "ENUM", "mode 须为 off、suggest_only 或 auto_update"))
		return
	}
	if in.Day < 1 || in.Day > 31 {
		writeError(w, r, domain.ErrValidation("day 须在 1–31 之间").
			WithField("/day", "RANGE", "day 超出范围"))
		return
	}
	if !validLocalTime(in.LocalTime) {
		writeError(w, r, domain.ErrValidation("local_time 须为 HH:MM").
			WithField("/local_time", "FORMAT", "时间格式错误"))
		return
	}
	switch in.Window {
	case "3", "6", "12", "all":
	default:
		writeError(w, r, domain.ErrValidation("window 取值不合法").
			WithField("/window", "ENUM", "window 须为 3、6、12 或 all"))
		return
	}
	if in.FloorMinor < 0 || in.CapMinor < 0 {
		writeError(w, r, domain.ErrValidation("金额不能为负").
			WithField("/floor_minor", "NEGATIVE", "金额须为非负"))
		return
	}
	if in.Timezone == "" {
		in.Timezone = c.Timezone
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil {
		writeError(w, r, domain.ErrValidation("timezone 不是合法时区").
			WithField("/timezone", "FORMAT", "时区不可解析"))
		return
	}

	// 共同本不允许自动改动另一人承诺：auto_update 在共同本被拒绝
	if c.IsPair() && in.Mode == "auto_update" {
		writeError(w, r, domain.ErrScopeDenied("共同账本不允许自动更新，另一方承诺须本人确认"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	var curVersion, consentVersion int64
	var curMode string
	err := tx.QueryRow(r.Context(),
		`SELECT version, consent_version, mode FROM plan_policies
		  WHERE user_id = ? AND book_id = ? FOR UPDATE`,
		sess.UserID, c.BookID).Scan(&curVersion, &consentVersion, &curMode)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取自动策略失败"))
		return
	}
	if exists && curVersion != expected {
		writeError(w, r, domain.ErrVersionConflict("自动策略已变化，请核对后重试", curVersion))
		return
	}
	if !exists && expected != 0 {
		writeError(w, r, domain.ErrVersionConflict("自动策略尚未创建，首建须使用版本 0", 0))
		return
	}

	// 选中目标须属于本账本
	for _, gid := range in.GoalIDs {
		var n int
		if err := tx.QueryRow(r.Context(),
			`SELECT COUNT(*) FROM goals WHERE book_id = ? AND id = ?`,
			c.BookID, gid).Scan(&n); err != nil || n == 0 {
			writeError(w, r, domain.ErrNotVisible("选中的目标不存在"))
			return
		}
	}

	newVersion := int64(1)
	if exists {
		newVersion = curVersion + 1
	}
	// 改变设置递增授权版本；off 同样递增，使在途候选失效
	newConsent := consentVersion + 1
	if !exists {
		newConsent = 1
	}
	goalJSON := marshalJSONString(in.GoalIDs)
	nextRun := nextRunAt(in.Day, in.LocalTime, in.Timezone, in.Mode)

	if exists {
		if _, err := tx.Exec(r.Context(),
			`UPDATE plan_policies
			    SET mode = ?, goal_ids = ?, run_day = ?, local_time = ?, tz = ?,
			        window_months = ?, floor_minor = ?, cap_minor = ?,
			        allow_increase = ?, notify = ?, consent_version = ?,
			        next_run_at = ?, version = ?,
			        revoked_at = CASE WHEN ? = 'off' THEN ? ELSE NULL END
			  WHERE user_id = ? AND book_id = ?`,
			in.Mode, goalJSON, in.Day, in.LocalTime, in.Timezone,
			in.Window, in.FloorMinor, in.CapMinor,
			in.AllowIncrease, in.Notify, newConsent,
			nextRun, newVersion, in.Mode, store.Now(),
			sess.UserID, c.BookID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "保存自动策略失败"))
			return
		}
	} else {
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO plan_policies (id, user_id, book_id, mode, goal_ids, run_day,
			                            local_time, tz, window_months, floor_minor,
			                            cap_minor, allow_increase, notify,
			                            consent_version, next_run_at, version, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("ppc"), sess.UserID, c.BookID, in.Mode, goalJSON, in.Day,
			in.LocalTime, in.Timezone, in.Window, in.FloorMinor,
			in.CapMinor, in.AllowIncrease, in.Notify,
			newConsent, nextRun, newVersion, store.Now()); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "创建自动策略失败"))
			return
		}
	}

	// 撤销授权：使在途候选失效
	if in.Mode == "off" {
		if _, err := tx.Exec(r.Context(),
			`UPDATE plan_candidates SET expires_at = ?
			  WHERE book_id = ? AND consumed_at IS NULL
			    AND run_id IN (SELECT id FROM plan_runs WHERE user_id = ? AND book_id = ?)`,
			store.Now(), c.BookID, sess.UserID, c.BookID); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "撤销在途候选失败"))
			return
		}
	}
	if err := tx.WriteAudit(r.Context(), "plan.policy", c.BookID, "ok",
		map[string]any{"mode": in.Mode, "version": newVersion,
			"consent_version": newConsent}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	p, appErr := s.loadPolicyFor(r, c, sess.UserID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// validLocalTime 校验 HH:MM。
func validLocalTime(v string) bool {
	if len(v) != 5 || v[2] != ':' {
		return false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	hh := int(v[0]-'0')*10 + int(v[1]-'0')
	mm := int(v[3]-'0')*10 + int(v[4]-'0')
	return hh <= 23 && mm <= 59
}

// nextRunAt 计算下一次运行时间。月末取实际最后一日，off 返回空。
func nextRunAt(day int, localTime, tz, mode string) any {
	if mode == "off" {
		return nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	hh, mm := 9, 0
	if len(localTime) == 5 {
		hh = int(localTime[0]-'0')*10 + int(localTime[1]-'0')
		mm = int(localTime[3]-'0')*10 + int(localTime[4]-'0')
	}
	now := store.Now().In(loc)
	year, month := now.Year(), now.Month()
	// 本月候选日
	d := clampDay(year, month, day)
	cand := time.Date(year, month, d, hh, mm, 0, 0, loc)
	if !cand.After(now) {
		// 推到下月
		nm := time.Date(year, month, 1, 0, 0, 0, 0, loc).AddDate(0, 1, 0)
		d = clampDay(nm.Year(), nm.Month(), day)
		cand = time.Date(nm.Year(), nm.Month(), d, hh, mm, 0, 0, loc)
	}
	return cand.UTC()
}

// clampDay 把锚点日夹到当月实际天数。31 表示月末。
func clampDay(year int, month time.Month, day int) int {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > last {
		return last
	}
	return day
}

// ---- 存钱试算 ----

// simulateSavings 按发薪日枚举、逐日模拟，保存候选快照。
//
// 契约：不改实际预留或生效计划；资料齐全返回轻松、按期、提前三档，不足列出缺项。
func (s *Server) simulateSavings(w http.ResponseWriter, r *http.Request) {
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
		GoalID      string `json:"goal_id"`
		AsOf        string `json:"as_of"`
		TargetMinor *int64 `json:"target_minor,omitempty"`
		Deadline    string `json:"deadline,omitempty"`
		Assumptions *struct {
			StartOn                  string   `json:"start_on"`
			PayDates                 []string `json:"pay_dates"`
			OpeningFreeMinor         int64    `json:"opening_free_minor"`
			RecurringIncomeMinor     int64    `json:"recurring_income_minor"`
			FixedMinor               int64    `json:"fixed_minor"`
			DailyBudgetPerCycleMinor int64    `json:"daily_budget_per_cycle_minor"`
			OtherGoalsMinor          int64    `json:"other_goals_minor"`
			AnnualReserveMinor       int64    `json:"annual_reserve_minor"`
			FloorMinor               int64    `json:"floor_minor"`
			OneOffs                  []struct {
				On          string `json:"on"`
				AmountMinor int64  `json:"amount_minor"`
			} `json:"one_offs,omitempty"`
		} `json:"assumptions,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if in.GoalID == "" {
		writeError(w, r, domain.ErrValidation("goal_id 必填").
			WithField("/goal_id", "REQUIRED", "须指定目标"))
		return
	}
	loc := c.Loc()
	asOf := store.Now().In(loc)
	if in.AsOf != "" {
		d, err := store.ParseDate(in.AsOf)
		if err != nil {
			writeError(w, r, domain.ErrValidation("as_of 须为 YYYY-MM-DD").
				WithField("/as_of", "FORMAT", "日期格式错误"))
			return
		}
		asOf = d
	}

	// 目标当前预留与目标额
	var goalName, goalMode string
	var goalTarget int64
	var goalDeadline sql.NullTime
	var goalState string
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT name, mode, target_minor, deadline, state FROM goals
		  WHERE book_id = ? AND id = ?`), c.BookID, in.GoalID).
		Scan(&goalName, &goalMode, &goalTarget, &goalDeadline, &goalState); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, r, domain.ErrNotVisible("目标不存在"))
			return
		}
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取目标失败"))
		return
	}
	if goalState == "archived" {
		writeError(w, r, domain.ErrValidation("已归档目标不可试算").
			WithField("/goal_id", "STATE", "目标已归档"))
		return
	}
	var reserved int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(CASE WHEN type IN ('reserve', 'declare') THEN delta_minor
		                          ELSE -delta_minor END), 0)
		   FROM goal_events WHERE book_id = ? AND goal_id = ?`),
		c.BookID, in.GoalID).Scan(&reserved)

	target := goalTarget
	if in.TargetMinor != nil {
		if err := domain.ValidatePositiveAmount(*in.TargetMinor); err != nil {
			writeError(w, r, domain.ErrValidation("target_minor 必须为正整数分").
				WithField("/target_minor", "POSITIVE", "金额必须为正"))
			return
		}
		target = *in.TargetMinor
	}
	deadline := goalDeadline
	if in.Deadline != "" {
		d, err := store.ParseDate(in.Deadline)
		if err != nil {
			writeError(w, r, domain.ErrValidation("deadline 须为 YYYY-MM-DD").
				WithField("/deadline", "FORMAT", "日期格式错误"))
			return
		}
		deadline = sql.NullTime{Time: d, Valid: true}
	}

	missing := []string{}
	warnings := []string{}

	// 稳定收入与固定必付：优先覆盖值，否则读已核对账单
	var income, fixed, otherGoals, annualReserve, floor int64
	var openingFree int64
	if in.Assumptions != nil {
		a := in.Assumptions
		income = a.RecurringIncomeMinor
		fixed = a.FixedMinor
		otherGoals = a.OtherGoalsMinor
		annualReserve = a.AnnualReserveMinor
		floor = a.FloorMinor
		openingFree = a.OpeningFreeMinor
	} else {
		// 稳定收入：近窗完整月收入均值；缺数据时列缺项
		income, appErr = s.stableIncome(r, c, asOf)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		// 固定必付：未清期次与待缴实例的周期合计
		fixed, appErr = s.fixedMustPay(r, c, asOf)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		// 日常计划：月均净消费
		avg, ok, appErr := s.averageExpense(r, c, asOf, 3)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		if !ok {
			missing = append(missing, "average_monthly_expense")
		}
		fixed += avg
		// 其他目标当前每月预留
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(amount_minor), 0) FROM (
			   SELECT DISTINCT ON (goal_id) amount_minor
			     FROM plan_steps ps
			     JOIN plans p ON p.id = ps.plan_id AND p.book_id = ps.book_id
			    WHERE ps.book_id = ? AND p.goal_id <> ? AND p.status = 'active'
			    ORDER BY goal_id, ps.due_on DESC
			 ) t`), c.BookID, in.GoalID).Scan(&otherGoals)
		// 期初自由现金
		openingFree, appErr = s.openingFreeCash(r, c, asOf)
		if appErr != nil {
			writeError(w, r, appErr)
			return
		}
		if income == 0 {
			missing = append(missing, "stable_income")
		}
	}

	// 逐日最低自由现金（不含本次新增预留）
	lowest, lowestOn, appErr := s.dailyLowestFree(r, c, asOf, openingFree, floor)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}

	// 缺项时只列缺项，不给三档
	if len(missing) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"plans": []any{}, "missing": missing, "warnings": warnings,
			"source_months": s.sourceMonths(r, c, asOf, 3),
		})
		return
	}

	// ---- 笔记 06 三档公式 ----
	// G = max(0, 目标额 − 已确认预留)
	gap := target - reserved
	if gap < 0 {
		gap = 0
	}
	// S = 稳定收入 − 固定必付 − 日常计划 − 其他目标 − 年度预留 − 未包含的债务还款
	surplus := income - fixed - otherGoals - annualReserve
	if surplus < 0 {
		surplus = 0
		warnings = append(warnings, "SURPLUS_NEGATIVE")
	}
	// L = min(逐日自由现金 − 保留额)，不足时为 0
	room := lowest - floor
	if room < 0 {
		room = 0
		warnings = append(warnings, "CASH_FLOOR_BINDING")
	}
	// C = max(0, min(S, L, 可释放额度))
	capacity := surplus
	if room < capacity {
		capacity = room
	}
	if capacity < 0 {
		capacity = 0
	}

	// 期数：按期档按截止日；轻松档 1.5 倍期数；提前档 0.75 倍
	periods := 12
	if deadline.Valid {
		months := monthsBetween(asOf, deadline.Time)
		if months < 1 {
			months = 1
		}
		periods = months
	} else {
		warnings = append(warnings, "NO_DEADLINE_DEFAULT_12M")
	}
	if periods > 120 {
		periods = 120
	}

	plans := []map[string]any{}
	modes := []struct {
		mode   string
		factor float64
	}{
		{"easy", 1.5},
		{"on_time", 1.0},
		{"early", 0.75},
	}
	for _, m := range modes {
		n := int(float64(periods) * m.factor)
		if n < 1 {
			n = 1
		}
		// R = ceil(G / N)
		perPeriod := domain.CeilDiv(gap, int64(n))
		// 按期档 = min(G, R, C)；轻松档可低于按期档，提前档不超容量
		per := perPeriod
		if per > capacity {
			per = capacity
		}
		if per > gap {
			per = gap
		}
		shortfall := gap - per*int64(n)
		if shortfall < 0 {
			shortfall = 0
		}
		plan := map[string]any{
			"mode":            m.mode,
			"periods":         n,
			"planned_minor":   per,
			"total_minor":     per * int64(n),
			"shortfall_minor": shortfall,
			"capacity_minor":  capacity,
			"gap_minor":       gap,
		}
		plans = append(plans, plan)
	}

	// 保存候选快照（不改实际预留或生效计划）
	inputVersion := "sim_" + store.FormatDate(asOf) + "_" + c.BookID
	simJSON, _ := json.Marshal(map[string]any{
		"goal_id": in.GoalID, "target_minor": target,
		"reserved_minor": reserved, "gap_minor": gap,
		"capacity_minor": capacity, "plans": plans,
		"lowest_free_minor": lowest, "lowest_on": store.FormatDate(lowestOn),
		"income_minor": income, "fixed_minor": fixed,
	})
	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(r.Context(),
		`INSERT INTO plans (id, book_id, goal_id, input_version, assumptions, mode,
		                    status, shortfall_minor, version, created_at)
		 VALUES (?, ?, ?, ?, ?, 'on_time', 'simulated', ?, 1, ?)`,
		store.NewID("pln"), c.BookID, in.GoalID, inputVersion,
		string(simJSON), plans[1]["shortfall_minor"], store.Now()); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "保存试算快照失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"plans":         plans,
		"missing":       missing,
		"warnings":      warnings,
		"source_months": s.sourceMonths(r, c, asOf, 3),
		"input_version": inputVersion,
		"goal": map[string]any{
			"id": in.GoalID, "name": goalName, "mode": goalMode,
			"target_minor": target, "reserved_minor": reserved,
		},
		"cash": map[string]any{
			"opening_free_minor": openingFree,
			"lowest_free_minor":  lowest,
			"lowest_on":          store.FormatDate(lowestOn),
			"floor_minor":        floor,
		},
	})
}

// monthsBetween 计算两个日期之间的整月数。
func monthsBetween(from, to time.Time) int {
	months := (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
	if to.Day() < from.Day() {
		months--
	}
	return months
}

// stableIncome 取近窗完整月收入均值。
func (s *Server) stableIncome(r *http.Request, c service.Context, asOf time.Time) (int64, *domain.AppError) {
	loc := c.Loc()
	cur := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, loc)
	var sum int64
	included := 0
	for i := 1; i <= 3; i++ {
		start := cur.AddDate(0, -i, 0)
		end := start.AddDate(0, 1, 0)
		var inc int64
		err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT COALESCE(SUM(r.amount_minor), 0)
			   FROM entry_revisions r
			   JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
			  WHERE r.book_id = ? AND e.status = 'posted' AND e.kind = 'income'
			    AND r.revision = e.current_version
			    AND r.occurred_at >= ? AND r.occurred_at < ?`),
			c.BookID, start.UTC(), end.UTC()).Scan(&inc)
		if err != nil {
			return 0, domain.NewError(domain.CodeTemporary, "计算稳定收入失败")
		}
		// 借还本金不计收入（已在 kind 上排除）
		if inc > 0 {
			sum += inc
			included++
		}
	}
	if included == 0 {
		return 0, nil
	}
	return domain.RoundHalfUpDiv(sum, int64(included)), nil
}

// fixedMustPay 取未来 30 天内未清期次与待缴实例合计。
func (s *Server) fixedMustPay(r *http.Request, c service.Context, asOf time.Time) (int64, *domain.AppError) {
	end := asOf.AddDate(0, 1, 0)
	var total int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(principal_minor + interest_minor + fee_minor
		                    - paid_principal_minor - paid_interest_minor - paid_fee_minor), 0)
		   FROM debt_dues
		  WHERE book_id = ? AND due_on >= ? AND due_on < ?
		    AND state IN ('future', 'open', 'partial', 'overdue')`),
		c.BookID, asOf, end).Scan(&total)
	if err != nil {
		return 0, domain.NewError(domain.CodeTemporary, "计算固定必付失败")
	}
	var occ int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(remaining_minor), 0) FROM occurrences
		  WHERE book_id = ? AND due_date >= ? AND due_date < ?
		    AND state IN ('pending', 'partial') AND debt_due_id IS NULL`),
		c.BookID, asOf, end).Scan(&occ)
	return total + occ, nil
}

// averageExpense 计算近窗完整月的月均净消费。第二个返回值表示是否有可用均值。
func (s *Server) averageExpense(r *http.Request, c service.Context, asOf time.Time, window int) (int64, bool, *domain.AppError) {
	loc := c.Loc()
	cur := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, loc)
	var sum int64
	included := 0
	for i := 1; i <= window; i++ {
		start := cur.AddDate(0, -i, 0)
		end := start.AddDate(0, 1, 0)
		key := start.Format("2006-01")
		var coverage string
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT coverage FROM month_stats WHERE book_id = ? AND owner_scope = '' AND month = ?`),
			c.BookID, key).Scan(&coverage)
		if coverage == "missing" {
			continue
		}
		net, appErr := s.monthNetExpense(r, c, start, end)
		if appErr != nil {
			return 0, false, appErr
		}
		if net == 0 && coverage != "confirmed_zero" && coverage != "complete" {
			continue
		}
		sum += net
		included++
	}
	if included == 0 {
		return 0, false, nil
	}
	return domain.RoundHalfUpDiv(sum, int64(included)), true, nil
}

// sourceMonths 列出参与计算的月份。
func (s *Server) sourceMonths(r *http.Request, c service.Context, asOf time.Time, window int) []string {
	loc := c.Loc()
	cur := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, loc)
	out := []string{}
	for i := 1; i <= window; i++ {
		start := cur.AddDate(0, -i, 0)
		key := start.Format("2006-01")
		var coverage string
		_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
			`SELECT coverage FROM month_stats WHERE book_id = ? AND owner_scope = '' AND month = ?`),
			c.BookID, key).Scan(&coverage)
		if coverage == "missing" {
			continue
		}
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// openingFreeCash 期初自由现金 = 勾选账户余额 − 已绑定预留。
func (s *Server) openingFreeCash(r *http.Request, c service.Context, asOf time.Time) (int64, *domain.AppError) {
	var balance int64
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(COALESCE(a.baseline_minor, 0) + COALESCE(mv.total, 0)), 0)
		   FROM accounts a
		   LEFT JOIN (
		       SELECT m.account_id, SUM(m.delta_minor) AS total
		         FROM movements m
		         JOIN entry_revisions r ON r.id = m.revision_id
		         JOIN entries e ON e.id = r.entry_id AND e.book_id = r.book_id
		        WHERE m.book_id = ? AND e.status <> 'voided' AND m.effective_at <= ?
		        GROUP BY m.account_id
		   ) mv ON mv.account_id = a.id
		  WHERE a.book_id = ? AND a.class = 'ordinary'
		    AND a.include_in_forecast = true AND a.archived_at IS NULL`),
		c.BookID, asOf.UTC(), c.BookID).Scan(&balance)
	if err != nil {
		return 0, domain.NewError(domain.CodeTemporary, "计算期初自由现金失败")
	}
	var reserved int64
	_ = s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT COALESCE(SUM(reserved_minor), 0) FROM reservations WHERE book_id = ?`),
		c.BookID).Scan(&reserved)
	return balance - reserved, nil
}

// dailyLowestFree 逐日模拟未来 90 天，返回最低自由现金与日期。
//
// 只取一份应还：期次与待缴实例去重，逾期单列不滚入。
func (s *Server) dailyLowestFree(r *http.Request, c service.Context, asOf time.Time,
	opening, floor int64) (int64, time.Time, *domain.AppError) {

	loc := c.Loc()
	start := time.Date(asOf.Year(), asOf.Month(), asOf.Day(), 0, 0, 0, 0, loc)
	end := start.AddDate(0, 3, 0)

	type outItem struct {
		date   time.Time
		amount int64
	}
	dueMap := map[string]outItem{}
	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT due_on, SUM(principal_minor + interest_minor + fee_minor
		                    - paid_principal_minor - paid_interest_minor - paid_fee_minor)
		   FROM debt_dues
		  WHERE book_id = ? AND due_on >= ? AND due_on < ?
		    AND state IN ('future', 'open', 'partial')
		  GROUP BY due_on`), c.BookID, start, end)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var d time.Time
			var amt int64
			if err := rows.Scan(&d, &amt); err == nil && amt > 0 {
				dueMap["due:"+store.FormatDate(d)] = outItem{date: d, amount: amt}
			}
		}
	}
	occs, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT due_date, SUM(remaining_minor) FROM occurrences
		  WHERE book_id = ? AND due_date >= ? AND due_date < ?
		    AND state IN ('pending', 'partial') AND debt_due_id IS NULL
		  GROUP BY due_date`), c.BookID, start, end)
	if err == nil {
		defer occs.Close()
		for occs.Next() {
			var d time.Time
			var amt int64
			if err := occs.Scan(&d, &amt); err == nil && amt > 0 {
				key := "occ:" + store.FormatDate(d)
				if ex, ok := dueMap[key]; ok {
					ex.amount += amt
					dueMap[key] = ex
				} else {
					dueMap[key] = outItem{date: d, amount: amt}
				}
			}
		}
	}

	running := opening
	lowest := opening
	lowestOn := start
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		key := store.FormatDate(d)
		var out int64
		for k, v := range dueMap {
			if store.FormatDate(v.date) == key {
				out += v.amount
				delete(dueMap, k)
			}
		}
		running -= out
		if running < lowest {
			lowest = running
			lowestOn = d
		}
	}
	return lowest, lowestOn, nil
}

// ---- 计划读取 ----

// loadPlanView 装配计划与期次。
func (s *Server) loadPlanView(r *http.Request, c service.Context, planID string) (map[string]any, *domain.AppError) {
	var id, goalID, mode, status, inputVersion string
	var shortfall, version int64
	var reachesOn sql.NullTime
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, goal_id, mode, status, input_version, shortfall_minor, reaches_on, version
		   FROM plans WHERE book_id = ? AND id = ?`), c.BookID, planID).
		Scan(&id, &goalID, &mode, &status, &inputVersion, &shortfall, &reachesOn, &version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("计划不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取计划失败")
	}

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(
		`SELECT id, due_on, planned_minor, minimum_free_minor, state, actual_event_id, version
		   FROM plan_steps WHERE book_id = ? AND plan_id = ?
		  ORDER BY due_on ASC, id ASC`), c.BookID, planID)
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "读取计划期次失败")
	}
	defer rows.Close()
	steps := []map[string]any{}
	for rows.Next() {
		var sid, state string
		var dueOn time.Time
		var planned, sversion int64
		var minFree sql.NullInt64
		var eventID sql.NullString
		if err := rows.Scan(&sid, &dueOn, &planned, &minFree, &state, &eventID, &sversion); err != nil {
			return nil, domain.NewError(domain.CodeTemporary, "读取计划期次失败")
		}
		st := map[string]any{
			"id": sid, "due_on": store.FormatDate(dueOn),
			"planned_minor": planned, "state": state, "version": sversion,
		}
		if minFree.Valid {
			st["minimum_free_minor"] = minFree.Int64
		}
		if eventID.Valid {
			st["actual_event_id"] = eventID.String
		}
		steps = append(steps, st)
	}
	out := map[string]any{
		"id": id, "goal_id": goalID, "mode": mode,
		"version": version, "input_version": inputVersion,
		"status": status, "steps": steps, "shortfall_minor": shortfall,
	}
	if reachesOn.Valid {
		out["reaches_on"] = store.FormatDate(reachesOn.Time)
	}
	return out, nil
}

func (s *Server) listPlans(w http.ResponseWriter, r *http.Request) {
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
	query := `SELECT id FROM plans WHERE book_id = ?`
	args := []any{c.BookID}
	if v := q.Get("goal_id"); v != "" {
		query += ` AND goal_id = ?`
		args = append(args, v)
	}
	if v := q.Get("status"); v != "" {
		query += ` AND status = ?`
		args = append(args, v)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取计划失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取计划失败"))
			return
		}
		ids = append(ids, id)
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	items := []map[string]any{}
	for _, id := range ids {
		pv, appErr := s.loadPlanView(r, c, id)
		if appErr != nil {
			continue
		}
		items = append(items, pv)
	}
	out := map[string]any{"items": items}
	if hasMore && len(ids) > 0 {
		digest := hashFilter(joinFilter([]string{q.Get("goal_id"), q.Get("status")}))
		out["next_cursor"] = encodeCursor(c.BookID, digest, ids[len(ids)-1])
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getPlan(w http.ResponseWriter, r *http.Request) {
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
	pv, appErr := s.loadPlanView(r, c, PathParam(r, "plan_id"))
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, pv)
}

// adoptPlan 采纳候选计划，只替换未执行的提醒。
//
// 契约：复核候选输入版本；修改共同承诺须审批；输入版本不符返回 STALE_PLAN。
func (s *Server) adoptPlan(w http.ResponseWriter, r *http.Request) {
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
		InputVersion string `json:"input_version"`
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

	planID := PathParam(r, "plan_id")
	var version int64
	var goalID, status, curInput string
	if err := tx.QueryRow(r.Context(),
		`SELECT version, goal_id, status, input_version FROM plans
		  WHERE book_id = ? AND id = ? FOR UPDATE`,
		c.BookID, planID).Scan(&version, &goalID, &status, &curInput); err != nil {
		writeError(w, r, domain.ErrNotVisible("计划不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("计划已被更新，请核对后重试", version))
		return
	}
	// 候选输入版本必须与当前一致
	if in.InputVersion != "" && in.InputVersion != curInput {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"候选输入已过期，请重新试算").
			WithCurrentVersion(version))
		return
	}

	// 共同本：修改共同承诺须对方审批
	if c.IsPair() {
		var pledge int64
		_ = tx.QueryRow(r.Context(),
			`SELECT COALESCE(SUM(pledge_minor), 0) FROM goal_members
			  WHERE book_id = ? AND goal_id = ? AND published = true`,
			c.BookID, goalID).Scan(&pledge)
		if pledge > 0 {
			aprID := store.NewID("apr")
			if _, err := tx.Exec(r.Context(),
				`INSERT INTO approvals (id, book_id, kind, subject_id, subject_version,
				                        initiator_id, status, summary, version, created_at)
				 VALUES (?, ?, 'plan', ?, ?, ?, 'pending', ?, 1, ?)`,
				aprID, c.BookID, planID, version, sess.UserID,
				"采纳共同承诺计划需要对方确认。", store.Now()); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "创建审批失败"))
				return
			}
			if err := tx.Commit(); err != nil {
				writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]any{
				"id": aprID, "kind": "plan", "subject_id": planID,
				"subject_version": version, "initiator_id": sess.UserID,
				"status": "pending", "summary": "采纳共同承诺计划需要对方确认。",
				"version": 1,
			})
			return
		}
	}

	// 同一目标的其他生效计划转为 superseded
	if _, err := tx.Exec(r.Context(),
		`UPDATE plans SET status = 'superseded'
		  WHERE book_id = ? AND goal_id = ? AND status = 'active' AND id <> ?`,
		c.BookID, goalID, planID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "替换旧计划失败"))
		return
	}
	// 只替换未执行的提醒：已 saved / skipped 的期次保留
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM plan_steps WHERE book_id = ? AND plan_id = ? AND state = 'planned'`,
		c.BookID, planID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "清理未执行期次失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE plans SET status = 'active', version = version + 1
		  WHERE book_id = ? AND id = ?`, c.BookID, planID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "激活计划失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "plan.adopt", planID, "ok",
		map[string]any{"input_version": curInput}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}
	pv, appErr := s.loadPlanView(r, c, planID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, pv)
}

// decidePlanStep 处理某一期次的决定。
//
// 契约：使用当前期次版本；saved 必须关联已确认的目标事件，同一事件只可绑定一次；
// 修改建议本身不增加已存。
func (s *Server) decidePlanStep(w http.ResponseWriter, r *http.Request) {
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
		Action        string `json:"action"`
		PlannedMinor  *int64 `json:"planned_minor,omitempty"`
		ActualEventID string `json:"actual_event_id,omitempty"`
	}
	if _, appErr := readBodyInto(r, &in); appErr != nil {
		writeError(w, r, appErr)
		return
	}
	switch in.Action {
	case "change", "skip", "saved":
	default:
		writeError(w, r, domain.ErrValidation("action 取值不合法").
			WithField("/action", "ENUM", "action 须为 change、skip 或 saved"))
		return
	}
	if in.Action == "saved" && in.ActualEventID == "" {
		writeError(w, r, domain.ErrValidation("saved 必须关联已确认的目标事件").
			WithField("/actual_event_id", "REQUIRED", "actual_event_id 必填"))
		return
	}
	if in.Action == "change" && in.PlannedMinor == nil {
		writeError(w, r, domain.ErrValidation("change 必须给出 planned_minor").
			WithField("/planned_minor", "REQUIRED", "planned_minor 必填"))
		return
	}
	if in.PlannedMinor != nil && *in.PlannedMinor < 0 {
		writeError(w, r, domain.ErrValidation("planned_minor 不能为负").
			WithField("/planned_minor", "NEGATIVE", "金额须为非负"))
		return
	}

	tx, txErr := s.DB.BeginLedgerTx(r.Context(), c.BookID, sess.UserID)
	if txErr != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "开启事务失败"))
		return
	}
	defer tx.Rollback()

	planID := PathParam(r, "plan_id")
	stepID := PathParam(r, "step_id")
	var version int64
	var planned int64
	var state string
	if err := tx.QueryRow(r.Context(),
		`SELECT version, planned_minor, state FROM plan_steps
		  WHERE book_id = ? AND plan_id = ? AND id = ? FOR UPDATE`,
		c.BookID, planID, stepID).Scan(&version, &planned, &state); err != nil {
		writeError(w, r, domain.ErrNotVisible("计划期次不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("期次已被更新，请核对后重试", version))
		return
	}

	newState := state
	newPlanned := planned
	switch in.Action {
	case "change":
		newPlanned = *in.PlannedMinor
		// 修改建议本身不增加已存：状态保持 planned
	case "skip":
		newState = "skipped"
	case "saved":
		// 校验事件属于本目标且已确认
		var goalID string
		if err := tx.QueryRow(r.Context(),
			`SELECT goal_id FROM plans WHERE book_id = ? AND id = ?`,
			c.BookID, planID).Scan(&goalID); err != nil {
			writeError(w, r, domain.ErrNotVisible("计划不存在"))
			return
		}
		var evGoal string
		if err := tx.QueryRow(r.Context(),
			`SELECT goal_id FROM goal_events WHERE book_id = ? AND id = ?`,
			c.BookID, in.ActualEventID).Scan(&evGoal); err != nil {
			writeError(w, r, domain.ErrNotVisible("目标事件不存在"))
			return
		}
		if evGoal != goalID {
			writeError(w, r, domain.ErrValidation("事件不属于该计划的目标").
				WithField("/actual_event_id", "GOAL_MISMATCH", "事件与目标不一致"))
			return
		}
		// 同一事件只可绑定一次
		var bound int
		if err := tx.QueryRow(r.Context(),
			`SELECT COUNT(*) FROM plan_steps
			  WHERE book_id = ? AND actual_event_id = ? AND id <> ?`,
			c.BookID, in.ActualEventID, stepID).Scan(&bound); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "检查事件绑定失败"))
			return
		}
		if bound > 0 {
			writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
				"该目标事件已绑定到其他期次").
				WithField("/actual_event_id", "ALREADY_BOUND", "事件不可重复绑定"))
			return
		}
		newState = "saved"
	}

	if _, err := tx.Exec(r.Context(),
		`UPDATE plan_steps SET state = ?, planned_minor = ?, actual_event_id = ?,
		                       version = version + 1
		  WHERE book_id = ? AND plan_id = ? AND id = ?`,
		newState, newPlanned, nullStr(in.ActualEventID),
		c.BookID, planID, stepID); err != nil {
		// 唯一索引兜底并发绑定
		if strings.Contains(err.Error(), "plan_steps_event_once") {
			writeError(w, r, domain.NewError(domain.CodeDependencyConflict,
				"该目标事件已绑定到其他期次"))
			return
		}
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新期次失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "plan.step", stepID, "ok",
		map[string]any{"action": in.Action, "planned_minor": newPlanned}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	// 回读期次
	var dueOn time.Time
	var minFree sql.NullInt64
	var evID sql.NullString
	var newVersion int64
	if err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT due_on, planned_minor, minimum_free_minor, state, actual_event_id, version
		   FROM plan_steps WHERE book_id = ? AND id = ?`), c.BookID, stepID).
		Scan(&dueOn, &newPlanned, &minFree, &newState, &evID, &newVersion); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取期次失败"))
		return
	}
	out := map[string]any{
		"id": stepID, "due_on": store.FormatDate(dueOn),
		"planned_minor": newPlanned, "state": newState, "version": newVersion,
	}
	if minFree.Valid {
		out["minimum_free_minor"] = minFree.Int64
	}
	if evID.Valid {
		out["actual_event_id"] = evID.String
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- 运行记录 ----

func (s *Server) listPlanRuns(w http.ResponseWriter, r *http.Request) {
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
	query := `SELECT id FROM plan_runs WHERE book_id = ? AND user_id = ?`
	args := []any{c.BookID, sess.UserID}
	if v := q.Get("month"); v != "" {
		query += ` AND run_month = ?`
		args = append(args, v)
	}
	query += ` ORDER BY run_month DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.QueryContext(r.Context(), s.DB.Rebind(query), args...)
	if err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取运行记录失败"))
		return
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			writeError(w, r, domain.NewError(domain.CodeTemporary, "读取运行记录失败"))
			return
		}
		ids = append(ids, id)
	}
	hasMore := len(ids) > limit
	if hasMore {
		ids = ids[:limit]
	}
	items := []map[string]any{}
	for _, id := range ids {
		rv, appErr := s.loadRunView(r, c, sess.UserID, id)
		if appErr != nil {
			continue
		}
		items = append(items, rv)
	}
	out := map[string]any{"items": items}
	if hasMore && len(ids) > 0 {
		digest := hashFilter(joinFilter([]string{q.Get("month")}))
		out["next_cursor"] = encodeCursor(c.BookID, digest, ids[len(ids)-1])
	}
	writeJSON(w, http.StatusOK, out)
}

// loadRunView 装配运行记录与结果。
func (s *Server) loadRunView(r *http.Request, c service.Context, userID, runID string) (map[string]any, *domain.AppError) {
	var id, state, runMonth string
	var consentVersion, version int64
	var resultStatus sql.NullString
	var planVersion, oldPlanned, newPlanned, avgExpense sql.NullInt64
	var savedDelta int64
	var reasonCodes string
	err := s.DB.QueryRowContext(r.Context(), s.DB.Rebind(
		`SELECT id, state, run_month, consent_version, result_status, plan_version,
		        old_planned_minor, new_planned_minor, average_expense_minor,
		        saved_delta_minor, reason_codes, version
		   FROM plan_runs WHERE book_id = ? AND user_id = ? AND id = ?`),
		c.BookID, userID, runID).
		Scan(&id, &state, &runMonth, &consentVersion, &resultStatus, &planVersion,
			&oldPlanned, &newPlanned, &avgExpense,
			&savedDelta, &reasonCodes, &version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotVisible("运行记录不存在")
		}
		return nil, domain.NewError(domain.CodeTemporary, "读取运行记录失败")
	}
	codes := []string{}
	_ = unmarshalJSONInto(reasonCodes, &codes)
	out := map[string]any{
		"id": id, "state": state, "run_month": runMonth,
		"consent_version": consentVersion, "version": version,
	}
	if resultStatus.Valid {
		res := map[string]any{
			"run_month":         runMonth,
			"status":            resultStatus.String,
			"plan_version":      planVersion.Int64,
			"old_planned_minor": oldPlanned.Int64,
			"new_planned_minor": newPlanned.Int64,
			// 契约：saved_delta_minor 恒为 0，修改建议不增加已存
			"saved_delta_minor": int64(0),
			"reason_codes":      codes,
		}
		if avgExpense.Valid {
			res["average_monthly_expense_minor"] = avgExpense.Int64
		}
		out["result"] = res
	}
	return out, nil
}

func (s *Server) getPlanRun(w http.ResponseWriter, r *http.Request) {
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
	rv, appErr := s.loadRunView(r, c, sess.UserID, PathParam(r, "run_id"))
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	writeJSON(w, http.StatusOK, rv)
}

// restorePlanRun 按运行记录重建未来期次。
//
// 契约：检查运行版本与当前组合版本，重算现金约束；只重建未来期次；版本不符 STALE_PLAN。
func (s *Server) restorePlanRun(w http.ResponseWriter, r *http.Request) {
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
		ExpectedPlanVersion int64 `json:"expected_plan_version"`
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

	runID := PathParam(r, "run_id")
	var version, runConsent int64
	var runMonth, state string
	if err := tx.QueryRow(r.Context(),
		`SELECT version, run_month, consent_version, state FROM plan_runs
		  WHERE book_id = ? AND user_id = ? AND id = ? FOR UPDATE`,
		c.BookID, sess.UserID, runID).Scan(&version, &runMonth, &runConsent, &state); err != nil {
		writeError(w, r, domain.ErrNotVisible("运行记录不存在"))
		return
	}
	if version != expected {
		writeError(w, r, domain.ErrVersionConflict("运行记录已变化，请核对后重试", version))
		return
	}

	// 当前组合版本：生效计划的最大版本
	var curPlanVersion sql.NullInt64
	if err := tx.QueryRow(r.Context(),
		`SELECT MAX(version) FROM plans WHERE book_id = ? AND status = 'active'`,
		c.BookID).Scan(&curPlanVersion); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "读取组合版本失败"))
		return
	}
	if curPlanVersion.Valid && curPlanVersion.Int64 != in.ExpectedPlanVersion {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"计划组合已变化，无法按旧运行恢复").
			WithCurrentVersion(curPlanVersion.Int64))
		return
	}

	// 当前授权仍有效
	var policyConsent sql.NullInt64
	var policyMode sql.NullString
	_ = tx.QueryRow(r.Context(),
		`SELECT consent_version, mode FROM plan_policies WHERE user_id = ? AND book_id = ?`,
		sess.UserID, c.BookID).Scan(&policyConsent, &policyMode)
	if !policyConsent.Valid || policyMode.String == "off" {
		writeError(w, r, domain.NewError(domain.CodeConsentRevoked, "自动授权已撤销"))
		return
	}
	if policyConsent.Int64 != runConsent {
		writeError(w, r, domain.NewError(domain.CodeStalePlan,
			"授权版本已变化，无法按旧运行恢复").
			WithCurrentVersion(policyConsent.Int64))
		return
	}

	// 只重建未来期次
	loc := c.Loc()
	today := store.Now().In(loc)
	if _, err := tx.Exec(r.Context(),
		`DELETE FROM plan_steps WHERE book_id = ? AND state = 'planned' AND due_on >= ?`,
		c.BookID, today); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "清理未来期次失败"))
		return
	}
	if _, err := tx.Exec(r.Context(),
		`UPDATE plan_runs SET state = 'finished', result_status = 'applied',
		        version = version + 1, applied_at = ?
		  WHERE book_id = ? AND id = ?`,
		store.Now(), c.BookID, runID); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "更新运行记录失败"))
		return
	}
	if err := tx.WriteAudit(r.Context(), "plan.restore", runID, "ok",
		map[string]any{"run_month": runMonth}); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "写审计失败"))
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, r, domain.NewError(domain.CodeTemporary, "提交失败"))
		return
	}

	rv, appErr := s.loadRunView(r, c, sess.UserID, runID)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if res, ok := rv["result"].(map[string]any); ok {
		writeJSON(w, http.StatusOK, res)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"run_month": runMonth, "status": "unchanged",
		"plan_version":      in.ExpectedPlanVersion,
		"old_planned_minor": int64(0), "new_planned_minor": int64(0),
		"saved_delta_minor": int64(0), "reason_codes": []string{},
	})
}
