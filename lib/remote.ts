// 远端账本适配层：把契约 API 的响应映射为原型既有的 Book/Space 结构，
// 让现有组件无需重写即可显示真实后端数据；写入时再把本地语义翻译成契约请求。
//
// 约定：
// - 金额一律是整数分，本地与契约一致，无需换算；
// - 本地时间用上海本地墙上时间 'YYYY-MM-DDTHH:mm'，契约用 RFC 3339 带偏移；
// - 本地账户/分类用名称作键，契约用 ID，这里维护双向映射。

import * as api from './api'
import type { Account as LocalAccount, Book, Entry, Goal, Item, Kind, Rule, Settlement } from './ledger'
import { emptyBook, type Scope, type Space } from './data'
import { monthShift, pad } from './ledger'

// ---- 时间 ----

/** 本地墙上时间 → 契约 RFC 3339（上海时区）。 */
export function toApiTime(local: string): string {
  if (!local) return new Date().toISOString()
  // 已带偏移或秒的按原样交给服务端
  if (/[+-]\d\d:\d\d$|Z$/.test(local)) return local
  return local.length === 16 ? local + ':00+08:00' : local + '+08:00'
}

/** 契约时间戳 → 上海本地墙上时间 'YYYY-MM-DDTHH:mm'。 */
export function fromApiTime(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso.slice(0, 16)
  return new Date(d.getTime() + 8 * 3600000).toISOString().slice(0, 16)
}

/** 本地日期 → 契约时间戳（当天 00:00 上海时间）。 */
export const toApiDate = (date: string) => toApiTime(date.slice(0, 10) + 'T00:00')

// ---- 类型映射 ----

const kindToApi: Record<Kind, api.EntryInput['kind']> = {
  支出: 'expense',
  收入: 'income',
  转账: 'transfer',
  还款: 'repayment',
  借出: 'lend',
  收回: 'collect',
  借入: 'borrow_personal',
  归还: 'return_personal',
  // 退款与报销回款走原单下的专用命令，不经 postEntry
  退款: 'expense',
  报销回款: 'expense',
}

const kindFromApi: Record<string, Kind> = {
  expense: '支出',
  income: '收入',
  transfer: '转账',
  repayment: '还款',
  borrow: '借入',
  lend: '借出',
  collect: '收回',
  borrow_personal: '借入',
  return_personal: '归还',
  refund: '退款',
  reimbursement: '报销回款',
  adjustment: '转账',
  settlement: '转账',
}

export const toApiKind = (k: Kind) => kindToApi[k] || 'expense'
export const fromApiKind = (k: string): Kind => kindFromApi[k] || '支出'

const subtypeLabel: Record<string, string> = {
  cash: '现金',
  bank: '储蓄卡',
  wallet: '第三方余额',
  credit_card: '信用卡',
  online_loan: '网贷',
  mortgage: '房贷',
  car: '车贷',
  other: '其他',
}
export const subtypeName = (s: string) => subtypeLabel[s] || '其他'

/** 本地账户类型标签 → 契约 class + subtype。 */
export function accountClassOf(label: string): {
  class: api.Account['class']
  subtype: api.Account['subtype']
} {
  switch (label) {
    case '现金':
      return { class: 'ordinary', subtype: 'cash' }
    case '储蓄卡':
      return { class: 'ordinary', subtype: 'bank' }
    case '信用卡':
      return { class: 'credit', subtype: 'credit_card' }
    case '网贷':
      return { class: 'credit', subtype: 'online_loan' }
    case '房贷':
      return { class: 'long_term', subtype: 'mortgage' }
    case '车贷':
      return { class: 'long_term', subtype: 'car' }
    default:
      return { class: 'ordinary', subtype: 'wallet' }
  }
}

const goalStateFromApi: Record<string, Goal['state']> = {
  pending: '待确认',
  active: '进行中',
  paused: '暂停',
  reached: '进行中',
  using: '进行中',
  archived: '归档',
}
export const goalStateToApi = (s: Goal['state']): api.GoalState =>
  s === '待确认' ? 'pending' : s === '暂停' ? 'paused' : s === '归档' ? 'archived' : 'active'

