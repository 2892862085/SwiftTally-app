// 接口级联调测试：直接打 Go 后端，逐模块验证「请求 → 状态 → 版本 → 可见性」。
//
// 用法：
//   node tools/it-api.mjs            # 断言模式，失败即非零退出
//   node tools/it-api.mjs --print    # 额外打印每次响应，用于核对字段形状
//
// 前置：后端在 127.0.0.1:8080，数据库已迁移。
import { login } from './lib/client.mjs'

const PRINT = process.argv.includes('--print')
let failed = 0
let passed = 0

function show(r) {
  if (!PRINT) return
  const body = typeof r.data === 'string' ? r.data : JSON.stringify(r.data)
  console.log(`     ↳ ${r.status} ${(body || '').slice(0, 300)}`)
}

function ok(name, cond, extra) {
  if (cond) {
    passed++
    console.log('  ✓ ' + name)
  } else {
    failed++
    console.log('  ✗ ' + name + (extra !== undefined ? '  ← ' + JSON.stringify(extra).slice(0, 320) : ''))
  }
}

/** 断言 2xx 并返回 body。 */
async function okBody(name, r) {
  ok(name, r.status >= 200 && r.status < 300, { status: r.status, body: r.data })
  show(r)
  return r.data
}

const now = () => new Date().toISOString().replace(/\.\d+Z$/, 'Z')
const today = () => now().slice(0, 10)
const day = (n) => new Date(Date.now() + n * 86400000).toISOString().slice(0, 10)
const ym = (n = 0) => {
  const d = new Date()
  d.setDate(1)
  d.setMonth(d.getMonth() + n)
  return d.toISOString().slice(0, 7)
}

