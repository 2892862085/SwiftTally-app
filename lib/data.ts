import type { Book } from './ledger'
export type Space = {
  personal: Book
  pair?: Book
  assistant: boolean
  decorations: boolean
  reminders: boolean
  payday: number
}
export type Scope = 'personal' | 'pair'
export function emptyBook(name: string, shared = false): Book {
  return {
    name,
    shared,
    accounts: shared
      ? []
      : ['日常钱包', '支付宝', '微信支付'].map((name) => ({ name, kind: '第三方余额', opening: null })),
    entries: [],
    rules: [],
    budgets: {},
    goals: [],
    settlements: [],
    templates: [],
  }
}
