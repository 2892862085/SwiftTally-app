import { anchor, monthOf, monthShift, shiftDay } from './ledger'
export const sampleInput = {
  cash: 250000,
  income: 820000,
  fixed: 310000,
  living: 240000,
  other: 65000,
  annual: 40000,
  extra: 135000,
  floor: 190000,
  loss: 0,
}
export type Forecast = typeof sampleInput
export function payDates(start: string, end: string, payday: number) {
  const dates: string[] = []
  for (let m = monthOf(start); m <= monthOf(end) && dates.length < 600; m = monthShift(m, 1)) {
    const date = anchor(m, payday)
    if (date >= start && date <= end) dates.push(date)
  }
  return dates
}
export function simulate(input: Forecast, dates: string[], gap: number, mode: number, payday = 10) {
  const { cash, income, fixed, living, other, annual, extra, floor, loss } = input
  const surplus = income - fixed - living - other - annual
  let remaining = gap,
    balance = cash,
    initialCap = 0,
    reached = ''
  const rows = dates.map((date, i) => {
    // In these manually budgeted cycles salary comes first, then all expenses.
    // With no later inflows the low point is the day before the next salary.
    const available = balance + surplus - (i === 0 ? extra + loss : 0)
    const cap = Math.max(0, Math.min(surplus, available - floor))
    if (!i) initialCap = cap
    const required = Math.ceil(remaining / (dates.length - i))
    const amount = Math.min(
      remaining,
      cap,
      mode === 1 ? required : mode === 0 ? Math.floor(initialCap / 2) : initialCap,
    )
    balance = available - amount
    remaining -= amount
    if (!remaining && !reached) reached = date
    return { date, amount, low: balance, remaining, until: shiftDay(anchor(monthShift(date, 1), payday), -1) }
  })
  return { rows, remaining, reached, initialCap, surplus }
}
