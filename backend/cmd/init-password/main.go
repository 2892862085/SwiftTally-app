// Command init-password 由管理员核实账号归属后，为旧账号一次性设置初始密码。
package main

import (
	"bufio"
	"context"
	"flag"
	"log"
	"os"
	"strings"
	"time"

	_ "github.com/lib/pq"

	"github.com/2892862085/SwiftTally-app/backend/internal/service"
	"github.com/2892862085/SwiftTally-app/backend/internal/store"
)

func main() {
	email := flag.String("email", "", "已核实的原账号邮箱")
	flag.Parse()
	dsn := os.Getenv("ST_DB_DSN")
	if *email == "" || dsn == "" {
		log.Fatal("需要 -email 和 ST_DB_DSN，请通过标准输入提供密码")
	}
	input := bufio.NewScanner(os.Stdin)
	if !input.Scan() {
		log.Fatal("未收到初始密码")
	}
	db, err := store.NewDB("postgres", dsn)
	if err != nil {
		log.Fatal("连接数据库失败")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Windows PowerShell 管道可能在第一行前添加 UTF-8 BOM。
	password := strings.TrimPrefix(input.Text(), "\uFEFF")
	if err := service.NewAuth(db).InitializePassword(ctx, *email, password); err != nil {
		log.Fatal(err.Message)
	}
	log.Print("已设置初始密码，旧会话已撤销")
}
