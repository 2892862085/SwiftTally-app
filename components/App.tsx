'use client'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import dynamic from 'next/dynamic'
import {
  Bell,
  BookOpenText,
  Calculator,
  CalendarHeart,
  CaretDown,
  CaretLeft,
  CaretRight,
  ChartBar,
  Check,
  Coins,
  Eye,
  EyeSlash,
  FileArrowUp,
  GearSix,
  Heart,
  HeartStraight,
  House,
  LockSimple,
  PawPrint,
  Plus,
  HourglassMedium,
  Sparkle,
  Target,
  Users,
  Wallet,
  X,
} from '@phosphor-icons/react'
import { type Scope, type Space } from '@/lib/data'
import { MonthGrid } from './Calendar'
import { fmt, monthOf, monthShift, shanghai, summary, type Plan } from '@/lib/ledger'
import * as api from '@/lib/api'
import { loadBook, type LoadedBook } from '@/lib/remote'
import { draftKey, PanelError, useApp, Workspace, type Page, type Panel, type NavOptions } from './context'
import { Cat, SleepingCat } from './Art'
import { Modal } from './UI'
import { Home, Rail } from './Home'
import { EntryEditor } from './Editor'
import { Entries, Detail } from './Entries'
import { Accounts, AccountEditor, Budget, BudgetEditor, RuleEditor, BillEditor, Insights } from './Reports'
import { Goals, GoalEditor, GoalDetails, ReserveEditor, Planner } from './Goals'
import { Assistant } from './Assistant'
import { Templates, Settings, Inbox, PairEditor, Together, Settle, JoinPair } from './More'
import { Importer } from './Csv'
import { Login } from './Login'
import { useSessionActivity } from './useSessionActivity'

const pages = {
  home: Home,
  entries: Entries,
  goals: Goals,
  accounts: Accounts,
  budget: Budget,
  insights: Insights,
  assistant: Assistant,
  inbox: Inbox,
  settings: Settings,
  together: Together,
  calendar: dynamic(() => import('./PairCalendar'), { loading: Loading }),
  wishes: dynamic(() => import('./Wishes'), { loading: Loading }),
  salary: dynamic(() => import('./Salary'), { loading: Loading }),
  cooling: dynamic(() => import('./Cooling'), { loading: Loading }),
}
const labels: Record<Page, string> = {
  home: '首页',
  entries: '流水',
  accounts: '账户',
  budget: '预算',
  goals: '目标',
  insights: '分析',
  assistant: '问栗子',
  inbox: '消息中心',
  settings: '设置',
  together: '情侣账本',
  calendar: '情侣日历',
  wishes: '约会心愿池',
  salary: '薪资计算器',
  cooling: '消费冷静期',
}
const plannerScope: Partial<Record<Page, Scope>> = {
  calendar: 'pair',
  wishes: 'pair',
  salary: 'personal',
  cooling: 'personal',
}
const nav: [Page, typeof House][] = [
  ['home', House],
  ['entries', BookOpenText],
  ['accounts', Wallet],
  ['budget', Coins],
  ['goals', Target],
  ['insights', ChartBar],
]
function readRoute(bookKey: string) {
  const [, prefix, key, sub] = location.pathname.split('/')
  const p = prefix === 'b' ? sub : prefix
  const page: Page = p && Object.hasOwn(pages, p) ? (p as Page) : 'home'
  return {
    page,
    scope:
      plannerScope[page] ??
      ((prefix === 'b'
        ? key === 'pair'
          ? 'pair'
          : 'personal'
        : sessionStorage.getItem(bookKey) === 'pair'
          ? 'pair'
          : 'personal') as Scope),
    newEntry: p === 'new',
  }
}
function Loading() {
  return (
    <div className="skeleton" aria-label="正在加载账本">
      <div />
      <div />
    </div>
  )
}

