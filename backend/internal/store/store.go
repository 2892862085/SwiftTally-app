// Package store 提供 SQL 仓储、事务与幂等键实现。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
)

// DB 包装数据库句柄与方言差异。
type DB struct {
	*sql.DB
	dialect string // "postgres" 或 "mysql"
}

// NewDB 创建数据库连接池。
func NewDB(driver, dsn string) (*DB, error) {
	sqlDB, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	sqlDB.SetMaxOpenConns(20)
	sqlDB.SetMaxIdleConns(5)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}
	d := "postgres"
	if strings.Contains(driver, "mysql") {
		d = "mysql"
	}
	return &DB{DB: sqlDB, dialect: d}, nil
}

// Dialect 返回当前方言。
func (db *DB) Dialect() string { return db.dialect }

// Rebind 把问号占位符转换为当前方言的形式。
// PostgreSQL 使用 $1..$n，MySQL 直接用问号。
func (db *DB) Rebind(query string) string {
	if db.dialect != "postgres" {
		return query
	}
	var sb strings.Builder
	n := 0
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			n++
			sb.WriteByte('$')
			sb.WriteString(fmt.Sprint(n))
			continue
		}
		sb.WriteByte(query[i])
	}
	return sb.String()
}

// LockForUpdate 返回当前方言的行锁子句。
// 契约要求按约定次序锁相关资源，并发冲突做有限次相同命令重试。
func (db *DB) LockForUpdate() string {
	if db.dialect == "mysql" {
		return " FOR UPDATE"
	}
	return " FOR UPDATE"
}

// Now 返回当前 UTC 时间点。
func Now() time.Time { return time.Now().UTC() }

// Tx 是一次事务的包装，携带账本与操作者上下文。
type Tx struct {
	tx     *sql.Tx
	db     *DB
	bookID string
	actor  string
}

// BeginLedgerTx 开启账务事务。
func (db *DB) BeginLedgerTx(ctx context.Context, bookID, actor string) (*Tx, error) {
	tx, err := db.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	return &Tx{tx: tx, db: db, bookID: bookID, actor: actor}, nil
}

// BeginEntryTx 与 PostEntry 使用相同锁序，先锁账本，再写流水和汇总。
// 否则并发更正可能持有汇总行等待账本，而新增正持有账本等待汇总行。
func (db *DB) BeginEntryTx(ctx context.Context, bookID, actor string) (*Tx, error) {
	tx, err := db.BeginLedgerTx(ctx, bookID, actor)
	if err != nil {
		return nil, err
	}
	var seq int64
	if err := tx.QueryRow(ctx, "SELECT change_seq FROM books WHERE id=? FOR UPDATE", bookID).Scan(&seq); err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

// Exec 执行写语句。
func (t *Tx) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(ctx, t.db.Rebind(query), args...)
}

// Query 执行查询。
func (t *Tx) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(ctx, t.db.Rebind(query), args...)
}

// QueryRow 执行单行查询。
func (t *Tx) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, t.db.Rebind(query), args...)
}

// Commit 提交事务。
func (t *Tx) Commit() error { return t.tx.Commit() }

// Rollback 回滚事务。已提交后调用返回错误，调用方可忽略。
func (t *Tx) Rollback() error { return t.tx.Rollback() }

// BookID 返回事务绑定的账本。
func (t *Tx) BookID() string { return t.bookID }

// Actor 返回操作者。
func (t *Tx) Actor() string { return t.actor }

// DB 返回底层句柄，用于方言相关判断。
func (t *Tx) DB() *DB { return t.db }

// NextBookSeq 递增账本变更序号。
// 契约：同一事务内写流水版本、账户变动、分摊、递增账本序号、写审计与待发送事件。
func (t *Tx) NextBookSeq(ctx context.Context) (int64, error) {
	var seq int64
	if t.db.dialect == "mysql" {
		err := t.QueryRow(ctx,
			`UPDATE books SET change_seq = change_seq + 1, updated_at = ? WHERE id = ? RETURNING change_seq`,
			Now(), t.bookID).Scan(&seq)
		if err != nil {
			return 0, err
		}
		return seq, nil
	}
	err := t.QueryRow(ctx,
		`UPDATE books SET change_seq = change_seq + 1, updated_at = now() WHERE id = ? RETURNING change_seq`,
		t.bookID).Scan(&seq)
	return seq, err
}

// 幂等键。

// IdempotencyRecord 是一条幂等记录。
type IdempotencyRecord struct {
	Status      string
	StatusCode  int
	Response    []byte
	ResultRef   string
	PayloadHash string
}

// IdempotencyScope 是幂等键的隔离范围：调用主体、连接、账本。
type IdempotencyScope struct {
	ActorID    string
	BookID     string
	RequestKey string
}

