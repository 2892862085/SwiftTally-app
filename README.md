# 爪爪记账 · SwiftTally

开发快照 **V0.0.1bate**

SwiftTally 使用 Next.js、React 和 TypeScript 提供中文网页，Go API 管理账号和账务，PostgreSQL 保存数据。金额以人民币分计算，日期按上海时区显示。

## 注册和登录

打开[首页](http://127.0.0.1:3000)，选择「注册账号」，填写邮箱、密码和确认密码。密码长度为 8 至 128 个字符。注册后自动登录，创建个人本、日常钱包和常用分类，初始流水为空。邮箱用于登录，当前没有邮箱验证或邮件找回密码功能。

- 刷新页面时通过 `GET /api/v1/session` 恢复会话。未登录访问业务地址会先显示登录页，登录后可继续访问原页面。
- 服务端设置有效期为 30 天的 HttpOnly 会话 Cookie。连续输错密码 5 次后，该账号暂停登录 10 分钟。
- 在设置中退出登录会撤销当前会话。未提交的手记草稿按账号和账本暂存在当前标签页，会话过期后可用原账号恢复。主动退出会清除本页的手记草稿。
- 旧版浏览器账本保留在原站点存储中，网页不再读取或自动上传。旧版已导出的流水可通过「导入 CSV」预检和提交。

## 本地运行

使用 Node.js 24、npm、Go 1.27 和 PostgreSQL 16。下面的命令使用 PowerShell，在项目根目录运行。将数据库地址换成开发环境实际的连接串。

### 启动 API

```powershell
Set-Location backend
$env:ST_DB_DSN = 'postgres://user:password@127.0.0.1:5432/swifttally?sslmode=disable'
$env:ST_PUBLIC_ADDR = '127.0.0.1:8080'
$env:ST_SECURE_COOKIE = 'false'
go run ./cmd/migrate
go run ./cmd/api
```

迁移命令适用于新库和已有 `schema_migrations` 记录的数据库。在手工导入过 0001 至 0004 且没有迁移记录的旧库中，直接执行 [0005_password_auth.sql](backend/migrations/0005_password_auth.sql)，避免重跑建表脚本。仅在本地 HTTP 开发环境关闭 Secure Cookie。生产环境应使用 HTTPS、同源代理和默认的 Secure Cookie。

### 启动网页

在另一个终端的项目根目录运行以下命令。

```powershell
npm ci
npm run dev -- -H 127.0.0.1 -p 3000
```

默认通过 Next.js 转发到 `http://127.0.0.1:8080`。如果 API 在其他地址，请在启动或构建网页前设置 `SWIFTTALLY_API`。点击猫头像进入设置，点击账本名称切换个人本与情侣本。桌面端可按 N 记账。

### 迁移旧验证码账号

旧账号没有密码，使用相同邮箱注册不会接管原账本。管理员核实账号归属后，可在已设置 `ST_DB_DSN` 的 `backend` 目录执行以下命令，使用 PowerShell 7 输入初始密码。

```powershell
Read-Host '初始密码' -MaskInput | go run ./cmd/init-password -email 'user@example.com'
```

该工具仅接受从未设置密码的账号，设置成功后会撤销该账号的旧会话，并保留原账本。

## 验证

```powershell
npm test
npm run typecheck
npm run build
go -C backend test ./...
npm run test:e2e
```

Playwright 使用真实的 API 注册测试账号并写入测试流水，请使用独立测试库。默认使用本机 Chrome 并在 3000 端口启动或复用网页。可通过 `BROWSER_CHANNEL=msedge` 使用 Edge，通过 `E2E_PORT` 指定端口。设置 `E2E_PRODUCTION=1` 时使用已构建的网页。

## 接口与账务

[开发交接说明](contracts/README.md) · [完整接口目录和字段](contracts/API.md) · [OpenAPI 3.1](contracts/openapi.yaml) · [MCP 工具](contracts/mcp-tools.json) · [请求和响应示例](contracts/examples.json) · [验收映射](contracts/acceptance.md)

- `lib/api.ts` 处理同源请求、会话和防伪令牌，`lib/remote.ts` 负责账本、账户、分类和流水映射。
- `lib/ledger.ts` 负责金额、分摊和月度汇总。`lib/csv.ts` 负责文件解析与字段映射，服务端处理预检、提交和撤回。
- `lib/forecast.ts` 按手填的未来收支做存钱试算，网页中的试算计划只保留在当前页面，刷新后需重新试算。

[旧版 Go 后端冒烟记录](https://github.com/2892862085/SwiftTally-app/blob/d0a3d553953068611dd59086313751067855c496/README.md) 保留早期验证码和幂等验证的历史结果。当前环境请使用上面的迁移命令和邮箱密码登录流程。
