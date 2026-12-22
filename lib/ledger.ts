export const types = [
  '支出',
  '收入',
  '转账',
  '还款',
  '退款',
  '报销回款',
  '借出',
  '收回',
  '借入',
  '归还',
] as const
export type Kind = (typeof types)[number]
export const expenseCats = [
  '餐饮',
  '交通',
  '日用',
  '居住',
  '购物',
  '医疗',
  '学习',
  '宠物',
  '娱乐',
  '人情',
  '旅行',
  '其他',
]
export const incomeCats = ['工资', '兼职', '利息', '其他收入']
export type Account = { name: string; kind: string; opening: number | null; movementTotal?: number }
export type Rule = {
  id: string
  name: string
  first: string
  amount: number
  category: string
  monthly: boolean
  skipped: string[]
  /**
   * 远端账本专用：服务端 occurrence 已经算好的月度实缴与待缴（单位：分）。
   * 本地模式没有该字段，仍按流水的 bill 关联推算。
   */
  adjust?: Record<string, { paid: number; left: number }>
}
export type Budget = { total: number; limits: Record<string, number> }
export type Reservation = { date: string; amount: number; account: string; other?: boolean }
export type Plan = { mode: number; dates: string[]; amounts: number[]; saved: number; skipped: string[] }
export type Goal = {
  id: string
  name: string
  target: number
  cap: number
  start: string
  deadline: string
  events: Reservation[]
  state: '进行中' | '暂停' | '归档' | '待确认'
  ratio?: number
  plan?: Plan
}
export type Item = {
  id: string
  time: string
  kind: Kind
  amount: number
  title: string
  category: string
  account: string
  to?: string
  origin?: string
  bill?: string
  goal?: string
  use?: number
  note?: string
  tags?: string
  channel?: string
  claim?: number
  refundable?: number
  claimRemaining?: number
  paid?: number
  share?: number
  status?: '待确认' | '已作废' | '待发生'
  disputed?: boolean
  source?: string
  batch?: string
  /** 只由规划页发起；必须由用户在记账弹窗中确认。 */
  planner?: { id: string; version: number }
}
export type Entry = Item & { history?: Item[] }
export type Settlement = {
  amount: number
  state: '提议' | '已转' | '已结清' | '已失效'
  date: string
  /** 远端账本才有：服务端结算 id 与版本，用于 sent / confirm / reject。 */
  id?: string
  version?: number
}
export type Book = {
  name: string
  shared: boolean
  entries: Entry[]
  sharedTotals?: {
    total: number
    paid: number
    share: number
    net: number
    settled: number
    disputed: boolean
  }
  budgets: Record<string, Budget>
  rules: Rule[]
  accounts: Account[]
  goals: Goal[]
  settlements: Settlement[]
  templates: Item[]
  archived?: boolean
  proposal?: { month: string; budget: Budget }
}
export const id = () => crypto.randomUUID() as string
export function cents(text: string, allowZero = false) {
  if (!/^\d{1,10}(\.\d{1,2})?$/.test(text.trim())) throw Error('请输入有效金额，最多两位小数')
  const [whole, part = ''] = text.trim().split('.')
  const n = Number(whole) * 100 + Number(part.padEnd(2, '0'))
  if (!allowZero && !n) throw Error('金额必须大于 0')
  return n
}
export function calculate(text: string) {
  if (!/^\d+(\.\d{1,2})?([+-]\d+(\.\d{1,2})?)*$/.test(text)) throw Error('请检查金额或算式，最多两位小数')
  const n = text
    .match(/[+-]?[\d.]+/g)!
    .reduce((v, s) => v + (s.startsWith('-') ? -1 : 1) * cents(s.replace(/^[-+]/, ''), true), 0)
  if (n <= 0 || n >= 1e12) throw Error('金额须大于 0 且整数部分不超过 10 位')
  return n
}
const dec = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
export const fmt = (n: number, short = false) =>
  short && n % 100 === 0 ? (n / 100).toLocaleString('zh-CN') : dec.format(n / 100)
export const raw = (n: number) => String(n / 100)
export const sum = <T>(rows: T[], fn: (row: T) => number) => rows.reduce((s, r) => s + fn(r), 0)
export function shanghai() {
  return new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 16)
}
export const shiftDay = (date: string, d: number) =>
  new Date(Date.parse(date.slice(0, 10)) + d * 86400000).toISOString().slice(0, 10)
