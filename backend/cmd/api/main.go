// Command api 启动爪爪记账后端 HTTP 服务。
//
// 契约要求内部操作（x-internal: true）只在内网监听器注册，
// 因此这里起两个监听器：公网只挂 /api/v1 与 /mcp，内网只挂 /internal/v1。
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"

	"github.com/2892862085/SwiftTally-app/backend/internal/httpapi"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/storage"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

// logMailer 是开发环境的验证码投递实现，只把验证码打到日志。
//
// 生产环境必须换成真实邮件服务；验证码不得出现在任何 API 响应中。
type logMailer struct{}

func (logMailer) SendLoginCode(_ context.Context, email, code string) error {
	log.Printf("[mailer] 登录验证码已投递到 %s：%s（开发环境模拟，勿用于生产）", email, code)
	return nil
}

func main() {
	driver := envOr("ST_DB_DRIVER", "postgres")
	dsn := os.Getenv("ST_DB_DSN")
	if dsn == "" {
		log.Fatal("缺少 ST_DB_DSN，例如 postgres://user:pass@localhost:5432/swifttally?sslmode=disable")
	}

	db, err := store.NewDB(driver, dsn)
	if err != nil {
		log.Fatalf("连接数据库失败：%v", err)
	}
	defer db.Close()

	ledger := service.NewLedger(db)
	auth := service.NewAuth(db, logMailer{})

	srv := httpapi.NewServer(ledger, auth, db, envOr("ST_SECURE_COOKIE", "true") == "true")

	// 私有对象存储
	if root := os.Getenv("ST_STORAGE_ROOT"); root != "" {
		secret := []byte(os.Getenv("ST_STORAGE_SECRET"))
		if len(secret) == 0 {
			secret = randomSecret()
			log.Printf("[warn] 未设置 ST_STORAGE_SECRET，本次使用临时密钥，重启后旧地址失效")
		}
		st, err := storage.New(root, envOr("ST_STORAGE_BASE_URL", "http://127.0.0.1:8080/storage"), secret)
		if err != nil {
			log.Fatalf("初始化对象存储失败：%v", err)
		}
		srv.Storage = st
	} else {
		log.Printf("[warn] 未设置 ST_STORAGE_ROOT，附件与导出功能不可用")
	}

	publicAddr := envOr("ST_PUBLIC_ADDR", ":8080")
	internalAddr := envOr("ST_INTERNAL_ADDR", "127.0.0.1:8081")

	// 公网：/api/v1 与 /mcp
	publicMux := http.NewServeMux()
	publicMux.Handle("/", srv.Handler(true))
	publicMux.Handle("/storage/", srv.StorageHandler())
	public := &http.Server{
		Addr:              publicAddr,
		Handler:           publicMux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// 内网：/internal/v1
	internal := &http.Server{
		Addr:              internalAddr,
		Handler:           srv.Handler(false),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("公网监听器启动于 %s（/api/v1、/mcp、/storage）", publicAddr)
		if err := public.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("公网监听器退出：%v", err)
		}
	}()
	go func() {
		log.Printf("内网监听器启动于 %s（/internal/v1）", internalAddr)
		if err := internal.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("内网监听器退出：%v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	log.Printf("收到退出信号，优雅关闭中")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = public.Shutdown(ctx)
	_ = internal.Shutdown(ctx)
	log.Printf("已关闭")
}

// envOr 读取环境变量，缺省时返回默认值。
func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// randomSecret 生成临时签名密钥。
func randomSecret() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return []byte(hex.EncodeToString([]byte(time.Now().String())))
	}
	return b
}
