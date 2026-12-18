# SwiftTally · Go 后端开发交接

**设计版本 1.0.0　·　待实施**　这个目录提供接口契约、业务约束与样例，适用于 Vue 3 前端、Go API 和独立 Go Worker。未附运行中的后端、密钥或真实账目。

## 给后端开发 AI 的任务

> 按本包的 1.0.0 接口契约实现 SwiftTally 后端。请先核对现有仓库，保留原型及用户数据。先交付可运行的个人账闭环，再按下文的 B、C、D 逐段实现。不得因已有前端使用本地存储就省略身份、账本鉴权、事务或幂等。金额用整数分，财务计算在 Go 后端完成。前端路径、HTTP 方法、字段名、权限和例外状态按契约对齐。每段完成后给出运行方式、已通过与未通过的用例，以及仍未实现的 operationId。

## 文件及优先级

1. [API.md](API.md) 按业务查操作与调用顺序，末尾查字段。可以只检索对应模块，避免将整个大文件反复加载。
2. [openapi.yaml](openapi.yaml) 是 HTTP 方法、路径、字段类型、安全方案和状态码的基准。按 operationId 建立 Go 处理器与测试映射。所有请求与响应类型在同一文件，无远程引用。
3. [mcp-tools.json](mcp-tools.json) 是外部 MCP 工具清单和 Schema。tools 对应工具定义，scopes 只供服务端授权映射。OAuth 授权服务对接成熟组件，应按 MCP 规范提供发现流程。
4. [examples.json](examples.json) 提供 20 个独立 HTTP 交互和一组 MCP 报文。参数中的路径占位符先替换，其余按 query 编码。示例有预置状态，不能当作依次调用即可建库的脚本。
5. [acceptance.md](acceptance.md) 把 36 条场景对应到具体操作，主要测试见下。交接包中的 SwiftTally 目录收录详细业务规则与模拟 CSV，优先读第 02、03、06、10、12–15 篇。

同名字段类型或路由写法冲突时按 OpenAPI 和 MCP Schema 对接。计算、状态迁移和数据权限以 API.md 及对应业务章节为准。发现无法同时满足的约束，列出冲突并保留已有接口的兼容性。变更契约需同步更新受影响的示例、版本与验收说明。

## 首个可联调版本

- **A1 登录到记账**　Go 项目建议放在 backend，独立构建 API 与 Worker。先用 PostgreSQL 作主库，已有 MySQL 环境可切到 InnoDB。Redis 仅缓存热点结果。部署一个关系库即可。准备数据库迁移、模拟邮件、两个独立账号和一个无关账号。
- **A2 先验证九个操作**　`register → getSession → listBooks → createAccount → listCategories → postEntry → getEntry → listEntries → queryRequest`。在个人本用已有分类记 26 元，重复请求不重复扣款。再用新分类“猫砂”记账，列表只多一个分类。第二个账号不可读取第一人的流水。
- **A3 补全个人账户**　对账、退款、报销、信用额度、借入、分期、房车贷、还款、附件和导入导出。用真实数据库事务同时提交两笔超额退款或两次还款，只允许一份有效结果。业务数据与审计、出站事件一致提交。
- **B 预算和目标**　按样例核对日均、月均、现金流、存入和动用。独立验证 12 万元等额本金贷款的首月、首年和全期合计。检查分期只记一次消费。
- **C 共同账本**　两名用户独立登录验证邀请、待批、垫付、争议、结算、关联和退出。验证未授权成员查询和已撤回连接不会得到私账字段。
- **D AI 和 MCP**　先让关闭模型的手动功能完整，再接入内置助手和月度任务。Worker 仅通过内部受控接口更新未来计划。用独立客户端联测 MCP 授权、工具、草稿和撤销。不得实现银行转账或自动扣款。

## 需要交付的验证材料

- 版本化迁移、初始化测试数据、环境变量示例和本地启动说明。使用测试邮件、模型和对象存储替身，禁止附真实凭证。
- 按契约校验方法、请求、响应、错误结构和权限。集成测试用真实关系库，金额、账期、幂等与跨账本用例要有断言。
- 给出已实现的网页、内部操作和 MCP 工具对照表，逐条标注未完成测试。不得将文档示例校验当作后端已通过验收。

本包不指定 Go Web 框架或具体数据库托管服务。项目示例采用上海时区和人民币。对外只开放网页 API 及授权后的 MCP，内网操作与私有账户数据不得暴露。