export default function App() {
  const [session, setSession] = useState<api.Session | null>()
  const [notice, setNotice] = useState('')
  const channel = useRef<BroadcastChannel | null>(null)

  function accept(value: api.Session | null, message = '') {
    api.setCsrf(value?.csrf_token || '')
    setSession(value)
    setNotice(message)
  }

  useEffect(() => {
    let active = true
    api.auth.getSession().then(
      (value) => {
        if (active) accept(value)
      },
      (err) => {
        if (active)
          accept(null, api.isApiError(err) && err.status === 401 ? '' : '暂时无法连接服务器，请稍后重试')
      },
    )
    const expired = () => accept(null, '会话已过期，请重新登录')
    window.addEventListener('swift:expired', expired)
    if (typeof BroadcastChannel !== 'undefined') {
      channel.current = new BroadcastChannel('swift:session')
      channel.current.onmessage = () => window.location.reload()
    }
    return () => {
      active = false
      window.removeEventListener('swift:expired', expired)
      channel.current?.close()
    }
  }, [])

  if (session === undefined) return <Loading />
  if (!session)
    return (
      <Login
        notice={notice}
        onSuccess={(value) => {
          accept(value)
          channel.current?.postMessage('login')
        }}
      />
    )
  return (
    <Account
      key={session.user.id}
      session={session}
      onLogout={() => {
        history.replaceState({}, '', '/')
        accept(null)
        channel.current?.postMessage('logout')
      }}
    />
  )
}

type Books = { personal: LoadedBook; pair?: LoadedBook }