const settlementStateFromApi: Record<string, Settlement['state']> = {
  proposed: '提议',
  sent: '已转',
  confirmed: '已结清',
  rejected: '已失效',
  expired: '已失效',
}

// ---- 远端账本缓存 ----

/** 一个账本的 ID 映射与版本号。写入时从这里取 If-Match。 */
export type RemoteIndex = {
  bookId: string
  bookVersion: number
  bookSeq: number
  names: NameIndex
  accountId: Record<string, string>
  accountVersion: Record<string, number>
  categoryId: Record<string, string>
  categories: api.Category[]
  categoryVersion: Record<string, number>
  entryVersion: Record<string, number>
  goalVersion: Record<string, number>
  goalMode: Record<string, api.GoalInput['mode']>
  scheduleId: Record<string, string>
  scheduleVersion: Record<string, number>
  templateId: Record<string, string>
  templateVersion: Record<string, number>
  budgetVersion: Record<string, number>
  settlementId: Record<number, string>
  settlementVersion: Record<number, number>
  selfId: string
  partnerId?: string
  /** 共同本成员行 id（splits / settlements 使用；selfId 是用户 id）。 */
  selfMemberId?: string
  partnerMemberId?: string
  /** 最近一次 /balances 的 basis_seq，发起结算时原样回传。 */
  basisSeq?: number
  /** 本期账单（服务端 occurrence）按 ruleId/month 索引的 id 与版本。 */
  occurrenceId: Record<string, string>
  occurrenceVersion: Record<string, number>
}

const emptyIndex = (bookId: string): RemoteIndex => ({
  bookId,
  bookVersion: 1,
  bookSeq: 0,
  names: { account: {}, category: {} },
  accountId: {},
  accountVersion: {},
  categoryId: {},
  categories: [],
  categoryVersion: {},
  entryVersion: {},
  goalVersion: {},
  goalMode: {},
  scheduleId: {},
  scheduleVersion: {},
  templateId: {},
  templateVersion: {},
  budgetVersion: {},
  settlementId: {},
  settlementVersion: {},
  selfId: '',
  occurrenceId: {},
  occurrenceVersion: {},
})

// ---- 读取：契约 → 本地 ----

function mapEntry(e: api.Entry, idx: RemoteIndex, names: NameIndex): Entry {
  const d = e.data || {}
  const kind = fromApiKind(String(d.kind || e.kind || ''))
  const categoryId = d.category_id ? String(d.category_id) : ''
  const accountId = d.account_id ? String(d.account_id) : ''
  const toId = d.to_account_id ? String(d.to_account_id) : ''
  const originId = d.origin_id ? String(d.origin_id) : ''
  const amount = Number(d.amount_minor ?? 0)
  const split =
    e.splits?.find((s) => (s.member_user_id || s.member_id) === idx.selfId) ||
    e.splits?.find((s) => s.member_id === idx.selfId)
  const item: Item = {
    id: e.id,
    time: fromApiTime(String(d.occurred_at || '')),
    kind,
    amount,
    title: String(d.merchant || names.category[categoryId] || kind),
    category: names.category[categoryId] || '',
    account: names.account[accountId] || '',
    to: toId ? names.account[toId] : undefined,
    origin: originId || undefined,
    note: d.note ? String(d.note) : undefined,
    tags: Array.isArray(d.tags) && d.tags.length ? d.tags.join(',') : undefined,
    channel: d.channel ? String(d.channel) : undefined,
    claim: d.claim_minor ? Number(d.claim_minor) : undefined,
    source: sourceLabel(e.source),
    status: e.status === 'voided' ? '已作废' : e.status === 'disputed' ? undefined : undefined,
    disputed: e.disputed || e.status === 'disputed' || undefined,
    refundable: e.refundable_minor,
    claimRemaining: e.claim_remaining_minor,
  }
  if (split) {
    item.paid = split.paid_minor
    item.share = split.share_minor
  }
  idx.entryVersion[e.id] = e.version
  return item
}

function sourceLabel(s: api.Entry['source']) {
  switch (s) {
    case 'import':
      return 'CSV'
    case 'assistant':
      return '栗子'
    case 'mcp':
      return 'Agent'
    case 'schedule':
      return '周期'
    case 'worker':
    case 'system':
      return '系统'
    default:
      return '手记'
  }
}

