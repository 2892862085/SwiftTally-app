# 账号、注册、分类、AI 与 MCP

本页记录 0.2.3-bata 的 Next.js 与 Go 实现。网页接口以 `/api/v1` 开头。需要登录的写操作沿用会话 Cookie、`X-CSRF-Token` 和随机 `Idempotency-Key`。对版本有要求的设置请先读取最新内容。公共注册接口由服务端读取站点策略，网页上的开关只决定显示方式。

## 部署

1. 使用 [Compose 部署说明](../README.md) 启动服务。新库和有迁移记录的旧库会自动执行 [迁移](../backend/migrations)，当前最新为 0012。手工建库且没有迁移记录时，先确认结构并按序补齐缺少的脚本。
2. 生产环境为所有 API 实例配置同一份随机 `ST_SETTINGS_KEY`，长度至少 32 字节。单机未配置时在操作系统的用户配置目录自动生成 `SwiftTally/settings.key`。随部署安全备份，禁止提交到仓库。遗失后需重新填写服务凭据。数据库只存加密后的 AI、SMTP、Turnstile 私密配置。
3. 需要外网安装时将 `ST_PUBLIC_URL` 设置为站点 HTTPS 源，例如 `https://tally.example.com`。同源转发 `/api/v1/` 和 `/mcp`。反向代理应覆盖可信的 Host、协议和来源地址，避免记录 Authorization、安装文件路径和正文。内网监听器保持私有。仅本机运行时，外部设备无法通过 127.0.0.1 下载。
4. 默认禁止访问本机和私网的模型与 SMTP 服务。开发环境可临时设置 `ST_ALLOW_LOCAL_SERVICES=true` 测试回环服务。测试邮箱使用 local 模式，无认证。生产邮件使用 TLS 或 STARTTLS。生产部署应保持 Secure Cookie。

## 账号和注册

| 操作 | 约束与结果 |
| --- | --- |
| GET `/auth/signup` | 返回 email、picture、picture_type 和公开 site_key。邮箱验证和 Turnstile 初始关闭。 |
| GET `/auth/puzzle` | 返回 id、type 和 image（PNG 数据 URL）。服务端保存与题目、模式和配置版本绑定的 HMAC 摘要。3 分钟内有效，答错或答对都会消耗该题。 |
| POST `/auth/code` | 提交 email、puzzle 和字符串 answer。启用图片验证时先检查答案，邮件验证码为 6 位，有效 10 分钟，最多尝试 5 次。 |
| POST `/auth/cooldown` | 提交 email，返回剩余秒数 retry_after。同一邮箱忽略大小写，默认冷却 60 秒。发信前由数据库占用时段，重复请求返回 429。 |
| POST `/auth/register` | 提交 email、password，可选 display_name。按策略附加 code 和 turnstile。首个成功提交的注册事务分配管理员权限并保存初始化状态。失败回滚不占名额，后续注册均为普通用户。升级保留已有角色。 |
| POST `/auth/login` | 邮箱和密码登录，记录最近登录时间、IP 和浏览器。 |
| GET `/session` | 恢复登录状态，返回当前 expires_at。读取操作不延长登录。 |
| POST `/session/activity` | 由用户交互触发，携带 CSRF 和幂等键。更新服务端到期时间和 HttpOnly Cookie，并返回 expires_at。过期后返回 401，无法续期。 |
| PATCH `/me/profile` | display_name 为 1 至 24 字符。更新用户名时同步更新默认个人账本，personal_book_name 返回本次同步的新名称。自定义账本、情侣账本与登录邮箱不变。 |
| GET / PUT `/admin/signup` | 仅管理员。编辑 SMTP、邮箱验证、图片验证、同邮箱冷却和 Turnstile。需带 version。密码和私密密钥只可替换，留空保留原服务凭据。 |
| GET `/admin/users`、PATCH `/admin/users/{id}` | 仅管理员。可改 email、password、banned。无需邮箱验证。变更撤销旧会话、MCP 连接和待下载文件。禁止封禁自己。 |

### 每日邮件备份

仅管理员可用，SMTP 与注册验证共用，启用互相独立。所有时间按北京时间调度。备份由 API 的后台任务负责，实例间用 PostgreSQL 行更新领取任务。