function Account({ session, onLogout }: { session: api.Session; onLogout: () => void }) {
  useSessionActivity(session)
  const [user, setUser] = useState(session.user)
  const [books, setBooks] = useState<Books>()
  const [plans, setPlans] = useState<Record<string, Plan>>({})
  const [settings, setSettings] = useState<api.Settings>()
  const [decorations, setDecorations] = useState(true)
  const [key, setKey] = useState<Scope>('personal'),
    [page, setPage] = useState<Page>('home')
  const [filters, setFilters] = useState<NavOptions>({}),
    [panel, setPanel] = useState<Panel | null>(null)
  const [month, setMonth] = useState(() => monthOf(shanghai())),
    [clock, setClock] = useState(shanghai)
  const [toast, setToast] = useState<string>(),
    [problem, setProblem] = useState('')
  const today = clock.slice(0, 10)
  const scope = key === 'pair' && books?.pair ? 'pair' : 'personal'
  const current = books?.[scope]
  const book = current?.book
  const hidden = settings?.hide_amounts ?? true
  const bookKey = 'swift:book:' + user.id
  const decorationsKey = 'swift:decorations:' + user.id
  const [monthError, setMonthError] = useState('')
  const [retry, setRetry] = useState(0)
  const monthRef = useRef(month)
  const returnMonth = useRef<string | null>(null)
  monthRef.current = month

  const close = useCallback(() => {
    setProblem('')
    setPanel(null)
    if (returnMonth.current) {
      setMonth(returnMonth.current)
      returnMonth.current = null
    }
    if (location.pathname.endsWith('/new')) history.replaceState({}, '', '/b/' + scope)
  }, [scope])
  function open(p: Panel) {
    if (
      book?.archived &&
      ['new', 'budget', 'rule', 'createGoal', 'settle', 'reserve', 'import'].includes(p.kind)
    ) {
      notify('此账本已归档')
      return
    }
    if (hidden && ['import', 'budget', 'settle', 'bill', 'new', 'reserve', 'forecast'].includes(p.kind)) {
      notify('请先显示金额，再查看或修改原始数字')
      return
    }
    setProblem('')
    // 关联流水可能次月才到账或提前付款；关闭详情后仍留在原来的试算或约会月份。
    if (p.kind === 'detail' && plannerScope[page]) returnMonth.current ??= month
    setPanel(p)
  }
  const notify = (message: string) => setToast(message)
  function go(next: Page, opts: NavOptions = {}) {
    returnMonth.current = null
    const target = plannerScope[next] || opts.scope || scope
    const url = ['settings', 'inbox'].includes(next)
      ? '/' + next
      : '/b/' + target + (next === 'home' ? '' : '/' + next)
    sessionStorage.setItem(bookKey, target)
    if (url !== location.pathname) history.pushState({}, '', url)
    if (target !== scope) setToast(undefined)
    setKey(target)
    setPage(next)
    setFilters(opts)
    setProblem('')
    setPanel(null)
    if (opts.month) setMonth(opts.month)
    window.scrollTo(0, 0)
  }
  const route = useCallback(() => {
    returnMonth.current = null
    const r = readRoute(bookKey)
    setPage(r.page)
    setKey(r.scope)
    setPanel(r.newEntry ? { kind: 'new' } : null)
    setFilters({})
    setProblem('')
    setToast(undefined)
  }, [bookKey])

  const refreshBooks = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const targetMonth = monthRef.current
        const [list, preferences] = await Promise.all([
          api.books.list({ limit: 100 }),
          api.auth.getSettings(),
        ])
        if (signal?.aborted) return
        const pairBook = list.items.find((b) => b.kind === 'pair')
        const [personal, pair] = await Promise.all([
          loadBook(
            session.default_book_id,
            targetMonth,
            user.id,
            undefined,
            signal,
            list.items.find((b) => b.id === session.default_book_id),
          ),
          pairBook && loadBook(pairBook.id, targetMonth, user.id, undefined, signal, pairBook),
        ])
        if (signal?.aborted) return
        setBooks({ personal, pair })
        setSettings(preferences)
        setProblem('')
      } catch (err) {
        if (!signal?.aborted) setProblem(api.isApiError(err) ? err.message : '账本加载失败，请重试')
      }
    },
    [session.default_book_id, user.id],
  )

  useEffect(() => {
    const controller = new AbortController()
    setDecorations(localStorage.getItem(decorationsKey) !== 'false')
    route()
    void refreshBooks(controller.signal)
    const timer = setInterval(() => setClock(shanghai()), 30000)
    window.addEventListener('popstate', route)
    return () => {
      controller.abort()
      clearInterval(timer)
      window.removeEventListener('popstate', route)
    }
  }, [decorationsKey, refreshBooks, route])

  // 切月只加载正在查看的账本，快速切换时丢弃已经过期的响应。
  useEffect(() => {
    if (!current || current.month === month) return
    const controller = new AbortController()
    setMonthError('')
    loadBook(current.index.bookId, month, user.id, undefined, controller.signal)
      .then((updated) => {
        if (!controller.signal.aborted)
          setBooks((prev) => (prev?.[scope] === current ? { ...prev, [scope]: updated } : prev))
      })
      .catch((err) => {
        if (!controller.signal.aborted) setMonthError(api.isApiError(err) ? err.message : '本月流水加载失败')
      })
    return () => controller.abort()
  }, [current, month, scope, user.id, retry])

  const syncCurrent = useCallback(
    async (signal?: AbortSignal) => {
      if (!current || current.month !== month) return
      const meta = await api.books.get(current.index.bookId)
      if (
        signal?.aborted ||
        (meta.book_seq === current.index.bookSeq && meta.version === current.index.bookVersion)
      )
        return
      const updated = await loadBook(meta.id, month, user.id, current, signal, meta)
      if (!signal?.aborted)
        setBooks((prev) => (prev?.[scope] === current ? { ...prev, [scope]: updated } : prev))
    },
    [current, month, scope, user.id],
  )

  // 当前月在前台检查序号。历史月份和正在编辑的表单不做后台刷新。
  useEffect(() => {
    if (!current || current.month !== month || month !== monthOf(today) || panel) return
    const controller = new AbortController()
    let busy = false
    async function sync() {
      if (document.hidden || busy || !current) return
      busy = true
      try {
        await syncCurrent(controller.signal)
      } catch {
        // 短暂断网保留上次完整快照，下次仍从同一序号重试。
      } finally {
        busy = false
      }
    }
    const timer = setInterval(sync, 30000)
    document.addEventListener('visibilitychange', sync)
    return () => {
      controller.abort()
      clearInterval(timer)
      document.removeEventListener('visibilitychange', sync)
    }
  }, [current, month, panel, syncCurrent, today])

  async function logout() {
    try {
      await api.auth.logout()
    } catch (err) {
      if (!api.isApiError(err) || err.status !== 401) {
        setProblem('退出登录失败，请检查网络后重试')
        return
      }
    }
    for (const item of [books?.personal, books?.pair]) {
      if (item) sessionStorage.removeItem(draftKey(user.id, item.index.bookId))
    }
    sessionStorage.removeItem(bookKey)
    onLogout()
  }

  async function savePreference(key: 'decorations' | 'assistant' | 'reminders' | 'hide_amounts') {
    if (!settings) return
    if (key === 'decorations') {
      localStorage.setItem(decorationsKey, String(!decorations))
      setDecorations(!decorations)
      return
    }
    const field = key === 'assistant' ? 'ai_enabled' : key === 'reminders' ? 'notify' : key
    const { version, ...values } = settings
    setToast(undefined)
    try {
      const next = await api.auth.saveSettings({ ...values, [field]: !settings[field] }, version)
      setSettings(next)
      setProblem('')
    } catch (err) {
      setProblem(api.isApiError(err) ? err.message : '保存偏好失败，请重试')
    }
  }

  async function act(fn: () => Promise<unknown>, message?: string) {
    if (!current) return false
    let result
    try {
      result = await fn()
    } catch (err) {
      if (api.isApiError(err)) {
        const field = err.fields[0]
        setProblem(field ? err.message + '（' + field.message + '）' : err.message)
      } else setProblem(err instanceof Error ? err.message : '操作失败，请稍后重试')
      return false
    }
    // 已成功写入时，刷新失败也不能让用户再次提交同一笔交易。
    try {
      const id = current.index.bookId
      const updated = await loadBook(id, monthRef.current, user.id, current)
      setBooks((prev) => {
        const previous = prev?.[scope]
        if (
          !prev ||
          !previous ||
          previous.index.bookId !== id ||
          previous.index.bookSeq > updated.index.bookSeq
        )
          return prev
        return { ...prev, [scope]: updated }
      })
      setProblem('')
      setToast(typeof result === 'string' ? result : message)
    } catch {
      setToast('已保存，账本刷新失败，请刷新页面查看')
    }
    return true
  }

  useEffect(() => {
    if (!toast) return
    const t = setTimeout(() => setToast(undefined), 5500)
    return () => clearTimeout(t)
  }, [toast])
  useEffect(() => {
    function keys(e: KeyboardEvent) {
      if (
        !panel &&
        !document.querySelector('dialog[open]') &&
        book &&
        !book.archived &&
        !e.ctrlKey &&
        !e.altKey &&
        !e.metaKey &&
        e.key.toLowerCase() === 'n' &&
        !(e.target as Element).closest('input,textarea,select,[contenteditable]')
      ) {
        e.preventDefault()
        open({ kind: 'new' })
      }
    }
    window.addEventListener('keydown', keys)
    return () => window.removeEventListener('keydown', keys)
  }, [panel, page, book, hidden])

  const monthly = useMemo(() => book && summary(book, month, today), [book, month, today])
  const viewedBook = useMemo(
    () => book && { ...book, goals: book.goals.map((g) => (plans[g.id] ? { ...g, plan: plans[g.id] } : g)) },
    [book, plans],
  )

  if (!books || !current || !book || !settings || !monthly || !viewedBook) {
    if (!problem) return <Loading />
    return (
      <main className="start">
        <section className="card stack">
          <p role="alert" className="error">
            {problem}
          </p>
          <button
            className="primary"
            onClick={() => {
              setProblem('')
              void refreshBooks()
            }}
          >
            重新加载账本
          </button>
          <button className="link" onClick={logout}>
            退出登录
          </button>
        </section>
      </main>
    )
  }
  const space: Space = {
    personal: books.personal.book,
    pair: books.pair?.book,
    assistant: settings.ai_enabled,
    decorations,
    reminders: settings.notify,
    payday: 10,
  }
  const report = { ...monthly }
  const loadingMonth = current.month !== month
  const budgetView = current.budget
  if (budgetView?.month === month && scope === 'personal') {
    const limit = api.minor(budgetView.limit_minor)
    if (limit > 0) {
      report.budget = { total: limit, limits: report.budget?.limits || {} }
      report.daily = api.minor(budgetView.daily_minor)
      report.reserved = api.minor(budgetView.pending_minor)
      report.spent = api.minor(budgetView.spent_minor ?? budgetView.used_minor)
      // API 的 remaining_minor 已扣待缴；本地 summary 和预算、冷静期页面约定分开显示。
      report.remaining = limit - report.spent
    }
  }
  const planning = plannerScope[page] === scope
  const Current = plannerScope[page] === 'pair' && !book.shared ? Together : pages[page]
  const message = problem && (
    <button onClick={() => setProblem('')} className="error w-full" role="alert">
      {problem} ×
    </button>
  )
  const content = (
    <Current key={scope + page + JSON.stringify(filters) + (page === 'assistant' ? String(hidden) : '')} />
  )
  return (
    <Workspace.Provider
      value={{
        space,
        scope,
        book: viewedBook,
        savePlan: (id, plan) => setPlans((prev) => ({ ...prev, [id]: plan })),
        today,
        now: clock,
        month,
        report,
        page,
        filters,
        panel,
        open,
        close,
        go,
        notify,
        setMonth,
        money: (n, short) => (hidden ? '••••' : '¥' + fmt(n, short)),
        hidden,
        toggle: () => savePreference('hide_amounts'),
        setPreference: savePreference,
        index: current.index,
        user,
        setUsername: (display_name, title) => {
          setUser((prev) => ({ ...prev, display_name }))
          if (title)
            setBooks(
              (prev) =>
                prev && {
                  ...prev,
                  personal: { ...prev.personal, book: { ...prev.personal.book, name: title } },
                },
            )
        },
        act,
        refreshBooks,
        syncCurrent,
        logout,
      }}
    >
      <div className="shell" data-decorations={space.decorations}>
        <Navigation />
        <main className="workspace">
          <Header />
          {!panel && message}
          {book.archived && <p className="notice">已归档 · 此共同本仅供查看</p>}
          {loadingMonth &&
            (monthError ? (
              <button className="error w-full" onClick={() => setRetry((i) => i + 1)}>
                {monthError} · 重试
              </button>
            ) : (
              <p role="status">正在读取 {month} 流水…</p>
            ))}
          <div
            className={planning ? 'planningLayout' : 'layout'}
            style={loadingMonth ? { display: 'none' } : undefined}
          >
            <div className="min-w-0">{content}</div>
            {!planning && <Rail />}
          </div>
        </main>
      </div>
      {panel && !(loadingMonth && panel.kind === 'detail') && (
        <div className="dialogLayer">
          <PanelError.Provider value={message}>
            {book.archived && panel.kind === 'new' ? (
              <Modal title="已归档">此账本仅供查看。</Modal>
            ) : hidden && panel.kind === 'new' ? (
              <Modal title="金额已隐藏">请先显示金额，再进入编辑。</Modal>
            ) : (
              <PanelContent key={panel.kind + ('id' in panel ? panel.id : '')} p={panel} />
            )}
          </PanelError.Provider>
        </div>
      )}
      {toast && !panel && (
        <div className="toast" role="status">
          <PawPrint size={21} weight="fill" />
          <span>{toast}</span>
          <button className="icon" aria-label="关闭提示" onClick={() => setToast(undefined)}>
            <X />
          </button>
        </div>
      )}
    </Workspace.Provider>
  )
}
function Navigation() {
  const { page, go, open, book, space, user, logout } = useApp()
  const pressed = useRef(false),
    timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const button = ([p, Icon]: [Page, typeof House]) => (
    <button className="navItem" key={p} aria-current={p === page ? 'page' : undefined} onClick={() => go(p)}>
      <Icon size={22} weight={p === page ? 'fill' : 'regular'} />
      {labels[p]}
    </button>
  )
  const add = (
    <button
      className="addButton"
      disabled={book.archived}
      onPointerDown={() => {
        pressed.current = false
        timer.current = setTimeout(() => {
          pressed.current = true
          open({ kind: 'templates' })
        }, 600)
      }}
      onPointerUp={() => clearTimeout(timer.current)}
      onPointerLeave={() => clearTimeout(timer.current)}
      onPointerCancel={() => clearTimeout(timer.current)}
      onClick={() => {
        if (!pressed.current) open({ kind: 'new' })
        pressed.current = false
      }}
    >
      <span>
        <Plus size={23} weight="bold" />
      </span>
      <span className="hidden lg:inline">记一笔</span>
      <span className="lg:hidden">记账</span>
      <kbd>N</kbd>
    </button>
  )
  const links = nav.filter(([p]) => !book.shared || p !== 'accounts')
  return (
    <>
      <aside className="sidebar">
        <button className="brand" onClick={() => go('home')}>
          <PawPrint size={39} weight="fill" />
          爪爪记账
        </button>
        {add}
        <nav className="stack">{links.map(button)}</nav>
        <div className="divider" />
        {book.shared ? (
          <>
            {button(['calendar', CalendarHeart])}
            {button(['wishes', HeartStraight])}
          </>
        ) : (
          <>
            {button(['salary', Calculator])}
            {button(['cooling', HourglassMedium])}
          </>
        )}
        {button(['together', Heart])}
        {space.assistant && button(['assistant', Sparkle])}
        {!book.shared && (
          <button className="navItem" onClick={() => open({ kind: 'import' })}>
            <FileArrowUp size={22} />
            导入账单
          </button>
        )}
        <div className="mt-auto pt-5">
          {space.decorations && <SleepingCat />}
          <div className="divider" />
          {button(['settings', GearSix])}
          <button className="profileButton" onClick={() => go('settings')}>
            <b className="truncate">{user.display_name}</b>
            <CaretRight size={14} />
          </button>
          <button className="navItem" onClick={logout}>
            退出登录
          </button>
        </div>
      </aside>
      <nav className="bottomNav">
        {[nav[0], nav[1]].map(button)}
        {add}
        {[nav[4], nav[5]].map(button)}
      </nav>
    </>
  )
}
function Header() {
  const { month, setMonth, book, page, open, go, report, hidden, toggle, space } = useApp()
  const alerts = (space.reminders && report.bills.length) || book.entries.some((e) => e.status === '待确认')
  return (
    <header className="topbar">
      <div className="flex items-center min-w-0 gap-1 md:gap-2">
        <button className="avatar icon" aria-label="进入设置" onClick={() => go('settings')}>
          {space.decorations ? <Cat /> : <GearSix size={25} />}
        </button>
        <button className="bookname" aria-haspopup="dialog" onClick={() => open({ kind: 'book' })}>
          <span className="truncate">{book.name}</span>
          <CaretDown size={18} weight="bold" />
        </button>
        <span className="privacy">
          {book.shared ? <Users size={15} /> : <LockSimple size={15} />}
          {book.shared ? '共同可见' : '仅自己可见'}
        </span>
      </div>
      <div className="flex items-center shrink-0 gap-1 md:gap-3">
        {page !== 'home' && (
          <button onClick={toggle} className="icon" aria-label={hidden ? '显示金额' : '隐藏金额'}>
            {hidden ? <EyeSlash size={21} /> : <Eye size={21} />}
          </button>
        )}
        <div className="month">
          <button className="icon" aria-label="上个月" onClick={() => setMonth(monthShift(month, -1))}>
            <CaretLeft size={17} />
          </button>
          <button className="monthValue" aria-haspopup="dialog" onClick={() => open({ kind: 'month' })}>
            <CalendarHeart size={22} weight="duotone" />
            <span>
              <span>{month.slice(0, 4)} 年 </span>
              {Number(month.slice(5))} 月
            </span>
            <CaretDown size={14} />
          </button>
          <button className="icon" aria-label="下个月" onClick={() => setMonth(monthShift(month, 1))}>
            <CaretRight size={17} />
          </button>
        </div>
        <button className="icon bell" aria-label="消息中心" onClick={() => go('inbox')}>
          <Bell size={24} />
          {!!alerts && <i />}
        </button>
      </div>
    </header>
  )
}
function MonthPicker() {
  const { month, setMonth, close } = useApp()
  return (
    <Modal title="选择月份" compact>
      <MonthGrid
        value={month}
        onChange={(m) => {
          setMonth(m)
          close()
        }}
      />
    </Modal>
  )
}
function PanelContent({ p }: { p: Panel }) {
  const { space, scope, open, go } = useApp()
  switch (p.kind) {
    case 'new':
      return <EntryEditor {...p} />
    case 'detail':
      return <Detail id={p.id} />
    case 'month':
      return <MonthPicker />
    case 'book':
      return (
        <Modal title="切换账本">
          <div className="stack">
            {(['personal', 'pair'] as const).map(
              (k) =>
                space[k] && (
                  <button
                    key={k}
                    className="choice bookChoice"
                    aria-pressed={scope === k}
                    onClick={() => go('home', { scope: k })}
                  >
                    <span className="mark">
                      {k === 'personal' ? (
                        <LockSimple weight="duotone" size={22} />
                      ) : (
                        <Heart weight="duotone" size={22} />
                      )}
                    </span>
                    <span className="truncate">{space[k]!.name}</span>
                    <small>
                      {space[k]!.archived ? '只读归档' : k === 'pair' ? '共同可见' : '仅自己可见'}
                    </small>
                    {scope === k && <Check className="ml-auto" />}
                  </button>
                ),
            )}
            {!space.pair && (
              <>
                <button className="soft" onClick={() => open({ kind: 'createPair' })}>
                  新建情侣本
                </button>
                <button className="link" onClick={() => open({ kind: 'joinPair' })}>
                  用邀请码加入情侣本
                </button>
              </>
            )}
          </div>
        </Modal>
      )
    case 'budget':
      return <BudgetEditor />
    case 'bill':
      return <BillEditor bill={p.bill} />
    case 'rule':
      return <RuleEditor />
    case 'account':
      return <AccountEditor account={p.account} />
    case 'createGoal':
      return <GoalEditor />
    case 'goal':
      return <GoalDetails id={p.id} />
    case 'reserve':
      return <ReserveEditor id={p.id} take={p.take} />
    case 'forecast':
      return <Planner id={p.id} />
    case 'templates':
      return <Templates />
    case 'createPair':
      return <PairEditor />
    case 'joinPair':
      return <JoinPair />
    case 'settle':
      return <Settle />
    case 'import':
      return <Importer />
  }
}