type NameIndex = { account: Record<string, string>; category: Record<string, string> }

export type LoadedBook = { book: Book; month: string; index: RemoteIndex; budget?: api.Budget }

type EntryQuery = NonNullable<Parameters<typeof api.entries.list>[1]>

async function readEntries(index: RemoteIndex, query: EntryQuery, signal?: AbortSignal) {
  const rows = await fetchAll((cursor) =>
    api.entries.list(index.bookId, { status: 'all', ...query, limit: 500, cursor }, signal),
  )
  return rows.map((row) => mapEntry(row, index, index.names))
}

// 导出和关联详情独立翻页，不把历史流水塞回当前月份或覆盖编辑版本。
export function readHistory(index: RemoteIndex, relatedTo?: string, signal?: AbortSignal) {
  return readEntries({ ...index, entryVersion: {} }, { related_to: relatedTo }, signal)
}

function namesChanged(before: NameIndex, after: NameIndex) {
  return (['account', 'category'] as const).some((key) =>
    Object.entries(before[key]).some(([id, name]) => after[key][id] !== name),
  )
}

async function loadMonth(index: RemoteIndex, month: string, previous?: LoadedBook, signal?: AbortSignal) {
  // 在读取流水之前取 book_seq。并发提交的记录最多在下一轮重复合并，不能跳过。
  if (
    previous &&
    previous.month === month &&
    previous.index.selfId === index.selfId &&
    previous.index.bookId === index.bookId &&
    !namesChanged(previous.index.names, index.names)
  ) {
    const after = previous.index.bookSeq
    if (after === index.bookSeq) {
      index.entryVersion = previous.index.entryVersion
      return previous.book.entries
    }
    if (after < index.bookSeq && index.bookSeq - after <= 500) {
      try {
        // 更正可把流水移出当月，增量不能只查当月日期。
        const changed = await readEntries(index, { changed_after: after }, signal)
        index.entryVersion = { ...previous.index.entryVersion, ...index.entryVersion }
        const entries = new Map(previous.book.entries.map((e) => [e.id, e]))
        for (const e of changed) {
          if (e.time.startsWith(month)) entries.set(e.id, e)
          else {
            entries.delete(e.id)
            delete index.entryVersion[e.id]
          }
        }
        return Array.from(entries.values())
      } catch (err) {
        if (!api.isApiError(err) || err.code !== 'CURSOR_EXPIRED') throw err
      }
    }
  }
  index.entryVersion = {}
  return readEntries(index, { from: month + '-01', to: monthShift(month, 1) + '-01' }, signal)
}