- `GET /admin/backup` 返回 enabled、recipient、send_at、version、smtp_ready、next_run_at、last_attempt_at、last_sent_at、last_error、running 和 attempts。传输时间戳使用 RFC 3339。
- `PUT /admin/backup` 提交 enabled、recipient、send_at 和 version。send_at 使用 24 小时制 HH:mm。默认关闭，预设 03:00。保存新配置后从下一个指定时间开始。
- `POST /admin/backup/send` 提交 version，将已启用的配置加入队列，60 秒内不重复发送。队列只使用已保存的收件人，邮件服务器接受后记录成功。自动任务每 15 秒检查一次，失败后间隔 15 分钟再试，每轮至多三次。
- 附件为 age 加密的 ZIP，包含 pg_dump 自定义格式的数据库快照和已就绪的附件。加密口令来自部署环境。恢复和大小限制见 [邮件备份](../README.md#每日邮件备份)。

### 登录与用户管理

- 网页在用户操作时上报活动，同一标签页每 15 秒至多一次。连续 30 分钟无操作需重新登录，单次登录最长 30 天。后台轮询和读会话不续期。多个标签页共享续期时间。服务端始终检查有效期，参见 [OWASP 会话过期说明](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html#session-expiration)。
- 用户管理列表及详情展示最近登录时间、登录 IP 和浏览器。管理员自己还可查看 current_connection 的当前连接信息。功能上线前的登录时间可以从会话创建时间恢复，历史 IP 与浏览器缺失时显示未记录。反向代理需正确覆盖 X-Forwarded-For，API 只接受来自本机代理的最后一段 IP。

### 图形验证码

`GET /admin/puzzle?type=normal` 仅供管理员预览，返回 type 和 image。预览没有可用于发信的题目 ID。`PUT /admin/signup` 的 picture 控制开关，picture_type 选择模式。旧设置默认 normal，切换后旧题失效。

| picture_type | 后台显示 | 用户如何作答 |
| --- | --- | --- |
| normal | 普通 | 4 位字母或数字，不区分大小写 |
| arithmetic | 算术 | 两个数字的加、减或乘，填非负整数结果 |
| chinese | 中文 | 依次输入图中 3 个汉字 |

API 内嵌 [EasyCaptcha](https://github.com/ele-admin/EasyCaptcha) 1.6.2，按需启动本机 Java 进程，空闲两分钟退出。使用 [JDK 的源码文件启动模式](https://docs.oracle.com/en/java/javase/11/tools/java.html)，服务器需有 JDK 11+ 和字体支持。中文模式需简体中文字体，Linux 可安装 Noto Sans CJK SC。启用前会检查能否出图，生成失败时不跳过验证。

### Turnstile

配置 [Cloudflare Turnstile](https://developers.cloudflare.com/turnstile/get-started/server-side-validation/) 后开启开关。注册时服务端向 Siteverify 校验返回结果、站点主机和 register 操作。前端未通过、服务不可用或返回不符时不创建账号。

## 模型

`GET /me/ai` 返回当前端点、models、active、has_key、version 和已保存的端点列表 presets。`PUT /me/ai` 提交 endpoint、models、active、version 和可选 key。首次使用每个端点需填写密钥，之后可直接切换。删除当前模型会改用列表中的第一项，删除最后一项后回到本地规则。

`POST /me/ai/models` 接收相同参数，用提供商的 `GET /models` 更新并保存列表。预设包括 [DeepSeek](https://api-docs.deepseek.com/api/list-models/)、MiniMax 国内与国际端点。自定义服务需兼容 OpenAI 对话接口。若服务不支持模型发现，可手动添加模型 ID。开启栗子助手后，个人本的模型请求发送当前问题和相关汇总。规则记账及共同账本留在站内。远程答复只作文本显示。

## 分类

在记账页展开「更多」手输新分类。自动创建的分类在最后一条有效引用消失后从选择器隐藏，保留历史流水。手动编辑、创建或导入后持久保留，可停用和恢复。

分类管理支持多选导出。以下为可导入的 JSON 文件。

```json
{
  "version": 1,
  "categories": [
    { "name": "宠物", "kind": "expense", "icon": { "type": "builtin", "id": "paw" } },
    { "name": "零用钱", "kind": "income", "icon": { "type": "svg", "svg": "" } }
  ]
}
```

空图标、空 SVG 使用首个内置图标 paw。SVG 保留完整静态源码，只允许 iconfont 风格的 svg 和 path，最大 64 KiB。PNG 使用 `{"type":"png","png":"data:image/png;base64,…"}`，上限 256 KiB 和 1024 × 1024 像素。网页转换为内置标识、`svg:` 源码或 PNG 数据后，提交 `POST /books/{id}/category-import` 的 items 数组。每批 1 至 500 项，请求上限 16 MiB。按方向和规范化名称合并，校验失败整批取消。

## MCP

- `GET /me/agents` 查看连接、账本、工具和到期时间。`POST /me/agents` 提交 name、book、write、tools、hours，时效可选 1、24、168、720、2160、8760 小时。`DELETE /me/agents/{id}` 撤销连接。
- 创建结果包含随机安装 URL、SHA-256 摘要和 expires。`GET /install/{随机名}.md` 无需网页会话，5 分钟内仅能成功下载一次。密钥在安装文档内，网页只显示一句安装提示。下载地址同样需保密。自签名证书例外只针对该次下载，核对摘要后再读取。客户端将密钥存入私密凭据区，禁止回显。
- [工具定义](mcp-tools.json) 列出 10 项工具。客户端使用 `POST /mcp`、Bearer 密钥和 JSON-RPC，依次调用 initialize、notifications/initialized、tools/list 和 tools/call。缺少或无效密钥返回 401，已撤销、过期或尚未完成授权的连接被拒绝。每次请求检查用户和账本状态、工具选择、读写模式和授权范围。
- 默认开放授权账本、记账选项、收支汇总、预算、草稿和草稿状态。只读模式禁用起草和直接记账。流水明细、目标、试算和直接记账默认关闭。共用账本需另一成员同意，禁止直接入账。
- 记账金额用分，时间用带时区的 RFC 3339。每笔操作独立生成 request_id，重试保持原值和内容。entry_prepare 创建 15 分钟草稿，可在「设置 → MCP 连接 → 查看记账草稿」确认。entry_record 仅在个人本显式授权时立即入账。网页管理能力和服务凭据不作为 MCP 工具提供。
