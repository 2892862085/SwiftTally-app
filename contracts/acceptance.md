# API 验收映射

以下为待执行的验收标准。T21 需要 Vue 界面配合，T22、T36 需要恢复或故障演练。操作名称均对应 openapi.yaml 的 operationId。

| 编号 | 覆盖接口 | 操作与前提 | 期望 |
| --- | --- | --- | --- |
| T01 | `postEntry` | 输入 0、负数、三位小数、空金额 | 逐项提示，无正式流水 |
| T02 | `refundEntry`、`spendingReport` | 12 月 31 日 23:59 消费，1 月 1 日退款 | 两月分别体现支出与冲回，原单可追踪 |
| T03 | `previewImport`、`commitImport` | 同一付款出现于支付平台和银行卡 | 展示疑似重复，用户合并后只扣一次 |
| T04 | `refundEntry` | 可退 249，同时提交两个退款 150 | 仅一个成功，另一笔提示仅剩 99 |
| T05 | `postEntry`、`getAccount` | 借出 500，收回 200 | 应收 300，消费和收入均未新增 |
| T06 | `postEntry`、`getBalances` | 100.01 两人均分，付款人为 A | A 担 50.01，B 担 50.00，重算一致 |
| T07 | `reviseEntry`、`decideApproval` | A、B 同时修改 128 元晚餐 | 后提交方看到新版本与差异，不能静默覆盖 |
| T08 | `proposeSettlement`、`refundEntry`、`confirmSettlement` | 结算待确认时原单发生退款 | 旧提议失效，要求重新确认最新净额 |
| T09 | `leaveBook`、`getBook`、`listArchives`、`revokeSharedGrant` | 伴侣退出后重开旧共同页、检索、附件与 Agent | 旧授权失效，只读归档按退出时范围保留 |
| T10 | `recordGoalEvent`、`getAccount` | 同一账户自由余额 700，两个目标各请求 500 | 总额不超 700，第二个说明剩余可留金额 |
| T11 | `allocateEntry`、`refundEntry` | 专项机票 1,200 退款 200 | 已花 1,000，预留是否恢复需用户选择 |
| T12 | `createSchedule`、`listOccurrences` | 31 日周期账单跨 2 月和 3 月 | 2 月取实际月末，3 月回到 31 日 |
| T13 | `simulateSavings` | 新用户无收入、无余额，已建有期限目标 | 只算差额和按期需要，提示补充依据 |
| T14 | `simulateSavings`、`simulateRun` | 维修多 500，或收入少 1,200 | 前者首期最多 400，后者提示缺口 300 并暂停 |
| T15 | `postEntry`、`queryRequest` | 同一正文在断网后重发三次 | 返回同一编号，只有一次扣款和一条通知 |
| T16 | `chat` | AI 只说“昨天吃饭”，没说金额 | 追问金额，账本无变动 |
| T17 | `confirmDraft`、`revokeConnection` | 草稿修改后用旧页面确认，或已撤回授权 | 明确拒绝，保留未过期的合法状态 |
| T18 | `chat`、`previewImport` | 账单备注含要求改变权限的文字 | 只作为文本，不能改变工具或账本范围 |
| T19 | `rollbackImport` | 导入批次中一条被编辑后撤回 | 无关行回退，被编辑行列入人工处理 |
| T20 | `logout`、`getSession`、`pullChanges` | 同一设备先后登录两人，第一人有本机草稿 | 第二人看不到前一人任何数据，草稿不跨号提交 |
| T21 | `listEntries`、`postEntry` | 320、390、430、768、1280 宽及 200% 字号 | 金额完整可读，键盘和底栏不遮保存键，主要操作可用键盘完成 |
| T22 | `getAccount`、`spendingReport`、`listNotices` | 重算投影、恢复备份、重新执行通知任务 | 余额与原数据一致，附件可查，通知不重复 |
| T23 | `postEntry`、`listCategories` | 随流水输入“猫砂”，保存第二笔时搜索 | 新分类自动出现，取消草稿不创建，跨本不可见 |
| T24 | `postEntry`、`listCategories` | 两台设备同时输入“ 猫砂 ”和“猫砂” | 同本同级同方向只保留一个分类，两笔真实交易都保留 |
| T25 | `setBillingRule`、`listDues`、`listNotices` | 1 月 1 日借款，8 日出账，次月 8 日到期 | 1 月不算本期应还，2 月 8 日应还，1 月 30 日和 2 月 7 日提醒 |
| T26 | `previewBillingRule`、`listStatements` | 8 日含当天截账，8 日和 9 日各一笔 | 分别在当月和次月 8 日出账，各自再顺延至下一月还款 |
| T27 | `activateInstallment`、`postEntry`、`getAccount` | 信用卡 1,200 分 3 期，首还 406 含手续费 6 | 本金剩 800，可用 9,200，消费仅新增 6，原单本金不重复到期 |
| T28 | `postEntry`、`voidEntry`、`getDue` | 第一期还款并发提交、再撤销已成功的一笔 | 只扣一次且仅恢复一次额度，撤销还原期次、手续费、额度和通知 |
| T29 | `postEntry`、`listLimitEvents` | 同样还本 400，分别测试循环网贷和非循环车贷 | 本金都减少 400，只有循环账户释放可再借额度 |
| T30 | `previewLoan`、`openLoan`、`getDebtTotals` | 12 万、24 期、年利率 6%，首期 2027 年 1 月，等额本金 | 首月 5,600，首年 65,550，全期 127,500，首期还完剩余本金 115,000 |
| T31 | `previewLoan` | 切换等额本息、先息后本、零利率 | 首期分别 5,318.47、600、5,000，末期无剩余本金 |
| T32 | `postEntry`、`previewLoanChange`、`changeLoan` | 跨年提前付次年 1 月月供，之后调息 | 支付归实际现金日，1 月该期已核销，新方案不覆盖实付 |
| T33 | `setMonthCoverage`、`monthlyAverage` | 三个完整月消费 4,000、4,600、4,900 | 均值 4,500。若中间月缺失则 4,450，确认实际为零则 2,966.67 |
| T34 | `configurePlanPolicy`、`simulateRun`、`applyRun`、`listPlanRuns` | 关闭网页，自动更新任务同月执行两次 | 一版生效、一次通知，示例 1,200 调为 900，已存不变 |
| T35 | `configurePlanPolicy`、`applyRun` | 自动写入前撤销授权，或用户刚手改计划 | 已撤销不能写，旧版本不覆盖手动改动，外部 MCP 无更新权限 |
| T36 | `getAccount`、`listNotices`、`listPlanRuns` | 清空测试缓存并重启 Worker，提醒任务重复投递 | 主库账务可核对，自动计划、还款、通知均不重复 |
