// SwiftTally 契约客户端。
//
// 目标形态以 contracts/openapi.yaml 与《统一 API 接口文档》为准；
// 但现有 Go 后端在若干请求体与响应上与契约不一致（见各处「后端现状」注释）。
// 这里按后端实际形状对接，让页面真正可用，并在注释里保留契约写法以便后续对齐。

const BASE = '/api/v1'

/** 契约统一的字段级错误。 */
export type FieldError = { field: string; code: string; message: string }

/** 契约统一的错误根对象。 */
export type ApiErrorBody = {
  code: string
  message: string
  request_id: string
  fields?: FieldError[]
  current_version?: number
  retry_after_seconds?: number
}

/** 请求失败时抛出。业务码绑定前端动作，调用方不解析 message。 */
export class ApiError extends Error {
  code: string
  status: number
  requestId: string
  fields: FieldError[]
  currentVersion?: number
  retryAfter?: number
  constructor(status: number, body: ApiErrorBody) {
    super(body.message)
    this.name = 'ApiError'
    this.status = status
    this.code = body.code
    this.requestId = body.request_id
    this.fields = body.fields ?? []
    this.currentVersion = body.current_version
    this.retryAfter = body.retry_after_seconds
  }
  /** 取某个字段的错误信息，用于在对应输入框下显示。 */
  field(name: string) {
    return this.fields.find((f) => f.field === name || f.field === '/' + name)?.message
  }
}

/** 是否为契约错误（区别于网络异常）。 */
export const isApiError = (e: unknown): e is ApiError => e instanceof ApiError

// ---- 会话与防伪令牌 ----

let csrf = ''
/** 记录登录响应或 getSession 返回的防伪令牌。 */
export function setCsrf(token: string) {
  csrf = token
}

// ---- 幂等键 ----

/** 生成符合契约的幂等键。同一次用户意图重试时必须复用同一个键。 */
export function newIdempotencyKey() {
  return 'web-' + crypto.randomUUID().replace(/-/g, '')
}

// ---- 基础请求 ----

type Query = Record<string, string | number | boolean | undefined | null>

function qs(query?: Query) {
  if (!query) return ''
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue
    p.set(k, String(v))
  }
  const s = p.toString()
  return s ? '?' + s : ''
}

type Options = {
  query?: Query
  body?: unknown
  /** If-Match 版本。 */
  version?: number | string
  /** 幂等键。省略时自动生成；重试同一意图时必须显式复用。 */
  key?: string
  signal?: AbortSignal
}

export async function request<T>(method: string, path: string, opts: Options = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const sessionToken = csrf
  const init: RequestInit = { method, credentials: 'include', signal: opts.signal, headers }
  if (method !== 'GET') {
    headers['Idempotency-Key'] = opts.key || newIdempotencyKey()
    if (csrf) headers['X-CSRF-Token'] = csrf
    if (opts.version !== undefined) headers['If-Match'] = '"' + opts.version + '"'
    if (opts.body !== undefined) {
      headers['Content-Type'] = 'application/json'
      init.body = JSON.stringify(opts.body)
    }
  }
  let res: Response
  try {
    res = await fetch(BASE + path + qs(opts.query), init)
  } catch (e) {
    if ((e as Error)?.name === 'AbortError') throw e
    // 网络层失败：状态未知，写操作应按原幂等键查单，不生成第二笔。
    throw new ApiError(0, { code: 'NETWORK', message: '网络不可用，请检查连接后重试', request_id: '' })
  }
  if (res.status === 204) return undefined as T
  const text = await res.text()
  let data
  try {
    data = text ? JSON.parse(text) : undefined
  } catch {
    throw new ApiError(res.status, {
      code: 'TEMPORARY',
      message: '暂时无法连接服务器，请稍后重试',
      request_id: '',
    })
  }
  if (res.status === 401 && sessionToken && csrf === sessionToken && data?.code === 'SESSION_EXPIRED') {
    setCsrf('')
    window.dispatchEvent(new Event('swift:expired'))
  }
  if (!res.ok) {
    throw new ApiError(
      res.status,
      data && typeof data === 'object' && 'code' in data
        ? (data as ApiErrorBody)
        : {
            code: 'TEMPORARY',
            message: '服务暂时不可用',
            request_id: res.headers.get('X-Request-ID') || '',
          },
    )
  }
  return data as T
}

const get = <T>(path: string, query?: Query, signal?: AbortSignal) =>
  request<T>('GET', path, { query, signal })
