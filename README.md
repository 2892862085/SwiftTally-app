# 爪爪记账 · SwiftTally

根据 Obsidian 知识库中的 SwiftTally 设计与验算样例实现的响应式 Web 前端。使用 Next.js、React、TypeScript、Tailwind CSS 和 Phosphor Icons。界面为中文，金额以人民币分计算，日期按上海时区显示。

## 下一版设计与当前原型

本文下方的启动命令和实现范围针对当前本机原型。Obsidian 知识库 `SwiftTally` 目录的新版设计采用前后端分离，Vue 3 独立构建，Go 提供 API、MCP 与后台任务，Redis 缓存，主库在 PostgreSQL 与 MySQL 中选择一个。

新设计涵盖随流水保存自定义分类、三类账户、账单与分期、还款恢复额度、房贷车贷的月度和年度统计，以及按月均消费自动更新存钱计划。参见笔记 02、09–11、13–15。这些是待实现的功能，当前本机原型仍按下文运行。

## 统一 API 文档与后端交接

[开发交接说明](contracts/README.md) · [完整接口目录和字段](contracts/API.md) · [OpenAPI 3.1](contracts/openapi.yaml) · [MCP 工具](contracts/mcp-tools.json) · [请求和响应示例](contracts/examples.json) · [验收映射](contracts/acceptance.md)

[后端交接包](docs/SwiftTally-backend-handoff.zip) 包含上述契约与配套业务笔记。交接包是设计基线；仓库内的 Go 后端启动方式见下文。

## Go 后端：本地启动与冒烟验证

Go API 和 Worker 的源码位于 `backend/`。以下步骤只启动 API，用于独立测试；Next.js 原型仍使用浏览器本地存储，不会自动连接此 API。

准备 Go 1.27.0 和本机 PostgreSQL。用有建库权限的本机角色创建一个全新的测试库，将下面 DSN 中的角色、密码和端口替换为本机值。不要对已有账务库运行初始迁移。

```bash
# 在仓库根目录执行
export ST_DB_DRIVER=postgres
export ST_DB_DSN='postgres://dev:dev_password@127.0.0.1:5432/swifttally_smoke?sslmode=disable'
createdb --maintenance-db="${ST_DB_DSN%/*}/postgres?sslmode=disable" swifttally_smoke
psql "$ST_DB_DSN" -v ON_ERROR_STOP=1 -f backend/migrations/0001_init.sql

cd backend
go test ./...
ST_PUBLIC_ADDR=127.0.0.1:18080 ST_INTERNAL_ADDR=127.0.0.1:18081 \
  ST_SECURE_COOKIE=false go run ./cmd/api
```

仅在本机 HTTP 测试时关闭 Secure Cookie。开发版验证码会写入 API 终端，不会发送真实邮件；请使用 `example.com` 测试邮箱。此流程不需要启动 Worker 或配置附件存储。

按 [验收映射](contracts/acceptance.md) 的 T15 验证：调用 `POST /api/v1/auth/challenges` 获取 `challenge_id`，把终端验证码提交到 `POST /api/v1/auth/verify`。保留会话 Cookie；后续写请求带 `X-CSRF-Token` 和 `Idempotency-Key`。在返回的 `default_book_id` 下创建 100 元期初余额的普通账户，选用默认「餐饮」分类，提交 26 元支出，再用同一幂等键和相同请求正文重发三次。通过标准是四次返回同一流水 ID、账本仅一条流水、余额为 74 元。

**实测（Go 1.27.0、PostgreSQL 19.0 beta）**：初始迁移、`go test ./...`、验证码登录均通过。测试账户创建时需显式传入 `limit_minor: 0`、`outstanding_minor: 0`、`frozen_minor: 0` 和 `revolving: false`，否则省略字段可能触发数据库非空约束。首次记账和三次重发均返回 `409 IN_PROGRESS`；流水仍为 0 条，余额仍为 100 元。因此 T15 未通过，不能把「没有扣款」当作「只扣了一次」。

## 本地运行（前端原型）

开发环境使用 Node.js 24 和 npm 11。