## 联调落地记录（2026-12-18）

### 本机运行方式（无需 Docker）

本机 Docker Desktop 服务无权限启动、MySQL root 口令未知，改用便携 PostgreSQL 16（Windows 二进制解压在 `.cache/pg/`，数据在 `.cache/pg/data`，仅监听 `127.0.0.1:55432`，trust 认证，仅限本机开发）。

| 组件 | 启动命令（`backend/` 目录） | 说明 |
| --- | --- | --- |
| 建库 + 迁移 | `ST_DB_DSN='postgres://postgres@127.0.0.1:55432/swifttally?sslmode=disable' go run ./cmd/migrate` | 目标库不存在会自动创建；已应用版本记在 `schema_migrations` |
| API | `go run ./cmd/api`，环境同上，另加 `ST_SECURE_COOKIE=false`、`ST_PUBLIC_ADDR=127.0.0.1:8080`、`ST_INTERNAL_ADDR=127.0.0.1:8081`、`ST_STORAGE_ROOT=../.cache/storage`、`ST_STORAGE_SECRET=devsecret`、`ST_STORAGE_BASE_URL=http://127.0.0.1:8080/storage` | 使用邮箱和密码注册或登录，需应用 0005 迁移 |
| Worker | `ST_WORKER_TICK=2s go run ./cmd/worker`（其余同 API） | 处理导出（CSV）与计划任务；`ST_WORKER_TICK` 可缩短轮询间隔，缺省 1 分钟 |
| 前端 | `SWIFTTALLY_API=http://127.0.0.1:8080 npx next dev -H 127.0.0.1 -p 3000`（`next.config.ts` 把 `/api/v1` 与 `/storage` 代理到后端） | 浏览器打开 `http://127.0.0.1:3000` |

`.cache/` 与 `backend/bin/` 已被版本忽略，不提交二进制与数据库文件。

### 迁移新增

- `0005_password_auth.sql` 在 users 上增加密码哈希、登录失败计数和锁定截止时间。旧账号的密码初始化见[运行说明](../README.md)。

- `0002_outbox_delivered_at.sql`：`outbox` 表补 `delivered_at` 列。Worker 投递事件后写回时间，原表缺列导致每次投递报 `column "delivered_at" does not exist`，重试永不停止。
- `0003_limit_events_dedupe_full.sql`：`limit_events_dedupe` 从部分唯一索引改为完整唯一索引。原部分索引无法被 `ON CONFLICT (book_id, revision_id, kind)` 推断，信用卡消费与贷款还款全部 503「占用额度失败」。
- `0004_month_stats_version.sql`：`month_stats` 补 `version` 列，`PUT /reports/coverage/{month}` 的版本 upsert 才可执行。

### 修复的后端契约缺陷（均由 `tools/it-api.mjs` 联测发现）

| 位置 | 缺陷 | 修复 |
| --- | --- | --- |
| `internal/storage/storage.go` | `path` 禁止键中出现 `/`，附件 `att/<book>/<id>`、导出 `export/<book>/<id>` 一律 `invalid key`；`Put` 也不建父目录 | 允许分层键，经 `path.Clean` 后校验仍在 root 内；`Put` 先 `MkdirAll` 父目录 |
| `cmd/worker/main.go` | 轮询间隔硬编码 1 分钟，联调/测试无法等 | 支持 `ST_WORKER_TICK`（最短 200ms），缺省仍 1 分钟 |
| `internal/service/entries.go`（写分摊） | `splits.member_id` 有外键指向 `members(book_id,id)`，但 `GET /books` 返回的成员 id 是**用户身份 id**，客户端无从得知成员行 id，任何带分摊的流水 503「写分摊失败」 | 新增 `resolveMemberID`：写分账时同时接受成员行 id 与用户 id，统一归一为成员行 id |
| `internal/httpapi/handlers_entries.go`（读分摊） | 只回成员行 id，前端按登录用户 id 匹配不到 | 分摊行额外回 `member_user_id` |
| `internal/httpapi/handlers_shared.go`（发起结算） | `to_member_id/from_member_id` 比对成员行 id，客户端传用户 id 时方向误报 | 先归一两种 id 再比对 |
| `internal/httpapi/handlers_shared.go`（`/balances` 与 `currentPayable`） | 已确认结算的符号写反：收款方确认到账后净应收反而增加（重复应收），付款方净欠也增加 | 净额改为 `paid - share + sent - received`；`/balances` 每行附 `user_id` |
| `internal/httpapi/handlers_assistant.go`（草稿视图） | 有缺项时不返回 `data`，而 `PUT /drafts/{id}` 要求整份 `data` 才能补齐——缺项草稿永远补不上 | 缺项时也返回已解析的 `data`，`missing` 照常列出、确认仍拦截 |
| `internal/httpapi/handlers_debt.go`（三处试算预览） | `source_version` 硬编码为 1，账户/贷款版本一旦递增，激活必报 409 `STALE_PREVIEW` | 返回账户（分期/贷款）或贷款合约（改期）的真实当前版本 |

