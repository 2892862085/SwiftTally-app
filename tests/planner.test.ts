import assert from 'node:assert/strict'
import test from 'node:test'
import { calendarMonth, lunarLabel } from '../lib/holidays'
import { dailyTotals, saveEntry, together, type Entry } from '../lib/ledger'
import { coolingState, gapDays, netPaid, type PlannerRow } from '../lib/planner'
import { calculateSalary, laborCost, parseSalary, salaryDraft, shift } from '../lib/salary'
import { seed } from './fixtures'

test('同日共同收支分别显示，退款冲减支出，收入不进入垫付与应担', () => {
  const book = seed().pair!
  const before = together(book)
  const entry: Entry = {
    id: 'p',
    kind: '收入',
    account: '',
    time: '2026-12-16T12:30',
    title: '共同收益',
    category: '其他收入',
    amount: 24000,
  }
  saveEntry(book, entry)
  assert.deepEqual(together(book), before)
  const rows = dailyTotals([
    ...book.entries,
    { ...entry, id: 'draft', status: '待确认' },
    { ...entry, id: 'void', status: '已作废' },
  ])
  assert.deepEqual(rows.get('2026-12-16'), { earned: 24000, spent: 16800 })
  assert.deepEqual(rows.get('2026-12-17'), { earned: 0, spent: -2000 })
  assert.equal(together(book, [{ ...entry, paid: 24000, share: 12000 }]).net, 0)
})

test('多年的节日、大小月除夕、双节与跨年切换', () => {
  // 对照香港天文台年历。部分运行时的 Intl 将 2027 正月初一误算成 2 月 7 日。
  const cases: Record<string, string> = {
    '2026-02-16': '除夕',
    '2026-02-17': '春节',
    '2026-03-03': '元宵节',
    '2026-04-05': '清明节',
    '2026-06-19': '端午节',
    '2026-08-19': '七夕节',
    '2026-09-25': '中秋节',
    '2026-12-25': '圣诞节',
    '2027-02-05': '除夕',
    '2027-02-06': '春节',
    '2027-02-14': '情人节',
    '2027-09-15': '中秋节',
    '2026-05-10': '母亲节',
    '2026-06-21': '父亲节',
    '2028-01-26': '春节',
  }
  for (const [day, title] of Object.entries(cases)) {
    assert.ok(
      calendarMonth(day.slice(0, 7))[day].occasions.some((o) => o.title === title),
      day + ' ' + title,
    )
  }
  assert.deepEqual(
    calendarMonth('2020-10')['2020-10-01'].occasions.map((o) => o.title),
    ['国庆节', '中秋节'],
  )
  assert.equal(lunarLabel('2027-02-06'), '正月初一')
  assert.equal(Object.keys(calendarMonth('2028-02')).length, 29)
  assert.equal(calendarMonth('2101-02')['2101-02-14'].occasions[0].title, '情人节')
})

test('节日开关、公历闰日、农历大小月、闰月生日与周年数', () => {
  const prefs = {
    hidden: ['情人节'],
    anniversaries: [
      { title: '结婚纪念日', day: '2024-02-14', lunar: false },
      { title: '一起旅行', day: '2024-02-29', lunar: false },
      { title: '农历生日', day: '2026-02-17', lunar: true },
      { title: '闰六月生日', day: '2025-07-25', lunar: true },
      { title: '腊月三十', day: '2024-02-09', lunar: true },
    ],
  }
  const feb = calendarMonth('2027-02', prefs)
  assert.deepEqual(feb['2027-02-14'].occasions, [{ title: '结婚纪念日', years: 3 }])
  assert.equal(feb['2027-02-28'].occasions[0].title, '一起旅行')
  assert.equal(feb['2027-02-06'].occasions[0].years, 1)
  assert.equal(feb['2027-02-05'].occasions[0].title, '腊月三十')
  assert.equal(calendarMonth('2023-02', prefs)['2023-02-14'].occasions.length, 0)
  const july = calendarMonth('2026-07', prefs)
  assert.equal(Object.values(july).find((d) => d.lunarLabel === '六月初一')?.occasions[0].title, '闰六月生日')
})

