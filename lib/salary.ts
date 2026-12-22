import { cents, days, pad, raw, sum } from './ledger'

// 所有持久化金额都是分。工时填百分之一小时，提成比例填万分之一；未选项目不保存、不参与计算。
export type SalarySheet = {
  mode: 'salary' | 'allowance'
  allowance_minor: number
  base_minor?: number
  commission?: { amount_minor: number; rate_bps?: number }
  attendance_minor?: number
  hourly_minor?: number
  pieces?: { count: number; unit_minor: number }[]
  insurance_minor?: number
  fund_minor?: number
  tax_minor: number
  living_minor: number
  start: string
  end: string
  break_minutes: number
  work_days: number
  hours_100: number
}
export const payParts = {
  base: '底薪',
  commission: '提成',
  attendance: '全勤奖',
  hourly: '工时',
  pieces: '计件',
} as const
export type PayPart = keyof typeof payParts
export type SalaryDraft = {
  mode: SalarySheet['mode']
  enabled: Record<PayPart, boolean>
  allowance: string
  base: string
  commission: string
  percent: boolean
  rate: string
  attendance: string
  hourly: string
  pieces: { count: string; price: string }[]
  hasInsurance: boolean
  insurance: string
  hasFund: boolean
  fund: string
  tax: string
  living: string
  start: string
  end: string
  rest: string
  workDays: string
  hours: string
}
function weekdays(month: string) {
  let count = 0
  for (let d = 1; d <= days(month); d++) {
    const dow = new Date(month + '-' + pad(d)).getUTCDay()
    if (dow > 0 && dow < 6) count++
  }
  return count
}
function amount(value?: number) {
  return value === undefined ? '' : raw(value)
}
export function salaryDraft(month: string, sheet?: SalarySheet): SalaryDraft {
  const isPay = sheet?.mode === 'salary'
  return {
    mode: sheet?.mode ?? 'salary',
    enabled: {
      base: !isPay || sheet?.base_minor !== undefined,
      commission: !!sheet?.commission,
      attendance: sheet?.attendance_minor !== undefined,
      hourly: sheet?.hourly_minor !== undefined,
      pieces: !!sheet?.pieces?.length,
    },
    allowance: amount(sheet?.allowance_minor || undefined),
    base: amount(sheet?.base_minor),
    commission: amount(sheet?.commission?.amount_minor),
    percent: sheet?.commission?.rate_bps !== undefined,
    rate: amount(sheet?.commission?.rate_bps),
    attendance: amount(sheet?.attendance_minor),
    hourly: amount(sheet?.hourly_minor),
    pieces: sheet?.pieces?.map((p) => ({ count: String(p.count), price: raw(p.unit_minor) })) ?? [
      { count: '', price: '' },
    ],
    hasInsurance: sheet?.insurance_minor !== undefined,
    insurance: amount(sheet?.insurance_minor),
    hasFund: sheet?.fund_minor !== undefined,
    fund: amount(sheet?.fund_minor),
    tax: amount(sheet?.tax_minor || undefined),
    living: amount(sheet?.living_minor || undefined),
    start: sheet?.start || '09:00',
    end: sheet?.end || '18:00',
    rest: String(isPay ? sheet.break_minutes : 60),
    workDays: String(isPay ? Math.min(days(month), sheet.work_days) : weekdays(month)),
    hours: amount(sheet?.hours_100 || undefined),
  }
}

function numberField(text: string, label: string, max: number, min = 0) {
  if (!/^\d+$/.test(text) || +text < min || +text > max)
    throw Error(label + '请填 ' + min + '–' + max + ' 的整数')
  return +text
}
function read(text: string, label: string) {
  if (!text.trim()) return 0
  try {
    return cents(text, true)
  } catch {
    throw Error(label + '请输入非负金额，最多两位小数')
  }
}
function clockMinutes(clock: string) {
  if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(clock)) throw Error('请填写有效的上下班时间')
  return +clock.slice(0, 2) * 60 + +clock.slice(3, 5)
}
export function shift(start: string, end: string, rest: number) {
  const begin = clockMinutes(start),
    finish = clockMinutes(end)
  if (begin === finish) throw Error('上下班时间不能相同')
  const minutes = ((finish - begin + 1440) % 1440) - rest
  if (!Number.isInteger(rest) || rest < 0 || minutes <= 0) throw Error('休息时间须小于上班时长')
  return { minutes, overnight: finish < begin }
}