const post = <T>(path: string, body?: unknown, opts: Options = {}) =>
  request<T>('POST', path, { ...opts, body })
const put = <T>(path: string, body?: unknown, opts: Options = {}) =>
  request<T>('PUT', path, { ...opts, body })
const patch = <T>(path: string, body?: unknown, opts: Options = {}) =>
  request<T>('PATCH', path, { ...opts, body })
const del = <T>(path: string, opts: Options = {}) => request<T>('DELETE', path, opts)

// ---- 契约类型 ----

export type Person = {
  is_admin?: boolean
  id: string
  email?: string
  display_name: string
  avatar_url?: string
}
export type Session = {
  user: Person
  csrf_token: string
  expires_at: string
  default_book_id: string
}
export type Settings = {
  timezone: string
  hide_amounts: boolean
  offline_enabled: boolean
  ai_enabled: boolean
  notify: boolean
  version: number
}
/** 后端现状：saveSettings 是全量替换，须带齐四个开关。 */
export type Preferences = {
  timezone: string
  hide_amounts: boolean
  offline_enabled: boolean
  ai_enabled: boolean
  notify: boolean
  quiet_start?: string
  quiet_end?: string
}
export type Ack = { ok?: boolean; status?: string; id?: string; version?: number }
export type Book = {
  id: string
  name: string
  kind: 'personal' | 'pair'
  timezone: string
  currency: 'CNY'
  state: 'inviting' | 'active' | 'frozen'
  members: Person[]
  book_seq: number
  version: number
}
export type Page<T> = { items: T[]; next_cursor?: string }
/** 后端现状：分类用 kind 表示方向（契约写 direction）。 */
export type Category = {
  id: string
  name: string
  kind: 'income' | 'expense'
  parent_id?: string
  icon?: string
  pinned?: boolean
  archived: boolean
  version: number
}
export type Account = {
  id: string
  name: string
  class: 'ordinary' | 'credit' | 'long_term'
  subtype: 'cash' | 'bank' | 'wallet' | 'credit_card' | 'online_loan' | 'mortgage' | 'car' | 'other'
  baseline_at?: string
  baseline_minor?: number
  limit_minor?: number
  outstanding_minor?: number
  frozen_minor?: number
  revolving?: boolean
  restore_rule?: 'principal' | 'final' | 'manual'
  include_in_forecast: boolean
  balance_minor?: number
  movement_minor: number
  available_limit_minor?: number
  free_minor?: number
  archived: boolean
  version: number
}
export type NewCategory = { name: string; parent_id?: string }
export type GoalUse = { goal_id: string; amount_minor: number }
export type SplitInput = { member_id: string; paid_minor: number; share_minor: number }
export type PaymentPart = {
  due_id: string
  expected_version: number
  principal_minor: number
  interest_minor: number
  fee_minor: number
}
/** postEntry 的请求体。按 kind 选一种结构，未声明字段会被服务端拒绝。 */
export type EntryInput = {
  kind:
    | 'expense'
    | 'income'
    | 'transfer'
    | 'borrow'
    | 'repayment'
    | 'lend'
    | 'collect'
    | 'borrow_personal'
    | 'return_personal'
  amount_minor: number
  currency: 'CNY'
  occurred_at: string
  note?: string
  tags?: string[]
  attachment_ids?: string[]
  merchant?: string
  channel?: string
  category_id?: string
  new_category?: NewCategory
  account_id?: string
  claim_minor?: number
  outside_budget?: boolean
  goal_uses?: GoalUse[]
  planner?: { id: string; version: number }
  from_account_id?: string
  to_account_id?: string
  fee_minor?: number
  debt_account_id?: string
  allocations?: PaymentPart[]
  release_status?: 'confirmed' | 'pending'
  counterparty?: string
  origin_id?: string
  splits?: SplitInput[]
}
export type Impact = {
  account_delta_minor?: number
  cash_delta_minor?: number
  debt_principal_delta_minor?: number
  expense_delta_minor: number
  budget_remaining_minor?: number
  available_limit_minor?: number
  due_remaining_minor?: number
}
export type Receipt = {
  id: string
  status: 'posted' | 'voided' | 'restored'
  version: number
  book_seq: number
  impact: Impact
  category_id?: string
  category_created?: boolean
}
export type Approval = {
  id: string
  kind: string
  subject_id: string
  subject_version: number
  initiator_id: string
  reviewer_id: string
  status: 'pending' | 'approved' | 'rejected' | 'cancelled' | 'expired'
  summary: string
  expires_at: string
  version: number
}
/** 202 待审批时返回 Approval，其余返回 Receipt。 */
export type PostResult = Receipt | Approval
export const isApproval = (r: PostResult): r is Approval => 'subject_id' in r && 'reviewer_id' in r
export type EntryData = Partial<EntryInput> & { [k: string]: unknown }
/**
 * 后端现状：省略契约必填的 book_seq、created_by，
 * 额外返回顶层 kind 与 created_at。
 */