test('底薪、提成、全勤、计时、多种计件、五险及双边公积金，实际净收入与储蓄分开', () => {
  const month = '2026-12'
  const draft = salaryDraft(month)
  Object.assign(draft, {
    base: '5000',
    commission: '10000',
    percent: true,
    rate: '3.5',
    attendance: '300',
    hourly: '20',
    workDays: '22',
    pieces: [
      { count: '150', price: '2.50' },
      { count: '10', price: '0.50' },
    ],
    hasInsurance: true,
    insurance: '500',
    hasFund: true,
    fund: '600',
    tax: '200',
    living: '2500',
  })
  draft.enabled = { base: true, commission: true, attendance: true, hourly: true, pieces: true }
  const sheet = parseSalary(month, draft)
  const r = calculateSalary(sheet)
  assert.equal(r.gross, 955000)
  assert.equal(r.deductions, 130000)
  assert.equal(r.net, 825000)
  assert.equal(r.restricted, 120000)
  assert.equal(r.liquid, 575000)
  assert.equal(r.totalSaved, 695000)
  assert.equal(r.seconds, 176 * 3600)
  assert.equal(r.perSecond, 8250 / (176 * 3600))
  assert.equal(r.hourlyNet, 4688)
  assert.equal(laborCost(r.net, r), '176 小时')
  assert.deepEqual(parseSalary(month, salaryDraft(month, sheet)), sheet)
  draft.enabled.pieces = false
  draft.enabled.hourly = false
  draft.hasInsurance = false
  draft.hasFund = false
  const off = calculateSalary(parseSalary(month, draft))
  assert.equal(off.net, 545000)
  assert.equal(off.restricted, 0)
})

test('跨夜排班，手工总工时优先，提成与工时分别四舍五入到分，生活费不虚构时薪', () => {
  const m = '2026-02'
  const d = salaryDraft(m)
  Object.assign(d, {
    start: '22:30',
    end: '07:00',
    rest: '30',
    workDays: '20',
    base: '100',
    hourly: '2.01',
    hours: '4.5',
    commission: '1.01',
    percent: true,
    rate: '50',
  })
  d.enabled.hourly = true
  d.enabled.commission = true
  const r = calculateSalary(parseSalary(m, d))
  assert.deepEqual(r.work, { minutes: 480, overnight: true })
  assert.equal(r.hourly, 905)
  assert.equal(r.commission, 51)
  assert.equal(r.seconds, 16200)
  assert.equal(r.net, 10956)
  d.mode = 'allowance'
  d.allowance = '2200'
  d.living = '2500'
  const money = calculateSalary(parseSalary(m, d))
  assert.equal(money.net, 220000)
  assert.equal(money.seconds, 0)
  assert.equal(money.liquid, -30000)
  assert.equal(laborCost(1000, money), null)
})

test('不接受不存在的班次、无效金额、超长工时和非整数件数', () => {
  const m = '2026-02'
  const d = salaryDraft(m)
  assert.throws(() => shift('09:00', '09:00', 0))
  assert.throws(() => shift('08:00', '09:00', 60))
  assert.throws(() => shift('25:00', '08:00', 0))
  for (const bad of [
    { workDays: '29' },
    { workDays: '0' },
    { rest: '-2' },
    { hours: '700' },
    { hours: '0' },
    { base: '8.888' },
    { base: '-1' },
    { base: '1e5' },
    { base: '100', tax: '100.01' },
  ]) {
    assert.throws(() => calculateSalary(parseSalary(m, { ...d, ...bad })))
  }
  d.enabled.pieces = true
  for (const count of ['1.5', '10000001', '-1', '0'])
    assert.throws(() => parseSalary(m, { ...d, pieces: [{ price: '20', count }] }))
  assert.throws(() => parseSalary(m, { ...d, pieces: [{ price: '9999999999', count: '2' }] }))
})

test('冷静期跨月到期、放弃与已购，已购实际支出取扣除退款后的金额', () => {
  const row: PlannerRow<'cool'> = {
    kind: 'cool',
    id: 'cool-sample',
    author_id: 'one',
    likes: [],
    version: 2,
    entries: [],
    data: {
      amount_minor: 29900,
      category: '购物',
      title: '耳机',
      until: '2027-01-01',
      reason: '',
      dismissed: false,
    },
  }
  assert.equal(gapDays(row.data.until, '2026-12-29'), 3)
  assert.equal(coolingState(row, '2026-12-31'), '冷静中')
  assert.equal(coolingState(row, '2027-01-01'), '待决定')
  row.data.dismissed = true
  assert.equal(coolingState(row, '2027-01-01'), '已放弃')
  row.entries = [{ id: 'e', occurred_at: '2027-01-02T10:30:00+08:00', amount_minor: 29900, net_minor: 22000 }]
  assert.equal(coolingState(row, '2027-01-01'), '已买')
  assert.equal(netPaid(row), 22000)
})