export function parseSalary(month: string, d: SalaryDraft): SalarySheet {
  const sheet: SalarySheet = {
    mode: d.mode,
    allowance_minor: 0,
    start: '',
    end: '',
    work_days: 0,
    break_minutes: 0,
    hours_100: 0,
    tax_minor: 0,
    living_minor: read(d.living, '每月生活开销'),
  }
  if (d.mode === 'allowance') {
    sheet.allowance_minor = read(d.allowance, '收到的生活费')
    return sheet
  }
  const enabled = d.enabled
  if (enabled.base) sheet.base_minor = read(d.base, '底薪')
  if (enabled.commission) {
    sheet.commission = { amount_minor: read(d.commission, d.percent ? '业绩' : '提成') }
    if (d.percent) {
      sheet.commission.rate_bps = read(d.rate, '提成比例')
      if (sheet.commission.rate_bps > 10000) throw Error('提成比例不能超过 100%')
    }
  }
  if (enabled.attendance) sheet.attendance_minor = read(d.attendance, '全勤奖')
  if (enabled.hourly) sheet.hourly_minor = read(d.hourly, '每小时工资')
  if (enabled.pieces)
    sheet.pieces = d.pieces.map((p, i) => {
      const count = numberField(p.count, '第 ' + (i + 1) + ' 项件数', 10_000_000, 1)
      const unit_minor = read(p.price, '计件单价')
      if (!unit_minor || unit_minor * count >= 1e12)
        throw Error('请填写大于 0 的单价，计件总额整数部分最多 10 位')
      return { count, unit_minor }
    })
  if (d.hasInsurance) sheet.insurance_minor = read(d.insurance, '五险个人扣款')
  if (d.hasFund) sheet.fund_minor = read(d.fund, '公积金个人单边')
  sheet.tax_minor = read(d.tax, '个税及其他扣款')
  sheet.start = d.start
  sheet.end = d.end
  sheet.break_minutes = numberField(d.rest, '休息分钟数', 1439)
  sheet.work_days = numberField(d.workDays, '出勤天数', days(month), 1)
  if (d.hours) {
    sheet.hours_100 = read(d.hours, '实际总工时')
    if (sheet.hours_100 <= 0 || sheet.hours_100 > days(month) * 2400)
      throw Error('实际总工时须大于 0 且不超过本月总小时数')
  }
  return sheet
}

function proportional(n: number, multiplier: number, divisor: number) {
  return Number((BigInt(n) * BigInt(multiplier) + BigInt(divisor / 2)) / BigInt(divisor))
}
export function calculateSalary(s: SalarySheet) {
  const work = s.mode === 'salary' ? shift(s.start, s.end, s.break_minutes) : { minutes: 0, overnight: false }
  const seconds = s.hours_100 ? s.hours_100 * 36 : work.minutes * s.work_days * 60
  const c = s.commission
  const commission = c
    ? c.rate_bps === undefined
      ? c.amount_minor
      : proportional(c.amount_minor, c.rate_bps, 10000)
    : 0
  const hourly = proportional(s.hourly_minor ?? 0, seconds, 3600)
  const pieces = sum(s.pieces ?? [], (p) => p.count * p.unit_minor)
  const gross =
    s.mode === 'allowance'
      ? s.allowance_minor
      : (s.base_minor ?? 0) + commission + (s.attendance_minor ?? 0) + hourly + pieces
  if (!Number.isSafeInteger(gross) || gross >= 1e12) throw Error('应发金额整数部分最多 10 位')
  const fund = s.fund_minor ?? 0
  const deductions = (s.insurance_minor ?? 0) + fund + s.tax_minor
  const net = gross - deductions
  if (net < 0) throw Error('扣款合计超过应发工资，请核对五险一金与其他扣款')
  const liquid = net - s.living_minor
  const restricted = fund * 2
  return {
    gross,
    commission,
    hourly,
    pieces,
    deductions,
    net,
    liquid,
    restricted,
    totalSaved: liquid + restricted,
    work,
    seconds,
    daily: s.work_days ? Math.round(net / s.work_days) : 0,
    hourlyNet: seconds ? Math.round((net * 3600) / seconds) : 0,
    perSecond: seconds ? net / 100 / seconds : 0,
  }
}
export type PayResult = ReturnType<typeof calculateSalary>
export function duration(minutes: number) {
  const value = Math.round(minutes)
  const h = Math.floor(value / 60),
    m = value % 60
  return [h ? h + ' 小时' : '', m || !h ? m + ' 分钟' : ''].filter(Boolean).join(' ')
}
export function laborCost(amountMinor: number, pay?: PayResult) {
  if (!pay?.seconds || pay.net <= 0) return null
  const minutes = Math.ceil((amountMinor * pay.seconds) / (pay.net * 60))
  return duration(minutes)
}