export const monthOf = (date: string) => date.slice(0, 7)
export const pad = (n: number) => String(n).padStart(2, '0')
export const dayLabel = (d: string) => Number(d.slice(5, 7)) + ' 月 ' + Number(d.slice(8, 10)) + ' 日'
export const days = (m: string) => new Date(Date.UTC(+m.slice(0, 4), +m.slice(5, 7), 0)).getUTCDate()
export function monthShift(m: string, by: number) {
  return new Date(Date.UTC(+m.slice(0, 4), +m.slice(5, 7) - 1 + by, 1)).toISOString().slice(0, 7)
}
export const anchor = (m: string, d: number) => m + '-' + pad(Math.min(d, days(m)))
export const active = (b: Book) => b.entries.filter((e) => !e.status)
export const isBack = (e: Item) => e.kind === '退款' || e.kind === '报销回款'
export const cost = (e: Item) => (e.kind === '支出' ? e.amount : isBack(e) ? -e.amount : 0)
export const income = (e: Item) => (e.kind === '收入' ? e.amount : 0)
export function dailyTotals(rows: Entry[]) {
  const result = new Map<string, { earned: number; spent: number }>()
  for (const e of rows) {
    if (e.status) continue
    const date = e.time.slice(0, 10)
    const total = result.get(date) ?? { spent: 0, earned: 0 }
    total.spent += cost(e)
    total.earned += income(e)
    result.set(date, total)
  }
  return result
}
export const incoming = (k: Kind) => ['收入', '退款', '报销回款', '借入', '收回'].includes(k)
export const transfer = (k: Kind) => k === '转账' || k === '还款'
export function movement(e: Item, name: string) {
  return e.account === name ? (incoming(e.kind) ? e.amount : -e.amount) : e.to === name ? e.amount : 0
}
export function balance(b: Book, account: string, until = '9999') {
  const a = b.accounts.find((a) => a.name === account)
  if (!a || a.opening === null) return null
  if (until === '9999' && a.movementTotal !== undefined) return a.opening + a.movementTotal
  return (
    a.opening +
    sum(
      active(b).filter((e) => e.time <= until),
      (e) => movement(e, account),
    )
  )
}
export const byTime = (a: Item, b: Item) => b.time.localeCompare(a.time) || b.id.localeCompare(a.id)
export const left = (b: Book, e: Item) =>
  e.refundable ??
  e.amount -
    sum(
      active(b).filter((x) => x.origin === e.id),
      (x) => x.amount,
    )
export const claimLeft = (b: Book, e: Item) =>
  e.claimRemaining ??
  Math.min(
    left(b, e),
    (e.claim || 0) -
      sum(
        active(b).filter((x) => x.kind === '报销回款' && x.origin === e.id),
        (x) => x.amount,
      ),
  )
export function occurrences(b: Book, month: string) {
  return b.rules
    .flatMap((rule) => {
      const due = anchor(month, Number(rule.first.slice(-2)))
      const key = rule.id + '/' + month
      if (due < rule.first || (!rule.monthly && due !== rule.first) || rule.skipped.includes(month)) return []
      // 远端：以服务端 occurrence 的状态为准；本地：按关联到本期账单的流水推算
      const adj = rule.adjust?.[month]
      const paid = adj
        ? adj.paid
        : sum(
            active(b).filter((e) => e.bill === key),
            cost,
          )
      return [{ ...rule, key, due, paid, left: adj ? adj.left : Math.max(0, rule.amount - paid) }]
    })
    .sort((a, b) => a.due.localeCompare(b.due))
}
export type Bill = ReturnType<typeof occurrences>[number]
export function summary(b: Book, month: string, today: string) {
  const rows = active(b)
    .filter((e) => e.time.startsWith(month))
    .sort(byTime)
  const spent = sum(rows, cost),
    earned = sum(rows, income)
  const budget = b.budgets[month],
    remaining = (budget?.total || 0) - spent
  const bills = occurrences(b, month).filter((r) => r.left > 0),
    reserved = sum(bills, (r) => r.left)
  const count = days(month) - (month === monthOf(today) ? Number(today.slice(-2)) - 1 : 0)
  const daily = Math.floor(Math.max(remaining - reserved, 0) / count)
  return { rows, spent, earned, budget, remaining, bills, reserved, count, daily }
}
// Allocate the last cent by largest fractional remainder. Break ties in favor of the payer.
export function split(amount: number, weight = 1, total = 2, selfPaid = true) {
  if (!Number.isSafeInteger(weight) || !Number.isSafeInteger(total) || weight < 0 || weight > total || !total)
    throw Error('请检查分摊比例')
  const a = BigInt(amount) * BigInt(weight),
    t = BigInt(total),
    r = (a % t) * 2n
  return Number(a / t) + (r > t || (r === t && selfPaid) ? 1 : 0)
}
export function together(b: Book, rows?: Entry[]) {
  if (!rows && b.sharedTotals) return b.sharedTotals
  rows ??= active(b)
  const sharedCosts = rows.filter((e) => e.kind === '支出' || e.kind === '退款')
  const paid = sum(sharedCosts, (e) => (e.paid || 0) * (isBack(e) ? -1 : 1))
  const share = sum(sharedCosts, (e) => (e.share || 0) * (isBack(e) ? -1 : 1))
  const total = sum(rows, cost)
  const settled = sum(
    b.settlements.filter((s) => s.state === '已结清'),
    (s) => s.amount,
  )
  return { total, paid, share, net: paid - share - settled, settled }
}
export function reserve(b: Book, g: Goal, account?: string) {
  const assigned = sum(
    g.events.filter((e) => !account || e.account === account),
    (e) => e.amount,
  )
  return (
    assigned -
    sum(
      active(b).filter((e) => e.goal === g.id && (!account || e.account === account)),
      (e) => e.use || 0,
    )
  )
}
export function free(b: Book, account: string) {
  const actual = balance(b, account)
  return actual === null ? null : actual - sum(b.goals, (g) => reserve(b, g, account))
}
export const spentOn = (b: Book, g: Goal) =>
  sum(
    active(b).filter((e) => e.goal === g.id),
    cost,
  )
