import { request } from './api'
import { monthOf, sum } from './ledger'
import type { SalarySheet } from './salary'

export type Anniversary = { title: string; day: string; lunar: boolean }
export type CalendarPrefs = { hidden: string[]; anniversaries: Anniversary[] }
export type DatePlan = {
  title: string
  day: string
  budget_minor: number
  place: string
  note: string
  wish: boolean
  done: boolean
  memory: string
}
export type CoolingItem = {
  title: string
  amount_minor: number
  category: string
  reason: string
  until: string
  dismissed: boolean
}

type Data = { salary: SalarySheet; calendar: CalendarPrefs; date: DatePlan; cool: CoolingItem }
export type PlannerView = 'calendar' | 'wishes' | 'salary' | 'cooling'
export type PlannerEntry = { id: string; occurred_at: string; amount_minor: number; net_minor: number }
export type PlannerRow<K extends keyof Data = keyof Data> = {
  [P in K]: {
    kind: P
    id: string
    version: number
    author_id: string
    likes: string[]
    entries: PlannerEntry[]
    data: Data[P]
  }
}[K]
export type Ref = { id: string; version: number }
export const refOf = ({ id, version }: Ref): Ref => ({ id, version })
export const netPaid = (item: PlannerRow) => sum(item.entries, (e) => e.net_minor)
export const gapDays = (day: string, since: string) =>
  Math.round((Date.parse(day) - Date.parse(since)) / 86400000)
export function when(day: string, today: string) {
  const diff = gapDays(day, today)
  if (diff === 0) return '今天'
  if (diff === 1) return '明天'
  return diff < 0 ? -diff + ' 天前' : '还有 ' + diff + ' 天'
}
export function coolingState(row: PlannerRow<'cool'>, today: string) {
  if (row.entries.length) return '已买'
  if (row.data.dismissed) return '已放弃'
  return row.data.until <= today ? '待决定' : '冷静中'
}
export function salaryFor(items: PlannerRow[], month: string) {
  return items.find((i): i is PlannerRow<'salary'> => i.kind === 'salary' && i.id === 'salary-' + month)
}

const path = (bookId: string) => '/books/' + bookId + '/planner'
type Receipt = { id: string; version: number }
export const planner = {
  get(bookId: string, month: string, view: PlannerView, signal: AbortSignal) {
    return request<{ items: PlannerRow[] }>('GET', path(bookId), {
      query: { month: monthOf(month), view },
      signal,
    })
  },
  save(bookId: string, ref: Ref, data: Data[keyof Data], key: string) {
    return request<Receipt>('PUT', path(bookId) + '/' + ref.id, { body: data, version: ref.version, key })
  },
  like(bookId: string, ref: Ref, liked: boolean, key: string) {
    return request<Receipt>('PUT', path(bookId) + '/' + ref.id + '/like', {
      body: { liked },
      version: ref.version,
      key,
    })
  },
  remove(bookId: string, ref: Ref, key: string) {
    return request<Receipt>('DELETE', path(bookId) + '/' + ref.id, { version: ref.version, key })
  },
}