// LockIdempotency 在事务内锁定幂等键并返回既有记录。
//
// 契约：
//   - 先鉴权，再比较请求方法、路径、查询、版本及规范化正文的摘要；
//   - 相同键同内容重放原状态码和回执，先于版本冲突判断；
//   - 不同内容返回 409 KEY_REUSED；
//   - 并发执行中可返回 409 IN_PROGRESS。
func (t *Tx) LockIdempotency(ctx context.Context, scope IdempotencyScope,
	method, path, query, payloadHash string) (*IdempotencyRecord, *domain.AppError) {

	// 先尝试插入占位行。插入成功即表示本次命令取得该键，尚无既有结果。
	res, err := t.Exec(ctx,
		`INSERT INTO requests (id, actor_id, book_id, request_key, method, path, query,
		                      payload_hash, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'in_progress', ?)
		 ON CONFLICT (actor_id, book_id, request_key) DO NOTHING`,
		newID("req"), scope.ActorID, nullIfEmpty(scope.BookID), scope.RequestKey,
		method, path, query, payloadHash, Now())
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "幂等键登记失败，请稍后重试")
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, domain.NewError(domain.CodeTemporary, "幂等键登记失败，请稍后重试")
	}
	if affected == 1 {
		// 本次事务新建了占位行：键归当前命令所有，没有可重放的既有结果。
		return nil, nil
	}

	// 键已存在：锁定既有记录，判断重放、复用或在途。
	var rec IdempotencyRecord
	var statusCode sql.NullInt64
	var response, resultRef sql.NullString
	err = t.QueryRow(ctx,
		`SELECT status, status_code, response, result_ref, payload_hash
		   FROM requests
		  WHERE actor_id = ? AND book_id IS NOT DISTINCT FROM ? AND request_key = ?
		  FOR UPDATE`,
		scope.ActorID, nullIfEmpty(scope.BookID), scope.RequestKey).
		Scan(&rec.Status, &statusCode, &response, &resultRef, &rec.PayloadHash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.NewError(domain.CodeTemporary, "幂等键读取失败")
		}
		return nil, domain.NewError(domain.CodeTemporary, "幂等键读取失败")
	}
	if statusCode.Valid {
		rec.StatusCode = int(statusCode.Int64)
	}
	if response.Valid {
		rec.Response = []byte(response.String)
	}
	if resultRef.Valid {
		rec.ResultRef = resultRef.String
	}

	// 同一键不同内容 → 409 KEY_REUSED
	if rec.PayloadHash != payloadHash {
		return nil, domain.NewError(domain.CodeKeyReused,
			"同一幂等键已用于不同请求内容，请使用新的键").
			WithField("Idempotency-Key", "KEY_REUSED", "同键不同内容")
	}
	if rec.Status == "in_progress" {
		return nil, domain.NewError(domain.CodeInProgress,
			"相同请求正在处理中，请先按幂等键查单").
			WithField("Idempotency-Key", "IN_PROGRESS", "在途请求")
	}
	return &rec, nil
}

// FinishIdempotency 记录命令结果。命令结果至少保留 30 天。
func (t *Tx) FinishIdempotency(ctx context.Context, scope IdempotencyScope,
	statusCode int, response []byte, resultRef string) error {
	_, err := t.Exec(ctx,
		`UPDATE requests
		    SET status = 'succeeded', status_code = ?, response = ?, result_ref = ?, finished_at = ?
		  WHERE actor_id = ? AND book_id IS NOT DISTINCT FROM ? AND request_key = ?`,
		statusCode, string(response), nullIfEmpty(resultRef), Now(),
		scope.ActorID, nullIfEmpty(scope.BookID), scope.RequestKey)
	return err
}

// FailIdempotency 记录命令失败，释放该键以便以新键重提。
func (t *Tx) FailIdempotency(ctx context.Context, scope IdempotencyScope) error {
	_, err := t.Exec(ctx,
		`UPDATE requests SET status = 'failed', finished_at = ?
		  WHERE actor_id = ? AND book_id IS NOT DISTINCT FROM ? AND request_key = ?`,
		Now(), scope.ActorID, nullIfEmpty(scope.BookID), scope.RequestKey)
	return err
}

// 审计与出站事件。

// WriteAudit 写审计记录。审计只记操作标识、主体、资源和结果。
func (t *Tx) WriteAudit(ctx context.Context, action, subject, result string, detail any) error {
	detailJSON := "{}"
	if detail != nil {
		if b, err := marshalJSON(detail); err == nil {
			detailJSON = string(b)
		}
	}
	_, err := t.Exec(ctx,
		`INSERT INTO audit_logs (id, book_id, actor_id, action, subject, result, detail, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		newID("aud"), nullIfEmpty(t.bookID), nullIfEmpty(t.actor),
		action, subject, result, detailJSON, Now())
	return err
}

// EnqueueOutbox 写出站事件。后台任务按 event_id 去重。
func (t *Tx) EnqueueOutbox(ctx context.Context, eventID, topic string, payload any) error {
	payloadJSON := "{}"
	if payload != nil {
		if b, err := marshalJSON(payload); err == nil {
			payloadJSON = string(b)
		}
	}
	_, err := t.Exec(ctx,
		`INSERT INTO outbox (id, book_id, event_id, topic, payload, state, next_run_at, created_at)
		 VALUES (?, ?, ?, ?, ?, 'pending', ?, ?)
		 ON CONFLICT (event_id) DO NOTHING`,
		newID("obx"), nullIfEmpty(t.bookID), eventID, topic, payloadJSON, Now(), Now())
	return err
}

// RecordChange 为不需要回传序号的操作一并推进序号和日志。
func (t *Tx) RecordChange(ctx context.Context, subject, subjectID, action string) error {
	seq, err := t.NextBookSeq(ctx)
	if err != nil {
		return err
	}
	return t.AppendChange(ctx, seq, subject, subjectID, action, nil)
}

// AppendChange 追加增量变更记录，按账本递增序号。
func (t *Tx) AppendChange(ctx context.Context, seq int64, subject, subjectID, action string, payload any) error {
	payloadJSON := "{}"
	if payload != nil {
		if b, err := marshalJSON(payload); err == nil {
			payloadJSON = string(b)
		}
	}
	_, err := t.Exec(ctx,
		`INSERT INTO change_log (book_id, seq, subject, subject_id, action, payload, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.bookID, seq, subject, subjectID, action, payloadJSON, Now())
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