/** 当前月份按变更序号刷新，历史月份在切换时按日期索引读取。 */
export async function loadBook(
  bookId: string,
  month: string,
  selfId: string,
  previous?: LoadedBook,
  signal?: AbortSignal,
  metadata?: api.Book,
): Promise<LoadedBook> {
  const idx = emptyIndex(bookId)
  idx.selfId = selfId
  const meta = metadata ?? (await api.books.get(bookId))
  signal?.throwIfAborted()
  idx.bookVersion = meta.version
  idx.bookSeq = meta.book_seq
  const partner = meta.members.find((m) => m.id !== selfId)
  if (partner) idx.partnerId = partner.id

  const shared = meta.kind === 'pair'
  const names = idx.names
  const book = emptyBook(meta.name, shared)
  book.archived = meta.state === 'frozen'

  // 分类（个人与共同本都有）
  const [cats, accs] = await Promise.all([
    fetchAll((cursor) => api.categories.list(bookId, { limit: 100, cursor, include_archived: true })),
    shared ? [] : fetchAll((cursor) => api.accounts.list(bookId, { limit: 100, cursor })),
  ])
  idx.categories = cats
  for (const c of cats) {
    if (!c.archived && (c.kind === 'expense' || !idx.categoryId[c.name])) idx.categoryId[c.name] = c.id
    idx.categoryVersion[c.name] = c.version
    names.category[c.id] = c.name
  }

  // 账户只在个人本
  if (!shared) {
    book.accounts = accs.map((a): LocalAccount => {
      idx.accountId[a.name] = a.id
      idx.accountVersion[a.name] = a.version
      names.account[a.id] = a.name
      return {
        name: a.name,
        kind: subtypeName(a.subtype),
        movementTotal: a.movement_minor,
        opening: a.baseline_minor === undefined || a.baseline_minor === null ? null : a.baseline_minor,
      }
    })
  }

  signal?.throwIfAborted()
  const [entries, budget, schedules, goalRows, templates] = await Promise.all([
    loadMonth(idx, month, previous, signal),
    api.planning.getBudget(bookId, month).catch((e) => {
      if (!api.isApiError(e) || e.status !== 404) throw e
      return undefined
    }),
    fetchAll((cursor) => api.planning.listSchedules(bookId, { limit: 100, cursor })),
    fetchAll((cursor) => api.goals.list(bookId, { limit: 100, cursor })),
    fetchAll(() => api.entries.listTemplates(bookId)),
  ])
  book.entries = entries
  if (budget) {
    const b = budget
    idx.budgetVersion[month] = b.version
    const limit = api.minor(b.limit_minor)
    if (limit > 0 || b.lines?.length) {
      const limits: Record<string, number> = {}
      for (const line of b.lines || []) {
        const name = names.category[line.category_id]
        if (name) limits[name] = api.minor(line.limit_minor)
      }
      book.budgets[month] = { total: limit, limits }
    }
  }

  // 周期账单
  book.rules = schedules.map((s): Rule => {
    idx.scheduleId[s.id] = s.id
    idx.scheduleVersion[s.id] = s.version
    return {
      id: s.id,
      name: s.name,
      // 后端只给 anchor_day 与 start_on，本地规则需要首次日期
      first: s.start_on || month + '-' + pad(s.anchor_day || 1),
      amount: s.amount_minor,
      category: s.category_id ? names.category[s.category_id] || '' : '',
      monthly: s.frequency === 'monthly',
      skipped: [],
    }
  })
  // 本期账单以服务端 occurrence 为准：matched/partial 记已缴，skipped 记跳过，
  // 并留下 id/version 供「跳过本次」「关联已有支出」写回。
  try {
    const from = month + '-01'
    const [y, m] = month.split('-').map(Number)
    const nextMonth = m === 12 ? `${y + 1}-01-01` : `${y}-${String(m + 1).padStart(2, '0')}-01`
    const occs = await fetchAll(async (cursor) => {
      void cursor // listOccurrences 不接受游标，一次给足范围
      return api.planning.listOccurrences(bookId, from, nextMonth)
    })
    const byRule = new Map(book.rules.map((r) => [r.id, r]))
    for (const o of occs) {
      if (!o.rule_id) continue
      const rule = byRule.get(o.rule_id)
      if (!rule) continue
      const dueMonth = String(o.due_date || '').slice(0, 7)
      if (!dueMonth) continue
      const key = rule.id + '/' + dueMonth
      idx.occurrenceId[key] = o.id
      idx.occurrenceVersion[key] = o.version
      if (o.state === 'skipped') {
        if (!rule.skipped.includes(dueMonth)) rule.skipped.push(dueMonth)
        continue
      }
      const remaining = Math.max(0, Number(o.remaining_minor ?? o.amount_minor ?? rule.amount))
      const paid = Math.max(0, rule.amount - remaining)
      rule.adjust = rule.adjust || {}
      rule.adjust[dueMonth] = { paid, left: o.state === 'matched' ? 0 : remaining }
    }
  } catch {
    // 账单接口不可用时退回本地推算，不阻塞首页
  }

  // 目标
  book.goals = await Promise.all(
    goalRows.map(async (g): Promise<Goal> => {
      idx.goalVersion[g.id] = g.version
      idx.goalMode[g.id] = g.mode
      const events = await fetchAll(() => api.goals.listEvents(bookId, g.id))
      return {
        id: g.id,
        name: g.name,
        target: g.target_minor || 0,
        cap: g.cap_minor || 0,
        start: month + '-01',
        deadline: g.deadline || '',
        events: events.map((ev) => {
          const delta = Number(ev.delta_minor ?? ev.amount_minor ?? 0)
          return {
            date: fromApiTime(String(ev.occurred_at || ev.created_at || '')).slice(0, 10),
            amount: ev.type === 'release' ? -Math.abs(delta) : delta,
            account: '',
            other: !!ev.member_id && ev.member_id !== selfId,
          }
        }),
        state: goalStateFromApi[g.state] || '进行中',
      }
    }),
  )

  // 模板
  book.templates = templates.map((t): Item => {
    idx.templateId[t.id] = t.id
    idx.templateVersion[t.id] = t.version
    return {
      id: t.id,
      time: '',
      kind: t.kind === 'income' ? '收入' : '支出',
      amount: t.amount_minor || 0,
      title: t.name,
      category: t.category_id ? names.category[t.category_id] || '' : '',
      account: t.account_id ? names.account[t.account_id] || '' : '',
    }
  })

  // 结算（仅共同本）
  if (shared) {
    // 两人已加入时，必须取得整本往来，不能把当前月分摊误作全部未结款。
    if (meta.members.length === 2) {
      const bal = await api.shared.balances(bookId)
      idx.basisSeq = bal.basis_seq
      for (const b of bal.balances || []) {
        if (b.user_id === selfId || b.member_id === selfId) {
          idx.selfMemberId = b.member_id
          book.sharedTotals = {
            total: bal.net_expense_minor,
            paid: b.paid_minor,
            share: b.share_minor,
            net: b.net_minor,
            settled: (b.settled_in_minor ?? 0) - (b.settled_out_minor ?? 0),
            disputed: bal.has_dispute,
          }
        } else idx.partnerMemberId = b.member_id
      }
      if (!book.sharedTotals) throw Error('无法读取共同账本往来')
    }
    try {
      const settlements = await fetchAll(() => api.shared.listSettlements(bookId))
      book.settlements = settlements.map((s, i) => {
        idx.settlementId[i] = s.id
        idx.settlementVersion[i] = s.version
        const from = s.from_member ?? ''
        const me = idx.selfMemberId || selfId
        const mine = from === me
        return {
          amount: mine ? -s.amount_minor : s.amount_minor,
          state: settlementStateFromApi[s.state] || '提议',
          date: s.created_at ? fromApiTime(s.created_at).slice(0, 10) : '',
          id: s.id,
          version: s.version,
        }
      })
    } catch {
      // 结算不可见时留空，不影响其余页面
    }
  }

  return { book, index: idx, budget, month }
}