```powershell
npm ci
npm run dev -- -H 127.0.0.1 -p 3000
```

打开 [首页](http://127.0.0.1:3000)。桌面按 `N` 记账，长按记账按钮可以选模板。点击猫头像打开设置，点击账本名切换个人本与情侣本。移动端使用底栏导航。

- 首次打开首页进入可重置的演示副本，演示日固定在 2026 年 12 月 17 日。初始样例保持不变，编辑仅影响此浏览器的副本。
- 从 [开始记账](http://127.0.0.1:3000/start) 建立独立本机账本，日期跟随上海时间。点击「看看样例」可返回演示环境。
- 两个环境各自使用 localStorage，未完成的手记暂存在当前标签页的 sessionStorage。存储按站点来源区分，切换主机名或端口会进入不同的存储空间。清理站点数据前先在设置导出。
- 本机版没有身份验证和加密存储。同一浏览器配置的使用者能看到数据，仅用于本地体验。请使用合成数据。

## 页面与验算

| 入口 | 操作 | 预期结果 |
| --- | --- | --- |
| [个人首页](http://127.0.0.1:3000/b/personal) | 在演示本查看预算、待缴和今日流水 | 已用 3,341.60，剩余 1,458.40，日均可安排 69.22 |
| [流水](http://127.0.0.1:3000/b/personal/entries) | 将午饭从 26 改为 28，随后恢复历史版本 | 钱包从 556 变为 554，恢复后为 556 |
| [账户](http://127.0.0.1:3000/b/personal/accounts) | 查看工资卡、钱包和信用卡 | 三账户净额合计 7,258.40 |
| [预算](http://127.0.0.1:3000/b/personal/budget) | 电费先付 200 | 预留从 420 降为 220 |
| [目标](http://127.0.0.1:3000/b/personal/goals) | 换台新电脑 → 存钱试算 → 调整 | 独立样本三档首期留 450、700、900，首期额外支出改为 1,850 后上限为 400 |
| [情侣账本](http://127.0.0.1:3000/b/pair/together) | 从演示本发起结算，逐步确认后将晚饭再退 10 | 初始应收 34，结清后再退款应付 5 |
| [分析](http://127.0.0.1:3000/b/personal/insights) | 选择分类、日期或未来现金变动 | 可查看关联流水，开销试算不写入预算 |
| [问栗子](http://127.0.0.1:3000/b/personal/assistant) | 输入「昨晚奶茶 16，夜宵 32」 | 两行草稿，确认前不记账 |
| [设置](http://127.0.0.1:3000/settings) | 重导 [原始样例 CSV](public/sample.csv) 到未改动的演示本 | 10 条重复，0 条新增 |

## 验证

```powershell
npm test
npm run typecheck
npm run build
npm run test:e2e
```

Playwright 默认使用本机 Chrome，在 3000 端口启动或复用开发服务。可通过环境变量 `BROWSER_CHANNEL=msedge` 使用已安装的 Edge。自动化测试使用独立浏览器上下文。

## 实现范围

- `lib/ledger.ts` 负责金额、账务版本、转账、退款、分摊、往来、目标预留和月度汇总。每次本机提交先在副本上运行校验，通过后整体写入。页面版本过旧时提示刷新。
- `lib/csv.ts` 处理通用 CSV 映射、预览、重复识别与批次回退。导入不包含期初、预算和周期账单。新建账户的期初保持未知，需自行核对。
- `lib/forecast.ts` 处理发薪日期、三档试算与逐期余额。每期假设发薪后再发生支出，最低点取下个发薪日前一天。电脑样例使用独立参数，新目标使用手填假设。未来 30 天现金图仅扣除已登记待缴项。
- `components/App.tsx` 管理前端路由和本机状态。双人角色、确认与结算在同一设备演练。栗子按本地关键词解析常见句式，写入前需核对。
- 此前端原型未接入真实邮箱登录、双人邀请与权限、数据库与跨设备同步、附件服务、系统推送、外部模型或 MCP 服务。没有资金代扣或划拨。完整的逐日多目标预测、私账与共同扣款关联、离线同步队列和异常恢复仍需后续实现。