export type Entry = {
  id: string
  version: number
  book_seq?: number
  status: 'posted' | 'voided' | 'disputed'
  created_by?: string
  disputed?: boolean
  source?: 'manual' | 'web' | 'worker' | 'import' | 'assistant' | 'mcp' | 'schedule' | 'system'
  kind?: string
  created_at?: string
  data: EntryData
  refundable_minor?: number
  claim_remaining_minor?: number
  reimbursable_minor?: number
  /** member_id 是成员行 id；member_user_id 是登录用户 id，前端按它匹配「我」。 */
  splits?: { member_id: string; member_user_id?: string; paid_minor: number; share_minor: number }[]
}
/** 后端现状：返回扁平快照（revision、created_at、created_by 与业务字段平铺）。 */
export type EntryRevision = {
  version?: number
  revision?: number
  actor_id?: string
  created_by?: string
  changed_at?: string
  created_at?: string
  reason?: string
  state?: 'posted' | 'disputed' | 'voided'
  data?: EntryData
  [k: string]: unknown
}
export type BudgetLine = { category_id: string; limit_minor: number | string; used_minor?: number | string }
/** 后端现状：用 spent_minor（契约写 used_minor），并多返回 remaining_days。 */
export type Budget = {
  month: string
  limit_minor: number | string
  used_minor?: number | string
  spent_minor?: number | string
  pending_minor: number | string
  remaining_minor: number | string
  daily_minor: number | string
  remaining_days?: number
  lines: BudgetLine[]
  version: number
}
export type SetBudgetInput = {
  limit_minor: number
  lines: { category_id: string; limit_minor: number }[]
}
/** 后端现状：扁平结构，用 anchor_day 与 start_on（契约写 first_due_on、lead_days、ends_on）。 */
export type Schedule = {
  id: string
  name: string
  kind: 'expense' | 'income' | 'subscription' | 'saving'
  frequency: 'once' | 'weekly' | 'monthly' | 'yearly'
  anchor_day?: number
  amount_minor: number
  account_id?: string
  category_id?: string
  start_on?: string
  active: boolean
  version: number
}
export type ScheduleInput = {
  name: string
  kind?: 'expense' | 'income' | 'subscription' | 'saving'
  frequency: 'once' | 'weekly' | 'monthly' | 'yearly'
  anchor_day?: number
  amount_minor: number
  account_id?: string
  category_id?: string
  start_on?: string
}
/** 后端现状：扁平结构，字段名 due_date 与 rule_id（契约写 due_on 与 schedule_id）。 */
export type Occurrence = {
  id: string
  rule_id?: string
  due_id?: string
  due_date: string
  amount_minor: number
  remaining_minor: number
  state: 'pending' | 'partial' | 'matched' | 'skipped' | 'overdue'
  version: number
}
/** 后端现状：mode 取 saving / spending / combo（契约写 save / spend / combined），无 start_on。 */
export type GoalMode = 'saving' | 'spending' | 'combo'
export type GoalState = 'pending' | 'active' | 'paused' | 'reached' | 'using' | 'archived'
export type Goal = {
  id: string
  name: string
  mode: GoalMode
  target_minor: number
  cap_minor: number
  deadline?: string
  priority: number
  state: GoalState
  reserved_minor: number | string
  spent_minor: number | string
  remaining_minor?: number | string
  version: number
}
export type GoalInput = {
  name: string
  mode: GoalMode
  target_minor: number
  cap_minor?: number
  deadline?: string
  priority?: number
  pledge_minor?: number
  publish_pledge?: boolean
}
export type GoalEvent = {
  id: string
  goal_id?: string
  member_id?: string
  type: 'reserve' | 'release' | 'move' | 'declare'
  delta_minor?: number
  amount_minor?: number
  occurred_at?: string
  created_at?: string
  account_id?: string
  [k: string]: unknown
}
export type Allocation = {
  id: string
  entry_id: string
  amount_minor: number
  version?: number
}
export type Template = {
  id: string
  name: string
  kind: 'expense' | 'income'
  category_id?: string
  account_id?: string
  amount_minor?: number
  version: number
}
export type CreateTemplateInput = {
  name?: string
  kind: 'expense' | 'income'
  category_id?: string
  account_id?: string
  amount_minor?: number
}
export type ReportGroup = {
  key: string
  label: string
  net_expense_minor: number | string
  filter: { group_by: string; key: string }
}
export type Report = {
  from: string
  to: string
  group_by: string
  net_expense_minor: number | string
  income_minor: number | string
  groups: ReportGroup[]
  report_id: string
}
export type Average = {
  as_of: string
  included_count: number
  input_version: string
  average_minor?: number | string
  months: { month: string; included: boolean; net_expense_minor: number | string }[]
  excluded: { month: string; reason: string }[]
}
export type Notice = {
  id: string
  book_id?: string
  kind: string
  title: string
  created_at: string
  read: boolean
  target_id?: string
  version: number
}
export type Change = { seq: number; resource: string; resource_id: string; action: string; version: number }
export type Changes = { items: Change[]; next_after: number; has_more: boolean }
export type RequestState = {
  state: 'processing' | 'succeeded' | 'failed'
  operation_id: string
  status_code?: number
  resource_id?: string
  code?: string
}
export type Balances = {
  net_expense_minor: number
  has_dispute: boolean
  basis_seq?: number
  /** 后端现状：逐人净额在 balances，不是 members；正数=应收，负数=应付。 */
  balances: {
    member_id: string
    user_id?: string
    member_name?: string
    paid_minor: number
    share_minor: number
    net_minor: number
    settled_out_minor?: number
    settled_in_minor?: number
  }[]
  /** 恒为 0（所有成员净额之和） */
  sum_minor?: number
}
export type Settlement = {
  id: string
  from_member: string
  to_member: string
  amount_minor: number
  state: 'proposed' | 'sent' | 'confirmed' | 'rejected' | 'expired'
  basis_seq?: number
  version: number
  created_at?: string
}

