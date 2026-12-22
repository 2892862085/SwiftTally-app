# 爪爪记账 · SwiftTally

一款可自行部署的中文记账应用。个人账本用于管理收入、支出、账户和预算，情侣账本用于共同记账、分摊与结算。网页适配手机和桌面浏览器，数据保存在自己的 PostgreSQL 数据库中。

[下载 0.2.3-bata](https://github.com/xiaoxiaocai521/SwiftTally-app/releases/tag/0.2.3-bata) · [快速部署](#docker-compose-快速部署) · [每日邮件备份](#每日邮件备份) · [目录说明](#目录说明)

## 可以做什么

- **记账与对账**　支持支出、收入、转账、还款、退款、分类统计和 CSV 导入。个人账本预设日常钱包、支付宝、微信支付，余额可稍后补录。
- **预算与目标**　查看月度预算、固定账单、存钱进度与现金预测。自定义分类可以使用内置图标、PNG 和受限 SVG，并支持 JSON 导入导出。
- **共同账本**　两人通过邀请配对，记录共同收支并核对分摊。共同收入不计入垫付和应担，个人账户与共同账本分开。
- **生活规划**　情侣本有情侣日历和约会心愿池；个人本有薪资计算器和消费冷静期。试算、计划和心愿不会自动生成流水。
- **AI 和 MCP**　可选 DeepSeek、MiniMax 或兼容端点。为外部 Agent 设置密钥有效期、读写权限和可用工具。
- **站点管理**　首个成功注册的用户成为管理员。支持用户管理、注册邮件验证、EasyCaptcha、Cloudflare Turnstile 和每日加密邮件备份。

## 使用生活规划

在首页切换账本，再点功能入口；桌面端也可直接点侧栏。情侣本可以从「切换账本」新建或用邀请码加入，发起人需到消息中心确认配对。

- **情侣日历**：选日期查看当天的收入、净支出与流水。点「节日与纪念日设置」选择要显示的节日，或输入结婚、恋爱、生日等首次公历日期，按公历或农历每年重复。农历支持 1901–2100 年；缺日取当月末日，缺闰月取同名普通月。节日标记不是放假或调休安排。
- **约会心愿池**：提出心愿、填预算，双方都想去后可选日期加入日历，也可以按预算上限随机选。更改未排期的心愿内容后需对方重新表态。日历也能独立新增计划。点击计划中的「记支出」可分次记录，完成后可写共同回忆。实际收支按流水日期算，计划进度按计划日期归组并扣除有效退款，不重复记账。
- **薪资计算器**：按月选择工资或收到的生活费。工资可叠加底薪、固定或按业绩比例提成、全勤奖、工时、多个计件单价。工时按上下班时间减休息时间，支持夜班；默认出勤为当月周一至周五，可改天数或直接填实际总工时。五险、个税及其他扣款按工资单手填，不代算税率。
- **消费冷静期**：输入想买的物品、预计价格、理由和决定日期。可对照所选月扣除待缴后的预算，用已保存的工资试算换算所需工时。到期可延长、放弃或核对实际金额再记支出。放弃的标价不算存款或收入。

工资试算中，**到手 = 应发 − 五险个人缴费 − 公积金单边 − 个税及其他扣款**；每秒收入按到手除以工作总秒数。单边公积金按个人和单位等额缴存，**双边 = 单边 × 2**，只算受限储蓄，不计入可花现金。扣掉预计生活开销后的现金结余加上双边公积金，才是当月预计净积累。年度汇总只累加该年已保存的试算，含未来月份，不代表实际账户余额。

个人试算与想买清单仅自己可见，情侣本的日历、计划、回忆和心愿双方可见。试算可沿用上月参数；实际到账后再点「按到手金额记收入」，核对金额和收款账户。更正或作废关联流水会更新规划中的实际金额，删除规划不会删除流水。

## Docker Compose 快速部署

适用于 Linux x86-64 或使用 Linux 容器的 Docker Desktop。需要 Docker Engine 与 Compose v2。前端为 Next.js，后端镜像内含 nginx、Go API、后台任务、数据库迁移、PostgreSQL 备份工具和图形验证码运行环境。Compose 另启 PostgreSQL 16 和 Redis 7，只向主机映射网页端口。

### 1. 下载编排文件并生成密钥

在新目录中运行以下命令。初始化脚本需要 OpenSSL，会创建仅当前用户可读写的 `.env`，已有文件不会被覆盖。

```sh
mkdir swifttally && cd swifttally
base=https://raw.githubusercontent.com/xiaoxiaocai521/SwiftTally-app/main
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
| backend | `ghcr.io/xiaoxiaocai521/swifttally-backend:0.2.3-bata` | Web 网关、API、任务与迁移 |
| frontend | `ghcr.io/xiaoxiaocai521/swifttally-frontend:0.2.3-bata` | 页面和静态资源 |
| db | `postgres:16-alpine` | 账号、账本与站点设置 |
| redis | `redis:7-alpine` | 短期缓存和限流 |

**离线部署**请从 [0.2.3-bata 发行页](https://github.com/xiaoxiaocai521/SwiftTally-app/releases/tag/0.2.3-bata) 一起下载 Linux amd64 离线镜像包、`docker-compose.yml` 和 `SHA256SUMS`。离线包使用仓库改名前的镜像名称，需配套使用该发行页的编排文件。校验后在同一目录执行以下命令。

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
- 从源码启动时，在新目录中执行以下命令。已有部署请沿用原来的 `.env`。

```sh
git clone --depth 1 https://github.com/xiaoxiaocai521/SwiftTally-app.git
cd SwiftTally-app
sh init-env.sh
docker compose -f docker-compose.yml -f compose.build.yml up -d --build --wait
```

开发环境使用 Node.js 22+、Go 1.27、PostgreSQL 16 和完整 JDK。命令行运行 API 时应提供匹配的 `pg_dump`。前端使用 `npm ci`、`npm run dev`，后端在 `backend` 下依次运行 `go run ./cmd/migrate` 和 `go run ./cmd/api`，另开终端运行 `go run ./cmd/worker`。设置 `ST_DB_DSN` 为 PostgreSQL 连接 URL。本机 HTTP 还需 `ST_SECURE_COOKIE=false`。

执行 `npm test`、`npm run typecheck` 和 `go -C backend test ./...` 检查代码。为 Go 集成测试设置独立的 `ST_TEST_DB_DSN`。Playwright 会注册账号和写入流水，请只对隔离实例运行 `npm run test:e2e`。

### 生活规划升级

本节对应当前源码，不代表旧版预构建镜像已包含新功能。先备份数据库，再从同一份源码更新前后端。前端执行 `npm ci` 安装锁定的农历库；后端使用现有迁移命令 `go -C backend run ./cmd/migrate` 按序执行至 [0014](backend/migrations/0014_life_planning.sql)。该迁移创建独立规划表与流水关联表，不改写已有流水。部署镜像时使用包含该迁移的后端和匹配的前端。日历、心愿、薪资试算不包含在流水 CSV 中，迁移实例请使用完整数据库备份。

### 大账本升级与冷热数据

首次升级请先备份 PostgreSQL，在记账较少的时段一起更新前后端。Compose 启动后端时会执行 [0013 迁移](backend/migrations/0013_ledger_rollups.sql)，根据原始流水回填每日支出、账户变动和共同账本分摊。回填期间相关表会暂停写入，之后每笔记账、更正和撤回都在同一事务内更新汇总。

- 默认以当前自然月为热数据。本机保存后立即刷新，页面在前台且未打开编辑面板时，每 30 秒和返回前台时检查变更序号。变更过多或日志已清理时，重新读取所选月份。
- 历史月份保留在原库，切月、关联查询和整本导出时按需读取。历史记录仍可更正，跨月退款会更新原单可退金额。
- 选中月份的流水每批读取最多 500 笔，列表每页显示 100 笔。筛选和搜索覆盖当月全部记录。单月数据量很大时，首次加载和整本导出仍需等待多批读取。

用独立测试库设置 `ST_TEST_DB_DSN` 后，执行 `go -C backend test ./internal/httpapi -run 'TestLargeLedger|TestBudgetInsertLatency|TestSharedRollups' -count=1 -v` 可复核万笔账本升级、分页、预算写入和共同账本汇总。

## 目录说明

使用已发布的镜像部署时，只需下载 [docker-compose.yml](docker-compose.yml) 和 [init-env.sh](init-env.sh)。下面列出从源码构建或修改功能时会用到的目录。

| 目录 | 用途 |
| --- | --- |
| [`app/`](app/) | Next.js 页面入口、全局布局、站点图标和样式。`[[...path]]/` 将各个页面地址交给记账应用处理。 |
| [`components/`](components/) | React 页面和交互组件，包括登录、记账、账户、报表、日历和设置。 |
| [`lib/`](lib/) | 前端共用逻辑，包括 API 请求、数据转换、账务预览、存钱试算和 CSV 解析。 |
| [`public/`](public/) | 浏览器可直接访问的静态文件，包括爪印图标和 CSV 导入模板。 |
| [`backend/`](backend/) | Go 后端、依赖清单、服务启动脚本、网关配置和后端镜像构建文件。 |
| [`contracts/`](contracts/) | [HTTP 接口定义](contracts/openapi.yaml) 和 [MCP 工具及权限定义](contracts/mcp-tools.json)。 |
| [`tests/`](tests/) | 前端单元测试、浏览器端到端测试及其样例数据。Go 测试与对应的后端源码放在一起。 |
| [`.github/workflows/`](.github/workflows/) | GitHub Actions 发布流程，负责构建前后端镜像并推送到 GHCR。 |

### 后端目录

| 目录 | 用途 |
| --- | --- |
| [`backend/cmd/`](backend/cmd/) | 可执行程序入口。`api/` 启动 HTTP 服务和邮件备份调度，`worker/` 执行后台任务，`migrate/` 升级数据库，`init-password/` 为旧账号初始化密码。 |
| [`backend/internal/`](backend/internal/) | 后端内部实现，供上述程序共用。 |
| [`backend/internal/httpapi/`](backend/internal/httpapi/) | 处理 HTTP 请求、登录验证、管理员设置、邮件备份和 MCP 请求。 |
| [`backend/internal/service/`](backend/internal/service/) | 执行注册、账本授权、记账、还款等业务操作，管理数据库事务。 |
| [`backend/internal/domain/`](backend/internal/domain/) | 金额、账单、贷款的计算规则和业务错误定义。 |
| [`backend/internal/store/`](backend/internal/store/) | 数据库连接、事务、幂等请求和标识符生成。 |
| [`backend/internal/storage/`](backend/internal/storage/) | 账本附件、导出文件的存取和限时下载链接。 |
| [`backend/internal/cache/`](backend/internal/cache/) | Redis 短期缓存，供图形验证码和请求限流使用。 |
| [`backend/internal/captcha/`](backend/internal/captcha/) | 图形验证码生成器、Java 桥接程序和 [EasyCaptcha 授权说明](backend/internal/captcha/README.md)。 |
| [`backend/internal/mcp/`](backend/internal/mcp/) | MCP 协议版本、工具名称、参数和授权范围。 |
| [`backend/migrations/`](backend/migrations/) | 按编号依次执行的 PostgreSQL 建表和升级脚本。 |

### 根目录部署文件

| 文件 | 用途 |
| --- | --- |
| [`docker-compose.yml`](docker-compose.yml) | 指定四个服务的镜像、端口、网络、数据卷和健康检查。 |
| [`compose.build.yml`](compose.build.yml) | 与主编排文件一起使用，改为从本地源码构建前后端镜像。 |
| [`Dockerfile`](Dockerfile) 与 [`backend/Dockerfile`](backend/Dockerfile) | 分别构建网页和后端镜像。 |
| [`init-env.sh`](init-env.sh) 与 [`.env.example`](.env.example) | 新部署可用脚本生成密钥，或参照模板手动创建 `.env`。 |
| [`VERSION`](VERSION) | 记录项目版本，发布镜像时用于核对 Git 标签。 |
