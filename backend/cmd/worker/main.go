// Command worker 执行后台任务：月度存钱计划、导出生成与出站事件投递。
//
// 月度任务按笔记 15 的顺序调用内网接口：
// getRunContext → simulateRun → applyRun，候选由 Go 侧统一分配，
// 提示词与模型不参与金额决定。
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"

	"github.com/2892862085/SwiftTally-app/backend/internal/storage"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// worker 是后台任务执行器。
type worker struct {
	db      *store.DB
	storage *storage.Store
	// internalBase 是内网监听器地址，用于调用月度任务接口。
	internalBase string
	client       *http.Client
}

// defaultTick 是两次轮询之间的默认间隔。
// 本地联调与自动测试用 ST_WORKER_TICK 缩短间隔（例如 2s），生产保持 1 分钟。
const defaultTick = time.Minute

// resolveTick 读取 ST_WORKER_TICK，非法值回落到默认间隔。
func resolveTick() time.Duration {
	raw := strings.TrimSpace(os.Getenv("ST_WORKER_TICK"))
	if raw == "" {
		return defaultTick
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 200*time.Millisecond {
		log.Printf("ST_WORKER_TICK=%q 非法，使用默认 %s", raw, defaultTick)
		return defaultTick
	}
	return d
}

func main() {
	driver := envOr("ST_DB_DRIVER", "postgres")
	dsn := os.Getenv("ST_DB_DSN")
	if dsn == "" {
		log.Fatal("缺少 ST_DB_DSN")
	}
	db, err := store.NewDB(driver, dsn)
	if err != nil {
		log.Fatalf("连接数据库失败：%v", err)
	}
	defer db.Close()

	w := &worker{
		db:           db,
		internalBase: strings.TrimRight(envOr("ST_INTERNAL_BASE", "http://127.0.0.1:8081"), "/"),
		client:       &http.Client{Timeout: 60 * time.Second},
	}
	if root := os.Getenv("ST_STORAGE_ROOT"); root != "" {
		secret := []byte(os.Getenv("ST_STORAGE_SECRET"))
		if len(secret) == 0 {
			log.Fatal("导出功能需要 ST_STORAGE_SECRET")
		}
		st, err := storage.New(root, envOr("ST_STORAGE_BASE_URL", "http://127.0.0.1:8080/storage"), secret)
		if err != nil {
			log.Fatalf("初始化对象存储失败：%v", err)
		}
		w.storage = st
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		log.Printf("收到退出信号，停止轮询")
		cancel()
	}()

	tick := resolveTick()
	log.Printf("worker 启动，轮询间隔 %s", tick)
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		w.runOnce(ctx)
		select {
		case <-ctx.Done():
			log.Printf("worker 已停止")
			return
		case <-ticker.C:
		}
	}
}

// runOnce 执行一轮任务。
func (w *worker) runOnce(ctx context.Context) {
	if err := w.schedulePlanRuns(ctx); err != nil {
		log.Printf("[plan] 调度失败：%v", err)
	}
	if err := w.processExports(ctx); err != nil {
		log.Printf("[export] 处理失败：%v", err)
	}
	if err := w.deliverOutbox(ctx); err != nil {
		log.Printf("[outbox] 投递失败：%v", err)
	}
}

// ---- 月度任务 ----

// schedulePlanRuns 为到期的策略创建月度任务并驱动执行。
func (w *worker) schedulePlanRuns(ctx context.Context) error {
	now := store.Now()
	rows, err := w.db.QueryContext(ctx, w.db.Rebind(
		`SELECT id, user_id, book_id, consent_version FROM plan_policies
		  WHERE mode <> 'off' AND revoked_at IS NULL
		    AND next_run_at IS NOT NULL AND next_run_at <= ?`), now)
	if err != nil {
		return err
	}
	type policy struct {
		id, userID, bookID string
		consentVersion     int64
	}
	policies := []policy{}
	for rows.Next() {
		var p policy
		if err := rows.Scan(&p.id, &p.userID, &p.bookID, &p.consentVersion); err == nil {
			policies = append(policies, p)
		}
	}
	rows.Close()

	for _, p := range policies {
		runMonth := now.Format("2006-01")
		runID := store.NewID("run")
		runKey := p.userID + ":" + p.bookID + ":" + runMonth
		// 同一授权人、账本、月份只创建一个任务
		_, err := w.db.ExecContext(ctx, w.db.Rebind(
			`INSERT INTO plan_runs (id, book_id, user_id, run_month, run_key, state,
			                        consent_version, version, created_at)
			 VALUES (?, ?, ?, ?, ?, 'pending', ?, 1, ?)
			 ON CONFLICT (user_id, book_id, run_month) DO NOTHING`),
			runID, p.bookID, p.userID, runMonth, runKey, p.consentVersion, now)
		if err != nil {
			log.Printf("[plan] 创建任务失败 %s：%v", runKey, err)
			continue
		}
		// 推进下一次运行时间
		if err := w.advanceNextRun(ctx, p.id); err != nil {
			log.Printf("[plan] 推进下次运行失败：%v", err)
		}
	}

	// 驱动待执行任务
	return w.drivePendingRuns(ctx)
}

