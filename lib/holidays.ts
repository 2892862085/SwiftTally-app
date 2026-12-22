import { Lunar, LunarMonth, Solar } from 'lunar-typescript'
import { anchor, days, pad } from './ledger'
import type { Anniversary, CalendarPrefs } from './planner'

const fixed: Record<string, string> = {
  '01-01': '元旦',
  '02-14': '情人节',
  '03-08': '妇女节',
  '05-01': '劳动节',
  '05-20': '520',
  '06-01': '儿童节',
  '09-10': '教师节',
  '10-01': '国庆节',
  '12-24': '平安夜',
  '12-25': '圣诞节',
  '12-31': '跨年夜',
}
const traditional = ['除夕', '春节', '元宵节', '端午节', '七夕节', '中秋节', '重阳节', '腊八节']
export const holidayNames = [...Object.values(fixed), '母亲节', '父亲节', '清明节', ...traditional]
export type Occasion = { title: string; years?: number }
export type SpecialDay = { lunarLabel: string; occasions: Occasion[] }
export const defaultPrefs: CalendarPrefs = { hidden: [], anniversaries: [] }

// 使用中国农历，不用 UTC、本机时区或固定公历日期模拟春节。超出支持区间仍可查看公历与流水。
export function supportsLunar(date: string) {
  return date >= '1901-01' && date < '2101-01'
}
function lunarOf(day: string) {
  const [y, m, d] = day.split('-').map(Number)
  return Solar.fromYmd(y, m, d).getLunar()
}
export function lunarLabel(day: string) {
  if (!supportsLunar(day)) return ''
  const lunar = lunarOf(day)
  return lunar.getMonthInChinese() + '月' + lunar.getDayInChinese()
}
function anniversaryInYear(a: Anniversary, year: number) {
  if (!a.lunar) {
    const day = anchor(year + '-' + a.day.slice(5, 7), +a.day.slice(-2))
    return [{ day, years: year - Number(a.day.slice(0, 4)) }]
  }
  if (!supportsLunar(a.day) || year < 1901 || year > 2100) return []
  const base = lunarOf(a.day)
  // 一个公历年可能包含两个不同农历年的同月同日，不能只换算一次。
  return [year - 1, year].flatMap((y) => {
    if (y < base.getYear()) return []
    const month = LunarMonth.fromYm(y, base.getMonth()) ?? LunarMonth.fromYm(y, Math.abs(base.getMonth()))
    if (!month) return []
    const lunar = Lunar.fromYmd(y, month.getMonth(), Math.min(base.getDay(), month.getDayCount()))
    return [{ day: lunar.getSolar().toYmd(), years: y - base.getYear() }]
  })
}
export function calendarMonth(month: string, prefs: CalendarPrefs = defaultPrefs) {
  const result: Record<string, SpecialDay> = {}
  const year = +month.slice(0, 4),
    m = +month.slice(5)
  for (let i = 1; i <= days(month); i++) {
    const day = month + '-' + pad(i)
    const tags: string[] = []
    const solar = fixed[day.slice(5)]
    if (solar) tags.push(solar)
    if (new Date(day).getUTCDay() === 0) {
      if (m === 5 && i >= 8 && i <= 14) tags.push('母亲节')
      if (m === 6 && i >= 15 && i <= 21) tags.push('父亲节')
    }
    let lunarLabel = ''
    if (supportsLunar(day)) {
      const lunar = Solar.fromYmd(year, m, i).getLunar()
      lunarLabel = lunar.getMonthInChinese() + '月' + lunar.getDayInChinese()
      if (lunar.getJieQi() === '清明') tags.push('清明节')
      tags.push(...lunar.getFestivals().filter((name) => traditional.includes(name)))
    }
    const occasions = tags.filter((title) => !prefs.hidden.includes(title)).map((title) => ({ title }))
    result[day] = { lunarLabel, occasions }
  }
  for (const a of prefs.anniversaries) {
    for (const { day, years } of anniversaryInYear(a, year)) {
      if (day >= a.day && result[day]) result[day].occasions.unshift({ title: a.title, years })
    }
  }
  return result
}
export function occasionLabel(o: Occasion) {
  return o.title + (o.years ? ' · ' + o.years + ' 周年' : '')
}
