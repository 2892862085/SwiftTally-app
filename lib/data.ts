import type { Book, Item } from './ledger'
export type Space = {
  version: number
  personal: Book
  pair?: Book
  assistant: boolean
  decorations: boolean
  reminders: boolean
  payday: number
}
export type Scope = 'personal' | 'pair'
export const exampleDate = '2026-12-17'
export function emptyBook(name: string, shared = false): Book {
  return {
    name,
    shared,
    accounts: shared ? [] : [{ name: '日常钱包', kind: '第三方余额', opening: null }],
    entries: [],
    rules: [],
    budgets: {},
    goals: [],
    settlements: [],
    templates: [],
  }
}
export function blank(name = '我的账本'): Space {
  return {
    version: 0,
    personal: emptyBook(name),
    assistant: true,
    decorations: true,
    reminders: true,
    payday: 10,
  }
}
export function seed() {
  const s = blank(),
    b = s.personal
  b.accounts[0].opening = 0
  b.accounts.push(
    { name: '工资卡', opening: 240000, kind: '储蓄卡' },
    { name: '信用卡', opening: 0, kind: '信用卡' },
  )
  const row = (
    id: string,
    time: string,
    kind: Item['kind'],
    amount: number,
    account: string,
    category: string,
    title: string,
    extras?: Partial<Item>,
  ): Item => ({
    id,
    time: '2026-12-' + time,
    kind,
    amount,
    account,
    category,
    title,
    source: 'CSV',
    ...extras,
  })
  b.entries = [
    row('P01', '01T09:00', '收入', 820000, '工资卡', '工资', '十二月工资'),
    row('P02', '02T10:00', '支出', 260000, '工资卡', '居住', '房租'),
    row('P03', '04T19:10', '支出', 32860, '工资卡', '日用', '生活超市'),
    row('P04', '05T08:30', '支出', 12000, '工资卡', '交通', '通勤月票'),
    row('P05', '06T09:30', '转账', 60000, '工资卡', '', '钱包充值', { to: '日常钱包' }),
    row('P06', '08T13:20', '支出', 29900, '信用卡', '购物', '运动鞋'),
    row('P07', '10T11:45', '退款', 5000, '信用卡', '购物', '运动鞋退差价', { origin: 'P06' }),
    row('P08', '15T16:10', '还款', 24900, '工资卡', '', '信用卡还款', { to: '信用卡' }),
    row('P09', '17T08:10', '支出', 1800, '日常钱包', '餐饮', '咖啡'),
    row('P10', '17T12:20', '支出', 2600, '日常钱包', '餐饮', '午饭', { note: '面馆' }),
  ]
  b.budgets['2026-12'] = {
    total: 480000,
    limits: { 居住: 310000, 餐饮: 80000, 交通: 20000, 日用: 40000, 购物: 30000 },
  }
  b.rules = [
    {
      id: 'power',
      name: '电费',
      amount: 32000,
      category: '居住',
      monthly: true,
      first: '2026-12-20',
      skipped: [],
    },
    {
      id: 'wifi',
      name: '宽带',
      amount: 10000,
      category: '居住',
      monthly: true,
      first: '2026-12-25',
      skipped: [],
    },
  ]
  b.goals = [
    {
      id: 'computer',
      name: '换台新电脑',
      target: 600000,
      cap: 0,
      start: '2026-12-01',
      deadline: '2027-06-30',
      events: [{ date: '2026-12-01', amount: 180000, account: '工资卡' }],
      state: '进行中',
    },
  ]
  const p = (s.pair = emptyBook('两只猫', true))
  p.entries = [
    row('C01', '16T18:30', '支出', 12800, '', '餐饮', '晚饭', { paid: 12800, share: 6400, source: '手记' }),
    row('C02', '16T20:12', '支出', 4000, '', '交通', '打车', { paid: 0, share: 2000, source: '手记' }),
    row('C03', '17T10:20', '退款', 2000, '', '餐饮', '晚饭退款', {
      origin: 'C01',
      paid: 2000,
      share: 1000,
      source: '手记',
    }),
  ]
  p.goals = [
    {
      id: 'sea',
      name: '一起去看海',
      target: 800000,
      cap: 800000,
      start: '2026-12-01',
      deadline: '2027-04-30',
      events: [
        { account: '', amount: 180000, date: '2026-12-01' },
        { account: '', amount: 120000, other: true, date: '2026-12-01' },
      ],
      state: '进行中',
      ratio: 60,
    },
  ]
  return s
}