// advanceNextRun 把策略的下一次运行时间推到下个月。
func (w *worker) advanceNextRun(ctx context.Context, policyID string) error {
	var day int
	var localTime, tz string
	if err := w.db.QueryRowContext(ctx, w.db.Rebind(
		`SELECT run_day, local_time, tz FROM plan_policies WHERE id = ?`), policyID).
		Scan(&day, &localTime, &tz); err != nil {
		return err
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	hh, mm := 9, 0
	if len(localTime) == 5 {
		hh, _ = strconv.Atoi(localTime[:2])
		mm, _ = strconv.Atoi(localTime[3:])
	}
	now := store.Now().In(loc)
	next := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, 1, 0)
	last := time.Date(next.Year(), next.Month()+1, 0, 0, 0, 0, 0, loc).Day()
	if day > last {
		day = last
	}
	next = time.Date(next.Year(), next.Month(), day, hh, mm, 0, 0, loc)
	_, err = w.db.ExecContext(ctx, w.db.Rebind(
		`UPDATE plan_policies SET next_run_at = ? WHERE id = ?`), next.UTC(), policyID)
	return err
}

// drivePendingRuns 按 getRunContext → simulateRun → applyRun 驱动任务。
func (w *worker) drivePendingRuns(ctx context.Context) error {
	rows, err := w.db.QueryContext(ctx, w.db.Rebind(
		`SELECT id FROM plan_runs WHERE state = 'pending' ORDER BY created_at ASC LIMIT 20`))
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	for _, runID := range ids {
		if err := w.driveOneRun(ctx, runID); err != nil {
			log.Printf("[plan] 任务 %s 失败：%v", runID, err)
			// 失败落库，不无限重试
			_, _ = w.db.ExecContext(ctx, w.db.Rebind(
				`UPDATE plan_runs SET state = 'failed', result_status = 'failed',
				        reason_codes = ?, version = version + 1
				  WHERE id = ? AND state IN ('pending', 'running')`),
				mustJSON([]string{"WORKER_ERROR"}), runID)
		}
	}
	return nil
}

// driveOneRun 执行单个任务的完整链路。
func (w *worker) driveOneRun(ctx context.Context, runID string) error {
	// 1. 取上下文（同时领取租约）
	var runCtx struct {
		InputVersion        string   `json:"input_version"`
		ConsentVersion      int64    `json:"consent_version"`
		ExpectedPlanVersion int64    `json:"expected_plan_version"`
		Missing             []string `json:"missing"`
	}
	if err := w.callInternal(ctx, http.MethodGet,
		"/internal/v1/plan-runs/"+runID+"/context", nil, &runCtx); err != nil {
		return err
	}
	// 缺项时只记录，不硬算
	if len(runCtx.Missing) > 0 {
		_, err := w.db.ExecContext(ctx, w.db.Rebind(
			`UPDATE plan_runs SET state = 'finished', result_status = 'blocked',
			        reason_codes = ?, version = version + 1
			  WHERE id = ?`), mustJSON(runCtx.Missing), runID)
		return err
	}

	// 2. 试算候选
	var cand struct {
		CandidateID     string   `json:"candidate_id"`
		OldPlannedMinor int64    `json:"old_planned_minor"`
		NewPlannedMinor int64    `json:"new_planned_minor"`
		ReasonCodes     []string `json:"reason_codes"`
	}
	simBody := map[string]any{
		"input_version":         runCtx.InputVersion,
		"consent_version":       runCtx.ConsentVersion,
		"expected_plan_version": runCtx.ExpectedPlanVersion,
	}
	if err := w.callInternal(ctx, http.MethodPost,
		"/internal/v1/plan-runs/"+runID+"/simulate", simBody, &cand); err != nil {
		return err
	}

	// 3. 生效：按策略模式决定建议还是自动更新
	var mode string
	if err := w.db.QueryRowContext(ctx, w.db.Rebind(
		`SELECT p.mode FROM plan_policies p
		   JOIN plan_runs r ON r.user_id = p.user_id AND r.book_id = p.book_id
		  WHERE r.id = ?`), runID).Scan(&mode); err != nil {
		return err
	}
	applyBody := map[string]any{
		"candidate_id":          cand.CandidateID,
		"input_version":         runCtx.InputVersion,
		"expected_plan_version": runCtx.ExpectedPlanVersion,
		"consent_version":       runCtx.ConsentVersion,
		"mode":                  mode,
	}
	var result map[string]any
	if err := w.callInternal(ctx, http.MethodPost,
		"/internal/v1/plan-runs/"+runID+"/apply", applyBody, &result); err != nil {
		return err
	}
	log.Printf("[plan] 任务 %s 完成：%v", runID, result["status"])
	return nil
}