// ---- 登录与偏好 ----

export const auth = {
  register: (
    email: string,
    password: string,
    options?: { display_name: string; code: string; turnstile: string },
  ) => post<Session>('/auth/register', { email, password, ...options }),
  login: (email: string, password: string) => post<Session>('/auth/login', { email, password }),
  getSession: () => get<Session>('/session'),
  recordActivity: () => post<Pick<Session, 'expires_at'>>('/session/activity', {}),
  logout: () => del<Ack>('/session'),
  getSettings: () => get<Settings>('/me/settings'),
  /** 后端现状：全量替换，须带齐四个开关。 */
  saveSettings: (body: Preferences, version: number) => put<Settings>('/me/settings', body, { version }),
  requestDeletion: () => del<Ack>('/me'),
}

// ---- 账本与成员 ----

const book = (id: string) => '/books/' + id

export const books = {
  list: (query?: { limit?: number; cursor?: string }) => get<Page<Book>>('/books', query),
  /** 后端现状：须带 currency 与 timezone。 */
  create: (
    body: { name: string; kind: 'personal' | 'pair'; currency?: string; timezone?: string },
    key?: string,
  ) => post<Book>('/books', { currency: 'CNY', timezone: 'Asia/Shanghai', ...body }, { key }),
  get: (id: string) => get<Book>(book(id)),
  rename: (id: string, name: string, version: number) =>
    patch<Book | Approval>(book(id), { name }, { version }),
  invitePartner: (id: string) =>
    post<{ id: string; expires_at: string; code?: string }>(book(id) + '/invites'),
  revokeInvite: (id: string, inviteId: string, version: number) =>
    del<Ack>(book(id) + '/invites/' + inviteId, { version }),
  previewInvite: (body: { code: string }) =>
    post<{ book_name: string; inviter_name: string }>('/invites/preview', body),
  acceptInvite: (body: { code: string }) => post<Approval>('/invites/accept', body),
  listApprovals: (id: string, query?: { status?: string; limit?: number; cursor?: string }) =>
    get<Page<Approval>>(book(id) + '/approvals', query),
  getApproval: (id: string, approvalId: string) =>
    get<Approval & { changes?: Record<string, unknown> }>(book(id) + '/approvals/' + approvalId),
  decideApproval: (
    id: string,
    approvalId: string,
    decision: 'approve' | 'reject',
    version: number,
    reason?: string,
  ) => post<Approval>(book(id) + '/approvals/' + approvalId + '/decide', { decision, reason }, { version }),
  leave: (id: string, version: number) => post<Ack>(book(id) + '/leave', undefined, { version }),
  listArchives: () => get<Page<{ id: string; book_id: string; created_at: string }>>('/archives'),
}

