# SwiftTally 统一 API 接口文档

**基础契约 1.0.0**　·　当前 Next.js 和 Go 版的注册、用户管理、分类、AI 与 10 个 MCP 工具详见[设置与接入](settings.md)。早期设计与本页增补冲突时以增补为准。

## 使用方式

1. 按业务在下面的目录跳转，或搜索接口的唯一英文名。每行定义方法、路径、使用者、作用、参数、成功结果及特殊错误。
2. 路径列中的 `B` 等于 `/api/v1/books/{book_id}`。例如 `POST B/entries` 实际请求为 `POST /api/v1/books/book_personal/entries`。花括号都替换成真实 ID，不能把大写 B 发给服务端。
3. 表格里的“体”对应 JSON 请求体，“查”对应查询字符串，“版本”表示强制带 `If-Match`。类型名称可在本文末尾的字段字典搜索。未列请求体时不发空对象。字段名后带 `?` 可省略，其他基础字段必填。条件必填和互斥规则见业务说明与 Schema。
4. 工程目录 `contracts/openapi.yaml` 保存完整 HTTP 路径、参数、类型、枚举与响应。`contracts/mcp-tools.json` 保存外部工具的输入输出 Schema 和权限。`contracts/examples.json` 包含 20 组 HTTP 样例和 1 组 JSON-RPC 样例。不得用原型里的 localStorage 字段代替这些契约。

### 按模块查找