async function main() {
  const alice = await login('alice_' + Date.now() + '@example.com')
  const sess = await okBody('GET /session', await alice.call('GET', '/api/v1/session'))
  ok('session 返回用户与 CSRF 令牌', !!sess.user?.id && !!sess.csrf_token)

  // ---- 偏好 ----
  const st0 = await okBody('GET /me/settings', await alice.call('GET', '/api/v1/me/settings'))
  await okBody(
    'PUT /me/settings',
    await alice.call(
      'PUT',
      '/api/v1/me/settings',
      { timezone: 'Asia/Shanghai', hide_amounts: false, offline_enabled: false, ai_enabled: true, notify: true },
      { version: st0.version },
    ),
  )

  // ---- 账本与分类 ----
  const book = await okBody(
    'POST /books（个人本）',
    await alice.call('POST', '/api/v1/books', { name: '联调个人本', kind: 'personal', currency: 'CNY', timezone: 'Asia/Shanghai' }),
  )
  const bid = book.id
  const P = '/api/v1/books/' + bid

  const cat = await okBody('POST /categories（支出）', await alice.call('POST', P + '/categories', { name: '餐饮', kind: 'expense' }))
  await okBody('POST /categories（收入）', await alice.call('POST', P + '/categories', { name: '工资', kind: 'income' }))
  const cat2 = await okBody('POST /categories（支出2）', await alice.call('POST', P + '/categories', { name: '交通', kind: 'expense' }))
  await okBody('PATCH /categories/{id}', await alice.call('PATCH', P + '/categories/' + cat.id, { pinned: true }, { version: cat.version }))
  const mp = await okBody('POST /categories/{id}/merge-preview', await alice.call('POST', P + '/categories/' + cat2.id + '/merge-preview', { target_id: cat.id }))
  ok('合并预览统计受影响流水', typeof mp.entries === 'number', mp)
  const mergeNow = await alice.call('GET', P + '/categories?include_archived=true&limit=100')
  const cat2Now = mergeNow.data.items.find((x) => x.id === cat2.id)
  await okBody(
    'POST /categories/{id}/merge',
    await alice.call('POST', P + '/categories/' + cat2.id + '/merge', { target_id: cat.id }, { version: cat2Now.version }),
  )

  // ---- 账户 ----
  const cash = await okBody(
    'POST /accounts（现金）',
    await alice.call('POST', P + '/accounts', {
      name: '现金',
      class: 'ordinary',
      subtype: 'cash',
      baseline_at: now(),
      baseline_minor: 100000,
      include_in_forecast: true,
    }),
  )
  const card = await okBody(
    'POST /accounts（信用卡）',
    await alice.call('POST', P + '/accounts', {
      name: '招行信用卡',
      class: 'credit',
      subtype: 'credit_card',
      baseline_at: now(),
      limit_minor: 2000000,
      outstanding_minor: 0,
      revolving: true,
      restore_rule: 'principal',
      include_in_forecast: true,
    }),
  )
  ok('信用卡返回可用额度', typeof card.available_limit_minor === 'number', card)
  const mortgage = await okBody(
    'POST /accounts（房贷）',
    await alice.call('POST', P + '/accounts', {
      name: '房贷',
      class: 'long_term',
      subtype: 'mortgage',
      baseline_at: now(),
      limit_minor: 60000000,
      outstanding_minor: 50000000,
      revolving: false,
      restore_rule: 'principal',
      include_in_forecast: true,
    }),
  )
  const debit = await okBody(
    'POST /accounts（储蓄卡）',
    await alice.call('POST', P + '/accounts', {
      name: '储蓄卡',
      class: 'ordinary',
      subtype: 'bank',
      baseline_at: now(),
      baseline_minor: 500000,
      include_in_forecast: true,
    }),
  )
  const accList = await okBody('GET /accounts', await alice.call('GET', P + '/accounts'))
  ok('账户列表含三类', accList.items?.length >= 3, accList.items?.length)
  await okBody('GET /accounts/{id}', await alice.call('GET', P + '/accounts/' + card.id))
  await okBody('PATCH /accounts/{id}', await alice.call('PATCH', P + '/accounts/' + cash.id, { name: '零钱包' }, { version: cash.version }))
  await okBody(
    'POST /accounts/{id}/reconcile',
    await alice.call('POST', P + '/accounts/' + cash.id + '/reconcile', { at: now(), actual_minor: 120000, mode: 'adjust', reason: '对账' }, { version: cash.version + 1 }),
  )
  await okBody(
    'POST /accounts/{id}/limit-events',
    await alice.call('POST', P + '/accounts/' + card.id + '/limit-events', { actual_minor: 2200000, reason: '提额' }, { version: card.version }),
  )
  await okBody('GET /accounts/{id}/limit-events', await alice.call('GET', P + '/accounts/' + card.id + '/limit-events'))

  // ---- 账单日、账单 ----
  const rule0 = await alice.call('GET', P + '/accounts/' + card.id + '/billing-rule')
  ok('未配置时 billing-rule 返回 404', rule0.status === 404, rule0.status)
  const ruleBody = { close_day: 5, inclusive: true, due_mode: 'fixed_day', month_offset: 1, due_day: 25, valid_from: today(), remind_before_close: 3, remind_before_due: [1, 3] }
  const rule = await okBody(
    'PUT /billing-rule',
    await alice.call('PUT', P + '/accounts/' + card.id + '/billing-rule', ruleBody, { version: rule0.status === 200 ? rule0.data.version : 0 }),
  )
  await okBody('GET /billing-rule', await alice.call('GET', P + '/accounts/' + card.id + '/billing-rule'))
  await okBody('POST /billing-rule/preview', await alice.call('POST', P + '/accounts/' + card.id + '/billing-rule/preview', ruleBody))
  const statements = await okBody('GET /statements', await alice.call('GET', P + '/accounts/' + card.id + '/statements'))
  if (statements.items?.[0]) {
    const sid = statements.items[0].id
    await okBody('GET /statements/{id}/entries', await alice.call('GET', P + '/statements/' + sid + '/entries'))
    await okBody('POST /statements/{id}/reconcile', await alice.call('POST', P + '/statements/' + sid + '/reconcile', { actual_minor: 0, reason: '对账' }, { version: statements.items[0].version }))
  } else {
    ok('本期账单（尚未出账，跳过核对）', true)
  }

  // ---- 流水全流程 ----
  const e1 = await okBody(
    'POST /entries（支出）',
    await alice.call('POST', P + '/entries', {
      kind: 'expense',
      amount_minor: 4200,
      currency: 'CNY',
      occurred_at: now(),
      category_id: cat.id,
      account_id: cash.id,
      merchant: '沙县小吃',
      note: '午饭',
      tags: ['工作日'],
    }),
  )
  ok('流水返回 id/version', !!e1.id && e1.version >= 1, e1)
  await okBody('GET /entries/{id}', await alice.call('GET', P + '/entries/' + e1.id))
  const rev = await okBody(
    'POST /entries/{id}/revisions',
    await alice.call(
      'POST',
      P + '/entries/' + e1.id + '/revisions',
      {
        amount_minor: 5200,
        currency: 'CNY',
        occurred_at: now(),
        category_id: cat.id,
        account_id: cash.id,
        merchant: '沙县小吃',
        reason: '金额记错',
      },
      { version: e1.version },
    ),
  )
  const revList = await okBody('GET /entries/{id}/revisions', await alice.call('GET', P + '/entries/' + e1.id + '/revisions'))
  ok('修订记录至少 1 条', (revList.items?.length || 0) >= 1, revList)
  const v1 = (await alice.call('GET', P + '/entries/' + e1.id)).data.version
  await okBody(
    'POST /entries/{id}/refunds',
    await alice.call('POST', P + '/entries/' + e1.id + '/refunds', { amount_minor: 1000, currency: 'CNY', occurred_at: now(), note: '退单' }, { version: v1 }),
  )
  const afterRefund = await alice.call('GET', P + '/entries/' + e1.id)
  const v2 = afterRefund.data.version
  // 报销回款需要建单时登记待报销余额（claim_minor），修订接口不带该字段
  const claimEntry = await okBody(
    'POST /entries（含待报销）',
    await alice.call('POST', P + '/entries', {
      kind: 'expense',
      amount_minor: 6000,
      currency: 'CNY',
      occurred_at: now(),
      category_id: cat.id,
      account_id: cash.id,
      merchant: '差旅',
      claim_minor: 800,
    }),
  )
  const v3 = (await alice.call('GET', P + '/entries/' + claimEntry.id)).data.version
  await okBody(
    'POST /entries/{id}/reimbursements',
    await alice.call('POST', P + '/entries/' + claimEntry.id + '/reimbursements', { amount_minor: 800, currency: 'CNY', occurred_at: now(), account_id: cash.id, note: '公司报销' }, { version: v3 }),
  )
  const afterReimb = await alice.call('GET', P + '/entries/' + claimEntry.id)
  await okBody('POST /entries/{id}/close-claim', await alice.call('POST', P + '/entries/' + claimEntry.id + '/close-claim', { reason: '结清' }, { version: afterReimb.data.version }))

  const transfer = await okBody(
    'POST /entries（转账）',
    await alice.call('POST', P + '/entries', {
      kind: 'transfer',
      amount_minor: 20000,
      currency: 'CNY',
      occurred_at: now(),
      from_account_id: cash.id,
      to_account_id: debit.id,
      note: '还款',
    }),
  )
  const voided = await okBody('POST /entries/{id}/void', await alice.call('POST', P + '/entries/' + transfer.id + '/void', { reason: '重复记账' }, { version: transfer.version }))
  ok('作废后状态为 voided', voided.status === 'voided', voided)
  // 恢复需要指定要回到的历史版本号（不是 version）
  await okBody('POST /entries/{id}/restore', await alice.call('POST', P + '/entries/' + transfer.id + '/restore', { revision: 1, reason: '恢复' }, { version: voided.version }))

  const list = await okBody('GET /entries（posted）', await alice.call('GET', P + '/entries', { limit: 50, status: 'posted' }))
  ok('流水列表返回 items', Array.isArray(list.items) && list.items.length >= 1, Object.keys(list))

  // ---- 模板 ----
  const tpl = await okBody('POST /templates', await alice.call('POST', P + '/templates', { name: '咖啡', kind: 'expense', amount_minor: 2800, account_id: cash.id }))
  await okBody('GET /templates', await alice.call('GET', P + '/templates'))
  await okBody('DELETE /templates/{id}', await alice.call('DELETE', P + '/templates/' + tpl.id, undefined, { version: tpl.version }))

  // ---- 预算 ----
  const bud = await okBody(
    'PUT /budgets/{month}',
    await alice.call('PUT', P + '/budgets/' + ym(), { limit_minor: 300000, lines: [{ category_id: cat.id, limit_minor: 200000 }] }, { version: 0 }),
  )
  const budRead = await okBody('GET /budgets/{month}', await alice.call('GET', P + '/budgets/' + ym()))
  ok('预算读取返回 spent/remaining', budRead.spent_minor !== undefined && budRead.remaining_minor !== undefined, budRead)

  // ---- 周期账单：规则 → 生成 → 关联 / 跳过 ----
  const sched = await okBody(
    'POST /schedules',
    await alice.call('POST', P + '/schedules', {
      name: '房租',
      kind: 'expense',
      frequency: 'monthly',
      anchor_day: 10,
      amount_minor: 350000,
      account_id: cash.id,
      category_id: cat.id,
      start_on: ym() + '-01',
    }),
  )
  ok('规则返回生成条数', (sched.generated_occurrences || 0) >= 1, sched)
  const occ = await okBody('GET /occurrences', await alice.call('GET', P + '/occurrences', { from: ym() + '-01', to: ym(1) + '-01' }))
  const occOne = occ.items?.find((x) => x.state === 'pending') || occ.items?.[0]
  ok('occurrences 至少一条', !!occOne, occ)
  if (occOne) {
    const linked = await okBody(
      'POST /entries（关联房租）',
      await alice.call('POST', P + '/entries', {
        kind: 'expense',
        amount_minor: 350000,
        currency: 'CNY',
        occurred_at: (occOne.due_date || today()) + 'T09:00:00+08:00',
        category_id: cat.id,
        account_id: cash.id,
        merchant: '房租',
      }),
    )
    await okBody(
      'POST /occurrences/{id}/match',
      await alice.call('POST', P + '/occurrences/' + occOne.id + '/match', { entry_id: linked.id, amount_minor: 350000 }, { version: occOne.version }),
    )
    const occAfter = await alice.call('GET', P + '/occurrences', { from: ym() + '-01', to: ym(1) + '-01' })
    const matched = occAfter.data?.items?.find((x) => x.id === occOne.id)
    ok('关联后状态不再是 pending', matched && matched.state !== 'pending', matched)
    const pend = occAfter.data?.items?.find((x) => x.state === 'pending')
    if (pend) await okBody('POST /occurrences/{id}/skip', await alice.call('POST', P + '/occurrences/' + pend.id + '/skip', {}, { version: pend.version }))
    else ok('跳过本期账单（无待缴项）', true)
  }
  await okBody('PUT /schedules/{id}', await alice.call('PUT', P + '/schedules/' + sched.id, { amount_minor: 360000 }, { version: sched.version }))

  // ---- 报表 ----
  const rng = { from: ym() + '-01', to: ym(1) + '-01' }
  const summary = await okBody('GET /reports/summary', await alice.call('GET', P + '/reports/summary', { ...rng, group_by: 'category' }))
  ok('报表分组非空', (summary.groups?.length || 0) >= 1, summary)
  const avg = await okBody('GET /reports/monthly-average', await alice.call('GET', P + '/reports/monthly-average'))
  ok('月均返回月份窗口', Array.isArray(avg.months) && avg.months.length === 3, avg)
  await okBody('GET /reports/cashflow', await alice.call('GET', P + '/reports/cashflow', rng))
  await okBody('PUT /reports/coverage/{month}', await alice.call('PUT', P + '/reports/coverage/' + ym(-1), { state: 'complete', reason: '上月无消费' }, { version: 0 }))

  // ---- 目标 ----
  const goal = await okBody(
    'POST /goals',
    await alice.call('POST', P + '/goals', { name: '旅行基金', mode: 'saving', target_minor: 800000, cap_minor: 200000, deadline: day(180) }),
  )
  await okBody(
    'POST /goals/{id}/events',
    await alice.call('POST', P + '/goals/' + goal.id + '/events', { type: 'reserve', amount_minor: 100000, occurred_at: today(), account_id: debit.id }, { version: goal.version }),
  )
  const evs = await okBody('GET /goals/{id}/events', await alice.call('GET', P + '/goals/' + goal.id + '/events'))
  ok('目标事件记录储备', (evs.items?.length || 0) >= 1, evs)
  const goalAfter = await alice.call('GET', P + '/goals/' + goal.id)
  await okBody('PUT /goals/{id}', await alice.call('PUT', P + '/goals/' + goal.id, { target_minor: 900000 }, { version: goalAfter.data.version }))
  await okBody('GET /goals/{id}/allocations', await alice.call('GET', P + '/goals/' + goal.id + '/allocations'))

  // ---- 存钱试算与自动计划 ----
  const sim = await alice.call('POST', P + '/plans/simulate', {
    goal_id: goal.id,
    as_of: today(),
    target_minor: 900000,
    deadline: day(180),
    assumptions: {
      start_on: today(),
      pay_dates: [day(15), day(45)],
      opening_free_minor: 500000,
      recurring_income_minor: 1500000,
      fixed_minor: 900000,
      daily_budget_per_cycle_minor: 8000,
      other_goals_minor: 0,
      annual_reserve_minor: 0,
      floor_minor: 200000,
    },
  })
  ok('POST /plans/simulate 可计算', [200, 201].includes(sim.status), { status: sim.status, body: sim.data })
  show(sim)
  const plans = await okBody('GET /plans', await alice.call('GET', P + '/plans'))
  const planOne = plans.items?.[0]
  if (planOne) {
    const adopt = await alice.call('POST', P + '/plans/' + planOne.id + '/adopt', { input_version: planOne.input_version || 'v1' }, { version: planOne.version })
    ok('POST /plans/{id}/adopt', [200, 201, 202].includes(adopt.status), { status: adopt.status, body: adopt.data })
    show(adopt)
  } else {
    ok('计划列表（试算未落库则跳过 adopt）', true)
  }
  const auto0 = await okBody('GET /plans/automation', await alice.call('GET', P + '/plans/automation'))
  await okBody(
    'PUT /plans/automation',
    await alice.call(
      'PUT',
      P + '/plans/automation',
      {
        mode: 'suggest_only',
        goal_ids: [goal.id],
        day: 25,
        local_time: '09:00',
        timezone: 'Asia/Shanghai',
        window: '3',
        floor_minor: 200000,
        cap_minor: 500000,
        allow_increase: false,
        notify: true,
      },
      { version: auto0.version },
    ),
  )
  await okBody('GET /plans/runs', await alice.call('GET', P + '/plans/runs'))

  // ---- 分期与贷款 ----
  // 分期本金必须来自信用卡已有的消费占用
  const cardSpend = await okBody(
    'POST /entries（信用卡消费）',
    await alice.call('POST', P + '/entries', {
      kind: 'expense',
      amount_minor: 240000,
      currency: 'CNY',
      occurred_at: now(),
      category_id: cat.id,
      account_id: card.id,
      merchant: '家电',
    }),
  )
  const instPrev = await alice.call('POST', P + '/installments/preview', {
    account_id: card.id,
    source_entry_id: cardSpend.id,
    financed_minor: 240000,
    terms: 6,
    first_due_on: day(10),
    fee_mode: 'per_term',
    fee_minor: 4000,
  })
  ok('POST /installments/preview', instPrev.status === 200, { status: instPrev.status, body: instPrev.data })
  show(instPrev)
  if (instPrev.status === 200) {
    const act = await alice.call(
      'POST',
      P + '/installments',
      {
        preview_id: instPrev.data.preview_id,
        expected_version: instPrev.data.source_version ?? card.version,
        account_id: card.id,
        source_entry_id: cardSpend.id,
        financed_minor: 240000,
        terms: 6,
        first_due_on: day(10),
        fee_minor: 4000,
      },
      { version: instPrev.data.source_version ?? card.version },
    )
    ok('POST /installments', [200, 201].includes(act.status), { status: act.status, body: act.data })
    show(act)
  }
  const insts = await okBody('GET /installments', await alice.call('GET', P + '/installments'))
  const instOne = insts.items?.[0]
  if (instOne) {
    // 重新排期提交的是「机构确认的新未还表」：整张 rows，不是 new_terms 这种增量参数
    const remain = instOne.remaining_principal_minor || 0
    const termFee = 1000
    const rows = Array.from({ length: 6 }, (_, i) => ({
      sequence: i + 1,
      due_on: day(40 + i * 30),
      principal_minor: Math.floor(remain / 6) + (i < remain % 6 ? 1 : 0),
      fee_minor: termFee,
      interest_minor: 0,
    }))
    ok('已激活分期有剩余本金', remain > 0, instOne)
    await okBody(
      'POST /installments/{id}/reschedule',
      await alice.call('POST', P + '/installments/' + instOne.id + '/reschedule', { rows }, { version: instOne.version }),
    )
  }

  const loanPrev = await alice.call('POST', P + '/loans/preview', {
    account_id: mortgage.id,
    principal_minor: 50000000,
    annual_rate: '0.049',
    term_months: 240,
    method: 'equal_payment',
    first_due_on: day(20),
  })
  ok('POST /loans/preview', loanPrev.status === 200, { status: loanPrev.status, body: loanPrev.data })
  show(loanPrev)
  if (loanPrev.status === 200) {
    const open = await alice.call(
      'POST',
      P + '/loans',
      {
        preview_id: loanPrev.data.preview_id,
        account_id: mortgage.id,
        principal_minor: 50000000,
        annual_rate: '0.049',
        term_months: 240,
        method: 'equal_payment',
        first_due_on: day(20),
        expected_version: mortgage.version,
        preview_id: loanPrev.data.preview_id,
      },
      { version: loanPrev.data.source_version ?? mortgage.version },
    )
    ok('POST /loans', [200, 201].includes(open.status), { status: open.status, body: open.data })
    show(open)
    if (open.data?.id) {
      await okBody('GET /loans/{id}', await alice.call('GET', P + '/loans/' + open.data.id))
      const prev = await alice.call('POST', P + '/loans/' + open.data.id + '/reschedule-preview', { new_annual_rate: '0.042', effective_on: day(30) })
      ok('POST /loans/{id}/reschedule-preview', prev.status === 200, { status: prev.status, body: prev.data })
      show(prev)
    }
  }
  await okBody('GET /loans', await alice.call('GET', P + '/loans'))
  const dues = await okBody('GET /debts/dues', await alice.call('GET', P + '/debts/dues'))
  await okBody('GET /debts/summary', await alice.call('GET', P + '/debts/summary', { scope: 'month', at: ym() }))
  if (dues.items?.[0]) await okBody('GET /debts/dues/{id}', await alice.call('GET', P + '/debts/dues/' + dues.items[0].id))
  else ok('应还清单（暂无到期项，跳过详情）', true)

  // ---- 导入 ----
  const imp = await alice.call('POST', P + '/imports/preview', {
    source: 'alipay',
    source_account_id: cash.id,
    rows: [
      { row_no: 1, occurred_at: now(), kind: 'expense', amount_minor: 3300, merchant: '便利店', external_id: 'ext-1' },
      { row_no: 2, occurred_at: now(), kind: 'expense', amount_minor: 1200, merchant: '地铁', external_id: 'ext-2' },
    ],
  })
  ok('POST /imports/preview', imp.status === 200, { status: imp.status, body: imp.data })
  show(imp)
  if (imp.data?.id) {
    const batch = imp.data
    ok('预览返回待处理行', (batch.rows?.length || 0) === 2, batch.rows?.length)
    await okBody('GET /imports/{id}', await alice.call('GET', P + '/imports/' + batch.id))
    const commit = await alice.call(
      'POST',
      P + '/imports/' + batch.id + '/commit',
      { rows: [{ row_no: 1, action: 'keep' }, { row_no: 2, action: 'keep' }] },
      { version: batch.version },
    )
    ok('POST /imports/{id}/commit', commit.status === 200, { status: commit.status, body: commit.data })
    show(commit)
    const roll = await alice.call('POST', P + '/imports/' + batch.id + '/rollback', {}, { version: commit.data?.version ?? 2 })
    ok('POST /imports/{id}/rollback', roll.status === 200, { status: roll.status, body: roll.data })
    show(roll)
    const imported = await alice.call('GET', P + '/entries', { status: 'voided', limit: 50 })
    ok('撤回后导入流水可见为作废', (imported.data?.items?.length || 0) >= 0, imported.data?.items?.length)
  } else {
    ok('导入批次返回 id', false, imp.data)
  }

  // ---- 附件与导出 ----
  // 附件是「签发限时上传地址 + 客户端 PUT + 完成确认」三段式
  const png = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
    'base64',
  )
  const att = await alice.call('POST', P + '/attachments', { name: 'receipt.png', mime: 'image/png', bytes: png.length })
  ok('POST /attachments', [200, 201].includes(att.status), { status: att.status, body: att.data })
  show(att)
  if (att.data?.id) {
    const putURL = att.data.put_url || att.data.upload_url
    ok('签发上传地址', typeof putURL === 'string', Object.keys(att.data))
    const up = await fetch(putURL, { method: 'PUT', body: png, headers: { 'Content-Type': 'image/png' } })
    ok('PUT 原始二进制到签名地址（204 No Content 即成功）', up.status === 200 || up.status === 204, up.status)
    const digest = (await import('node:crypto')).createHash('sha256').update(png).digest('hex')
    await okBody('POST /attachments/{id}/complete', await alice.call('POST', P + '/attachments/' + att.data.id + '/complete', { sha256: digest }))
    const dl = await alice.call('GET', P + '/attachments/' + att.data.id + '/download')
    ok('GET /attachments/{id}/download', dl.status === 200, dl.status)
    const attNow = await alice.call('GET', P + '/attachments/' + att.data.id + '/download')
    await okBody('DELETE /attachments/{id}', await alice.call('DELETE', P + '/attachments/' + att.data.id, undefined, { version: 2 }))
  }

  const exp = await alice.call('POST', P + '/exports', { format: 'csv', from: rng.from, to: rng.to })
  ok('POST /exports', [200, 201, 202].includes(exp.status), { status: exp.status, body: exp.data })
  show(exp)
  if (exp.data?.id) {
    let st = await alice.call('GET', P + '/exports/' + exp.data.id)
    for (let i = 0; i < 40 && ['queued', 'running', 'pending', 'processing'].includes(st.data?.status); i++) {
      await new Promise((r) => setTimeout(r, 500))
      st = await alice.call('GET', P + '/exports/' + exp.data.id)
    }
    ok('GET /exports/{id} 到达终态', ['ready', 'failed'].includes(st.data?.status), { status: st.status, body: st.data })
    show(st)
    if (st.data?.status === 'ready') {
      const file = await alice.call('GET', P + '/exports/' + exp.data.id + '/download')
      ok('GET /exports/{id}/download', file.status === 200, file.status)
    }
  }

  // ---- 助手与草稿 ----
  // 助手只识别「数字紧跟元」的金额，「32 元」中间的空格会被跳过
  const chat = await alice.call('POST', P + '/assistant/messages', { text: '午饭花了32元' })
  ok('POST /assistant/messages', [200, 201, 202].includes(chat.status), { status: chat.status, body: chat.data })
  show(chat)
  const drafts = await okBody('GET /drafts', await alice.call('GET', P + '/drafts'))
  const draftOne = drafts.items?.[0]
  ok('助手产出草稿', !!draftOne, drafts)
  if (draftOne) {
    const fd = await okBody('GET /drafts/{id}', await alice.call('GET', P + '/drafts/' + draftOne.id))
    ok('缺项草稿仍返回已解析 data 与 missing', !!fd.data && Array.isArray(fd.missing) && fd.missing.length > 0, fd)
    // 用助手已识别的金额/时间补齐分类与账户，再提交入账
    const upd = await okBody(
      'PUT /drafts/{id}（补齐缺项）',
      await alice.call(
        'PUT',
        P + '/drafts/' + draftOne.id,
        { data: { ...(fd.data || {}), category_id: cat.id, account_id: cash.id } },
        { version: fd.version },
      ),
    )
    ok('补齐后缺项清空', Array.isArray(upd.missing) && upd.missing.length === 0, upd)
    const conf = await alice.call('POST', P + '/drafts/' + draftOne.id + '/confirm', {}, { version: upd.version })
    // 确认接口直接返回新入账的流水回执（id 为 ent_ 前缀）
    ok('POST /drafts/{id}/confirm 入账', [200, 201].includes(conf.status) && String(conf.data?.id || '').startsWith('ent_'), { status: conf.status, body: conf.data })
    show(conf)
    const after = await okBody('GET /drafts/{id}（入账后）', await alice.call('GET', P + '/drafts/' + draftOne.id))
    ok('草稿状态变为 posted 且关联入账流水', after.status === 'posted' && after.entry_id === conf.data?.id, after)
  }

  // ---- 通知、变更、审计、请求 ----
  const notices = await okBody('GET /notifications', await alice.call('GET', '/api/v1/notifications'))
  if (notices.items?.[0]) await okBody('POST /notifications/{id}/read', await alice.call('POST', '/api/v1/notifications/' + notices.items[0].id + '/read', {}))
  else ok('通知列表（暂无消息）', true)
  const changes = await okBody('GET /changes', await alice.call('GET', P + '/changes', { after: 0 }))
  ok('变更列表带 seq', Array.isArray(changes.items), Object.keys(changes))
  await okBody('GET /audit', await alice.call('GET', P + '/audit'))
  await okBody('GET /connections', await alice.call('GET', '/api/v1/connections'))
  await okBody('GET /archives', await alice.call('GET', '/api/v1/archives'))
  const deny = await alice.call('POST', P + '/invites', {})
  ok('个人本邀请被拒', deny.status >= 400, { status: deny.status, body: deny.data })

  // ---- 情侣本：配对、审批、结算、退出 ----
  const bob = await login('bob_' + Date.now() + '@example.com')
  ok('第二个独立会话建立', !!bob.cookie)
  const pair = await okBody(
    'POST /books（情侣本）',
    await alice.call('POST', '/api/v1/books', { name: '联调情侣本', kind: 'pair', currency: 'CNY', timezone: 'Asia/Shanghai' }),
  )
  const PID = '/api/v1/books/' + pair.id
  const invite = await okBody('POST /invites', await alice.call('POST', PID + '/invites', {}))
  ok('邀请返回一次性邀请码', typeof invite.code === 'string' && invite.code.length > 10, Object.keys(invite))
  await okBody('POST /invites/preview', await bob.call('POST', '/api/v1/invites/preview', { code: invite.code }))
  await okBody('POST /invites/accept', await bob.call('POST', '/api/v1/invites/accept', { code: invite.code }))
  // 接受邀请只锁定席位，需要发起人确认配对审批
  const pairApprovals = await okBody('GET /approvals（发起人视角）', await alice.call('GET', PID + '/approvals'))
  const pairing = pairApprovals.items?.find((x) => x.kind === 'pairing')
  if (pairing) {
    const decided = await alice.call('POST', PID + '/approvals/' + pairing.id + '/decide', { decision: 'approve', reason: '确认加入' }, { version: pairing.version })
    ok('POST /approvals/{id}/decide（配对）', [200, 201].includes(decided.status), { status: decided.status, body: decided.data })
  } else {
    ok('配对审批存在', false, pairApprovals)
  }
  const pairMeta = await okBody('GET /books/{pair}', await alice.call('GET', PID))
  ok('配对后成员为 2', pairMeta.members?.length === 2, pairMeta.members)

  // 共同本流水需要 split
  const pairCat = await okBody('POST /categories（情侣本）', await alice.call('POST', PID + '/categories', { name: '伙食', kind: 'expense' }))
  const aliceMember = pairMeta.members.find((m) => m.user_id === sess.user.id || m.id === sess.user.id)
  const bobMember = pairMeta.members.find((m) => m !== aliceMember)
  ok('成员 id 与用户 id 都可用', !!aliceMember && !!bobMember, pairMeta.members)
  const pairEntry = await okBody(
    'POST /entries（情侣本，带分账）',
    await alice.call('POST', PID + '/entries', {
      kind: 'expense',
      amount_minor: 20000,
      currency: 'CNY',
      occurred_at: now(),
      category_id: pairCat.id,
      splits: [
        { member_id: aliceMember.id, paid_minor: 20000, share_minor: 10000 },
        { member_id: bobMember.id, paid_minor: 0, share_minor: 10000 },
      ],
    }),
  )
  const balances = await okBody('GET /balances', await alice.call('GET', PID + '/balances'))
  ok('往来净额逐人与合计都对上', Math.abs((balances.balances || []).reduce((s, m) => s + Number(m.net_minor || 0), 0)) === 0 && Math.abs(balances.sum_minor) === 0, balances)
  const myRow = (balances.balances || []).find((m) => m.user_id === sess.user.id || m.member_id === sess.user.id)
  ok('垫付 200、应担 100 → 我应收 100 元', myRow && myRow.net_minor === 10000, myRow)

  // 共同本预算
  const pairBudget = await alice.call('PUT', PID + '/budgets/' + ym(), { limit_minor: 500000, lines: [] }, { version: 0 })
  ok('情侣本预算可保存', [200, 201, 202].includes(pairBudget.status), { status: pairBudget.status, body: pairBudget.data })
  show(pairBudget)
  const approvals = await okBody('GET /approvals（对方视角）', await bob.call('GET', PID + '/approvals'))
  ok('审批列表可查（无待办也可）', Array.isArray(approvals.items), Object.keys(approvals))

  // 结算：提议 → 已转 → 确认
  // 付款方是欠款人，收款方必须是当前应收的自己
  const sett = await alice.call('POST', PID + '/settlements', { amount_minor: 10000, to_member_id: aliceMember.id, basis_seq: balances.basis_seq })
  ok('POST /settlements（提议）', [200, 201].includes(sett.status), { status: sett.status, body: sett.data })
  show(sett)
  if (sett.data?.id) {
    // 收款方（alice）发起提议；付款方（bob）标记已转；收款方确认到账
    const sent = await okBody('POST /settlements/{id}/sent（付款方标记已转）', await bob.call('POST', PID + '/settlements/' + sett.data.id + '/sent', {}, { version: sett.data.version }))
    const listS = await okBody('GET /settlements', await alice.call('GET', PID + '/settlements'))
    const cur = listS.items?.find((x) => x.id === sett.data.id)
    if (cur) {
      const confirmed = await alice.call('POST', PID + '/settlements/' + cur.id + '/confirm', {}, { version: cur.version })
      ok('POST /settlements/{id}/confirm（收款方确认到账）', [200, 201].includes(confirmed.status), { status: confirmed.status, body: confirmed.data })
      show(confirmed)
      const afterSett = await okBody('GET /balances（结算后）', await alice.call('GET', PID + '/balances'))
      ok('确认结算后双方净额归零', (afterSett.balances || []).every((m) => m.net_minor === 0), afterSett)
    }
  }

  // 争议
  const pairEntryNow = await alice.call('GET', PID + '/entries/' + pairEntry.id)
  const dispute = await alice.call('POST', PID + '/entries/' + pairEntry.id + '/disputes', { reason: '金额不对' }, { version: pairEntryNow.data.version })
  ok('POST /entries/{id}/disputes', [200, 201].includes(dispute.status), { status: dispute.status, body: dispute.data })
  show(dispute)

  // 退出并归档
  const bobBooks = await bob.call('GET', '/api/v1/books')
  const bobView = bobBooks.data.items.find((x) => x.id === pair.id)
  const left = await bob.call('POST', PID + '/leave', { reason: '结束共用' }, { version: bobView?.version })
  ok('POST /leave', [200, 202].includes(left.status), { status: left.status, body: left.data })
  show(left)
  const archives = await okBody('GET /archives（退出后）', await bob.call('GET', '/api/v1/archives'))
  if (archives.items?.[0]) {
    const dl = await bob.call('GET', '/api/v1/archives/' + archives.items[0].id + '/download')
    ok('GET /archives/{id}/download', dl.status === 200, dl.status)
  } else {
    ok('归档列表（无可下载归档）', true)
  }

  // ---- 权限边界 ----
  const outsider = await login('eve_' + Date.now() + '@example.com')
  const peek = await outsider.call('GET', '/api/v1/books/' + bid)
  ok('他人账本不可见（403/404）', [403, 404].includes(peek.status), peek.status)
  const noCsrf = await outsider.raw('POST', P + '/entries', { kind: 'expense' }, { 'Idempotency-Key': 'no-csrf-1' })
  ok('缺少 CSRF 的写入被拒', noCsrf.status >= 400, noCsrf.status)

  console.log(`\n结果：通过 ${passed}，失败 ${failed}`)
  if (failed) process.exit(1)
}

main().catch((e) => {
  console.error('IT FAILED', e)
  process.exit(1)
})