/** 游标翻页取全量。 */
async function fetchAll<T>(page: (cursor?: string) => Promise<api.Page<T>>): Promise<T[]> {
  const out: T[] = []
  let cursor: string | undefined
  const seen = new Set<string>()
  for (;;) {
    const res = await page(cursor)
    out.push(...(res.items || []))
    if (!res.next_cursor) break
    if (seen.has(res.next_cursor)) throw Error('分页游标重复，请重试')
    seen.add(res.next_cursor)
    cursor = res.next_cursor
  }
  return out
}

// ---- 写入：本地语义 → 契约请求 ----

export type PostOutcome = { receipt?: api.Receipt; approval?: api.Approval }

function itemSplits(idx: RemoteIndex, item: Item) {
  if (item.kind !== '支出' || item.paid === undefined || item.share === undefined || !idx.partnerId)
    return undefined
  return [
    { member_id: idx.selfId, paid_minor: item.paid, share_minor: item.share },
    { member_id: idx.partnerId, paid_minor: item.amount - item.paid, share_minor: item.amount - item.share },
  ]
}

/** 记一笔。退款与报销回款必须走原单专用命令。 */
export async function postItem(
  idx: RemoteIndex,
  item: Item,
  opts: { key?: string; goalAmount?: number } = {},
): Promise<PostOutcome> {
  const bookId = idx.bookId
  // 退款 / 报销回款：原单下的专用命令
  if ((item.kind === '退款' || item.kind === '报销回款') && item.origin) {
    const originVersion = idx.entryVersion[item.origin] ?? 1
    const accountId = item.account ? idx.accountId[item.account] : undefined
    const res =
      item.kind === '退款'
        ? await api.entries.refund(
            bookId,
            item.origin,
            {
              amount_minor: item.amount,
              currency: 'CNY',
              occurred_at: toApiTime(item.time),
              note: item.note,
              account_id: accountId,
              refund_member_id:
                item.paid !== undefined && idx.partnerId
                  ? item.paid > 0
                    ? idx.selfId
                    : idx.partnerId
                  : undefined,
            },
            originVersion,
            opts.key,
          )
        : await api.entries.reimburse(
            bookId,
            item.origin,
            {
              amount_minor: item.amount,
              currency: 'CNY',
              occurred_at: toApiTime(item.time),
              account_id: accountId || '',
              note: item.note,
            },
            originVersion,
          )
    return normalize(res)
  }

  const kind = toApiKind(item.kind)
  const body: api.EntryInput = {
    kind,
    planner: item.planner,
    amount_minor: item.amount,
    currency: 'CNY',
    occurred_at: toApiTime(item.time),
  }
  if (item.title) body.merchant = item.title
  if (item.note) body.note = item.note
  if (item.channel) body.channel = item.channel
  if (item.tags)
    body.tags = item.tags
      .split(',')
      .map((t) => t.trim())
      .filter(Boolean)

  if (kind === 'transfer' || kind === 'repayment') {
    body.from_account_id = idx.accountId[item.account]
    body.to_account_id = idx.accountId[item.to || '']
  } else if (
    kind === 'lend' ||
    kind === 'collect' ||
    kind === 'borrow_personal' ||
    kind === 'return_personal'
  ) {
    body.account_id = idx.accountId[item.account]
    body.counterparty = item.title || '对方'
    if (item.origin) body.origin_id = item.origin
  } else {
    body.account_id = idx.accountId[item.account]
    const categoryId = categoryFor(idx, item)
    if (categoryId) body.category_id = categoryId
    else if (item.category) body.new_category = { name: item.category }
    if (item.claim) body.claim_minor = item.claim
    if (item.goal && opts.goalAmount) {
      body.goal_uses = [{ goal_id: item.goal, amount_minor: opts.goalAmount }]
    }
  }

  // 共同本分摊
  body.splits = itemSplits(idx, item)

  const res = await api.entries.post(bookId, body, opts.key)
  return normalize(res)
}

