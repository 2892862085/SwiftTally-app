# 爪爪记账 · SwiftTally

一款可自行部署的中文记账应用。个人账本用于管理收入、支出、账户和预算，情侣账本用于共同记账、分摊与结算。网页适配手机和桌面浏览器，数据保存在自己的 PostgreSQL 数据库中。

[下载 0.2.3-bata](https://github.com/2892862085/SwiftTally-app/releases/tag/0.2.3-bata) · [Docker Compose](docker-compose.yml) · [设置和 MCP](contracts/settings.md) · [API 文档](contracts/API.md)

## 可以做什么

- **记账与对账**　支持支出、收入、转账、还款、退款、分类统计和 CSV 导入。个人账本预设日常钱包、支付宝、微信支付，余额可稍后补录。
- **预算与目标**　查看月度预算、固定账单、存钱进度与现金预测。自定义分类可以使用内置图标、PNG 和受限 SVG，并支持 JSON 导入导出。
- **共同账本**　两人通过邀请配对，记录共同消费并核对分摊。个人账户与共同账本分开。
- **AI 和 MCP**　可选 DeepSeek、MiniMax 或兼容端点。为外部 Agent 设置密钥有效期、读写权限和可用工具。
- **站点管理**　首个成功注册的用户成为管理员。支持用户管理、注册邮件验证、EasyCaptcha、Cloudflare Turnstile 和每日加密邮件备份。

![桌面端账本预览](docs/desktop.png)

## Docker Compose 快速部署

适用于 Linux x86-64 或使用 Linux 容器的 Docker Desktop。需要 Docker Engine 与 Compose v2。前端为 Next.js，后端镜像内含 nginx、Go API、后台任务、数据库迁移、PostgreSQL 备份工具和图形验证码运行环境。Compose 另启 PostgreSQL 16 和 Redis 7，只向主机映射网页端口。

### 1. 下载编排文件并生成密钥

在新目录中运行以下命令。初始化脚本需要 OpenSSL，会创建仅当前用户可读写的 `.env`，已有文件不会被覆盖。

```sh
mkdir swifttally && cd swifttally
base=https://github.com/2892862085/SwiftTally-app/releases/download/0.2.3-bata
curl -fLO "$base/docker-compose.yml"
curl -fLO "$base/init-env.sh"
sh init-env.sh
```

Windows 用户也可以将 [环境模板](.env.example) 另存为 `.env`，为四个空项分别生成独立的随机值。PowerShell 7.2 及以上可使用 `[Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))`，每项执行一次。请单独保存 `.env`，不要上传到 Git 或放在网站公开目录。

### 2. 拉取镜像并启动

```sh
docker compose config --quiet
docker compose pull
docker compose up -d --wait
docker compose ps
```

打开 [http://127.0.0.1:3000](http://127.0.0.1:3000)，**先由站点负责人完成首次注册，再向其他人开放**。检查是否就绪可访问 [注册策略接口](http://127.0.0.1:3000/api/v1/auth/signup)，无需创建测试账号。

| 服务 | 默认镜像 | 用途 |
| --- | --- | --- |
| backend | `ghcr.io/2892862085/swifttally-backend:0.2.3-bata` | Web 网关、API、任务与迁移 |
| frontend | `ghcr.io/2892862085/swifttally-frontend:0.2.3-bata` | 页面和静态资源 |
| db | `postgres:16-alpine` | 账号、账本与站点设置 |
| redis | `redis:7-alpine` | 短期缓存和限流 |

如无法访问镜像仓库，可从发行页下载 Linux amd64 离线镜像包及 `SHA256SUMS`。校验后在同一目录执行以下命令，镜像包包含上述四个服务。

```sh
docker load -i swifttally-0.2.3-bata-linux-amd64.tar.gz
docker compose up -d --pull never --wait
```

### 3. 域名和 HTTPS

使用反向代理将站点转发到网关端口，保留原始 Host 和真实来源 IP。生产环境启用 HTTPS，限制网关端口只供代理访问。按部署地址调整 `.env` 后执行 `docker compose up -d --wait`。

| 变量 | 说明 |
| --- | --- |
| `WEB_PORT` | 默认 3000，可改为其他空闲端口 |
| `ST_PUBLIC_URL` | 站点地址，例如 `https://tally.example.com` |
| `ST_STORAGE_BASE_URL` | 同域文件地址，例如 `https://tally.example.com/storage` |
| `ST_SECURE_COOKIE` | HTTPS 下设为 `true`，本机 HTTP 调试使用 `false` |
| `POSTGRES_PASSWORD` | 首次初始化用的数据库密码，建议十六进制随机值。已有数据卷要沿用原值 |
| `ST_SETTINGS_KEY` | 加密服务凭据，至少 32 字节，重启和迁移时保持不变 |
| `ST_STORAGE_SECRET` | 文件访问签名密钥，需持久保存 |
| `ST_BACKUP_PASSWORD` | 邮件附件加密口令，至少 32 字节。旧部署未配置时使用 `ST_SETTINGS_KEY` |
| `ST_ALLOW_LOCAL_SERVICES` | 默认关闭。仅本机调试需要访问回环模型或测试邮箱时开启 |

## 每日邮件备份

1. 用管理员账号进入 **设置 → 注册与验证**，填写 SMTP 主机、端口、TLS 或 STARTTLS、发件邮箱和服务商授权码，保存。只发备份时可以关闭注册邮箱验证。
2. 进入 **设置 → 邮件备份**，启用每日备份，填写一个收件邮箱，选择北京时间并保存。可点击 **立即发送一次备份** 验证收件和附件。
3. 在发送记录查看下次执行、最近成功时间和失败原因。调度器每 15 秒检查一次，停机期间错过的任务在恢复后补发一份。失败后每隔 15 分钟重试，每轮最多三次，遇到下一次日程时转入新一轮。

附件 `SwiftTally-日期-时间.zip.age` 内含全站数据库和已上传的账本附件。登录会话、临时验证码、短期安装文档和自动发信计划不随备份恢复。邮件中不会附带解密口令。加密附件上限为 16 MiB，编码后邮件会更大，请核对邮箱服务商的限制。超过上限时请使用服务器级备份。

### 恢复到新实例

先准备一套**独立的新部署目录和空数据卷**，保留原部署的设置密钥与文件签名密钥，使用与备份对应的版本。下面以默认数据库名和用户名为例，需要 [age](https://github.com/FiloSottile/age) 和 unzip。输入备份生成时的口令，解密后的文件包含敏感数据。

```sh
umask 077
age -d -o backup.zip SwiftTally-日期-时间.zip.age
unzip backup.zip -d restore
docker compose -p swifttally-restore up -d --wait db
docker compose -p swifttally-restore cp restore/database.dump db:/tmp/database.dump
docker compose -p swifttally-restore exec -T db pg_restore --exit-on-error --no-owner --no-privileges -U swifttally -d swifttally /tmp/database.dump
docker compose -p swifttally-restore exec -T db rm /tmp/database.dump
docker compose -p swifttally-restore create backend
if [ -d restore/att ]; then
  docker compose -p swifttally-restore cp restore/att backend:/var/lib/swifttally/storage/
fi
docker compose -p swifttally-restore up -d --wait
```

同一台主机上并行恢复时应另设 `WEB_PORT`。恢复后重新登录，核对账户、流水和附件，再按需重新开启邮件计划。妥善清理明文恢复文件。

## 升级、日志和源码构建

- 升级前先备份数据和 `.env`。使用目标版本的编排文件，更新 `ST_VERSION`，再运行 `docker compose pull` 和 `docker compose up -d --wait`。后端启动时按序应用未执行的迁移。手工导入的旧库若没有 `schema_migrations`，先核实已执行的脚本。
- `docker compose logs --tail 100 backend` 查看日志。`docker compose down` 停止服务并保留数据卷。`db_data` 保存数据库，`storage_data` 保存附件。不要在保留数据时添加 `-v`。
- 从源码启动时，先克隆仓库并在项目根目录准备 `.env`，然后执行以下命令。

```sh
git clone --branch 0.2.3-bata https://github.com/2892862085/SwiftTally-app.git
cd SwiftTally-app
sh init-env.sh
docker compose -f docker-compose.yml -f compose.build.yml up -d --build --wait
```

开发环境使用 Node.js 22+、Go 1.27、PostgreSQL 16 和完整 JDK。命令行运行 API 时应提供匹配的 `pg_dump`。前端使用 `npm ci`、`npm run dev`，后端在 `backend` 下依次运行 `go run ./cmd/migrate` 和 `go run ./cmd/api`，另开终端运行 `go run ./cmd/worker`。设置 `ST_DB_DSN` 为 PostgreSQL 连接 URL。本机 HTTP 还需 `ST_SECURE_COOKIE=false`。

执行 `npm test`、`npm run typecheck` 和 `go -C backend test ./...` 检查代码。为 Go 集成测试设置独立的 `ST_TEST_DB_DSN`。Playwright 会注册账号和写入流水，请只对隔离实例运行 `npm run test:e2e`。

更多细节见 [设置与接入说明](contracts/settings.md)、[MCP 工具](contracts/mcp-tools.json) 和 [EasyCaptcha 授权说明](backend/internal/captcha/README.md)。