// ---- 分类与账户 ----

export const categories = {
  list: (
    id: string,
    query?: {
      direction?: 'income' | 'expense'
      parent_id?: string
      q?: string
      include_archived?: boolean
      limit?: number
      cursor?: string
    },
  ) => get<Page<Category>>(book(id) + '/categories', query),
  /** 后端现状：方向字段名是 kind。 */
  create: (
    id: string,
    body: { name: string; kind: 'income' | 'expense'; parent_id?: string; icon?: string; pinned?: boolean },
  ) => post<Category>(book(id) + '/categories', body),
  edit: (
    id: string,
    categoryId: string,
    body: {
      name?: string
      parent_id?: string
      icon?: string
      sort_order?: number
      pinned?: boolean
      archived?: boolean
    },
    version: number,
  ) => patch<Category>(book(id) + '/categories/' + categoryId, body, { version }),
  remove: (id: string, categoryId: string, version: number) =>
    del<Ack>(book(id) + '/categories/' + categoryId, { version }),
}

export const accounts = {
  list: (id: string, query?: { class?: string; archived?: boolean; limit?: number; cursor?: string }) =>
    get<Page<Account>>(book(id) + '/accounts', query),
  create: (
    id: string,
    body: {
      name: string
      class: 'ordinary' | 'credit' | 'long_term'
      subtype: Account['subtype']
      include_in_forecast: boolean
      baseline_at?: string
      baseline_minor?: number
      limit_minor?: number
      outstanding_minor?: number
      frozen_minor?: number
      revolving?: boolean
      restore_rule?: Account['restore_rule']
    },
  ) => post<Account>(book(id) + '/accounts', body),
  get: (id: string, accountId: string, at?: string) =>
    get<Account>(book(id) + '/accounts/' + accountId, { at }),
  update: (id: string, accountId: string, body: Record<string, unknown>, version: number) =>
    patch<Account>(book(id) + '/accounts/' + accountId, body, { version }),
  /** 后端现状：字段是 at（契约写 as_of）。 */
  reconcile: (
    id: string,
    accountId: string,
    body: { at: string; actual_minor: number; mode: 'check' | 'adjust' | 'baseline'; reason?: string },
    version: number,
  ) =>
    post<{ delta_minor?: number; balance_minor?: number; state?: string }>(
      book(id) + '/accounts/' + accountId + '/reconcile',
      body,
      { version },
    ),
}

// ---- 流水与往来 ----

export const entries = {
  list: (
    id: string,
    query?: {
      from?: string
      to?: string
      kind?: string
      account_id?: string
      category_id?: string
      q?: string
      tag?: string
      min_minor?: number
      max_minor?: number
      creator_id?: string
      source?: string
      goal_id?: string
      changed_after?: number
      related_to?: string
      status?: 'posted' | 'voided' | 'disputed' | 'all'
      limit?: number
      cursor?: string
    },
    signal?: AbortSignal,
  ) => get<Page<Entry>>(book(id) + '/entries', query, signal),
  get: (id: string, entryId: string) => get<Entry>(book(id) + '/entries/' + entryId),
  /** 正式记一笔。需要共同审批时返回 202 Approval。 */
  post: (id: string, body: EntryInput, key?: string) =>
    post<PostResult>(book(id) + '/entries', body, { key }),
  history: (id: string, entryId: string) =>
    get<Page<EntryRevision>>(book(id) + '/entries/' + entryId + '/revisions'),
  /**
   * 更正流水。
   * 后端现状：请求体是扁平字段，契约写 { data, reason }。
   */
  revise: (
    id: string,
    entryId: string,
    body: {
      amount_minor: number
      currency?: string
      occurred_at: string
      category_id?: string
      new_category?: NewCategory
      account_id?: string
      merchant?: string
      note?: string
      reason: string
      tags?: string[]
      splits?: SplitInput[]
    },
    version: number,
    key?: string,
  ) => post<PostResult>(book(id) + '/entries/' + entryId + '/revisions', body, { version, key }),
  void: (id: string, entryId: string, reason: string, version: number, key?: string) =>
    post<PostResult>(book(id) + '/entries/' + entryId + '/void', { reason }, { version, key }),
  restore: (id: string, entryId: string, revision: number, reason: string, version: number) =>
    post<PostResult>(book(id) + '/entries/' + entryId + '/restore', { revision, reason }, { version }),
  refund: (
    id: string,
    entryId: string,
    body: {
      amount_minor: number
      currency: 'CNY'
      occurred_at: string
      note?: string
      account_id?: string
      refund_member_id?: string
    },
    version: number,
    key?: string,
  ) => post<PostResult>(book(id) + '/entries/' + entryId + '/refunds', body, { version, key }),
  reimburse: (
    id: string,
    entryId: string,
    body: {
      amount_minor: number
      currency: 'CNY'
      occurred_at: string
      account_id: string
      note?: string
    },
    version: number,
  ) => post<PostResult>(book(id) + '/entries/' + entryId + '/reimbursements', body, { version }),
  closeClaim: (id: string, entryId: string, version: number, reason?: string) =>
    post<Ack>(
      book(id) + '/entries/' + entryId + '/close-claim',
      { reason: reason || '关闭剩余报销' },
      { version },
    ),
  listTemplates: (id: string) => get<Page<Template>>(book(id) + '/templates'),
  createTemplate: (id: string, body: CreateTemplateInput) => post<Template>(book(id) + '/templates', body),
  deleteTemplate: (id: string, templateId: string, version: number) =>
    del<Ack>(book(id) + '/templates/' + templateId, { version }),
}