### 前端新增对接

- `lib/api.ts`：补 `assistant`、`drafts`、`imports`、`exportsApi`、`attachments` 命名空间；修正 `Balances`（后端是 `balances[]` + `sum_minor`，非 `members`）、`Settlement.created_at`、`invitePartner` 返回 `code`、`Entry.splits[].member_user_id`、`ImportBatch.state`。
- `lib/remote.ts`：`loadBook` 拉取服务端 occurrences，映射到 `Rule.adjust` 与 `skipped`（`lib/ledger.ts` 的 `occurrences()` 优先采用），并记录 occurrence id/version；共同本从 `/balances` 取得成员行 id 与 `basis_seq`；分摊按 `member_user_id` 匹配当前用户；结算记录携带 `id/version`。
- `components/Reports.tsx`：账单「关联已有支出」「跳过本次」走 `POST /occurrences/{id}/match|skip`；`Editor.tsx` 保存「记录实际缴费」后自动关联本期 occurrence。
- `components/More.tsx`：新建情侣本改走 `POST /books(kind=pair)` + `POST /invites` 并展示一次性邀请码；新增「用邀请码加入」（预览 → 接受）；退出共同本走 `POST /leave` 并刷新会话；结算提议/已转/确认到账/取消按角色对接 `/settlements`；消息中心展示并处理服务端审批（配对/授权/计划）与未读通知。
- `components/Assistant.tsx`：对话走 `POST /assistant/messages`，草稿列表走 `GET /drafts`，缺项草稿可在页面选账户/分类补齐后 `PUT` + `confirm` 入账（确认前不入账）。
- `components/Csv.tsx`：服务端预检（`POST /imports/preview`）、提交（`/commit`，ready 行 keep，其余 skip）、撤回最近一批（`GET` 取版本后 `/rollback`）；修正 `ImportBatch` 字段名。

### 尚未在网页端单独暴露（接口与测试已就绪）

- 账单日规则/信用卡账单/分期/贷款/应还清单：后端接口全部可用（见 `tools/it-api.mjs` 断言），网页原型无这些页面，尚未加界面。
- 文件附件（图片上传/下载）、导出任务（CSV 走 Worker 生成）与存钱试算/自动计划（`/plans/*`）同样是接口已通、网页尚无入口；`Adopt`/计划步骤当前前后端组合尚未覆盖。

### 测试入口

| 命令 | 覆盖 |
| --- | --- |
| `npm test` | 9 个前端纯逻辑用例全过 |
| `node tools/it-api.mjs` | 157 条接口断言全过：会话/偏好、账本/分类/账户（含信用/房贷）、账单日与账单、流水修订/退款/报销/作废/恢复/转账、模板、预算、周期账单 occurrence 生成→关联→跳过、报表与月均与覆盖、目标与储备、分期与贷款（试算→激活→改期）、导入预览→提交→撤回、附件上传三段式、导出任务与下载、助手对话→草稿补齐→确认入账、通知/变更/审计/连接、两个账号共同本配对审批/分摊/往来净额/结算三方流转/争议/退出与归档、越权与缺 CSRF 拒绝 |
| `node tools/e2e-remote.mjs` | 浏览器 390×844：登录→自动建本→记账→刷新→后端仅一笔→更正→作废→建账户→设预算→退出，无 console error |
| `node tools/e2e-remote2.mjs` | 浏览器：打开助手开关→对话生成草稿（确认前不入账）→补齐账户/分类→确认入账 3200 分且草稿 posted→分析/消息中心/一起页渲染，无 console error |
| `node tools/probe.mjs --print` | 打印各接口真实响应形状，便于继续写对接代码 |