// callInternal 调用内网接口。
func (w *worker) callInternal(ctx context.Context, method, path string,
	body any, out any) error {

	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, w.internalBase+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if method != http.MethodGet {
		// 内部操作同样要求幂等键
		req.Header.Set("Idempotency-Key", store.NewID("wrk")+"-"+store.Now().Format("20060102150405"))
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%s %s 返回 %d：%s", method, path, resp.StatusCode, string(raw))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析 %s 响应失败：%w", path, err)
		}
	}
	return nil
}

// ---- 导出 ----

// processExports 生成排队的导出文件。
func (w *worker) processExports(ctx context.Context) error {
	if w.storage == nil {
		return nil
	}
	rows, err := w.db.QueryContext(ctx, w.db.Rebind(
		`SELECT id, book_id, requester_id, format, scope, filename FROM export_jobs
		  WHERE state = 'queued' ORDER BY created_at ASC LIMIT 5`))
	if err != nil {
		return err
	}
	type job struct {
		id, bookID, requesterID, format, scope, filename string
	}
	jobs := []job{}
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.id, &j.bookID, &j.requesterID, &j.format, &j.scope, &j.filename); err == nil {
			jobs = append(jobs, j)
		}
	}
	rows.Close()

	for _, j := range jobs {
		// 抢占
		res, err := w.db.ExecContext(ctx, w.db.Rebind(
			`UPDATE export_jobs SET state = 'running' WHERE id = ? AND state = 'queued'`), j.id)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		if err := w.buildExport(ctx, j.id, j.bookID, j.format, j.scope, j.filename); err != nil {
			log.Printf("[export] %s 失败：%v", j.id, err)
			_, _ = w.db.ExecContext(ctx, w.db.Rebind(
				`UPDATE export_jobs SET state = 'failed', error_message = ?, finished_at = ?
				  WHERE id = ?`), err.Error(), store.Now(), j.id)
		}
	}
	return nil
}