// ---- 预算、日历与报表 ----

export const planning = {
  getBudget: (id: string, month: string) => get<Budget>(book(id) + '/budgets/' + month),
  setBudget: (id: string, month: string, body: SetBudgetInput, version: number) =>
    put<Budget | Approval>(book(id) + '/budgets/' + month, body, { version }),
  listSchedules: (id: string, query?: { active?: boolean; limit?: number; cursor?: string }) =>
    get<Page<Schedule>>(book(id) + '/schedules', query),
  createSchedule: (id: string, body: ScheduleInput) => post<Schedule>(book(id) + '/schedules', body),
  replaceSchedule: (
    id: string,
    scheduleId: string,
    body: { name?: string; amount_minor?: number; anchor_day?: number; active?: boolean },
    version: number,
  ) => put<Schedule>(book(id) + '/schedules/' + scheduleId, body, { version }),
  listOccurrences: (id: string, from: string, to: string) =>
    get<Page<Occurrence>>(book(id) + '/occurrences', { from, to }),
  matchOccurrence: (
    id: string,
    occurrenceId: string,
    body: { entry_id: string; amount_minor: number },
    version: number,
  ) => post<Occurrence>(book(id) + '/occurrences/' + occurrenceId + '/match', body, { version }),
  skipOccurrence: (id: string, occurrenceId: string, version: number) =>
    post<Occurrence>(book(id) + '/occurrences/' + occurrenceId + '/skip', undefined, { version }),
  report: (
    id: string,
    query: {
      from: string
      to: string
      group_by?: 'category' | 'merchant' | 'tag' | 'day' | 'month' | 'member'
      compare?: boolean
    },
  ) => get<Report>(book(id) + '/reports/summary', query),
  monthlyAverage: (id: string, query?: { window?: number; as_of?: string }) =>
    get<Average>(book(id) + '/reports/monthly-average', query),
  cashflow: (id: string, from: string, to: string) =>
    get<{ days: { date: string; balance_minor: number; outflow_minor: number }[]; missing?: string[] }>(
      book(id) + '/reports/cashflow',
      { from, to },
    ),
}

// ---- 目标与贡献 ----

export const goals = {
  list: (id: string, query?: { state?: string; limit?: number; cursor?: string }) =>
    get<Page<Goal>>(book(id) + '/goals', query),
  create: (id: string, body: GoalInput) => post<Goal | Approval>(book(id) + '/goals', body),
  get: (id: string, goalId: string) => get<Goal>(book(id) + '/goals/' + goalId),
  update: (
    id: string,
    goalId: string,
    body: {
      name?: string
      target_minor?: number
      cap_minor?: number
      deadline?: string
      priority?: number
      state?: GoalState
    },
    version: number,
  ) => put<Goal | Approval>(book(id) + '/goals/' + goalId, body, { version }),
  listEvents: (id: string, goalId: string) => get<Page<GoalEvent>>(book(id) + '/goals/' + goalId + '/events'),
  recordEvent: (
    id: string,
    goalId: string,
    body: {
      type: 'reserve' | 'release' | 'move' | 'declare'
      amount_minor: number
      occurred_at: string
      account_id?: string
      transfer_id?: string
      target_goal_id?: string
      target_version?: number
    },
    version: number,
  ) => post<GoalEvent>(book(id) + '/goals/' + goalId + '/events', body, { version }),
  listAllocations: (id: string, goalId: string) =>
    get<Page<Allocation>>(book(id) + '/goals/' + goalId + '/allocations'),
  /** 后端现状：只收 entry_id 与 amount_minor（契约还要 entry_version、use_reserved_minor）。 */
  allocate: (id: string, goalId: string, body: { entry_id: string; amount_minor: number }, version: number) =>
    post<Allocation>(book(id) + '/goals/' + goalId + '/allocations', body, { version }),
  removeAllocation: (id: string, goalId: string, allocationId: string, version: number) =>
    del<Ack>(book(id) + '/goals/' + goalId + '/allocations/' + allocationId, { version }),
}