export function invalidate(b: Book) {
  b.settlements.forEach((s) => {
    if (s.state === '提议' || s.state === '已转') s.state = '已失效'
  })
}
export function saveEntry(b: Book, input: Item) {
  if (b.archived) throw Error('账本已归档')
  const { history, ...e } = input as Entry
  const i = b.entries.findIndex((row) => row.id === e.id),
    old = b.entries[i]
  if (old && JSON.stringify({ ...old, history: undefined }) === JSON.stringify(e)) return
  const others = active(b).filter((r) => r.id !== e.id)
  if (!Number.isSafeInteger(e.amount) || e.amount <= 0 || e.amount >= 1e12) throw Error('请检查金额')
  if (
    !types.includes(e.kind) ||
    !/^\d{4}-\d\d-\d\dT\d\d:\d\d$/.test(e.time) ||
    !Number.isFinite(Date.parse(e.time)) ||
    shiftDay(e.time, 0) !== e.time.slice(0, 10)
  )
    throw Error('请检查类型和日期')
  if (
    others.some((x) => x.origin === e.id) &&
    (e.status ||
      e.amount !== old.amount ||
      e.kind !== old.kind ||
      e.category !== old.category ||
      e.goal !== old.goal ||
      e.time !== old.time)
  )
    throw Error('请先处理关联的退款或回款')
  if (!e.status || e.status !== '已作废') {
    if (!b.shared) {
      const valid = (name?: string) => b.accounts.some((a) => a.name === name)
      if (!valid(e.account)) throw Error('请选择有效账户')
      if (transfer(e.kind) && (!valid(e.to) || e.to === e.account)) throw Error('请选择不同的转入账户')
    } else if (
      !['支出', '收入', '退款'].includes(e.kind) ||
      e.account ||
      e.to ||
      e.note ||
      e.tags ||
      e.channel
    )
      throw Error('共同本仅记录公开收支与退款')
    if (e.claim && (e.claim > e.amount || e.kind !== '支出')) throw Error('可报销额度不能超过支出')
    if (isBack(e) || e.kind === '归还' || e.kind === '收回') {
      const orig = others.find((r) => r.id === e.origin)
      if (!orig || orig.kind !== (e.kind === '收回' ? '借出' : e.kind === '归还' ? '借入' : '支出'))
        throw Error('缺少有效原单')
      if (e.time < orig.time) throw Error('回款不能早于原单')
      const backs = others.filter((x) => x.origin === orig.id),
        returned = sum(backs, (x) => x.amount)
      const limit = Math.min(
        orig.amount - returned,
        e.kind === '报销回款'
          ? (orig.claim || 0) -
              sum(
                backs.filter((x) => x.kind === '报销回款'),
                (x) => x.amount,
              )
          : Infinity,
      )
      if (e.amount > limit) throw Error('超过剩余额度，最多 ¥' + fmt(limit))
      e.category = orig.category
      e.goal = orig.goal
      if (b.shared) {
        e.share =
          split(returned + e.amount, orig.share!, orig.amount, orig.paid! > 0) - sum(backs, (x) => x.share!)
      }
    }
    if (
      b.shared &&
      e.kind !== '收入' &&
      [e.paid, e.share].some((n) => n === undefined || !Number.isInteger(n) || n < 0 || n > e.amount)
    )
      throw Error('请核对实付和应担')
    if (e.use) {
      const g = b.goals.find((g) => g.id === e.goal)
      if (!g || Math.abs(e.use) > e.amount || (e.use < 0 && !isBack(e))) throw Error('请核对目标使用金额')
      if (e.use > 0 && e.use > reserve({ ...b, entries: others }, g, e.account))
        throw Error('该账户目标预留不足')
      if (
        e.use < 0 &&
        -e.use >
          (others.find((x) => x.id === e.origin)?.use || 0) +
            sum(
              others.filter((x) => x.origin === e.origin),
              (x) => x.use || 0,
            )
      )
        throw Error('退回重存超过原动用金额')
    }
  }
  if (old) {
    const { history: versions, ...previous } = old
    b.entries[i] = { ...e, history: [...(versions || []), previous] }
  } else b.entries.push(e)
  if (b.goals.some((g) => reserve(b, g) < 0 || b.accounts.some((a) => reserve(b, g, a.name) < 0)))
    throw Error('请先处理关联的目标预留')
  if (b.shared && (!e.status || (old && !old.status) || e.disputed)) invalidate(b)
}