/** 更正流水：提交完整替换值。 */
export async function reviseItem(
  idx: RemoteIndex,
  entryId: string,
  item: Item,
  reason: string,
  key?: string,
): Promise<PostOutcome> {
  // 后端现状：更正请求体是扁平字段（契约写 { data, reason }）
  const res = await api.entries.revise(
    idx.bookId,
    entryId,
    {
      amount_minor: item.amount,
      currency: 'CNY',
      occurred_at: toApiTime(item.time),
      reason: reason || '用户更正',
      splits: itemSplits(idx, item),
      merchant: item.title || undefined,
      note: item.note,
      account_id: item.account ? idx.accountId[item.account] : undefined,
      category_id: categoryFor(idx, item),
      new_category:
        item.category && (item.kind === '收入' || item.kind === '支出') && !categoryFor(idx, item)
          ? { name: item.category }
          : undefined,
      tags: item.tags
        ? item.tags
            .split(',')
            .map((t) => t.trim())
            .filter(Boolean)
        : undefined,
    },
    idx.entryVersion[entryId] ?? 1,
    key,
  )
  return normalize(res)
}

export async function voidItem(idx: RemoteIndex, entryId: string, reason: string, key?: string) {
  const res = await api.entries.void(
    idx.bookId,
    entryId,
    reason || '用户作废',
    idx.entryVersion[entryId] ?? 1,
    key,
  )
  return normalize(res)
}

export async function restoreItem(idx: RemoteIndex, entryId: string, revision: number, reason: string) {
  const res = await api.entries.restore(
    idx.bookId,
    entryId,
    revision,
    reason || '恢复历史版本',
    idx.entryVersion[entryId] ?? 1,
  )
  return normalize(res)
}

function normalize(res: api.PostResult): PostOutcome {
  return api.isApproval(res) ? { approval: res } : { receipt: res }
}

export { api }
export type { RemoteIndex as Index }
export type { Scope, Space }

function categoryFor(idx: RemoteIndex, item: Item) {
  return idx.categories.find(
    (c) =>
      !c.archived && c.kind === (item.kind === '收入' ? 'income' : 'expense') && c.name === item.category,
  )?.id
}
