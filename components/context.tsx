import { createContext, useContext } from 'react'
import type { Book, Item, Entry, summary, Bill, Account, Plan } from '@/lib/ledger'
import type { Space, Scope } from '@/lib/data'
import type { Index } from '@/lib/remote'
import type { Person } from '@/lib/api'
export type Page =
  | 'home'
  | 'entries'
  | 'accounts'
  | 'budget'
  | 'insights'
  | 'goals'
  | 'assistant'
  | 'together'
  | 'calendar'
  | 'wishes'
  | 'salary'
  | 'cooling'
  | 'inbox'
  | 'settings'
export type Panel =
  | { kind: 'new'; draft?: Partial<Item>; edit?: Entry; review?: boolean }
  | { kind: 'detail'; id: string }
  | { kind: 'goal' | 'forecast' | 'reserve'; id: string; take?: boolean }
  | { kind: 'account'; account?: Account }
  | { kind: 'bill'; bill: Bill }
  | {
      kind:
        | 'book'
        | 'month'
        | 'templates'
        | 'budget'
        | 'rule'
        | 'createGoal'
        | 'import'
        | 'createPair'
        | 'joinPair'
        | 'settle'
    }
export type NavOptions = {
  question?: string
  scope?: Scope
  category?: string
  account?: string
  day?: string
  month?: string
  type?: string
}
type Context = {
  book: Book
  space: Space
  scope: Scope
  now: string
  today: string
  month: string
  report: ReturnType<typeof summary>
  money: (n: number, short?: boolean) => string
  hidden: boolean
  toggle: () => void
  page: Page
  go: (page: Page, opts?: NavOptions) => void
  filters: NavOptions
  setMonth: (m: string) => void
  open: (p: Panel) => void
  close: () => void
  panel: Panel | null
  notify: (message: string) => void
  savePlan: (id: string, plan: Plan) => void
  setPreference: (key: 'decorations' | 'assistant' | 'reminders') => void
  /** 当前账本的 ID 映射与版本号，用于取 If-Match 与资源 ID。 */
  index: Index
  /** 当前登录用户。 */
  user: Person
  setUsername: (name: string, personalBookName?: string) => void
  /**
   * 远端写入：执行一次 API 调用，成功后按变更序号更新账本并提示。
   * fn 返回字符串时作为提示文案，否则用 message。失败时保留输入并返回 false。
   */
  act: (fn: () => Promise<unknown>, message?: string) => Promise<boolean>
  refreshBooks: () => Promise<void>
  syncCurrent: () => Promise<void>
  /** 退出登录并清理当前用户缓存。 */
  logout: () => Promise<void>
}
export const PanelError = createContext<React.ReactNode>(null)
export const Workspace = createContext<Context | null>(null)
export function useApp() {
  return useContext(Workspace)!
}

export const draftKey = (userId: string, bookId: string) => 'swift:draft:' + userId + ':' + bookId