// buildExport 生成导出内容并写入对象存储。
func (w *worker) buildExport(ctx context.Context, exportID, bookID, format, scopeJSON, filename string) error {
	var scope struct {
		From       string `json:"from"`
		To         string `json:"to"`
		CategoryID string `json:"category_id"`
		AccountID  string `json:"account_id"`
		SharedOnly bool   `json:"shared_only"`
	}
	_ = json.Unmarshal([]byte(scopeJSON), &scope)

	query := `SELECT e.id, e.kind, rv.occurred_at, rv.amount_minor, rv.currency,
	                 rv.category_id, rv.account_id, rv.merchant
	            FROM entries e
	            JOIN entry_revisions rv ON rv.entry_id = e.id AND rv.book_id = e.book_id
	                               AND rv.revision = e.current_version
	           WHERE e.book_id = ? AND e.status = 'posted'`
	args := []any{bookID}
	if scope.From != "" {
		if t, err := store.ParseDate(scope.From); err == nil {
			query += ` AND rv.occurred_at >= ?`
			args = append(args, t.UTC())
		}
	}
	if scope.To != "" {
		if t, err := store.ParseDate(scope.To); err == nil {
			query += ` AND rv.occurred_at < ?`
			args = append(args, t.UTC().AddDate(0, 0, 1))
		}
	}
	if scope.CategoryID != "" {
		query += ` AND rv.category_id = ?`
		args = append(args, scope.CategoryID)
	}
	if scope.AccountID != "" {
		query += ` AND rv.account_id = ?`
		args = append(args, scope.AccountID)
	}
	query += ` ORDER BY rv.occurred_at ASC`

	rows, err := w.db.QueryContext(ctx, w.db.Rebind(query), args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	var buf bytes.Buffer
	var csvWriter *csv.Writer
	if format == "csv" {
		csvWriter = csv.NewWriter(&buf)
		// 共同本只导出共同字段：不含私人账户与商户
		if scope.SharedOnly {
			_ = csvWriter.Write([]string{"id", "kind", "occurred_at", "amount_minor", "currency", "category_id"})
		} else {
			_ = csvWriter.Write([]string{"id", "kind", "occurred_at", "amount_minor", "currency", "category_id", "account_id", "merchant"})
		}
	}
	jsonItems := []map[string]any{}

	for rows.Next() {
		var id, kind, currency string
		var at time.Time
		var amount int64
		var catID, accID, merchant *string
		if err := rows.Scan(&id, &kind, &at, &amount, &currency, &catID, &accID, &merchant); err != nil {
			return err
		}
		cat := ""
		if catID != nil {
			cat = *catID
		}
		acc := ""
		if accID != nil {
			acc = *accID
		}
		mer := ""
		if merchant != nil {
			mer = *merchant
		}
		if format == "csv" {
			if scope.SharedOnly {
				_ = csvWriter.Write([]string{id, kind, store.FormatTime(at),
					strconv.FormatInt(amount, 10), currency, cat})
			} else {
				_ = csvWriter.Write([]string{id, kind, store.FormatTime(at),
					strconv.FormatInt(amount, 10), currency, cat, acc, mer})
			}
		} else {
			item := map[string]any{
				"id": id, "kind": kind, "occurred_at": store.FormatTime(at),
				"amount_minor": amount, "currency": currency, "category_id": cat,
			}
			if !scope.SharedOnly {
				item["account_id"] = acc
				item["merchant"] = mer
			}
			jsonItems = append(jsonItems, item)
		}
	}
	if format == "csv" {
		csvWriter.Flush()
		if err := csvWriter.Error(); err != nil {
			return err
		}
	} else {
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(map[string]any{
			"book_id": bookID, "exported_at": store.FormatTime(store.Now()),
			"items": jsonItems,
		}); err != nil {
			return err
		}
	}

	objectKey := "export/" + bookID + "/" + exportID
	if _, err := w.storage.Put(objectKey, bytes.NewReader(buf.Bytes())); err != nil {
		return err
	}
	expires := store.Now().Add(7 * 24 * time.Hour)
	_, err = w.db.ExecContext(ctx, w.db.Rebind(
		`UPDATE export_jobs SET state = 'ready', object_key = ?, filename = ?,
		        expires_at = ?, finished_at = ?
		  WHERE id = ?`), objectKey, filename, expires, store.Now(), exportID)
	return err
}

// ---- 出站事件 ----

// deliverOutbox 投递出站事件。
func (w *worker) deliverOutbox(ctx context.Context) error {
	rows, err := w.db.QueryContext(ctx, w.db.Rebind(
		`SELECT id, topic, payload FROM outbox
		  WHERE delivered_at IS NULL ORDER BY created_at ASC LIMIT 50`))
	if err != nil {
		return err
	}
	type event struct {
		id, topic, payload string
	}
	events := []event{}
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.id, &e.topic, &e.payload); err == nil {
			events = append(events, e)
		}
	}
	rows.Close()

	endpoint := os.Getenv("ST_OUTBOX_ENDPOINT")
	for _, e := range events {
		// 没有配置投递端点时只标记已处理，避免无限堆积
		if endpoint == "" {
			_, _ = w.db.ExecContext(ctx, w.db.Rebind(
				`UPDATE outbox SET delivered_at = ? WHERE id = ?`), store.Now(), e.id)
			continue
		}
		body, _ := json.Marshal(map[string]any{
			"id": e.id, "topic": e.topic, "payload": json.RawMessage(e.payload),
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := w.client.Do(req)
		if err != nil {
			log.Printf("[outbox] 投递 %s 失败：%v", e.id, err)
			continue
		}
		resp.Body.Close()
		if resp.StatusCode < 400 {
			_, _ = w.db.ExecContext(ctx, w.db.Rebind(
				`UPDATE outbox SET delivered_at = ? WHERE id = ?`), store.Now(), e.id)
		}
	}
	return nil
}

// ---- 辅助 ----

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}