// ---- 共同账本与结算 ----

export const shared = {
  balances: (id: string) => get<Balances>(book(id) + '/balances'),
  raiseDispute: (id: string, entryId: string, reason: string, version: number) =>
    post<{ id: string; state: string }>(
      book(id) + '/entries/' + entryId + '/disputes',
      { reason },
      { version },
    ),
  resolveDispute: (id: string, disputeId: string, version: number) =>
    post<{ id: string; state: string }>(book(id) + '/disputes/' + disputeId + '/resolve', undefined, {
      version,
    }),
  listSettlements: (id: string) => get<Page<Settlement>>(book(id) + '/settlements'),
  proposeSettlement: (
    id: string,
    body: { amount_minor: number; basis_seq: number; from_member_id?: string; to_member_id?: string },
  ) => post<Settlement>(book(id) + '/settlements', body),
  markSent: (id: string, settlementId: string, version: number) =>
    post<Settlement>(book(id) + '/settlements/' + settlementId + '/sent', undefined, { version }),
  confirm: (id: string, settlementId: string, version: number) =>
    post<Settlement>(book(id) + '/settlements/' + settlementId + '/confirm', undefined, { version }),
  reject: (id: string, settlementId: string, reason: string, version: number) =>
    post<Settlement>(book(id) + '/settlements/' + settlementId + '/reject', { reason }, { version }),
}

// ---- 通知与同步 ----

export const sync = {
  notices: (query?: { unread?: boolean; book_id?: string; limit?: number; cursor?: string }) =>
    get<Page<Notice>>('/notifications', query),
  readNotice: (noticeId: string) => post<Ack>('/notifications/' + noticeId + '/read'),
  pullChanges: (id: string, after: number, limit?: number) =>
    get<Changes>(book(id) + '/changes', { after, limit }),
  /** 超时后按原幂等键查单。状态不明时仍复用原键，不重新生成扣款。 */
  queryRequest: (id: string, key: string) => get<RequestState>(book(id) + '/requests/' + key),
  listConnections: () =>
    get<Page<{ id: string; client_name: string; scopes: string[]; version: number }>>('/connections'),
  revokeConnection: (connectionId: string, version: number) =>
    del<Ack>('/connections/' + connectionId, { version }),
  listAudit: (
    id: string,
    query?: { from?: string; to?: string; action?: string; limit?: number; cursor?: string },
  ) =>
    get<
      Page<{
        id: string
        action: string
        subject_id: string
        result: string
        occurred_at: string
        actor_label: string
      }>
    >(book(id) + '/audit', query),
}

/** 金额汇总字段可能以十进制字符串返回（超出安全整数范围时）。 */
export const minor = (v: number | string | undefined | null): number =>
  v === undefined || v === null ? 0 : typeof v === 'number' ? v : Number(v)

// ---- 助手与草稿（阶段 D） ----

/** 草稿状态：缺项待补 / 待确认 / 待共同本审批 / 已入账 / 已过期 / 已作废。 */
export type DraftStatus =
  'incomplete' | 'pending_review' | 'awaiting_approval' | 'posted' | 'expired' | 'cancelled'

export type AssistantDraft = {
  id: string
  status: DraftStatus
  version: number
  origin?: 'assistant' | 'mcp'
  missing: string[]
  warnings: string[]
  expires_at?: string
  /** 已入账后的流水 id */
  entry_id?: string
  approval_id?: string
  /** 已解析的入账字段（缺项时也返回，便于补齐） */
  data?: Record<string, unknown>
}

export type AssistantReply = {
  id: string
  conversation_id: string
  role: 'assistant'
  text: string
  created_at: string
  drafts?: AssistantDraft[]
}

/** 仍是待处理状态的草稿。 */
export const draftOpen = (d: AssistantDraft) =>
  d.status === 'incomplete' || d.status === 'pending_review' || d.status === 'awaiting_approval'

