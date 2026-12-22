import { useEffect, useState } from 'react'
import { ArrowRight, CaretRight, WechatLogo } from '@phosphor-icons/react'
import {
  anchor,
  balance,
  cents,
  cost,
  dayLabel,
  days,
  free,
  monthOf,
  monthShift,
  occurrences,
  pad,
  raw,
  shiftDay,
  sum,
  type Account,
  type Bill,
} from '@/lib/ledger'
import { categoryNames } from './CategoryIcon'
import { DateField } from './Calendar'
import { useApp } from './context'
import { Add, Bar, Empty, Field, Form, Info, Mark, Modal, More } from './UI'
import * as api from '@/lib/api'
import { accountClassOf, toApiTime } from '@/lib/remote'

function AccountMark({ name, kind }: Account) {
  if (kind !== '第三方余额') return <Mark name={kind} />
  if (name === '支付宝')
    return (
      <span className="mark sky text-[22px] font-bold" aria-hidden="true">
        支
      </span>
    )
  if (name === '微信支付')
    return (
      <span className="mark" aria-hidden="true">
        <WechatLogo size={26} weight="fill" />
      </span>
    )
  return <Mark name="钱包" />
}

export function Accounts() {
  const { book, open, go, money, now } = useApp()
  if (book.shared)
    return (
      <Empty
        title="共同本不展示个人账户"
        action="打开我的账本"
        onClick={() => go('accounts', { scope: 'personal' })}
      />
    )
  const known = book.accounts.filter((a) => a.opening !== null)
  return (
    <section className="card stack">
      <div className="between">
        <h2>我的账户</h2>
        <Add onClick={() => open({ kind: 'account' })}>添加账户</Add>
      </div>
      <div className="notice">
        <small>
          {known.length < book.accounts.length ? '已知账户净额' : '账户净额'} · 截至 {now.slice(0, 10)}
        </small>
        <h2 className="mt-2">
          {known.length ? money(sum(known, (a) => balance(book, a.name)!)) : '余额待补'}
        </h2>
      </div>
      {book.accounts.map((a) => {
        const f = free(book, a.name),
          n = balance(book, a.name)
        return (
          <div key={a.name}>
            <div className="between gap-3">
              <AccountMark {...a} />
              <div className="grow">
                <h3>{a.name}</h3>
                <small>{a.kind}</small>
              </div>
              <b>{n === null ? '余额待补' : money(n)}</b>
            </div>
            {f !== null && f !== n && (
              <small className="block mt-2">
                自由余额 {money(f)}
                {f < 0 ? ' · 请核对预留' : ''}
              </small>
            )}
            <div className="between">
              <button className="link" onClick={() => open({ kind: 'account', account: a })}>
                {n === null ? '补录余额' : '余额对账'}
              </button>
              <More onClick={() => go('entries', { account: a.name })}>账户流水</More>
            </div>
          </div>
        )
      })}
      <button
        className="soft"
        onClick={() =>
          open({ kind: 'new', draft: { kind: '转账', category: '', to: book.accounts[1]?.name } })
        }
      >
        转账或还款 <ArrowRight />
      </button>
    </section>
  )
}
export function AccountEditor({ account: a }: { account?: Account }) {
  const { book, close, money, now, index, act } = useApp()
  const [cut, setCut] = useState(now),
    [num, setNum] = useState('')
  const [snapshot, setSnapshot] = useState<{ cut: string; change?: number }>()
  useEffect(() => {
    if (!a || !cut) return
    let live = true
    api.accounts
      .get(index.bookId, index.accountId[a.name], toApiTime(cut))
      .then((result) => {
        if (live) setSnapshot({ cut, change: result.movement_minor })
      })
      .catch(() => {
        if (live) setSnapshot({ cut })
      })
    return () => {
      live = false
    }
  }, [index, a, cut])
  const change = snapshot?.cut === cut ? snapshot.change : undefined
  const n = a && a.opening !== null && change !== undefined ? a.opening + change : null
  return (
    <Modal title={a ? a.name + ' · 对账' : '添加账户'}>
      <Form
        onSave={async (d) => {
          const name = a?.name || String(d.get('name')).trim()
          if (!name || (!a && book.accounts.some((x) => x.name === name))) throw Error('账户名称为空或已使用')
          const value = num ? (num.startsWith('-') ? -1 : 1) * cents(num.replace(/^-/, ''), true) : null
          if (a && value === null) throw Error('请填入截止时间的实际余额')

          if (a) {
            const firstBalance = a.opening === null && accountClassOf(a.kind).class === 'ordinary'
            const ok = await act(
              () =>
                api.accounts.reconcile(
                  index.bookId,
                  index.accountId[a.name],
                  {
                    mode: firstBalance ? 'baseline' : 'adjust',
                    actual_minor: value!,
                    at: toApiTime(cut),
                    reason: firstBalance ? '补录余额' : '余额对账',
                  },
                  index.accountVersion[a.name] ?? 1,
                ),
              '已更新余额基准',
            )
            if (ok) close()
            return
          }
          const kind = accountClassOf(String(d.get('kind')))
          const ok = await act(
            () =>
              api.accounts.create(index.bookId, {
                name,
                class: kind.class,
                subtype: kind.subtype,
                include_in_forecast: true,
                ...(value === null ? {} : { baseline_minor: value, baseline_at: toApiTime(now) }),
                ...(kind.class !== 'ordinary' ? { limit_minor: 0, revolving: true } : {}),
              }),
            '已添加账户',
          )
          if (ok) close()
        }}
        disabled={!!a && change === undefined}
        submit={a ? '确认调整期初余额' : '保存账户'}
      >
        {a ? (
          <>
            <DateField label="截止时间" withTime value={cut} max={now} onChange={setCut} />
            <Info label="期初余额">{a.opening === null ? '待补' : money(a.opening)}</Info>
            <Info label="累计变动">
              {change === undefined
                ? snapshot?.cut === cut
                  ? '读取失败，请重试'
                  : '计算中…'
                : money(change)}
            </Info>
            <Info label="推算余额">{n === null ? '未知' : money(n)}</Info>
          </>
        ) : (
          <>
            <Field title="账户名称">
              <input required name="name" maxLength={20} />
            </Field>
            <Field title="类型">
              <select name="kind">
                {['现金', '储蓄卡', '第三方余额', '信用卡'].map((v) => (
                  <option key={v}>{v}</option>
                ))}
              </select>
            </Field>
          </>
        )}
        <Field title={a ? '实际余额' : '期初余额（可选）'}>
          <input
            value={num}
            placeholder="欠款用负数表示"
            inputMode="decimal"
            onChange={(e) => setNum(e.target.value)}
          />
        </Field>
        {a && (
          <p className="notice">
            {num && n !== null && Number.isFinite(+num) && '差额 ' + money(Math.round(+num * 100) - n) + '。'}
            确认前请检查漏记或重复流水。将由实际余额倒推期初余额，影响历史余额，不计为收支。
          </p>
        )}
      </Form>
    </Modal>
  )
}
export function Budget() {
  const { book, report: r, go, open, money, today, month } = useApp()
  const bills = occurrences(book, month)
  return (
    <div className="stack">
      <section className="card stack">
        <div className="between">
          <h2>月度预算</h2>
          {!book.archived && (
            <button className="link" onClick={() => open({ kind: 'budget' })}>
              {r.budget ? '调整额度' : '设本月预算'}
            </button>
          )}
        </div>
        {r.budget ? (
          <>
            <Info label="预算总额">{money(r.budget.total)}</Info>
            <Bar value={r.spent} total={r.budget.total} />
            <div>
              <button className="between w-full" onClick={() => go('entries')}>
                <span>净支出</span>
                <strong className="flex gap-2 items-center">
                  {money(r.spent)}
                  <CaretRight />
                </strong>
              </button>
              <Info label={r.remaining < 0 ? '超出预算' : '预算剩余'}>{money(Math.abs(r.remaining))}</Info>
              <Info label="待缴预留">{money(r.reserved)}</Info>
            </div>
            {month === monthOf(today) && (
              <div className="notice">
                <b>每天可安排 {money(r.daily)}</b>
                <p className="mt-2">
                  （{money(r.remaining)} − {money(r.reserved)}）÷ 含今天 {r.count} 天
                </p>
                <small>
                  {r.remaining >= r.reserved
                    ? '按预算向下取到分，余下 ' +
                      money(r.remaining - r.reserved - r.daily * r.count) +
                      ' 留到最后。'
                    : '待缴后缺口 ' + money(r.reserved - r.remaining) + '，建议先核对固定账单。'}
                </small>
              </div>
            )}
            <h3>分类预算</h3>
            {Object.entries(r.budget.limits).map(([name, limit]) => {
              const n = sum(
                r.rows.filter((e) => e.category === name),
                cost,
              )
              return (
                <button className="text-left" key={name} onClick={() => go('entries', { category: name })}>
                  <div className="between mb-2">
                    <span>
                      {name}
                      {n > limit ? ' · 超额' : n < 0 ? ' · 净退回' : ''}
                    </span>
                    <small>
                      {money(n, true)} / {money(limit, true)}
                    </small>
                  </div>
                  <Bar value={n} total={limit} />
                </button>
              )
            })}
          </>
        ) : (
          <p className="notice">本月净支出 {money(r.spent)}，可设置覆盖整月的总额。</p>
        )}
        {book.proposal && <small>共同预算调整待对方核对，请前往消息中心。</small>}
      </section>
      {!book.shared && (
        <section className="card stack">
          <div className="between">
            <h2>固定账单</h2>
            <Add onClick={() => open({ kind: 'rule' })}>添加</Add>
          </div>
          {bills.map((b) => (
            <button key={b.id} className="between" onClick={() => open({ kind: 'bill', bill: b })}>
              <span>
                {b.name} · {dayLabel(b.due)}
              </span>
              <strong>{b.left ? '待缴 ' + money(b.left) : '已缴清'}</strong>
            </button>
          ))}
          {!bills.length && <Empty title="本月没有固定账单" />}
          <More onClick={() => go('entries')}>查看流水</More>
        </section>
      )}
    </div>
  )
}
export function BudgetEditor() {
  const { book, close, month, money, report: r, index, act } = useApp()
  const prev = book.budgets[monthShift(month, -1)]
  const [budget, setBudget] = useState(r.budget)
  return (
    <Modal title={month + ' 月度预算'}>
      <Form
        onSave={async (data) => {
          const total = cents(String(data.get('total')))
          const limits: Record<string, number> = {}
          for (const c of categoryNames(index.categories))
            if (data.get(c)) limits[c] = cents(String(data.get(c)), true)
          const over = sum(Object.values(limits), (v) => v) - total
          if (over > 0) throw Error('分类限额合计超过总额 ' + money(over))

          const lines = Object.entries(limits)
            .map(([name, limit]) => ({ category_id: index.categoryId[name], limit_minor: limit }))
            .filter((l) => !!l.category_id)
          const ok = await act(
            () =>
              api.planning.setBudget(
                index.bookId,
                month,
                { limit_minor: total, lines },
                index.budgetVersion[month] ?? 0,
              ),
            book.shared ? '等待对方确认' : '已更新预算',
          )
          if (ok) close()
        }}
        submit={book.shared ? '请对方确认' : '应用到整月'}
      >
        {prev && !r.budget && (
          <button type="button" className="link" onClick={() => setBudget(prev)}>
            照上月分类建立预算
          </button>
        )}
        <small>包含本月已有净支出 {money(r.spent)}。分类未分配部分为机动额度。</small>
        <div key={budget?.total}>
          <Field title="月预算">
            <input inputMode="decimal" name="total" defaultValue={budget ? raw(budget.total) : ''} required />
          </Field>
          <div className="grid grid-cols-2 gap-3 mt-3">
            {categoryNames(index.categories).map((c) => (
              <Field key={c} title={c}>
                <input
                  name={c}
                  inputMode="decimal"
                  placeholder="不限"
                  defaultValue={budget && c in budget.limits ? raw(budget.limits[c]) : ''}
                />
              </Field>
            ))}
          </div>
        </div>
      </Form>
    </Modal>
  )
}
export function RuleEditor() {
  const { close, today, month, index, act } = useApp()
  const [first, setFirst] = useState(today.startsWith(month) ? today : month + '-01'),
    [monthly, setMonthly] = useState(true)
  return (
    <Modal title="添加固定账单">
      <Form
        onSave={async (d) => {
          const name = String(d.get('name')).trim(),
            amount = cents(String(d.get('amount')))
          if (!name) throw Error('请填写项目')

          const categoryId = index.categoryId[String(d.get('category'))]
          const ok = await act(
            () =>
              api.planning.createSchedule(index.bookId, {
                name,
                kind: 'expense',
                frequency: monthly ? 'monthly' : 'once',
                anchor_day: Number(first.slice(-2)),
                start_on: first,
                amount_minor: amount,
                category_id: categoryId,
              }),
            '已添加待缴账单',
          )
          if (ok) close()
        }}
      >
        <Field title="项目">
          <input name="name" required placeholder="例如电费" />
        </Field>
        <Field title="预计金额">
          <input name="amount" required inputMode="decimal" />
        </Field>
        <Field title="分类">
          <select
            name="category"
            defaultValue={
              categoryNames(index.categories).includes('居住') ? '居住' : categoryNames(index.categories)[0]
            }
          >
            {categoryNames(index.categories).map((v) => (
              <option key={v}>{v}</option>
            ))}
          </select>
        </Field>
        <DateField label="首次日期" value={first} onChange={setFirst} />
        <label>
          <input type="checkbox" checked={monthly} onChange={() => setMonthly(!monthly)} /> 每月重复
        </label>
        {monthly && first && (
          <small>
            {[0, 1, 2].map((i) => anchor(monthShift(first, i), Number(first.slice(-2)))).join('　')}
          </small>
        )}
      </Form>
    </Modal>
  )
}
export function BillEditor({ bill: b }: { bill: Bill }) {
  const { open, close, money, report, index, act } = useApp()
  const matches = report.rows.filter((e) => !e.bill && e.kind === '支出' && e.category === b.category)
  const occId = index.occurrenceId?.[b.key]
  const occVersion = index.occurrenceVersion?.[b.key] ?? 1
  return (
    <Modal title={b.name}>
      <div className="stack">
        <Info label="到期日">{b.due}</Info>
        <Info label="预计金额">{money(b.amount)}</Info>
        <Info label="已缴">{money(b.paid)}</Info>
        <Info label="还需缴纳">{money(b.left)}</Info>
        {b.left > 0 && (
          <>
            <button
              className="primary"
              onClick={() =>
                open({
                  kind: 'new',
                  draft: { bill: b.key, title: b.name, category: b.category, amount: b.left },
                })
              }
            >
              记录实际缴费
            </button>
            <small>修改金额可部分缴费，差额继续预留。若已付清，可跳过本次余款。</small>
            {!!matches.length && (
              <details>
                <summary>关联本月已有{b.category}支出</summary>
                {matches.map((e) => (
                  <button
                    className="link"
                    key={e.id}
                    onClick={async () => {
                      if (!occId) throw Error('这一期账单还没在服务端生成，刷新后再试')
                      const linked = Math.min(e.amount, b.left)
                      const ok = await act(
                        () =>
                          api.planning.matchOccurrence(
                            index.bookId,
                            occId,
                            { entry_id: e.id, amount_minor: linked },
                            occVersion,
                          ),
                        linked < e.amount ? '已关联部分金额，余款继续预留' : '已关联',
                      )
                      if (ok) close()
                    }}
                  >
                    {e.title} {money(e.amount)}
                  </button>
                ))}
              </details>
            )}
            <button
              className="soft"
              onClick={async () => {
                if (!occId) throw Error('这一期账单还没在服务端生成，刷新后再试')
                const ok = await act(
                  () => api.planning.skipOccurrence(index.bookId, occId, occVersion),
                  '本次已跳过',
                )
                if (ok) close()
              }}
            >
              跳过本次{b.paid ? '余款' : ''}
            </button>
          </>
        )}
      </div>
    </Modal>
  )
}
function CashCalendar() {
  const { book, today, money, go, hidden } = useApp()
  const accounts = book.accounts.filter((a) => a.kind !== '信用卡')
  if (!accounts.length || accounts.some((a) => a.opening === null))
    return (
      <section className="card stack">
        <h2>未来 30 天可用现金</h2>
        <small>先补齐现金账户余额，才能推算余额低点。</small>
        <More onClick={() => go('accounts')}>补录余额</More>
      </section>
    )
  const dates = Array.from({ length: 30 }, (_, i) => shiftDay(today, i))
  const bills = [...new Set(dates.map(monthOf))]
    .flatMap((m) => occurrences(book, m))
    .filter((b) => b.left > 0)
  const start = sum(accounts, (a) => free(book, a.name)!)
  let cash = start
  const rows = dates.map((date) => {
    const due = bills.filter((r) => r.due === date || (date === today && r.due < today))
    cash -= sum(due, (r) => r.left)
    return { date, cash, due }
  })
  const low = rows.reduce((min, r) => (r.cash < min.cash ? r : min))
  const range = Math.max(1, start - low.cash)
  const line = rows.map((row, i) => i * 10 + ',' + (8 + (74 * (start - row.cash)) / range)).join(' ')
  return (
    <section className="card stack">
      <h2>未来 30 天可用现金</h2>
      <small>
        从今天起，按现金账户自由余额扣除已登记的待缴项目。未计入未来工资、日常消费或未执行的存钱计划。
      </small>
      <Info label="当前自由余额">{money(start)}</Info>
      {!hidden && (
        <svg viewBox="0 0 290 92" className="w-full text-green" aria-hidden="true">
          <polygon points={'0,92 ' + line + ' 290,92'} fill="#e3f2ea" />
          <polyline points={line} fill="none" stroke="currentColor" strokeWidth={2} strokeLinejoin="round" />
        </svg>
      )}
      <div className="notice">
        {dayLabel(low.date)} 首次达到预计最低余额 {money(low.cash)}
      </div>
      <details>
        <summary>查看逐日余额</summary>
        {rows.map((r) => (
          <button
            key={r.date}
            className="between w-full text-left"
            onClick={() => go('entries', { day: r.date, month: monthOf(r.date) })}
          >
            <span>
              {dayLabel(r.date)} {r.due.map((b) => b.name).join('、')}
            </span>
            <strong>{money(r.cash)}</strong>
          </button>
        ))}
      </details>
    </section>
  )
}
function SavingsWhatIf() {
  const { report, month, money, go } = useApp()
  const costs = report.rows.filter((e) => e.kind === '支出' && e.category)
  const categories = [...new Set(costs.map((e) => e.category))]
  const [cat, setCat] = useState(''),
    [count, setCount] = useState(1),
    [price, setPrice] = useState('0')
  const selected = categories.includes(cat) ? cat : categories[0]
  const entries = costs.filter((e) => e.category === selected)
  if (!entries.length) return null
  const mean = Math.floor(sum(entries, (e) => e.amount) / entries.length)
  const times = Math.max(0, Math.min(count, entries.length))
  const valid = /^\d{1,10}(\.\d{1,2})?$/.test(price)
  const saving = times * (mean - (valid ? cents(price, true) : 0))
  return (
    <section className="card stack">
      <h2>下月开销试算</h2>
      <Field title="想调整的分类">
        <select
          value={selected}
          onChange={(e) => {
            setCat(e.target.value)
            setCount(1)
          }}
        >
          {categories.map((c) => (
            <option key={c}>{c}</option>
          ))}
        </select>
      </Field>
      <More onClick={() => go('entries', { category: selected })}>
        本月消费 {entries.length} 笔，单笔均价 {money(mean)}
      </More>
      <div className="grid grid-cols-2 gap-3">
        <Field title="下月减少次数">
          <input
            type="number"
            min={0}
            max={entries.length}
            value={times}
            onChange={(e) => setCount(Math.trunc(+e.target.value))}
          />
        </Field>
        <Field title="每次替代成本">
          <input inputMode="decimal" value={price} onChange={(e) => setPrice(e.target.value)} />
        </Field>
      </div>
      {valid ? (
        <p className="notice">
          预计{monthShift(month, 1).replace('-', ' 年 ')} 月{saving >= 0 ? '少花' : '多花'}{' '}
          {money(Math.abs(saving))}。仅做比较，不改变预算或已存金额。
        </p>
      ) : (
        <p className="error">替代成本最多保留两位小数</p>
      )}
    </section>
  )
}
export function Insights() {
  const { report: r, book, go, month, today, money, hidden, index } = useApp()
  const prev = monthShift(month, -1),
    end = Math.min(days(prev), month === monthOf(today) ? +today.slice(-2) : days(month))
  // 只在查看分析时取上月同区间的分类合计。
  const [comparison, setComparison] = useState<api.Report | null>()
  useEffect(() => {
    let live = true
    setComparison(undefined)
    api.planning
      .report(index.bookId, { from: prev + '-01', to: shiftDay(prev + '-01', end), group_by: 'category' })
      .then((data) => {
        if (live) setComparison(data)
      })
      .catch(() => {
        if (live) setComparison(null)
      })
    return () => {
      live = false
    }
  }, [index, prev, end])
  const before = new Map<string, number>()
  for (const g of comparison?.groups || []) {
    const name = g.key ? g.label : ''
    before.set(name, (before.get(name) || 0) + api.minor(g.net_expense_minor))
  }
  const totals = new Map<string, { name: string; amount: number; change: number; count: number }>()
  for (const [name, v] of before) totals.set(name, { name, amount: 0, change: -v, count: 0 })
  for (const row of r.rows) {
    const value = cost(row)
    if (!value) continue
    const name = row.category
    const cat = totals.get(name) ?? { name, amount: 0, change: 0, count: 0 }
    cat.amount += value
    if (+row.time.slice(8, 10) <= end) cat.change += value
    cat.count++
    totals.set(name, cat)
  }
  const cats = Array.from(totals.values()).sort((a, b) => b.amount - a.amount)
  const total = sum(cats, (c) => Math.max(0, c.amount))
  return (
    <div className="stack">
      <section className="card stack">
        <div className="between">
          <h2>收支分析</h2>
          <More onClick={() => go('entries')}>查流水</More>
        </div>
        <div className="notice">
          <small>{book.shared ? '共同净支出' : '本月结余'}</small>
          <h2 className="mt-2">{money(book.shared ? r.spent : r.earned - r.spent)}</h2>
        </div>
        <div>
          <Info label={book.shared ? '共同收入' : '收入'}>{money(r.earned)}</Info>
          <Info label="毛支出">
            {money(
              sum(
                r.rows.filter((e) => e.kind === '支出'),
                cost,
              ),
            )}
          </Info>
          <Info label="退款与报销">
            {money(
              -sum(
                r.rows.filter((e) => cost(e) < 0),
                cost,
              ),
            )}
          </Info>
          <Info label="净支出">{money(r.spent)}</Info>
        </div>
        <div>
          <h3>每日净支出</h3>
          <div className="chart">
            {Array.from({ length: days(month) }, (_, i) => {
              const day = month + '-' + pad(i + 1),
                v = sum(
                  r.rows.filter((e) => e.time.startsWith(day)),
                  cost,
                )
              return (
                <button
                  key={day}
                  onClick={() => go('entries', { day })}
                  title={day + ' ' + money(v)}
                  aria-label={day + ' ' + money(v)}
                >
                  <span
                    className={v < 0 ? 'refund' : ''}
                    style={{
                      height: hidden
                        ? 2
                        : Math.max(2, Math.min(100, (Math.abs(v) / Math.max(1, total)) * 115)) + '%',
                    }}
                  />
                </button>
              )
            })}
          </div>
          <div className="between">
            <small>1 日</small>
            <small>{days(month)} 日</small>
          </div>
        </div>
      </section>
      <section className="card stack">
        <h2>钱花在哪</h2>
        <small>
          {comparison === undefined
            ? '正在读取上月数据…'
            : comparison === null
              ? '上月对比暂时不可用'
              : before.size
                ? '对比上月 1–' + end + ' 日的同区间支出'
                : '上月同区间暂无记录，暂不比较'}
        </small>
        {cats.map((c) => (
          <button key={c.name} onClick={() => go('entries', { category: c.name })}>
            <div className="between gap-3 mb-2">
              <b>
                {c.name} · {c.count} 笔
              </b>
              <span>
                {money(c.amount)}
                {!hidden && c.amount > 0 ? ' · ' + ((100 * c.amount) / total).toFixed(1) + '%' : ''}
              </span>
            </div>
            <Bar value={c.amount} total={total} />
            {!!before.size && (
              <small className="block text-left mt-1">
                {c.change > 0 ? '增加' : c.change < 0 ? '减少' : '持平'} {money(Math.abs(c.change))}
              </small>
            )}
          </button>
        ))}
        {!cats.length && <Empty title="还没有支出记录" />}
        <More onClick={() => go('goals')}>查看存钱目标与试算</More>
      </section>
      {!book.shared && (
        <>
          <CashCalendar />
          {total > 0 && <SavingsWhatIf />}
        </>
      )}
    </div>
  )
}
