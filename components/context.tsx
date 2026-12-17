import { createContext, useContext } from 'react'
import type { Book, Item, Entry, summary, Bill, Account } from '@/lib/ledger'
import type { Space, Scope } from '@/lib/data'
export type Page =
  | 'home'
  | 'entries'
  | 'accounts'
  | 'budget'
  | 'insights'
  | 'goals'
  | 'assistant'
  | 'together'
  | 'inbox'
  | 'settings'
  | 'start'
export type Panel =
  | { kind: 'new'; draft?: Partial<Item>; edit?: Entry; review?: boolean }
  | { kind: 'detail'; id: string }
  | { kind: 'goal' | 'forecast' | 'reserve'; id: string; take?: boolean }
  | { kind: 'account'; account?: Account }
  | { kind: 'bill'; bill: Bill }
  | {
      kind:
        'book' | 'month' | 'templates' | 'budget' | 'rule' | 'createGoal' | 'import' | 'createPair' | 'settle'
    }
export type NavOptions = {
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
  demo: boolean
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
  update: (fn: (b: Book, s: Space) => void, message?: string, undo?: boolean) => boolean
  notify: (message: string) => void
  enter: (demo: boolean, space?: Space) => void
  reset: () => void
}
export const PanelError = createContext<React.ReactNode>(null)
export const Workspace = createContext<Context | null>(null)
export function useApp() {
  return useContext(Workspace)!
}