export const assistant = {
  send: (id: string, body: { text: string; conversation_id?: string }) =>
    post<AssistantReply>(book(id) + '/assistant/messages', body),
  messages: (id: string, query?: { conversation_id?: string; limit?: number; cursor?: string }) =>
    get<
      Page<{
        id: string
        conversation_id: string
        role: 'user' | 'assistant'
        text?: string
        content?: string
        draft_ids?: string[]
        created_at: string
      }>
    >(book(id) + '/assistant/messages', query),
  removeConversation: (id: string, conversationId: string) =>
    del<Ack>(book(id) + '/assistant/conversations/' + conversationId),
}

export const drafts = {
  list: (id: string, query?: { status?: string; limit?: number; cursor?: string }) =>
    get<Page<AssistantDraft>>(book(id) + '/drafts', query),
  get: (id: string, draftId: string) => get<AssistantDraft>(book(id) + '/drafts/' + draftId),
  /** editDraft 要求整份 data（不合并）；缺项草稿先取 get 得到的 data 再补齐。 */
  update: (id: string, draftId: string, data: Record<string, unknown>, version: number) =>
    put<AssistantDraft>(book(id) + '/drafts/' + draftId, { data }, { version }),
  /** 确认入账，返回新流水（id 为 ent_ 前缀）。 */
  confirm: (id: string, draftId: string, version: number) =>
    post<Entry>(book(id) + '/drafts/' + draftId + '/confirm', {}, { version }),
  remove: (id: string, draftId: string, version: number) =>
    del<Ack>(book(id) + '/drafts/' + draftId, { version }),
}

// ---- 导入、附件与导出 ----

export type ImportRow = {
  row_no: number
  occurred_at?: string
  kind?: 'expense' | 'income' | 'transfer'
  amount_minor?: number
  account_name?: string
  to_account_name?: string
  category_name?: string
  merchant?: string
  external_id?: string
  original_external_id?: string
  state?: string
}

export type ImportRowView = {
  row_no: number
  state: string
  action?: string
  message?: string
  entry_id?: string
}

export type ImportBatch = {
  id: string
  /** preview / committed / partial / rolled_back …（服务端字段名是 state） */
  state: string
  version: number
  source?: string
  rows?: ImportRowView[]
  expense_minor?: number
  income_minor?: number
  expires_at?: string
}

export const imports = {
  preview: (id: string, body: { source: string; source_account_id: string; rows: ImportRow[] }) =>
    post<ImportBatch>(book(id) + '/imports/preview', body),
  get: (id: string, batchId: string) => get<ImportBatch>(book(id) + '/imports/' + batchId),
  /** action: keep 入账 / skip 忽略 / merge 归并到已有流水 */
  commit: (
    id: string,
    batchId: string,
    rows: { row_no: number; action: 'keep' | 'skip' | 'merge'; entry_id?: string }[],
    version: number,
  ) => post<ImportBatch>(book(id) + '/imports/' + batchId + '/commit', { rows }, { version }),
  rollback: (id: string, batchId: string, version: number) =>
    post<ImportBatch>(book(id) + '/imports/' + batchId + '/rollback', {}, { version }),
}

export type ExportJob = {
  id: string
  status: 'queued' | 'running' | 'ready' | 'failed' | 'expired'
  format?: string
  filename?: string
  expires_at?: string
  error?: string
}

export const exportsApi = {
  request: (id: string, body: { format: 'csv' | 'xlsx' | 'json'; from: string; to: string }) =>
    post<ExportJob>(book(id) + '/exports', body),
  get: (id: string, exportId: string) => get<ExportJob>(book(id) + '/exports/' + exportId),
  downloadUrl: (id: string, exportId: string) => BASE + book(id) + '/exports/' + exportId + '/download',
}

export const attachments = {
  prepare: (id: string, body: { name: string; mime: string; bytes: number }) =>
    post<{ id: string; put_url?: string; upload_url?: string; version?: number }>(
      book(id) + '/attachments',
      body,
    ),
  complete: (id: string, attachmentId: string, sha256: string) =>
    post<{ id: string; version?: number; state?: string }>(
      book(id) + '/attachments/' + attachmentId + '/complete',
      { sha256 },
    ),
  downloadUrl: (id: string, attachmentId: string) =>
    BASE + book(id) + '/attachments/' + attachmentId + '/download',
  remove: (id: string, attachmentId: string, version: number) =>
    del<Ack>(book(id) + '/attachments/' + attachmentId, { version }),
}
