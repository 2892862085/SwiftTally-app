// Command migrate 按文件名顺序应用 migrations/*.sql，并在 schema_migrations 记录已应用版本。
//
// 用法（在 backend 目录）：
//
//	ST_DB_DSN='postgres://postgres@127.0.0.1:55432/swifttally?sslmode=disable' go run ./cmd/migrate
//	go run ./cmd/migrate -dsn '...' -create=false -dir migrations
//
// 目标库不存在时默认自动创建（仅 PostgreSQL 且 DSN 为 URL 形式）。
// 每个迁移文件在独立事务中执行，PostgreSQL 的 DDL 可随事务回滚；MySQL 的 DDL 不支持回滚，
// 失败时 migrate_applied 不会写入，需人工确认后清理半成品再重试。
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
)

func main() {
	driver := flag.String("driver", envOr("ST_DB_DRIVER", "postgres"), "数据库驱动：postgres 或 mysql")
	dsn := flag.String("dsn", os.Getenv("ST_DB_DSN"), "连接串，缺省读 ST_DB_DSN")
	dir := flag.String("dir", "migrations", "迁移文件目录")
	create := flag.Bool("create", true, "目标库不存在时自动创建（仅 PostgreSQL URL DSN）")
	flag.Parse()

	if *dsn == "" {
		log.Fatal("缺少 -dsn 或 ST_DB_DSN")
	}

	if *create && *driver == "postgres" {
		if err := ensureDatabase(*dsn); err != nil {
			log.Printf("[warn] 自动建库跳过：%v", err)
		}
	}

	db, err := sql.Open(*driver, *dsn)
	if err != nil {
		log.Fatalf("打开数据库失败：%v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("连接数据库失败：%v", err)
	}

	if err := ensureTable(ctx, db, *driver); err != nil {
		log.Fatalf("初始化迁移记录表失败：%v", err)
	}

	applied, err := appliedVersions(ctx, db)
	if err != nil {
		log.Fatalf("读取已应用版本失败：%v", err)
	}

	files, err := filepath.Glob(filepath.Join(*dir, "*.sql"))
	if err != nil {
		log.Fatalf("扫描迁移目录失败：%v", err)
	}
	sort.Strings(files)

	pending := 0
	for _, f := range files {
		version := strings.TrimSuffix(filepath.Base(f), ".sql")
		if applied[version] {
			continue
		}
		body, err := os.ReadFile(f)
		if err != nil {
			log.Fatalf("读取 %s 失败：%v", f, err)
		}
		pending++
		start := time.Now()
		// 大账本首次回填可能超过连接检查的 30 秒，每个文件单独计时。
		migrationCtx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
		err = applyFile(migrationCtx, db, *driver, version, string(body))
		stop()
		if err != nil {
			log.Fatalf("应用 %s 失败：%v", version, err)
		}
		log.Printf("已应用 %s（%s，%d 条语句）", version, time.Since(start).Round(time.Millisecond), countStatements(string(body)))
	}

	if pending == 0 {
		log.Printf("数据库已是最新，共 %d 个迁移", len(files))
	} else {
		log.Printf("完成，本次应用 %d 个迁移，累计 %d 个文件", pending, len(files))
	}
}

// ensureDatabase 在维护库上检查并创建目标库。
func ensureDatabase(dsn string) error {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		return fmt.Errorf("DSN 不是 URL 形式，无法自动建库")
	}
	target := strings.TrimPrefix(u.Path, "/")
	if target == "" {
		return fmt.Errorf("DSN 未指定数据库名")
	}

	maint := *u
	maint.Path = "/postgres"
	mdb, err := sql.Open("postgres", maint.String())
	if err != nil {
		return err
	}
	defer mdb.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var exists bool
	if err := mdb.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", target).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	// 库名来自 DSN，做最小转义（标识符双引号）。
	quoted := `"` + strings.ReplaceAll(target, `"`, `""`) + `"`
	if _, err := mdb.ExecContext(ctx, "CREATE DATABASE "+quoted+" ENCODING 'UTF8'"); err != nil {
		return err
	}
	log.Printf("已创建数据库 %s", target)
	return nil
}

// ensureTable 建立迁移记录表。
func ensureTable(ctx context.Context, db *sql.DB, driver string) error {
	ddl := `CREATE TABLE IF NOT EXISTS schema_migrations (
    version    VARCHAR(255) PRIMARY KEY,
    applied_at TIMESTAMP NOT NULL
)`
	if driver == "postgres" {
		ddl = `CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`
	}
	_, err := db.ExecContext(ctx, ddl)
	return err
}

func appliedVersions(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}

// applyFile 在一个事务内执行整个迁移文件并登记版本。
func applyFile(ctx context.Context, db *sql.DB, driver, version, body string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for i, stmt := range splitStatements(body) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("第 %d 条语句：%w", i+1, err)
		}
	}

	placeholder := "?"
	if driver == "postgres" {
		placeholder = "$1"
	}
	insert := "INSERT INTO schema_migrations (version, applied_at) VALUES (" + placeholder + ", CURRENT_TIMESTAMP)"
	if driver == "postgres" {
		insert = "INSERT INTO schema_migrations (version) VALUES ($1)"
	}
	if _, err := tx.ExecContext(ctx, insert, version); err != nil {
		return err
	}
	return tx.Commit()
}

// txControl 识别迁移文件内部的事务控制语句。
// 迁移文件自带 BEGIN;/COMMIT; 包裹时，外层事务已开启，这些语句必须跳过；
// 文件末尾缺 COMMIT 的写法同样由外层事务统一提交，避免出现半提交。
var txControl = map[string]bool{
	"BEGIN":             true,
	"BEGIN TRANSACTION": true,
	"START TRANSACTION": true,
	"COMMIT":            true,
	"ROLLBACK":          true,
	"END":               true,
}

// splitStatements 按分号切分，忽略空白、只含注释的片段与事务控制语句。
// PostgreSQL 函数体使用成对的 $$，其中的行尾分号属于函数内部。
func splitStatements(body string) []string {
	var out []string
	var sb strings.Builder
	inFunction := false
	for _, line := range strings.Split(body, "\n") {
		sb.WriteString(line)
		sb.WriteByte('\n')
		if !strings.HasPrefix(strings.TrimSpace(line), "--") && strings.Count(line, "$$")%2 != 0 {
			inFunction = !inFunction
		}
		if !inFunction && strings.HasSuffix(strings.TrimSpace(line), ";") {
			stmt := strings.TrimSpace(sb.String())
			sb.Reset()
			if meaningful(stmt) {
				out = append(out, stmt)
			}
		}
	}
	if stmt := strings.TrimSpace(sb.String()); meaningful(stmt) {
		out = append(out, stmt)
	}
	return out
}

// meaningful 判断片段是否含有可执行内容（排除纯注释与事务控制语句）。
func meaningful(chunk string) bool {
	var code []string
	for _, line := range strings.Split(chunk, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "--") {
			continue
		}
		code = append(code, t)
	}
	if len(code) == 0 {
		return false
	}
	joined := strings.Join(code, " ")
	joined = strings.TrimSuffix(strings.TrimSpace(joined), ";")
	return !txControl[strings.ToUpper(strings.TrimSpace(joined))]
}

func countStatements(body string) int { return len(splitStatements(body)) }

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