- [登录与偏好](#登录与偏好)　7 个操作，阶段 A
- [账本与成员](#账本与成员)　14 个操作，阶段 A/C
- [分类与账户](#分类与账户)　13 个操作，阶段 A
- [流水与往来](#流水与往来)　13 个操作，阶段 A/C
- [账单、分期与贷款](#账单分期与贷款)　19 个操作，阶段 A
- [预算、日历与报表](#预算日历与报表)　12 个操作，阶段 B
- [共同账本与结算](#共同账本与结算)　12 个操作，阶段 C
- [目标与贡献](#目标与贡献)　9 个操作，阶段 B/C
- [存钱试算与自动计划](#存钱试算与自动计划)　10 个操作，阶段 D
- [月度任务专用](#月度任务专用)　3 个操作，阶段 D
- [导入、附件与导出](#导入附件与导出)　11 个操作，阶段 A/C
- [助手、草稿与授权](#助手草稿与授权)　15 个操作，阶段 D
- [通知与同步](#通知与同步)　4 个操作，阶段 A

- [外部 MCP 工具](#外部-mcp-工具)　每个工具的参数、授权和返回字段
- [联调顺序](#联调顺序)　前后端按步骤联测
- [请求示例](#请求示例)　包含成功、待审批和失败分支
- [字段字典](#字段字典)　按类型名排序

## 所有接口共用的规则

**服务边界**　Vue 请求 `/api/v1`。只有 Go Worker 的受限工具适配器可以访问 `/internal/v1`。外部 Agent 单独走 `/mcp`，不允许拿其令牌确认网页草稿。部署时将标有 `x-internal: true` 的 3 个操作从公网路由和对外文档排除。静态路径如 `/plans/automation`、`/plans/runs` 优先于动态 `/plans/{plan_id}`。前端页面 `/b/...` 不是 API 地址。

| 权限标记 | 服务端必须验证 |
| --- | --- |
| 公开 | 限注册和登录。核对请求来源，连续输错 5 次密码后暂停登录 10 分钟 |
| 本人 | 有效站内会话，用户资料、消息、连接、归档只属于当前用户 |
| 成员 | 当前账本有效成员且资源属于该本。本人草稿、模板、对话再检验所有者 |
| 个人 | 个人本所有者，贷款、现金、私人关联与附件仅本人访问 |
| 共同 | 已配对共同本成员，并核对付款人、收款人等动作角色 |
| 邀请人 / 审核人 | 仅指定发起人或审核人。禁止代签、过期确认和自批 |
| 内部 | 校验服务受众、运行编号、用户授权版本、时限及本次可调用操作 |

### 身份和请求头

- 注册或登录成功后获取会话。由服务端设置 `st_session` Cookie，启用 Secure、HttpOnly、SameSite=Lax。站内请求携带会话，变更附 `X-CSRF-Token`，值取自登录响应或 `getSession`。校验来源。公开登录不要求已有会话。内部委托使用专用 Bearer，不接收浏览器 Cookie。
- JSON 使用 UTF-8 和 `Content-Type: application/json`。成功响应直接返回指定对象，无额外 data 外层。二进制下载使用 `application/octet-stream`。所有错误是同一 Error 结构。服务端生成跟踪编号，响应头 `X-Request-ID` 与错误体 request_id 对应。
- 所有非 GET 的 HTTP 操作都带 `Idempotency-Key`，8–96 位英文字母、数字、下划线或短横线。建议随机 UUID。注册和登录只校验键的格式，重复注册由邮箱唯一约束拦截。此规则不适用于第三方存储的签名 URL 和独立的 MCP 协议。
- 对标“版本”的操作附 `If-Match: "3"`，使用被改对象的 version。可覆盖配置第一次写入使用 `"0"`。审批用审批版本，分配还款用各期 expected_version，贷款与分期激活用快照 source_version。切勿把 book_seq 当成所有对象的版本。
- 幂等键按调用主体、连接、账本隔离，同范围内不得跨方法或资源复用。服务端先鉴权，再比较请求方法、路径、查询、版本及规范化正文的摘要。相同键同内容重放原状态码和回执，先于版本冲突判断。不同内容返回 409 KEY_REUSED。并发执行中可返回 409 IN_PROGRESS。命令结果至少保留 30 天，离线超窗先人工核对。密码和会话凭证不得进入日志。

### 数据、分页与事务

| 约定 | 固定口径 |
| --- | --- |
| 金额 | CNY，所有 `*_minor` 为分。1 元等于 100。单笔金额为正，方向由 kind 决定，余额与变化量可负。Go 用 int64，JSON 整数限定安全范围。单笔超范围返回 422 AMOUNT_OUT_OF_RANGE。仅 Schema 明确支持字符串的汇总字段在超范围时用十进制整数字符串返回，禁止截断 |
| 时间 | 时间戳按 RFC 3339 带偏移，数据库存 UTC。日期 YYYY-MM-DD，月份 YYYY-MM，按账本时区划日。from 含当天，to 不含当天。月末短月取实际最后一日 |
| 利率 | 年利率小数文本，6% 传 `"0.06"`。期限用月，逐期利息四舍五入到分，末期本金补差额 |
| 列表 | `limit` 默认 30，最大 100。服务端返回 `items` 和可选 `next_cursor`，末页省略游标。游标绑定当前筛选、身份与账本。流水按 occurred_at、id 降序，其余按业务日期、id 稳定排序 |
| 输入 | 未声明字段拒绝。可选字段缺省与数字 0 含义不同，未知余额省略，不传 null。PATCH 只变提交字段，PUT 全量替换。分页以外数组默认不超过 500 项 |
| 数据范围 | 以身份和路径中的 book_id 授权。关联的账户、分类、期次与目标须属同本，个人映射另验两本权限。共同响应不含私人余额、扣款账号、合同、成员私聊与私人附件 |
| 提交 | 同一主库事务中核验版本，锁定账户、原单、期次与目标，写流水及关联影响、幂等结果、book_seq、审计和通知事件。事务提交后刷新 Redis。导入按行隔离。Redis 失效时可回源，不可用缓存决定金额 |
| 状态 | 200 完成，201 新建，202 已受理或待审批。审批返回 Approval，不影响账务。批准后重读提案关联对象和 changes。草稿 pending_review、待到账和已提议都不能显示已结清 |

### 错误处理

```json
{
  "code": "REPAYMENT_MISMATCH",
  "message": "实付与分期分配合计不一致",
  "request_id": "req_demo_2027",
  "fields": [{"field": "/allocations", "code": "SUM_MISMATCH", "message": "请核对各期本金与费用。"}]
}
```

| HTTP | 常见业务码 | 前端动作 |
| --- | --- | --- |
| 400 | MALFORMED | 核对必填请求头、JSON 结构及参数格式 |
| 401 | SESSION_EXPIRED、INVALID_CREDENTIALS | 重新验证身份，保留未提交内容 |
| 403 / 404 | SCOPE_DENIED、CONSENT_REVOKED / NOT_VISIBLE | 停止请求，清理失权数据。禁止泄露其他账本资源是否存在 |
| 409 | EMAIL_TAKEN、KEY_REUSED、IN_PROGRESS、VERSION_CONFLICT、DUE_CHANGED、STALE_PLAN | 在途先查单。冲突取最新值，核对后以新键重提变更，不覆盖其他人的修改 |
| 422 | VALIDATION_FAILED、SPLIT_MISMATCH、REFUND_TOO_LARGE、REPAYMENT_MISMATCH | 在对应字段显示错误及允许上限，保留其他输入 |
| 429 / 503 | RATE_LIMITED / TEMPORARY | 等待 Retry-After 指定秒数，写操作先查状态并沿用原键 |

下面“异常”列在功能说明之后，列出该操作特别需要处理的业务错误。其他通用错误按本节和 OpenAPI responses 执行。

## 登录与偏好

先完成会话与账本选择，账户和个人偏好跟随当前身份。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `POST /api/v1/auth/register` | **注册并登录**<br>`register` · 公开 | 原子创建个人本、日常钱包、支付宝、微信支付和默认分类，重复邮箱返回 409 EMAIL_TAKEN | 体 Credentials → 201 Session |
| `POST /api/v1/auth/login` | **邮箱密码登录**<br>`login` · 公开 | 邮箱或密码错误返回 401 INVALID_CREDENTIALS | 体 Credentials → 200 Session |
| `GET /api/v1/session` | **读取当前会话**<br>`getSession` · 本人 | 刷新页面获取用户、默认账本和当前防伪令牌。 | 无额外参数 → `200 Session` |
| `POST /api/v1/session/activity` | **用户操作续期**<br>`recordActivity` · 本人 | 操作时更新 30 分钟空闲期限，单次登录最长 30 天。仅检查会话不续期。 | CSRF 与幂等键 → `200` 返回 `expires_at` 并更新 Cookie |
| `DELETE /api/v1/session` | **退出当前设备**<br>`logout` · 本人 | 使会话失效并清除 Cookie，前端清除当前用户缓存。 | 无额外参数 → `200 Ack` |
| `GET /api/v1/me/settings` | **读取个人偏好**<br>`getSettings` · 本人 | 获取金额遮挡、提醒、AI 和离线设置。 | 无额外参数 → `200 Settings` |
| `PUT /api/v1/me/settings` | **替换个人偏好**<br>`saveSettings` · 本人 | 关闭 AI 时同时停用以后模型调用和未完成的自动任务。 | 版本，体 `Preferences` → `200 Settings` |
| `DELETE /api/v1/me` | **申请注销**<br>`requestDeletion` · 本人 | 须近期重新验证身份。停用连接，进入注销处理，按既定策略处置共同历史。 | 无额外参数 → `202 Ack` |

## 账本与成员

个人本一人，共同本最多两位成员。邀请通过两步确认。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET /api/v1/books` | **列出可访问账本**<br>`listBooks` · 本人 | 仅包含本人可见的有效或等待配对的账本。 | 查 `limit?:limit`、`cursor?:cursor` → `200 BookPage` |
| `POST /api/v1/books` | **新建账本**<br>`createBook` · 本人 | 个人本立即生效并创建日常钱包、支付宝和微信支付。情侣本进入待邀请，不创建个人账户。锁定币种与时区。 | 体 `CreateBookInput` → `201 Book` |
| `GET B` | **读取账本及成员**<br>`getBook` · 成员 | 返回当前状态、成员、版本和增量同步起点。 | 无额外参数 → `200 Book` |
| `PATCH B` | **修改账本名称**<br>`renameBook` · 成员 | 个人本直接改名，情侣本需对方确认。 | 版本，体 `RenameBookInput` → `200 Book` 或 `202 Approval` |
| `POST B/invites` | **创建一次性邀请**<br>`invitePartner` · 邀请人 | 仅未配对的发起人操作，24 小时有效，换新作废原链接。 | 无额外参数 → `201 Invitation` |
| `DELETE B/invites/{invite_id}` | **撤销未使用邀请**<br>`revokeInvite` · 邀请人 | 同步关闭未完成的邀请确认。 | 版本 → `200 Ack` |
| `POST /api/v1/invites/preview` | **预览邀请**<br>`previewInvite` · 本人 | 只返回公开邀请信息，不加入、不消费邀请码。 | 体 `PreviewInviteInput` → `200 InvitePreview` |
| `POST /api/v1/invites/accept` | **接受配对邀请**<br>`acceptInvite` · 本人 | 锁定席位并请求发起人确认。尚不开放共同流水。 异常 `409 INVITE_EXPIRED`、`409 BOOK_FULL` | 体 `AcceptInviteInput` → `202 Approval` |
| `GET B/approvals` | **查看共同审批**<br>`listApprovals` · 成员 | 按状态列出本人相关的配对、分摊、预算及目标提案。 | 查 `status?:pending/approved/rejected/cancelled/expired`、`limit?:limit`、`cursor?:cursor` → `200 ApprovalPage` |
| `POST B/approvals/{approval_id}/decide` | **同意或拒绝共同操作**<br>`decideApproval` · 审核人 | 仅指定审核人可决策。核对原对象版本后原子执行一次，拒绝保留旧版。 异常 `409 STALE_APPROVAL`、`403 SELF_APPROVAL` | 版本，体 `DecideApprovalInput` → `200 Approval` |
| `POST B/leave` | **退出并封存共同本**<br>`leaveBook` · 共同 | 任一成员可发起。冻结旧本、撤销授权、生成各自只读副本，未结款保留。 | 版本 → `200 Ack` |
| `GET /api/v1/archives` | **列出历史归档**<br>`listArchives` · 本人 | 仅展示本人已取得的冻结副本，归档不复用原成员资格。 | 查 `limit?:limit`、`cursor?:cursor` → `200 ArchivePage` |
| `GET /api/v1/archives/{archive_id}/download` | **下载只读历史**<br>`getArchive` · 本人 | 只含退出时可见的共同字段，以 JSON 文件返回。 | 无额外参数 → `200 文件流` |
| `GET B/approvals/{approval_id}` | **核验提案具体差异**<br>`getApproval` · 成员 | 展示拟变更字段和原对象版本。禁止跨本或回传私账详情。 | 无额外参数 → `200 ApprovalDetails` |

## 分类与账户

分类按账本、方向和父级隔离。账户只在本人的个人本管理。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET B/categories` | **选取记账分类**<br>`listCategories` · 成员 | 默认排除停用项，支持搜索、方向和父级筛选，按置顶与最近使用排序。 | 查 `direction?:income/expense`、`parent_id?:id`、`q?:str`、`include_archived?:bool`、`limit?:limit`、`cursor?:cursor` → `200 CategoryPage` |
| `POST B/categories` | **单独新增分类**<br>`createCategory` · 成员 | 同名有效项复用并返回已有 ID。已停用同名分类须显式恢复。 异常 `409 CATEGORY_ARCHIVED` | 体 `CreateCategoryInput` → `200 Category` |
| `PATCH B/categories/{category_id}` | **改名、排序或停用分类**<br>`editCategory` · 成员 | 至少修改一项。保留历史引用，不允许循环父级。 | 版本，体 `EditCategoryInput` → `200 Category` |
| `DELETE B/categories/{category_id}` | **删除空分类**<br>`removeCategory` · 成员 | 仅允许无历史引用且无子分类的自建分类。 异常 `409 CATEGORY_IN_USE` | 版本 → `200 Ack` |
| `POST B/categories/{category_id}/merge-preview` | **预览合并范围**<br>`previewCategoryMerge` · 成员 | 只统计同方向同账本的受影响流水、预算与模板。 | 体 `PreviewCategoryMergeInput` → `200 MergePreview` |
| `POST B/categories/{category_id}/merge` | **按预览合并分类**<br>`mergeCategory` · 成员 | 原分类停用，迁移关联并重算受影响月份。共同本有预算变更时需审批。 异常 `409 STALE_PREVIEW` | 版本，体 `MergeCategoryInput` → `200 Category` 或 `202 Approval` |
| `GET B/accounts` | **列出三类账户**<br>`listAccounts` · 个人 | 返回普通账户、信用卡与网贷、房贷与车贷的余额和可用额度。 | 查 `class?:ordinary/credit/long_term`、`archived?:bool`、`limit?:limit`、`cursor?:cursor` → `200 AccountPage` |
| `POST B/accounts` | **开户与期初录入**<br>`createAccount` · 个人 | 建立余额基准，期初不生成收入、支出或当期整笔到期负债。 | 体 `AccountInput` → `201 Account` |
| `GET B/accounts/{account_id}` | **查询单账户**<br>`getAccount` · 个人 | 返回授信、占用、冻结、剩余本金或自由余额。 | 无额外参数 → `200 Account` |
| `PATCH B/accounts/{account_id}` | **调整额度或账户设置**<br>`updateAccount` · 个人 | 至少提供一项。额度下调不抹掉欠款。未结清、未解除预留时禁止归档。 | 版本，体 `UpdateAccountInput` → `200 Account` |
| `POST B/accounts/{account_id}/reconcile` | **对账或建立余额基线**<br>`reconcileAccount` · 个人 | check 仅试算差额，adjust 须记录原因，baseline 用于未知余额，调整不计消费。 | 版本，体 `ReconcileAccountInput` → `200 ReconcileResult` |
| `GET B/accounts/{account_id}/limit-events` | **查看额度变动**<br>`listLimitEvents` · 个人 | 区分消费占用、冻结、归还恢复和冲销。 | 查 `limit?:limit`、`cursor?:cursor` → `200 LimitEventPage` |
| `POST B/accounts/{account_id}/limit-events` | **核对机构额度**<br>`confirmLimit` · 个人 | 仅处理手工确认或延迟释放差异。根据当前实数记录差额，禁止重复释放。 | 版本，体 `ConfirmLimitInput` → `200 LimitEvent` |

## 流水与往来

创建不依赖 AI。所有正式写入共用账务服务，任何需双人确认的情况返回 202。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET B/entries` | **检索流水**<br>`listEntries` · 成员 | 默认有效流水，按发生时间和 ID 倒序，金额和日期条件可组合。 | 查 `from?:date`、`to?:date`、`kind?:str`、`account_id?:id`、`category_id?:id`、`q?:str`、`tag?:short`、`min_minor?:amt`、`max_minor?:amt`、`creator_id?:id`、`source?:str`、`goal_id?:id`、`status?:posted/voided/disputed`、`limit?:limit`、`cursor?:cursor` → `200 EntryPage` |
| `GET B/entries/{entry_id}` | **打开流水详情**<br>`getEntry` · 成员 | 返回当前版本、分摊与退款和报销可用余量。 | 无额外参数 → `200 Entry` |
| `POST B/entries` | **正式记一笔**<br>`postEntry` · 成员 | 创建收支、转账、借入、还款或私人往来。分类、期次核销、额度和账户变动同一事务。共同非默认拆分或代填对方付款时先请求对方同意。 异常 `422 SPLIT_MISMATCH`、`409 DUE_CHANGED`、`422 REPAYMENT_MISMATCH`、`422 RESERVE_SHORT`、`409 CATEGORY_ARCHIVED` | 体 `EntryInput` → `201 Receipt` 或 `202 Approval` |
| `GET B/entries/{entry_id}/revisions` | **查询版本历史**<br>`listEntryHistory` · 成员 | 按版本倒序列出快照、修改人和原因。 | 查 `limit?:limit`、`cursor?:cursor` → `200 EntryRevisionPage` |
| `POST B/entries/{entry_id}/revisions` | **更正流水**<br>`reviseEntry` · 成员 | 提交完整替换值，保留原 ID 及类型，冲回旧影响并按新值入账。共同财务更改须审批。 异常 `409 DEPENDENCY_CONFLICT` | 版本，体 `ReviseEntryInput` → `200 Receipt` 或 `202 Approval` |
| `POST B/entries/{entry_id}/void` | **作废并冲销流水**<br>`voidEntry` · 成员 | 有未处理依赖则拒绝。成功后还原扣款、分摊、预留、额度及提醒。 异常 `409 DEPENDENCY_CONFLICT` | 版本，体 `VoidEntryInput` → `200 Receipt` 或 `202 Approval` |
| `POST B/entries/{entry_id}/restore` | **恢复或回到历史版本**<br>`restoreEntry` · 成员 | 指定历史版本，重新验证可退、可用额度与关联，追加新版本。 | 版本，体 `RestoreEntryInput` → `200 Receipt` 或 `202 Approval` |
| `POST B/entries/{entry_id}/refunds` | **处理部分或全部退款**<br>`refundEntry` · 成员 | 锁原消费单，按到账日冲回分类。与报销共享累计可退上限。共同消费按累计退款分摊。 异常 `422 REFUND_TOO_LARGE` | 版本，体 `RefundInput` → `201 Receipt` 或 `202 Approval` |
| `POST B/entries/{entry_id}/reimbursements` | **登记报销回款**<br>`postReimbursement` · 个人 | 仅个人本。到账减少待报销与净支出，不计收入。 异常 `422 REFUND_TOO_LARGE` | 版本，体 `PostReimbursementInput` → `201 Receipt` |
| `POST B/entries/{entry_id}/close-claim` | **关闭剩余报销待收**<br>`closeClaim` · 个人 | 保留实际支出和已到账回款，仅关闭未收回部分。 | 版本，体 `CloseClaimInput` → `200 Ack` |
| `GET B/templates` | **查询快记模板**<br>`listTemplates` · 成员 | 按本人及所选账本筛选。 | 查 `limit?:limit`、`cursor?:cursor` → `200 TemplatePage` |
| `POST B/templates` | **保存快记模板**<br>`createTemplate` · 成员 | 仅记住分类、账户和默认额，不复制附件和审批。 | 体 `CreateTemplateInput` → `201 Template` |
| `DELETE B/templates/{template_id}` | **移除本人模板**<br>`deleteTemplate` · 成员 | 不改变历史流水。 | 版本 → `200 Ack` |

## 账单、分期与贷款

按机构入账日划分账期，按到期日汇总负债，按实际付款日改变现金。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET B/accounts/{account_id}/billing-rule` | **查看账期和提醒设置**<br>`getBillingRule` · 个人 | 返回生效规则与三期日历。尚未配置使用 404。 | 无额外参数 → `200 BillingSettings` |
| `POST B/accounts/{account_id}/billing-rule/preview` | **预览出账与到期日**<br>`previewBillingRule` · 个人 | 以新规则模拟三期，不改账单。短月用月末，随后恢复原锚点。 | 体 `BillingRule` → `200 BillingSettings` |
| `PUT B/accounts/{account_id}/billing-rule` | **保存账期与提醒**<br>`setBillingRule` · 个人 | 按生效日替换未锁定账期和提醒。首建版本 0。 异常 `422 INVALID_BILL_CYCLE` | 版本，体 `BillingRule` → `200 BillingSettings` |
| `GET B/accounts/{account_id}/statements` | **查询已出及未出账单**<br>`listStatements` · 个人 | 月份按出账月过滤。已转分期与可核销余款分开显示。 | 查 `month?:month`、`state?:open/issued/partial/paid/overdue`、`limit?:limit`、`cursor?:cursor` → `200 StatementPage` |
| `GET B/statements/{statement_id}/entries` | **查看账单原始项目**<br>`listStatementEntries` · 个人 | 按实际入账归集链查询消费、退款、转分期来源。 | 查 `limit?:limit`、`cursor?:cursor` → `200 EntryPage` |
| `POST B/statements/{statement_id}/reconcile` | **按机构账单核对**<br>`reconcileStatement` · 个人 | 修正已出账金额、日期和最低额，未解释的差额进入待核对，不能凭空生成消费。 | 版本，体 `ReconcileStatementInput` → `200 Statement` |
| `GET B/debts/dues` | **选取还款期次**<br>`listDues` · 个人 | 统一列出有效账单余额、分期与贷款，原转出本金不再入列。给记还款提供 due_id 和 version。 | 查 `account_id?:id`、`source_id?:id`、`from?:date`、`to?:date`、`state?:future/open/partial/settled/overdue`、`limit?:limit`、`cursor?:cursor` → `200 DebtDuePage` |
| `GET B/debts/summary` | **按月、年或全期统计负债**<br>`getDebtTotals` · 个人 | month 必传 YYYY-MM，year 必传 YYYY，all 不传 at。分别汇总期间应还、实还分配和剩余。以前逾期及截至 as_of 的剩余本金不累加。 | 查 `scope:month/year/all`、`at?:str`、`as_of?:date`、`account_id?:id` → `200 DebtTotal` |
| `POST B/installments/preview` | **计算转分期方案**<br>`previewInstallment` · 个人 | 锁定试算依据，核对可分期本金和首期日期。仅创建候选。 异常 `422 FINANCED_TOO_LARGE` | 体 `InstalInput` → `200 FinancingPreview` |
| `POST B/installments` | **确认消费或账单转分期**<br>`activateInstallment` · 个人 | 按快照替换原到期项的转出本金，保留原消费与已发生的额度占用。 异常 `409 STALE_PREVIEW` | 体 `ActivateInstallmentInput` → `201 Financing` |
| `GET B/installments` | **列出分期及剩余本金**<br>`listInstallments` · 个人 | 按账户查看历史与有效分期。 | 查 `account_id?:id`、`limit?:limit`、`cursor?:cursor` → `200 FinancingPage` |
| `POST B/installments/{installment_id}/reschedule` | **调整分期或提前结清表**<br>`reviseInstallment` · 个人 | 使用机构确认的新未还表替换老版本，保留已分配金额。实际扣款走还款接口。 | 版本，体 `ReviseInstallmentInput` → `200 Financing` |
| `POST B/loans/preview` | **试算房贷与车贷**<br>`previewLoan` · 个人 | 给出先息后本、等额本金、等额本息或自定义的一种逐月还款表，末期补齐尾差。 | 体 `LoanInput` → `200 FinancingPreview` |
| `POST B/loans` | **激活贷款合同**<br>`openLoan` · 个人 | 校验试算版本后生成还款表。建立合同不重复入账放款，已放款仅关联既有流水或期初。 异常 `409 STALE_PREVIEW` | 体 `OpenLoanInput` → `201 Loan` |
| `GET B/loans` | **查询贷款清单**<br>`listLoans` · 个人 | 按长期借贷账户列出合同及下次到期日。 | 查 `account_id?:id`、`limit?:limit`、`cursor?:cursor` → `200 LoanPage` |
| `GET B/loans/{loan_id}` | **查看合同和执行利率**<br>`getLoan` · 个人 | 完整合同与当前计划，逐期行按 source_id 另查。 | 无额外参数 → `200 Loan` |
| `POST B/loans/{loan_id}/reschedule-preview` | **比较调息或提前还款**<br>`previewLoanChange` · 个人 | 预览剩余本金、月供与期限变化。提前还本需金额与新方案类型。 | 体 `PreviewLoanChangeInput` → `200 FinancingPreview` |
| `POST B/loans/{loan_id}/reschedule` | **确认重排未来月供**<br>`changeLoan` · 个人 | 原子替换未来有效版本。提前还本新建一次性应还项并保留未清本金至实际还款。已核销期次不改。 异常 `409 STALE_PREVIEW` | 版本，体 `ChangeLoanInput` → `200 Loan` |
| `GET B/debts/dues/{due_id}` | **读取单期剩余与版本**<br>`getDue` · 个人 | 用于还款确认前刷新期次，已作废版本不可核销。 | 无额外参数 → `200 DebtDue` |

## 预算、日历与报表

金额来自已入账有效版本。共同本采用共同消费，个人本只汇总已关联的本人份额。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET B/budgets/{month}` | **查询预算和日均可花**<br>`getBudget` · 成员 | 显示总额、分类限额、待缴和剩余，历史月返回实际日均。 | 无额外参数 → `200 Budget` |
| `PUT B/budgets/{month}` | **建立或替换月份预算**<br>`setBudget` · 成员 | 分类额度总和不能超过总额。首建版本 0。共同预算改额须审批。 异常 `422 BUDGET_OVERFLOW` | 版本，体 `SetBudgetInput` → `200 Budget` 或 `202 Approval` |
| `GET B/schedules` | **查看周期规则**<br>`listSchedules` · 成员 | 读取当前与停用规则。 | 查 `active?:bool`、`limit?:limit`、`cursor?:cursor` → `200 SchedulePage` |
| `POST B/schedules` | **设立周期账单**<br>`createSchedule` · 成员 | 保存规则并生成待办，不提前入账。 | 体 `ScheduleInput` → `201 Schedule` |
| `PUT B/schedules/{schedule_id}` | **调整后续规则**<br>`replaceSchedule` · 成员 | 只调整未核销的未来项目。active=false 停止生成。 | 版本，体 `ReplaceScheduleInput` → `200 Schedule` |
| `GET B/occurrences` | **查询账单日历**<br>`listOccurrences` · 成员 | 按日期合并周期实例和还款到期项，due_id 非空时只能用还款流水核销。 | 查 `from:date`、`to:date`、`limit?:limit`、`cursor?:cursor` → `200 OccurrencePage` |
| `POST B/occurrences/{occurrence_id}/match` | **用已有流水核销待办**<br>`matchOccurrence` · 成员 | 核销金额不超过实例和流水未分配额，允许部分履行。 | 版本，体 `MatchOccurrenceInput` → `200 Occurrence` |
| `POST B/occurrences/{occurrence_id}/skip` | **跳过本次待办**<br>`skipOccurrence` · 成员 | 不删下次安排，不得跳过真实债务。 | 版本 → `200 Occurrence` |
| `GET B/reports/summary` | **查询收支分析**<br>`spendingReport` · 成员 | 净消费扣退款与报销，排除资金划转及还本。分组返回明细筛选键，可同比较等长时间段。 | 查 `from:date`、`to:date`、`group_by?:category/merchant/tag/day/month/member`、`compare?:bool` → `200 Report` |
| `GET B/reports/monthly-average` | **计算月均总消费**<br>`monthlyAverage` · 成员 | 仅完整自然月的月净消费算术平均，最后按分四舍五入。排除当月。 | 查 `window?:window`、`as_of?:date` → `200 Average` |
| `PUT B/reports/coverage/{month}` | **确认整月覆盖情况**<br>`setMonthCoverage` · 成员 | 补录后核对完整度。零消费须本人确认，标记更新后重算相关窗口。 | 版本，体 `SetMonthCoverageInput` → `200 Coverage` |
| `GET B/reports/cashflow` | **查看逐日余额预测**<br>`cashForecast` · 个人 | 最多 366 天，按真实扣款、未清款和预留去重。缺少余额时列缺项。 | 查 `from:date`、`to:date` → `200 CashSeries` |

## 共同账本与结算

只在两名有效成员的共同账本操作，双方分摊与私人扣款分开。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET B/balances` | **计算双方应收付**<br>`getBalances` · 共同 | 按有效净垫付减净应担，加转出结算减收款结算。未确认项不计。 | 无额外参数 → `200 Balances` |
| `POST B/entries/{entry_id}/disputes` | **对共同流水提出异议**<br>`raiseDispute` · 共同 | 保留原金额和争议标记，暂停整本新结算。 | 版本，体 `RaiseDisputeInput` → `201 Dispute` |
| `POST B/disputes/{dispute_id}/resolve` | **关闭争议**<br>`resolveDispute` · 共同 | 由提出者确认已解决，修改金额另走共同更正。 | 版本，体 `ResolveDisputeInput` → `200 Dispute` |
| `GET B/settlements` | **列出结算历史**<br>`listSettlements` · 共同 | 按创建时间倒序，包含失效和已结清的提议。 | 查 `limit?:limit`、`cursor?:cursor` → `200 SettlementPage` |
| `POST B/settlements` | **提议部分或全部结算**<br>`proposeSettlement` · 共同 | 校验往来版本、应付方向、金额及唯一有效提议，不产生消费。 异常 `409 SETTLEMENT_CHANGED`、`409 DISPUTED` | 体 `ProposeSettlementInput` → `201 Settlement` |
| `POST B/settlements/{settlement_id}/sent` | **标记已线下转出**<br>`markSettlementSent` · 共同 | 只有付款方可标记，仍不改变双方净额。 | 版本 → `200 Settlement` |
| `POST B/settlements/{settlement_id}/confirm` | **确认收款并抵销往来**<br>`confirmSettlement` · 共同 | 仅收款方可确认 sent 记录，复核应付未变后生效。 异常 `409 SETTLEMENT_CHANGED` | 版本 → `200 Settlement` |
| `POST B/settlements/{settlement_id}/reject` | **拒绝或撤销未结提议**<br>`rejectSettlement` · 共同 | 保留原因与原始往来，不可直接撤销已确认结算。 | 版本，体 `RejectSettlementInput` → `200 Settlement` |
| `GET B/private-links` | **查询本人私账关联**<br>`listPrivateLinks` · 个人 | 路径使用个人本，仅列本人关联快照和待更新状态。 | 查 `limit?:limit`、`cursor?:cursor` → `200 PrivateLinkPage` |
| `POST B/private-links` | **关联共同支出与本人扣款**<br>`linkSharedEntry` · 个人 | 同时验证两本权限。传已有扣款、本人账户或仅同步应担三选一。保留现金原值，个人消费只计关联份额。 | 体 `LinkSharedEntryInput` → `201 PrivateLink` |
| `POST B/private-links/{link_id}/sync` | **核对退款或更正后同步**<br>`refreshPrivateLink` · 个人 | 核验共同版本并确认实际收款账户，重新计算本人应担。 | 版本，体 `RefreshPrivateLinkInput` → `200 PrivateLink` |
| `DELETE B/private-links/{link_id}` | **解除本人关联**<br>`unlinkSharedEntry` · 个人 | 恢复原分类并取消应担投影，保留真实扣款。 | 版本 → `200 Ack` |

## 目标与贡献

预留不等于消费，专项分配不复制流水。共同目标只公开获准贡献。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET B/goals` | **列出个人或共同目标**<br>`listGoals` · 成员 | 使用所选账本可见进度，排除对方私有信息。 | 查 `state?:pending/active/paused/reached/using/archived`、`limit?:limit`、`cursor?:cursor` → `200 GoalPage` |
| `POST B/goals` | **建立储蓄、专项或组合目标**<br>`createGoal` · 成员 | 检查模式和金额，共同承诺需另一方同意。 | 体 `GoalInput` → `201 Goal` 或 `202 Approval` |
| `GET B/goals/{goal_id}` | **查看目标进度**<br>`getGoal` · 成员 | 分别显示当前预留、专项净花费和剩余差额。 | 无额外参数 → `200 Goal` |
| `PUT B/goals/{goal_id}` | **修改目标和状态**<br>`updateGoal` · 成员 | 替换金额、日期、优先级或暂停归档。共同设置需审批，归档前处理余额。 | 版本，体 `UpdateGoalInput` → `200 Goal` 或 `202 Approval` |
| `GET B/goals/{goal_id}/events` | **查看贡献与存取历史**<br>`listGoalEvents` · 成员 | 共同视图隐去私账账户、真实转账和私人来源引用。 | 查 `limit?:limit`、`cursor?:cursor` → `200 GoalEventPage` |
| `POST B/goals/{goal_id}/events` | **存入、释放、转移或声明贡献**<br>`recordGoalEvent` · 成员 | reserve 需本人账户或既有转账。move 须目标 ID 与对端版本。共同本仅本人可公布自己的贡献，外部自报不改变私人余额。 异常 `422 RESERVE_SHORT` | 版本，体 `RecordGoalEventInput` → `201 GoalEvent` |
| `GET B/goals/{goal_id}/allocations` | **查询专项消费**<br>`listAllocations` · 成员 | 返回关联流水及动用预留金额。 | 查 `limit?:limit`、`cursor?:cursor` → `200 AllocationPage` |
| `POST B/goals/{goal_id}/allocations` | **关联已有消费并动用预留**<br>`allocateEntry` · 成员 | 跨目标累计分配不超该笔净额。只释放本人确认的预留，退款恢复另确认。 异常 `422 RESERVE_SHORT`、`422 ALLOCATION_EXCEEDED` | 版本，体 `AllocateEntryInput` → `201 Allocation` |
| `DELETE B/goals/{goal_id}/allocations/{allocation_id}` | **解除专项分配**<br>`removeAllocation` · 成员 | 复核分配版本和后续依赖后冲回目标影响，保留原消费。 | 版本 → `200 Ack` |

## 存钱试算与自动计划

试算、采纳、计划执行分三个阶段。计划更新不得更改实际存款。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `POST B/plans/simulate` | **生成三个候选方案**<br>`simulateSavings` · 成员 | 按发薪日枚举、逐日模拟，保存候选快照，不改实际预留或生效计划。 | 体 `SimulationInput` → `200 Simulation` |
| `POST B/plans/{plan_id}/adopt` | **采纳一版手动方案**<br>`adoptPlan` · 成员 | 复核候选输入版本，只替换未执行的提醒。若修改共同承诺须审批。 异常 `409 STALE_PLAN` | 版本，体 `AdoptPlanInput` → `200 Plan` 或 `202 Approval` |
| `GET B/plans` | **列出计划和历史版本**<br>`listPlans` · 成员 | 按目标、状态查询。 | 查 `goal_id?:id`、`status?:simulated/active/stale/superseded`、`limit?:limit`、`cursor?:cursor` → `200 PlanPage` |
| `GET B/plans/{plan_id}` | **读取逐期计划**<br>`getPlan` · 成员 | 返回预计完成日、每期待存、最低余额和实际执行引用。 | 无额外参数 → `200 Plan` |
| `POST B/plans/{plan_id}/steps/{step_id}/decide` | **改期额、跳过或关联实存**<br>`decidePlanStep` · 成员 | 使用当前期次版本。saved 必须关联已确认的目标事件，同一事件只可绑定一次。修改建议本身不增加已存。 | 版本，体 `DecidePlanStepInput` → `200 Step` |
| `GET B/plans/automation` | **读取每月计划授权**<br>`getPlanPolicy` · 成员 | 只返回本人策略及下一次运行时间。 | 无额外参数 → `200 Policy` |
| `PUT B/plans/automation` | **开启、调整或暂停每月任务**<br>`configurePlanPolicy` · 成员 | 首建版本 0。改变设置递增授权版本，撤销使在途写入无效。共同本不允许自动改动另一人承诺。 | 版本，体 `PolicyInput` → `200 Policy` |
| `GET B/plans/runs` | **查看月度执行历史**<br>`listPlanRuns` · 成员 | 查看本人授权的任务、输入月份和结果变化。 | 查 `month?:month`、`limit?:limit`、`cursor?:cursor` → `200 RunPage` |
| `GET B/plans/runs/{run_id}` | **打开执行记录**<br>`getPlanRun` · 成员 | 按运行 ID 展示变动额、状态与原因。 | 无额外参数 → `200 Run` |
| `POST B/plans/runs/{run_id}/restore` | **恢复自动更新前的安排**<br>`restorePlanRun` · 成员 | 检查运行版本与当前组合版本，重算现金约束。只重建未来期次。 异常 `409 STALE_PLAN` | 版本，体 `RestorePlanRunInput` → `200 RunResult` |

## 月度任务专用

只在内网注册这三个操作。Go Worker 生成任务，使用绑定 run_id 与服务受众的短时服务凭证。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET /internal/v1/plan-runs/{run_id}/context` | **读取授权任务上下文**<br>`getRunContext` · 内部 | 复核执行月、账本、当前授权和任务租约。 | 无额外参数 → `200 RunContext` |
| `POST /internal/v1/plan-runs/{run_id}/simulate` | **按优先级分配月度储蓄**<br>`simulateRun` · 内部 | 校验输入版本，Go 对所有选中目标共同分配。候选绑定任务、输入、授权及计划版本。 异常 `409 STALE_PLAN` | 体 `SimulateRunInput` → `200 Candidate` |
| `POST /internal/v1/plan-runs/{run_id}/apply` | **应用已核验候选**<br>`applyRun` · 内部 | 同一月度任务至多一次生效。suggest_only 只存建议，auto_update 原子替换未来计划与提醒。拒绝任意金额、旧数据、越权或手工锁定的变更。 异常 `403 CONSENT_REVOKED`、`409 STALE_PLAN`、`409 CANDIDATE_EXPIRED` | 体 `ApplyRunInput` → `200 RunResult` |

## 导入、附件与导出

CSV 默认由浏览器解码映射为行，失败和疑似重复逐条返回。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `POST B/imports/preview` | **检查一批标准化账单**<br>`previewImport` · 个人 | 每批最多 500 行。查来源事件号和相似项，映射分类和原单，保留 24 小时，不影响账务。 | 体 `PreviewImportInput` → `200 Batch` |
| `GET B/imports/{batch_id}` | **获取逐行结果**<br>`getImport` · 个人 | 返回本人的预览、错误、成功编号和可撤回状态。 | 无额外参数 → `200 Batch` |
| `POST B/imports/{batch_id}/commit` | **确认勾选行并导入**<br>`commitImport` · 个人 | 按行原子，先原单后回款，行号唯一。未选择的行不处理。跨来源合并须指定 existing_entry_id。 | 版本，体 `CommitImportInput` → `200 Batch` |
| `POST B/imports/{batch_id}/rollback` | **撤回可逆的批次流水**<br>`rollbackImport` · 个人 | 按依赖逆序冲回，编辑过或已被引用的列 blocked，保留其他成功结果。 | 版本 → `200 Batch` |
| `POST B/attachments` | **申请上传凭据**<br>`prepareAttachment` · 个人 | 私有附件限 JPEG、PNG、WebP 和 10 MiB。签发单对象限时地址。 | 体 `Upload` → `201 UploadTicket` |
| `POST B/attachments/{attachment_id}/complete` | **核实上传并入库**<br>`completeAttachment` · 个人 | 校验真实文件类型和大小，去除位置元数据。仅 ready 状态可绑流水。 | 无额外参数 → `200 Ack` |
| `GET B/attachments/{attachment_id}/download` | **查看本人票据**<br>`downloadAttachment` · 个人 | 重新验权后返回私有文件流，禁止共享缓存。 | 无额外参数 → `200 文件流` |
| `DELETE B/attachments/{attachment_id}` | **删除无引用附件**<br>`deleteAttachment` · 个人 | 已绑定须先更正原流水解除引用。 | 版本 → `200 Ack` |
| `POST B/exports` | **生成账单导出任务**<br>`requestExport` · 成员 | 个人本可导出完整 JSON 或筛选 CSV。共同本只导出共同字段，并留导出事件。 | 体 `RequestExportInput` → `202 ExportJob` |
| `GET B/exports/{export_id}` | **查询导出进度**<br>`checkExport` · 成员 | 仅发起人查看状态、有效期与失败原因。 | 无额外参数 → `200 ExportJob` |
| `GET B/exports/{export_id}/download` | **下载已生成的文件**<br>`downloadExport` · 成员 | 须 ready 且仍有原账本权限。文件名通过 Content-Disposition 返回。 异常 `409 EXPORT_NOT_READY` | 无额外参数 → `200 文件流` |

## 助手、草稿与授权

站内对话私有。修改、确认与取消草稿仅发起人本人通过网页操作。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `POST B/assistant/messages` | **发送对话或多笔记账请求**<br>`chat` · 成员 | 对话依账本和本人隔离。只读问题附来源引用，多笔请求返回可逐笔核对的草稿，不能直接入账。 | 体 `ChatInput` → `200 Message` |
| `GET B/assistant/messages` | **读取个人对话**<br>`listMessages` · 成员 | 同一用户同一账本按会话查询，不向伴侣公开。 | 查 `conversation_id?:id`、`limit?:limit`、`cursor?:cursor` → `200 MessagePage` |
| `DELETE B/assistant/conversations/{conversation_id}` | **删除本人会话**<br>`eraseConversation` · 成员 | 取消未提交的站内草稿，不影响已确认的流水。 | 无额外参数 → `200 Ack` |
| `GET B/drafts` | **列出待核对草稿**<br>`listDrafts` · 成员 | 含本人授权连接起草的可见记录。 | 查 `origin?:assistant/mcp`、`limit?:limit`、`cursor?:cursor` → `200 DraftPage` |
| `GET B/drafts/{draft_id}` | **打开核对页**<br>`getDraft` · 成员 | 登录后复核所有权和来源，链接本身不授权。 | 无额外参数 → `200 Draft` |
| `PUT B/drafts/{draft_id}` | **替换草稿内容**<br>`editDraft` · 成员 | 重新解析分类、金额和分摊，更新预览及警告。 | 版本，体 `EditDraftInput` → `200 Draft` |
| `POST B/drafts/{draft_id}/confirm` | **本人确认入账**<br>`confirmDraft` · 成员 | 核对草稿、授权、时效、重复与成员规则。仅正式入账才返回流水回执，需要共同审批时返回提案。 异常 `409 DRAFT_EXPIRED`、`409 DUPLICATE_SUSPECTED`、`403 CONSENT_REVOKED` | 版本 → `200 Receipt` 或 `202 Approval` |
| `DELETE B/drafts/{draft_id}` | **取消未提交草稿**<br>`cancelDraft` · 成员 | 取消后拒绝提交，不改变余额。 | 版本 → `200 Ack` |
| `GET /api/v1/connections` | **查看已授权客户端**<br>`listConnections` · 本人 | 只列自己的客户端、账本和获准范围。 | 查 `limit?:limit`、`cursor?:cursor` → `200 ConnectionPage` |
| `PUT /api/v1/connections/{connection_id}/grants` | **更改连接授权**<br>`setGrants` · 本人 | OAuth 已验证的客户端由授权流程登记。指定一个账本和权限替换该本授权，不能超过已同意的 OAuth 范围。共同本待双方同意。 | 版本，体 `SetGrantsInput` → `200 Connection` 或 `202 Approval` |
| `DELETE /api/v1/connections/{connection_id}` | **撤销本人连接**<br>`revokeConnection` · 本人 | 停用授权、关联草稿和后续访问，不删除已入账记录。 | 版本 → `200 Ack` |
| `DELETE B/grants/{grant_id}` | **撤回共同本授权**<br>`revokeSharedGrant` · 共同 | 任一共同成员均可立即撤回该共享授权。 | 版本 → `200 Ack` |
| `GET B/grants` | **查看共同本外部授权**<br>`listSharedGrants` · 共同 | 双方只见客户端名称、权限与状态，不展示私人连接资料。 | 查 `limit?:limit`、`cursor?:cursor` → `200 SharedGrantPage` |
| `GET B/audit` | **查询授权与账务操作记录**<br>`listAudit` · 成员 | 按可见范围裁剪，不返回原始令牌、指令或他人私账。 | 查 `from?:date`、`to?:date`、`action?:str`、`limit?:limit`、`cursor?:cursor` → `200 AuditPage` |
| `GET /api/v1/connections/{connection_id}` | **核对客户端权限**<br>`getConnection` · 本人 | 查看本人的连接状态与授权范围，修改前获取版本。 | 无额外参数 → `200 Connection` |

## 通知与同步

站内消息按本人筛选，变更拉取须按账本连续应用。

| 方法与路径 | 操作 / 权限 | 功能和约束 | 参数 → 成功返回 |
| --- | --- | --- | --- |
| `GET /api/v1/notifications` | **查询提醒收件箱**<br>`listNotices` · 本人 | 未读筛选覆盖临近还款、审批、导入和月度更新消息。 | 查 `unread?:bool`、`book_id?:id`、`limit?:limit`、`cursor?:cursor` → `200 NoticePage` |
| `POST /api/v1/notifications/{notice_id}/read` | **标为已读**<br>`readNotice` · 本人 | 已读不等于已还款、已审批或已存入。 | 无额外参数 → `200 Ack` |
| `GET B/changes` | **拉取增量变更**<br>`pullChanges` · 成员 | 按递增序号拉取。0 为初始位置，游标过旧需丢弃旧快照并按可见范围重读。 异常 `409 CURSOR_EXPIRED` | 查 `after:n`、`limit?:limit` → `200 Changes` |
| `GET B/requests/{key}` | **超时后按幂等键查单**<br>`queryRequest` · 成员 | 仅查当前用户和账本的命令。状态不明仍复用原请求键，不重新生成扣款。 | 无额外参数 → `200 RequestState` |

## 外部 MCP 工具

外部入口为 `/mcp`。使用 Streamable HTTP，协商基线 2025-11-25。POST 承载 JSON-RPC，GET 返回 405。当前使用用户在设置里创建的 Bearer 密钥，仅展示连接已获准的工具。每次检查到期时间、请求来源、连接授权、当前成员关系及双方同意状态。

客户端初始化后用 `tools/list` 获取定义，`tools/call` 按名称调用。`mcp-tools.json` 中 tools 数组是工具定义，scopes 是服务端授权映射。成功结果按 outputSchema 放入 structuredContent，并附可读 content。协议错误走 JSON-RPC，业务失败返回 isError=true 与可纠正原因，不能据此推断已入账。

| 工具 / 范围 | 功能 | 入参与返回字段 | 复用操作 |
| --- | --- | --- | --- |
| `books_list`<br>`books:read` | **查看获授权账本**。仅列连接有权访问的账本别名、ID、币种和时区。 | 无 → `books:*VisibleBook` | listBooks |
| `entry_options`<br>`options:read` | **查询草稿候选项**。返回分类、收支方向、脱敏账户和成员别名。共同本账户列表为空，始终不含余额。 | `book_id:id` → `categories:*VisibleOption`、`accounts:*VisibleOption`、`members:*VisibleOption` | listCategories / listAccounts |
| `entries_search`<br>`entries:read` | **按条件查询明细**。日期跨度不超过 93 天，每页最多 50 条。隐去原图、备注、商户原文和订单号。 | `book_id:id`、`from:date`、`to:date`、`category_id?:id`、`kind?:str`、`cursor?:cursor`、`limit?:limit` → `items:*VisibleLine`、`next_cursor?:cursor` | listEntries |
| `spending_summary`<br>`reports:read` | **分析消费和月均**。返回收支汇总和分组净消费。月均按结束日前完整自然月计算，不返回债务明细。 | `book_id:id`、`from:date`、`to:date`、`group_by?:category/day/month`、`window?:window` → `net_expense_minor:delta`、`income_minor:amt`、`average_minor?:delta`、`included_count:n`、`changes:*Breakdown` | spendingReport / monthlyAverage |
| `budget_status`<br>`reports:read` | **查询月度预算**。只返回预算与预算内待付，隐藏私人账户余额。 | `book_id:id`、`month:month` → `limit_minor:amt`、`remaining_minor:delta`、`pending_minor:amt`、`daily_minor:amt`、`gap_minor:amt` | getBudget |
| `goals_list`<br>`goals:read` | **查看可见目标**。只展示获授权目标进度和主动公开的承诺。 | `book_id:id` → `goals:*VisibleGoal` | listGoals |
| `savings_simulate`<br>`plans:simulate` | **试算目标**。只返回简化试算和缺项，不返回候选写入权限。共同场景只用已公开承诺。 | `book_id:id`、`goal_id:id`、`target_minor?:money`、`deadline?:date` → `scenarios:*Scenario`、`missing:*str` | simulateSavings |
| `entry_record`<br>`entries:write` | **直接记账**。个人本显式授权，默认关闭。 | `book_id`、`request_id`、`kind`、`amount_minor`、`currency`、`occurred_at`、`account_id`、`category_id`、`merchant?` → `entry_id`、`status` | postEntry |
| `entry_prepare`<br>`drafts:write` | **起草一笔收支**。只建 15 分钟草稿。个人收支需账户，情侣支出用 payer 与 split。缺关键字段先追问，复用 request_id 不能改变内容。 | `book_id:id`、`request_id:key`、`kind:expense/income`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`account_id?:id`、`category_id?:id`、`new_category?:NewCategory`、`payer?:self/partner`、`split?:equal/custom`、`self_share_minor?:amt` → `draft_id:id`、`status:=pending_review`、`self_share_minor?:amt`、`receivable_minor?:amt`、`review_path:path`、`expires_at:time`、`warnings?:*str` | 草稿服务 → getDraft / confirmDraft（仅网页本人） |
| `draft_status`<br>`drafts:read` | **查询草稿回执**。只查由当前连接创建且权限仍有效的草稿。正式入账后才能提供流水编号。 | `book_id:id`、`draft_id:id` → `status:pending_review/awaiting_approval/posted/cancelled/expired`、`entry_id?:id` | getDraft 的只读投影 |

个人草稿输入账户与收支分类。共同草稿选择付款人和分摊，custom 还须传 self_share_minor。权限不足或关键字段缺失时先补齐。entry_prepare 仅返回待核对草稿和网页路径，15 分钟失效，request_id 在当前连接和账本内去重。本人登录网页确认后，draft_status 查到 posted 和 entry_id 才能宣称成功。外部 Agent 不得访问自动计划应用、删除、结算确认与网页审批。

## 联调顺序

| 用例 | 调用顺序与关键结果 |
| --- | --- |
| 初次登录 | register 或 login 取会话、csrf_token、default_book_id → listBooks → getBook 保存 book_seq。刷新页面先 getSession |
| 快记 | listAccounts 和 listCategories 取 ID → postEntry 传 account_id 及 category_id 或 new_category → 保存返回 id 与 version → listEntries、getBudget 和 spendingReport 核对。取消或失败不创建分类 |
| 更正、退款与断网重试 | getEntry 取 version → reviseEntry 或 refundEntry 传 If-Match → 若请求超时调用 queryRequest 查原键，成功后按 resource_id 读正式资源。保持请求键直到状态确定。pullChanges 用 next_after 补拉 |
| 还款与恢复额度 | createAccount 建普通账户、借贷账户 → setBillingRule → postEntry 借入或刷卡 → listStatements → listDues 取 ID 和版本 → postEntry 的 repayment 分配各期 → getDue、getAccount、getDebtTotals 核对金额。还本不计消费，利费首次确认才计费用 |
| 分期与房车贷 | previewInstallment → activateInstallment。previewLoan → openLoan。两者传 preview_id 与 source_version 对应的 expected_version。用 source_id 拉还款表。调息先 previewLoanChange，再 changeLoan。月年总账不重复计入原单本金 |
| 共同消费 | invitePartner → previewInvite → acceptInvite → 邀请人 decideApproval。postEntry 中两人 paid_minor 与 share_minor 合计分别等于总额。本人按默认分摊付款可直接入账。代填付款等情况返回 202，审批通过前禁止影响往来 |
| 结算与异议 | getBalances 获取 basis_seq → proposeSettlement → 付款方 markSettlementSent → 收款方 confirmSettlement。期间退款或争议使原提案失效，重新查净额。已付不等于已收 |
| 目标 | createGoal → recordGoalEvent 预留 → allocateEntry 关联消费 → getGoal。实际余额、自由余额、预留、专项已花分开。采纳和跳过计划不产生资金事件 |
| 每月自动更新 | monthlyAverage 核对完整月份 → configurePlanPolicy。Go Worker 以授权人、账本、运行月唯一建任务 → getRunContext → simulateRun → applyRun。复用 candidate_id、input_version、expected_plan_version、consent_version。只能改未来计划，saved_delta_minor 恒为 0。撤权立即停止 |
| 导入与附件 | previewImport → getImport → commitImport → 必要时 rollbackImport。prepareAttachment → 签名 URL 上传二进制 → completeAttachment → 仅将 ready 的附件 ID 放入个人流水 |
| 外部记账 | books_list → entry_options → entry_prepare → 网页 getDraft、confirmDraft → draft_status。本人、连接、有效期和版本都需核对。共同审批未完成仍非 posted |

### 必须由服务端保证的计算

- **预算与消费**。净消费为有效支出和首次发生的利费扣退款及报销，排除借还本金、内部转账、结算和资金预留。用完整自然月净消费之和除以完整月数，按分四舍五入。没有完整月省略均值，未知月不按零计。预算剩余额度扣必付项后按含今天的剩余天数向下分配。
- **信用账户**。已用本金含分期本金，只扣一次。循环可用额度按授信减占用本金和冻结数计算，按合同恢复。非循环贷款偿还降低欠款，不增加可借资金。期末短月恢复原设定日。实际还款按支付日记现金，期间负债按到期日归集。
- **多期结算**。每一期本金、利息、费用之和的合计须等于实付，金额不能超过未清数，任何一期冲突时整体拒绝。修改、撤销须重放后续余额、账单与提醒。月、年、全期分别聚合有效期次，单列未还本金快照。
- **共同账本**。净额为净垫付减净应担，加已确认转出减已确认收到。均分有余数时按小数余量分配，平局优先付款人，再按稳定成员次序。两人净额总和为零。
- **自动计划**。同一份现金按目标优先级只分配一次。取任务需要额、周期余量、逐日现金最低点减用户保留额、来源账户上限、授权上限的最小值，最低为零。旧候选不能覆盖更新后的手工选择。月均消费已含的固定支出与利费先拆除再套用未来账单。

## 请求示例

数据全部为合成样本，每组可以独立使用。示意中的 Cookie、令牌和内部凭证须由测试环境提供。路径参数取 params，余下字段为查询参数。错误示例用于验证后端的业务拒绝分支。完整 20 组见 examples.json。

### 午饭 26 元

```json
{
  "title": "午饭 26 元",
  "operationId": "postEntry",
  "method": "POST",
  "path_template": "/api/v1/books/{book_id}/entries",
  "params": {
    "book_id": "book_personal"
  },
  "headers": {
    "Idempotency-Key": "demo-command-001",
    "X-CSRF-Token": "<session-csrf>"
  },
  "status": 201,
  "body": {
    "kind": "expense",
    "amount_minor": 2600,
    "currency": "CNY",
    "account_id": "wallet",
    "category_id": "food",
    "occurred_at": "2026-12-17T12:20:00+08:00",
    "merchant": "面馆"
  },
  "response": {
    "id": "entry_10",
    "status": "posted",
    "version": 1,
    "book_seq": 10,
    "impact": {
      "account_delta_minor": -2600,
      "expense_delta_minor": 2600,
      "budget_remaining_minor": 145840
    }
  }
}
```

### 还本金 400 与手续费 6

```json
{
  "title": "还本金 400 与手续费 6",
  "operationId": "postEntry",
  "method": "POST",
  "path_template": "/api/v1/books/{book_id}/entries",
  "params": {
    "book_id": "book_personal"
  },
  "headers": {
    "Idempotency-Key": "demo-command-003",
    "X-CSRF-Token": "<session-csrf>"
  },
  "status": 201,
  "body": {
    "kind": "repayment",
    "amount_minor": 40600,
    "currency": "CNY",
    "from_account_id": "salary",
    "debt_account_id": "card",
    "occurred_at": "2027-02-08T10:30:00+08:00",
    "allocations": [
      {
        "due_id": "term_1",
        "expected_version": 2,
        "principal_minor": 40000,
        "interest_minor": 0,
        "fee_minor": 600
      }
    ]
  },
  "response": {
    "id": "e_repay",
    "status": "posted",
    "version": 1,
    "book_seq": 32,
    "impact": {
      "cash_delta_minor": -40600,
      "debt_principal_delta_minor": -40000,
      "available_limit_minor": 920000,
      "due_remaining_minor": 0,
      "expense_delta_minor": 600
    }
  }
}
```

### 期次已被另一个设备核销

```json
{
  "title": "期次已被另一个设备核销",
  "operationId": "postEntry",
  "method": "POST",
  "path_template": "/api/v1/books/{book_id}/entries",
  "params": {
    "book_id": "book_personal"
  },
  "headers": {
    "Idempotency-Key": "demo-command-004",
    "X-CSRF-Token": "<session-csrf>"
  },
  "status": 409,
  "body": {
    "kind": "repayment",
    "amount_minor": 40600,
    "currency": "CNY",
    "from_account_id": "salary",
    "debt_account_id": "card",
    "occurred_at": "2027-02-08T10:30:00+08:00",
    "allocations": [
      {
        "due_id": "term_1",
        "expected_version": 2,
        "principal_minor": 40000,
        "interest_minor": 0,
        "fee_minor": 600
      }
    ]
  },
  "response": {
    "code": "DUE_CHANGED",
    "message": "期次已变化，请重新选择。",
    "request_id": "req_conflict",
    "current_version": 3
  }
}
```

### 每月 8 日出账，次月 8 日还款

```json
{
  "title": "每月 8 日出账，次月 8 日还款",
  "operationId": "setBillingRule",
  "method": "PUT",
  "path_template": "/api/v1/books/{book_id}/accounts/{account_id}/billing-rule",
  "params": {
    "book_id": "book_personal",
    "account_id": "card"
  },
  "headers": {
    "Idempotency-Key": "demo-command-006",
    "X-CSRF-Token": "<session-csrf>",
    "If-Match": "\"0\""
  },
  "status": 200,
  "body": {
    "close_day": 8,
    "inclusive": true,
    "due_mode": "fixed_day",
    "month_offset": 1,
    "due_day": 8,
    "valid_from": "2027-01-01",
    "remind_before_close": 1,
    "month_end_lead": 1,
    "remind_before_due": [
      1
    ],
    "notify_at": "09:00"
  },
  "response": {
    "account_id": "card",
    "version": 1,
    "rule": {
      "close_day": 8,
      "inclusive": true,
      "due_mode": "fixed_day",
      "month_offset": 1,
      "due_day": 8,
      "valid_from": "2027-01-01",
      "remind_before_close": 1,
      "month_end_lead": 1,
      "remind_before_due": [
        1
      ],
      "notify_at": "09:00"
    },
    "periods": [
      {
        "start": "2026-12-09",
        "end_exclusive": "2027-01-09",
        "close_date": "2027-01-08",
        "due_date": "2027-02-08",
        "reminder_dates": [
          "2027-01-07",
          "2027-01-30",
          "2027-02-07"
        ]
      },
      {
        "start": "2027-01-09",
        "end_exclusive": "2027-02-09",
        "close_date": "2027-02-08",
        "due_date": "2027-03-08",
        "reminder_dates": [
          "2027-02-07",
          "2027-02-27",
          "2027-03-07"
        ]
      },
      {
        "start": "2027-02-09",
        "end_exclusive": "2027-03-09",
        "close_date": "2027-03-08",
        "due_date": "2027-04-08",
        "reminder_dates": [
          "2027-03-07",
          "2027-03-30",
          "2027-04-07"
        ]
      }
    ]
  }
}
```

### 按授权每月更新 1200 元至 900 元

```json
{
  "title": "按授权每月更新 1200 元至 900 元",
  "operationId": "applyRun",
  "method": "POST",
  "path_template": "/internal/v1/plan-runs/{run_id}/apply",
  "params": {
    "run_id": "run_jan_27"
  },
  "headers": {
    "Idempotency-Key": "demo-command-012"
  },
  "status": 200,
  "body": {
    "candidate_id": "candidate_jan_27",
    "input_version": "book_42_seq_318",
    "expected_plan_version": 6,
    "consent_version": 3,
    "mode": "auto_update"
  },
  "response": {
    "run_month": "2027-01",
    "status": "applied",
    "plan_version": 7,
    "average_monthly_expense_minor": 450000,
    "old_planned_minor": 120000,
    "new_planned_minor": 90000,
    "saved_delta_minor": 0,
    "reason_codes": [
      "UPCOMING_REPAYMENT",
      "CASH_FLOOR"
    ]
  }
}
```

### 主动替另一位填付款需审批

```json
{
  "title": "主动替另一位填付款需审批",
  "operationId": "postEntry",
  "method": "POST",
  "path_template": "/api/v1/books/{book_id}/entries",
  "params": {
    "book_id": "book_pair"
  },
  "headers": {
    "Idempotency-Key": "demo-command-018",
    "X-CSRF-Token": "<session-csrf>"
  },
  "status": 202,
  "body": {
    "kind": "expense",
    "amount_minor": 12800,
    "currency": "CNY",
    "occurred_at": "2026-12-17T18:30:00+08:00",
    "category_id": "food",
    "splits": [
      {
        "member_id": "alice",
        "paid_minor": 0,
        "share_minor": 6400
      },
      {
        "member_id": "yao",
        "paid_minor": 12800,
        "share_minor": 6400
      }
    ]
  },
  "response": {
    "id": "approval_1",
    "kind": "expense",
    "subject_id": "proposal_1",
    "subject_version": 1,
    "initiator_id": "alice",
    "reviewer_id": "yao",
    "status": "pending",
    "summary": "对方填报你已支付 128 元，请核对。",
    "expires_at": "2026-12-18T18:30:00+08:00",
    "version": 1
  }
}
```

### 外部 Agent 请求与草稿回执

```json
{
  "jsonrpc": "2.0",
  "id": 17,
  "method": "tools/call",
  "params": {
    "name": "entry_prepare",
    "arguments": {
      "book_id": "book_pair",
      "request_id": "dinner-20261217-01",
      "kind": "expense",
      "amount_minor": 12800,
      "currency": "CNY",
      "occurred_at": "2026-12-17T18:30:00+08:00",
      "category_id": "food",
      "payer": "self",
      "split": "equal"
    }
  }
}
```

```json
{
  "jsonrpc": "2.0",
  "id": 17,
  "result": {
    "content": [
      {
        "type": "text",
        "text": "待你在网页确认。晚饭 128 元，每人 64 元。"
      }
    ],
    "structuredContent": {
      "draft_id": "d_17",
      "status": "pending_review",
      "self_share_minor": 6400,
      "receivable_minor": 6400,
      "review_path": "/b/book_pair/review/d_17",
      "expires_at": "2026-12-17T18:45:00+08:00"
    },
    "isError": false
  }
}
```

## 字段字典

**阅读示例**　`account_id:id` 是必填标识符，`tags?:*short` 是可省略的短文字数组。`*` 表示可空数组，`+` 表示至少一项，`=` 表示固定值，斜杠分隔枚举。框架不得把未知字段静默写入对象。共用类型在下表中定义。其余大写名称按字母顺序查下表后面的对象字典。

| 基础类型 | 定义 |
| --- | --- |
| id / key | ID 为 1–96 位字母、数字、下划线或连字符。幂等键至少 8 位 |
| money / amt / delta | 分，分别为正整数、非负整数、可带符号整数，绝对值不超过 9007199254740991 |
| n / pos / bool | 非负整数、正整数、布尔值 |
| str / name / short / text | 非空字符串，最长分别为 128、48、32、2000 个字符 |
| date / time / month / day / hm | 日期、带偏移时间戳、月份、1–31 的日号、24 小时制 HH:mm |
| token / cursor / mail / url / path | 不透明令牌、分页游标、邮箱、URI、站内草稿路径 |
| cur / rate / window / limit | CNY、年利率小数文本、3 或 6 或 12 或 all 的字符串、1–100 页大小 |
| scopeName / image_mime | 见 MCP 工具权限列。附件支持 image/jpeg、image/png、image/webp |
| Page 结尾 | items 为去掉 Page 的对象数组，末页省略 next_cursor。无需生成第二套分页信封 |


### A

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **AcceptInviteInput** | `invite_token:token` | — |
| **Account** | `id:id`、`name:name`、`class:ordinary/credit/long_term`、`subtype:cash/bank/wallet/credit_card/online_loan/mortgage/car/other`、`baseline_at?:time`、`baseline_minor?:delta`、`limit_minor?:amt`、`outstanding_minor?:amt`、`frozen_minor?:amt`、`revolving?:bool`、`restore_rule?:principal/final/manual`、`include_in_forecast:bool`、`balance_minor?:delta`、`available_limit_minor?:amt`、`free_minor?:delta`、`archived:bool`、`version:pos` | 未核对的余额与未知可用值省略。普通余额有符号，未还本金用正值表示。 |
| **AccountInput** | `name:name`、`class:ordinary/credit/long_term`、`subtype:cash/bank/wallet/credit_card/online_loan/mortgage/car/other`、`baseline_at?:time`、`baseline_minor?:delta`、`limit_minor?:amt`、`outstanding_minor?:amt`、`frozen_minor?:amt`、`revolving?:bool`、`restore_rule?:principal/final/manual`、`include_in_forecast:bool` | 普通账户可缺基准余额，未知不能写零。两类负债须有额度和循环设置，outstanding_minor 为正向欠款本金，不能与负余额重复相加。 |
| **Ack** | `id:id`、`status:str`、`version:n` | 只确认指定资源状态变更。 |
| **ActivateInstallmentInput** | `preview_id:id`、`expected_version:n` | — |
| **AdoptPlanInput** | `input_version:str` | — |
| **AllocateEntryInput** | `entry_id:id`、`entry_version:pos`、`amount_minor:money`、`use_reserved_minor:amt` | — |
| **Allocation** | `id:id`、`entry_id:id`、`amount_minor:money`、`use_reserved_minor:amt`、`version:pos` | — |
| **ApplyRunInput** | `candidate_id:id`、`input_version:str`、`expected_plan_version:n`、`consent_version:n`、`mode:suggest_only/auto_update` | — |
| **Approval** | `id:id`、`kind:str`、`subject_id:id`、`subject_version:n`、`initiator_id:id`、`reviewer_id:id`、`status:pending/approved/rejected/cancelled/expired`、`summary:text`、`expires_at:time`、`version:pos` | id 是审批号，subject_id 是被审批对象或提案号。 |
| **ApprovalDetails** | `approval:Approval`、`public_changes:+FieldChange` | 只含共同可见的字段差异。成员尚未加入时，审批详情只供邀请人查看。 |
| **Archive** | `id:id`、`name:name`、`frozen_at:time`、`unsettled_minor:delta` | — |
| **Audit** | `id:id`、`actor_label:str`、`action:str`、`occurred_at:time`、`result:str`、`subject_id?:id` | — |
| **Average** | `months:*Coverage`、`included_count:n`、`average_minor?:delta`、`book_seq:n` | 无完整月则缺省均值。已确认零消费月纳入，缺月不纳入。 |

### B

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Balances** | `positions:+Position`、`disputed_count:n`、`basis_seq:n` | — |
| **Batch** | `id:id`、`version:pos`、`state:preview/committed/partial/rolled_back`、`rows:+ImportFinding`、`income_minor:amt`、`expense_minor:delta`、`expires_at?:time` | — |
| **BillingRule** | `close_day?:day`、`inclusive:bool`、`due_mode:after_close/fixed_day/after_borrow/manual`、`month_offset?:n`、`due_day?:day`、`days_after?:n`、`valid_from:date`、`remind_before_close?:n`、`month_end_lead?:n`、`remind_before_due:*n`、`notify_at:hm` | fixed_day 需要 close_day、month_offset 与 due_day。after_close 按出账后 days_after 天。after_borrow 从借款月偏移。manual 采用机构表。提醒提前量按自然日计，0 表示当天。 |
| **BillingSettings** | `account_id:id`、`version:n`、`rule:BillingRule`、`periods:*Period` | 展示未来三期。 |
| **Book** | `id:id`、`name:name`、`kind:personal/pair`、`timezone:str`、`currency:cur`、`state:inviting/active/frozen`、`members:*Person`、`book_seq:n`、`version:pos` | — |
| **Borrow** | `kind:=borrow`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`debt_account_id:id`、`to_account_id:id`、`posted_on?:date`、`first_due_on?:date` | 借贷账户放款到普通账户。按规则占用额度，不计收入。 |
| **Breakdown** | `key:str`、`label:str`、`expense_minor:delta`、`count:n`、`previous_minor?:delta` | — |
| **Budget** | `month:month`、`limit_minor:amt`、`used_minor:delta`、`pending_minor:amt`、`remaining_minor:delta`、`daily_minor:amt`、`lines:*BudgetLine`、`version:pos` | — |
| **BudgetLine** | `category_id:id`、`limit_minor:amt`、`used_minor?:delta` | — |
| **BudgetSetting** | `category_id:id`、`limit_minor:amt` | — |

### C

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Candidate** | `candidate_id:id`、`input_version:str`、`expected_plan_version:n`、`consent_version:n`、`plans:*Plan`、`old_planned_minor:amt`、`new_planned_minor:amt`、`reason_codes:*str`、`expires_at:time` | — |
| **CashDay** | `date:date`、`income_minor:amt`、`payments_minor:amt`、`free_minor?:delta`、`below_floor:bool` | — |
| **CashSeries** | `days:*CashDay`、`lowest_on?:date`、`lowest_minor?:delta`、`missing:*str` | — |
| **Category** | `id:id`、`name:name`、`direction:income/expense`、`parent_id?:id`、`icon?:str`、`rank:n`、`archived:bool`、`version:pos` | — |
| **Credentials** | `email:mail`、`password:string` | 密码为 8 至 128 个字符，注册时不能全为空白 |
| **Change** | `seq:pos`、`resource:str`、`resource_id:id`、`action:upsert/remove/invalidate`、`version:n` | — |
| **ChangeLoanInput** | `preview_id:id`、`reason:text` | — |
| **Changes** | `items:*Change`、`next_after:n`、`has_more:bool` | next_after 是服务端已扫描位置，可能跨过本人无权查看的事件。 |
| **ChatInput** | `text:text`、`conversation_id?:id` | — |
| **CloseClaimInput** | `reason:text` | — |
| **CommitImportInput** | `rows:+RowResolution` | — |
| **ConfirmLimitInput** | `actual_available_minor:amt`、`occurred_at:time`、`reason:text`、`entry_id?:id` | — |
| **Connection** | `id:id`、`client_name:str`、`scopes:*scopeName`、`book_ids:*id`、`state:pending/active/revoked/expired`、`expires_at:time`、`version:pos` | — |
| **Coverage** | `month:month`、`state:complete/missing/review`、`expense_minor?:delta`、`reason?:text`、`version:n` | — |
| **CreateBookInput** | `name:name`、`kind:personal/pair`、`timezone:str`、`currency:cur` | — |
| **CreateCategoryInput** | `direction:income/expense`、`name:name`、`parent_id?:id`、`icon?:str` | — |
| **CreateTemplateInput** | `name:name`、`kind:expense/income`、`category_id:id`、`account_id?:id`、`amount_minor?:money` | — |

### D

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **DatedCost** | `on:date`、`amount_minor:money` | — |
| **DebtDue** | `id:id`、`account_id:id`、`source_type:statement/installment/loan`、`source_id:id`、`sequence:pos`、`due_on:date`、`principal_minor:amt`、`interest_minor:amt`、`fee_minor:amt`、`paid_minor:amt`、`remaining_minor:amt`、`state:future/open/partial/settled/overdue`、`version:pos` | — |
| **DebtTotal** | `principal_minor:amt`、`interest_minor:amt`、`fee_minor:amt`、`payable_minor:amt`、`paid_minor:amt`、`remaining_minor:amt`、`earlier_overdue_minor:amt`、`outstanding_principal_minor:amt` | 前七项按到期日口径，最后一项为查询日本金快照。 |
| **DecideApprovalInput** | `decision:approve/reject`、`reason?:text` | — |
| **DecidePlanStepInput** | `action:change/skip/saved`、`planned_minor?:amt`、`actual_event_id?:id` | — |
| **Dispute** | `id:id`、`entry_id:id`、`raised_by:id`、`reason:text`、`state:open/resolved`、`version:pos` | — |
| **Draft** | `id:id`、`status:incomplete/pending_review/awaiting_approval/posted/expired/cancelled`、`version:pos`、`data?:EntryInput`、`origin:assistant/mcp`、`missing:*str`、`warnings:*text`、`expires_at:time`、`entry_id?:id`、`approval_id?:id` | 缺必填时不提供完整 data，依据 missing 补齐后替换。 |
| **DueLine** | `due_on:date`、`principal_minor:amt`、`interest_minor:amt`、`fee_minor:amt` | 均为本期金额，三项合计为本期应还。 |

### E

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Earn** | `kind:=income`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`account_id:id`、`category_id?:id`、`new_category?:NewCategory`、`merchant?:str`、`channel?:str`、`goal_uses?:*GoalUse` | 指定普通账户和一种分类。 |
| **EditCategoryInput** | `name?:name`、`parent_id?:id`、`icon?:str`、`rank?:n`、`archived?:bool` | — |
| **EditDraftInput** | `data:EntryInput` | — |
| **Entry** | `id:id`、`version:pos`、`book_seq:pos`、`status:posted/voided/disputed`、`created_by:id`、`source:manual/import/assistant/mcp/schedule/system`、`data:EntryData`、`refundable_minor?:amt`、`reimbursable_minor?:amt` | 当前生效版本。新建分类在读取时返回最终 category_id。 |
| **EntryData** | `EntryInput` / `LinkedReturn` | 读取流水及版本快照的数据。 |
| **EntryInput** | `Spend` / `Earn` / `Transfer` / `Borrow` / `Repayment` / `PersonalDebt` | 按 kind 选一。退款与报销回款使用原单下的专用命令。 每个对象须匹配且仅匹配一种结构。 |
| **EntryRevision** | `version:pos`、`actor_id:id`、`changed_at:time`、`reason:text`、`data:EntryData`、`state:posted/disputed/voided` | — |
| **Error** | `code:str`、`message:text`、`request_id:id`、`fields?:*FieldError`、`current_version?:n`、`retry_after_seconds?:n` | 失败统一根对象。跨本错误不泄露字段、余额或版本。 |
| **ExportJob** | `id:id`、`status:queued/running/ready/expired/failed`、`expires_at?:time`、`reason?:text` | — |

### F

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **FieldChange** | `field:str`、`before?:text`、`after?:text` | — |
| **FieldError** | `field:str`、`code:str`、`message:text`、`allowed_minor?:amt` | field 为请求字段名或 JSON Pointer。 |
| **Financing** | `id:id`、`account_id:id`、`version:pos`、`state:active/settled/superseded`、`principal_minor:money`、`remaining_principal_minor:amt`、`next_due_on?:date`、`terms:pos` | 实际还款表调用 listDues，source_id 传本 id。 |
| **FinancingPreview** | `preview_id:id`、`source_version:n`、`expires_at:time`、`principal_minor:money`、`interest_minor:amt`、`fees_minor:amt`、`total_minor:money`、`lines:+DueLine` | 试算快照绑定本人、账户、输入与版本，确认必须复核有效期、余量和来源。 |
| **ForecastInput** | `start_on:date`、`pay_dates:+date`、`opening_free_minor:delta`、`recurring_income_minor:amt`、`fixed_minor:amt`、`daily_budget_per_cycle_minor:amt`、`other_goals_minor:amt`、`annual_reserve_minor:amt`、`floor_minor:amt`、`one_offs?:*DatedCost` | 仅私人手动场景允许覆盖现金假设。紧盯每日最低余额与已登记的还款日，勿重复扣还款。 |

### G

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Goal** | `id:id`、`version:pos`、`state:pending/active/paused/reached/using/archived`、`definition:GoalInput`、`reserved_minor:amt`、`spent_minor:delta`、`gap_minor?:amt` | — |
| **GoalEvent** | `id:id`、`member_id:id`、`type:reserve/release/move/spend/restore/declare`、`amount_minor:money`、`occurred_at:time`、`entry_id?:id`、`goal_version:pos` | — |
| **GoalInput** | `name:name`、`mode:save/spend/combined`、`start_on:date`、`target_minor?:money`、`cap_minor?:money`、`deadline?:date`、`priority:n`、`pledges?:*Pledge` | save 必须给 target_minor，spend 必须给 cap_minor，combined 两项都给。共同承诺合计匹配目标。 |
| **GoalUse** | `goal_id:id`、`amount_minor:money`、`use_reserved_minor:amt` | 实际动用额不大于本笔分配额及本人已预留。 |

### I

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Impact** | `account_delta_minor?:delta`、`cash_delta_minor?:delta`、`debt_principal_delta_minor?:delta`、`expense_delta_minor:delta`、`budget_remaining_minor?:delta`、`available_limit_minor?:amt`、`due_remaining_minor?:amt` | 仅返回有权限且适用的变动。多期还款的剩余值合计本次分配到的期次。 |
| **ImportFinding** | `row_no:pos`、`state:ready/duplicate/review/invalid/posted/rolled_back/blocked`、`message?:text`、`entry_id?:id`、`duplicate_id?:id` | — |
| **ImportRow** | `row_no:pos`、`external_id?:str`、`occurred_at?:time`、`kind?:str`、`amount_minor?:money`、`account_name?:str`、`to_account_name?:str`、`category_name?:str`、`merchant?:str`、`original_external_id?:str`、`state?:str` | 允许不完整行供预检。外部编号用文本。已识别还款须补齐期次分配。 |
| **InstalInput** | `account_id:id`、`source_entry_id?:id`、`source_statement_id?:id`、`financed_minor:money`、`terms:pos`、`first_due_on:date`、`fee_mode:none/per_term/upfront/custom`、`fee_minor?:amt`、`restore_rule:principal/final/manual`、`lines?:+DueLine` | 二选一指定消费单或整张账单。费用额按 fee_mode 表示每期或首期一次，custom 必须给逐期表。 |
| **Invitation** | `id:id`、`invite_token:token`、`expires_at:time`、`version:pos` | — |
| **InvitePreview** | `book_name:name`、`inviter:Person`、`expires_at:time`、`sharing_notice:text` | — |

### L

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **LimitEvent** | `id:id`、`occurred_at:time`、`delta_minor:delta`、`reason:text`、`entry_id?:id`、`available_minor:amt`、`version:pos` | — |
| **LinkSharedEntryInput** | `shared_book_id:id`、`shared_entry_id:id`、`shared_version:pos`、`private_entry_id?:id`、`account_id?:id`、`share_only:bool` | — |
| **LinkedReturn** | `kind:refund/reimbursement`、`origin_id:id`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`account_id?:id`、`refund_member_id?:id` | 退款、报销回款的完整行，用于读取、导入和版本更正。 |
| **Loan** | `id:id`、`version:pos`、`contract:LoanInput`、`schedule:Financing` | — |
| **LoanInput** | `account_id:id`、`principal_minor:money`、`annual_rate:rate`、`term_months:pos`、`first_due_on:date`、`due_day:day`、`method:interest_first/equal_principal/annuity/custom`、`disbursed_on:date`、`baseline_on?:date`、`remaining_principal_minor?:amt`、`paid_terms?:n`、`fee_minor?:amt`、`lines?:+DueLine` | 合同额度取账户。年限×12 加余月，最多 480 期。annual_rate 为年利率小数文本，6% 传 0.06。自定义必传逐期表。存量贷款可录基准剩余本金。 |

### M

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **MatchOccurrenceInput** | `entry_id:id`、`amount_minor:money` | — |
| **MergeCategoryInput** | `preview_id:id`、`budget_policy:keep_target/keep_source/combine` | — |
| **MergePreview** | `preview_id:id`、`entry_count:n`、`template_count:n`、`budget_months:*month`、`expires_at:time` | — |
| **Message** | `id:id`、`conversation_id:id`、`role:user/assistant`、`text:text`、`created_at:time`、`drafts?:*Draft`、`report_id?:id` | — |

### N

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **NewCategory** | `name:name`、`parent_id?:id` | 规范化后同名则复用。缺省 parent_id 表示根。 |
| **Notice** | `id:id`、`book_id?:id`、`kind:str`、`title:str`、`created_at:time`、`read:bool`、`target_id?:id`、`version:pos` | — |

### O

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Occurrence** | `id:id`、`schedule_id?:id`、`due_id?:id`、`due_on:date`、`label:str`、`amount_minor:amt`、`remaining_minor:amt`、`state:pending/partial/matched/skipped/overdue`、`version:pos` | — |
| **OpenLoanInput** | `preview_id:id`、`expected_version:n`、`disbursement_entry_id?:id` | — |

### P

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **PaymentPart** | `due_id:id`、`expected_version:pos`、`principal_minor:amt`、`interest_minor:amt`、`fee_minor:amt` | 指定一期的实际分配。四舍五入前禁止二进制浮点记账。 |
| **Period** | `start:date`、`end_exclusive:date`、`close_date:date`、`due_date:date`、`reminder_dates:*date` | — |
| **Person** | `id:id`、`display_name:name`、`email?:mail`、`avatar_url?:url` | — |
| **PersonalDebt** | `kind:lend/collect/borrow_personal/return_personal`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`account_id:id`、`counterparty:str`、`origin_id?:id` | 私人借出、收回、借入与归还。收回和归还必传原单。 |
| **Plan** | `id:id`、`goal_id:id`、`mode:easy/on_time/early`、`version:pos`、`input_version:str`、`status:simulated/active/stale/superseded`、`steps:*Step`、`shortfall_minor:amt`、`reaches_on?:date` | — |
| **Pledge** | `member_id:id`、`amount_minor:amt` | — |
| **Policy** | `mode:off/suggest_only/auto_update`、`goal_ids:*id`、`day:day`、`local_time:hm`、`timezone:str`、`window:window`、`floor_minor:amt`、`cap_minor:amt`、`allow_increase:bool`、`notify:bool`、`consent_version:n`、`version:n`、`next_run_at?:time` | — |
| **PolicyInput** | `mode:off/suggest_only/auto_update`、`goal_ids:*id`、`day:day`、`local_time:hm`、`timezone:str`、`window:window`、`floor_minor:amt`、`cap_minor:amt`、`allow_increase:bool`、`notify:bool` | 每人每本一个策略，选中目标共用上限。off 撤回授权，月末取实际最后一日。 |
| **Position** | `member_id:id`、`net_paid_minor:delta`、`burden_minor:delta`、`settled_out_minor:amt`、`settled_in_minor:amt`、`net_minor:delta` | 净额为正应收、为负应付。两人相加严格等于零。 |
| **PostReimbursementInput** | `account_id:id`、`amount_minor:money`、`occurred_at:time`、`note?:text` | — |
| **Preferences** | `timezone:str`、`hide_amounts:bool`、`offline_enabled:bool`、`ai_enabled:bool`、`notify:bool`、`quiet_start?:hm`、`quiet_end?:hm` | — |
| **PreviewCategoryMergeInput** | `target_id:id` | — |
| **PreviewImportInput** | `source:str`、`source_account_id:id`、`rows:+ImportRow` | — |
| **PreviewInviteInput** | `invite_token:token` | — |
| **PreviewLoanChangeInput** | `reason:rate_change/prepay/payoff/correction`、`effective_on:date`、`annual_rate?:rate`、`prepay_minor?:amt`、`strategy?:lower_payment/shorter_term`、`lines?:+DueLine` | — |
| **PrivateLink** | `id:id`、`shared_entry_id:id`、`shared_version:pos`、`private_entry_id?:id`、`share_minor:amt`、`state:current/stale/detached`、`version:pos` | — |
| **ProposeSettlementInput** | `from_member_id:id`、`to_member_id:id`、`basis_seq:n`、`amount_minor:money` | — |

### R

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **RaiseDisputeInput** | `reason:text` | — |
| **Receipt** | `id:id`、`status:posted/voided/restored`、`version:pos`、`book_seq:pos`、`impact:Impact`、`category_id?:id`、`category_created?:bool` | 正式流水回执。id 对应流水，携带入账结果和账本序号。 |
| **ReconcileAccountInput** | `at:time`、`actual_minor:delta`、`mode:check/adjust/baseline`、`reason?:text` | — |
| **ReconcileResult** | `account:Account`、`calculated_minor?:delta`、`difference_minor?:delta`、`adjustment_id?:id`、`state:matched/different/adjusted/baseline_set` | — |
| **ReconcileStatementInput** | `due_date:date`、`statement_minor:amt`、`minimum_minor?:amt`、`reason:text` | — |
| **RecordGoalEventInput** | `type:reserve/release/move/restore/declare`、`amount_minor:money`、`occurred_at:time`、`account_id?:id`、`transfer_id?:id`、`target_goal_id?:id`、`target_version?:pos`、`private_reservation_id?:id`、`refund_id?:id` | — |
| **RefreshPrivateLinkInput** | `shared_version:pos`、`refund_account_id?:id` | — |
| **RefundInput** | `amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`account_id?:id`、`refund_member_id?:id` | 原单来自路径。私人退款指定到账账户，共同退款指定收款成员并按原应担冲回。 |
| **RejectSettlementInput** | `reason:text` | — |
| **RenameBookInput** | `name:name` | — |
| **Repayment** | `kind:=repayment`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`from_account_id:id`、`debt_account_id:id`、`allocations:+PaymentPart`、`release_status?:confirmed/pending` | 普通账户还本付息。所有分配合计须等于实付总额。未到账时先标预计释放，确认后再变更可用额度。 |
| **ReplaceScheduleInput** | `rule:ScheduleInput`、`active:bool`、`effective_on:date` | — |
| **Report** | `from:date`、`to:date`、`income_minor:amt`、`gross_expense_minor:amt`、`returned_minor:amt`、`net_expense_minor:delta`、`surplus_minor:delta`、`cash_delta_minor?:delta`、`groups:*Breakdown`、`complete:bool`、`report_id:id`、`book_seq:n` | — |
| **RequestExportInput** | `format:csv/json`、`from?:date`、`to?:date`、`category_id?:id`、`account_id?:id` | — |
| **RequestState** | `state:processing/succeeded/failed`、`status_code?:n`、`resource_id?:id`、`operation_id:str`、`code?:str` | — |
| **ResolveDisputeInput** | `reason:text` | — |
| **RestoreEntryInput** | `revision:pos`、`reason:text` | — |
| **RestorePlanRunInput** | `expected_plan_version:n` | — |
| **ReviseEntryInput** | `data:EntryData`、`reason:text` | — |
| **ReviseInstallmentInput** | `reason:text`、`lines:+DueLine` | — |
| **RowResolution** | `row_no:pos`、`action:keep/skip/merge`、`replace_with?:EntryData`、`existing_entry_id?:id` | — |
| **Run** | `id:id`、`state:pending/running/finished/failed/cancelled`、`run_month:month`、`consent_version:n`、`result?:RunResult`、`version:pos` | — |
| **RunContext** | `run_id:id`、`run_month:month`、`input_version:str`、`consent_version:n`、`expected_plan_version:n`、`average:Average`、`projected_income_minor:amt`、`upcoming_debt_minor:amt`、`goal_ids:*id`、`missing:*str` | 按本人授权裁剪，不返回原始流水、对话、银行卡。 |
| **RunResult** | `run_month:month`、`status:applied/suggested/blocked/failed/unchanged`、`plan_version:n`、`average_monthly_expense_minor?:delta`、`old_planned_minor:amt`、`new_planned_minor:amt`、`saved_delta_minor:delta`、`reason_codes:*str` | 金额为目标组合计。saved_delta_minor 恒为 0。 |

### S

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Scenario** | `mode:easy/on_time/early`、`suggested_minor:amt`、`shortfall_minor:amt`、`reaches_on?:date` | — |
| **Schedule** | `id:id`、`version:pos`、`active:bool`、`rule:ScheduleInput` | — |
| **ScheduleInput** | `name:name`、`kind:expense/income/subscription/saving`、`first_due_on:date`、`frequency:once/weekly/monthly/yearly`、`amount_minor:money`、`account_id?:id`、`category_id?:id`、`ends_on?:date`、`lead_days:*n` | 债务提醒由到期表生成，不在这里重复创建。共同本禁止传私人账户。 |
| **Session** | `user:Person`、`csrf_token:token`、`expires_at:time`、`default_book_id:id` | Cookie 由服务端下发，JSON 不含 Cookie。 |
| **SetBudgetInput** | `limit_minor:amt`、`lines:*BudgetSetting` | — |
| **SetGrantsInput** | `book_id:id`、`scopes:*scopeName`、`expires_at:time` | — |
| **SetMonthCoverageInput** | `state:complete/missing/review`、`reason:text` | — |
| **Settings** | `timezone:str`、`hide_amounts:bool`、`offline_enabled:bool`、`ai_enabled:bool`、`notify:bool`、`quiet_start?:hm`、`quiet_end?:hm`、`version:n` | — |
| **Settlement** | `id:id`、`from_member_id:id`、`to_member_id:id`、`amount_minor:money`、`basis_seq:n`、`state:proposed/sent/confirmed/rejected/stale/expired`、`version:pos` | — |
| **SharedGrant** | `id:id`、`client_name:str`、`scopes:*scopeName`、`state:active/pending/revoked`、`version:pos` | — |
| **SimulateRunInput** | `input_version:str`、`consent_version:n`、`expected_plan_version:n` | — |
| **Simulation** | `plans:*Plan`、`missing:*str`、`warnings:*text`、`source_months:*month` | 资料齐全返回轻松、按期、提前三档。不足时列出缺项。 |
| **SimulationInput** | `goal_id:id`、`as_of:date`、`target_minor?:money`、`deadline?:date`、`assumptions?:ForecastInput` | 无覆盖值时从已核对账单读取。共同试算只取公开承诺。 |
| **Spend** | `kind:=expense`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`category_id?:id`、`new_category?:NewCategory`、`merchant?:str`、`channel?:str`、`goal_uses?:*GoalUse`、`account_id?:id`、`splits?:+Split`、`claim_minor?:amt`、`outside_budget?:bool` | 已有分类和新分类严格二选一。个人本传扣款账户，情侣本只传完整分摊，不允许附私人账户。报销额不能超出总额。 |
| **Split** | `member_id:id`、`paid_minor:amt`、`share_minor:amt` | 实付与应担均非负，两列各自合计等于本笔总额。 |
| **Statement** | `id:id`、`account_id:id`、`period:Period`、`statement_minor:amt`、`converted_minor:amt`、`outstanding_minor:amt`、`minimum_minor?:amt`、`state:open/issued/partial/paid/overdue`、`version:pos` | — |
| **Step** | `id:id`、`due_on:date`、`planned_minor:amt`、`minimum_free_minor?:delta`、`state:planned/saved/skipped`、`actual_event_id?:id`、`version:pos` | — |

### T

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **Template** | `id:id`、`name:name`、`kind:expense/income`、`category_id:id`、`account_id?:id`、`amount_minor?:money`、`version:pos` | — |
| **Transfer** | `kind:=transfer`、`amount_minor:money`、`currency:cur`、`occurred_at:time`、`note?:text`、`tags?:*short`、`attachment_ids?:*id`、`from_account_id:id`、`to_account_id:id`、`fee_minor?:amt` | 限不同普通账户。手续费另列支出，主金额不含手续费。 |

### U

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **UpdateAccountInput** | `name?:name`、`limit_minor?:amt`、`frozen_minor?:amt`、`restore_rule?:principal/final/manual`、`include_in_forecast?:bool`、`archived?:bool` | — |
| **UpdateGoalInput** | `definition:GoalInput`、`state:active/paused/using/archived` | — |
| **Upload** | `name:str`、`mime:image_mime`、`bytes:pos` | — |
| **UploadTicket** | `id:id`、`put_url:url`、`expires_at:time` | 客户端在有效期内 PUT 原始二进制到私有存储地址，Content-Type 与申请值一致。 |

### V

| 对象 | 字段或互斥类型 | 说明 |
| --- | --- | --- |
| **VisibleBook** | `id:id`、`alias:name`、`currency:cur`、`timezone:str` | — |
| **VisibleGoal** | `id:id`、`name:name`、`reserved_minor:amt`、`gap_minor?:amt`、`deadline?:date`、`pledged_minor?:amt` | — |
| **VisibleLine** | `id:id`、`occurred_at:time`、`kind:str`、`amount_minor:money`、`category_id?:id` | — |
| **VisibleOption** | `id:id`、`alias:name` | — |
| **VoidEntryInput** | `reason:text` | — |

## 协议参考

HTTP 契约按 [OpenAPI 3.1](https://spec.openapis.org/oas/v3.1.0.html) 描述。站内会话和防伪请求头参照 [OWASP CSRF 防护指南](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html)。外部连接按 [MCP 传输](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)、[授权](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization) 和 [工具规范](https://modelcontextprotocol.io/specification/2025-11-25/server/tools) 实现。金额口径与审批规则是本项目的设计约定。
