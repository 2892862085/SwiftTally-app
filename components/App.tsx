'use client'
import { useCallback, useEffect, useRef, useState } from 'react'
import {
  Bell,
  BookOpenText,
  CalendarBlank,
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
  House,
  LockSimple,
  PawPrint,
  Plus,
  Sparkle,
  Target,
  Users,
  Wallet,
  X,
} from '@phosphor-icons/react'
import { blank, exampleDate, seed, type Scope, type Space } from '@/lib/data'
import { fmt, monthOf, monthShift, pad, shanghai, summary, type Book } from '@/lib/ledger'
import { PanelError, useApp, Workspace, type Page, type Panel, type NavOptions } from './context'
import { Cat, SleepingCat } from './Art'
import { Modal } from './UI'
import { Home, Rail } from './Home'
import { EntryEditor } from './Editor'
import { Entries, Detail } from './Entries'
import { Accounts, AccountEditor, Budget, BudgetEditor, RuleEditor, BillEditor, Insights } from './Reports'
import { Goals, GoalEditor, GoalDetails, ReserveEditor, Planner } from './Goals'
import { Assistant } from './Assistant'
import { Templates, Settings, Start, Inbox, PairEditor, Together, Settle } from './More'
import { Importer } from './Csv'

const pages = {
  home: Home,
  entries: Entries,
  goals: Goals,
  accounts: Accounts,
  budget: Budget,
  insights: Insights,
  assistant: Assistant,
  inbox: Inbox,
  start: Start,
  settings: Settings,
  together: Together,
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
  start: '开始记账',
  together: '情侣账本',
}
const nav: [Page, typeof House][] = [
  ['home', House],
  ['entries', BookOpenText],
  ['accounts', Wallet],
  ['budget', Coins],
  ['goals', Target],
  ['insights', ChartBar],
]
function readRoute() {
  const [, prefix, key, sub] = location.pathname.split('/')
  const p = prefix === 'b' ? sub : prefix
  const page: Page = p && Object.hasOwn(pages, p) ? (p as Page) : 'home'
  return {
    page,
    scope: (prefix === 'b'
      ? key === 'pair'
        ? 'pair'
        : 'personal'
      : sessionStorage.getItem('swift:book') === 'pair'
        ? 'pair'
        : 'personal') as Scope,
    newEntry: p === 'new',
  }
}
const storageKey = (demo: boolean) => (demo ? 'swift:trial:v1' : 'swift:local:v1')
function load(demo: boolean): Space {
  const stored = localStorage.getItem(storageKey(demo))
  return stored ? JSON.parse(stored) : demo ? seed() : blank()
}
type Toast = { message: string; undo?: Space; version?: number }
export default function App() {
  const [demo, setDemo] = useState(true),
    [space, setSpace] = useState<Space>()
  const [key, setKey] = useState<Scope>('personal'),
    [page, setPage] = useState<Page>('home')
  const [filters, setFilters] = useState<NavOptions>({}),
    [panel, setPanel] = useState<Panel | null>(null)
  const [hidden, setHidden] = useState(false),
    [month, setMonth] = useState(''),
    [clock, setClock] = useState('')
  const [toast, setToast] = useState<Toast>(),
    [problem, setProblem] = useState('')
  const [fatal, setFatal] = useState(false)
  const latest = useRef(space)
  const today = demo ? exampleDate : clock.slice(0, 10)
  const scope = key === 'pair' && space?.pair ? 'pair' : 'personal'
  const now = demo ? today + 'T' + (clock.slice(11) < '18:30' ? '18:30' : clock.slice(11)) : clock
  const book = space?.[scope]
  const close = useCallback(() => {
    setProblem('')
    setPanel(null)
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
    setPanel(p)
  }
  const notify = (message: string) => setToast({ message })
  function go(next: Page, opts: NavOptions = {}) {
    const target = opts.scope || scope
    const url = ['settings', 'start', 'inbox'].includes(next)
      ? '/' + next
      : '/b/' + target + (next === 'home' ? '' : '/' + next)
    sessionStorage.setItem('swift:book', target)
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
  function enter(trial: boolean, initial?: Space) {
    try {
      if (initial) localStorage.setItem(storageKey(trial), JSON.stringify(initial))
      const value = initial || load(trial)
      localStorage.setItem('swift:mode', trial ? 'demo' : 'local')
      setSpace(value)
      latest.current = value
      setDemo(trial)
      setMonth(monthOf(trial ? exampleDate : shanghai()))
      setToast(undefined)
      go('home', { scope: 'personal' })
    } catch {
      setProblem('无法保存到浏览器，请检查存储权限或空间。')
    }
  }
  function update(fn: (b: Book, s: Space) => void, message?: string, undo = false) {
    if (!space || !book) return false
    try {
      const current = load(demo)
      if (current.version !== space.version || space !== latest.current)
        throw Error('数据已在另一个页面更新，请刷新后核对最新版本。')
      const next = structuredClone(space)
      fn(next[scope]!, next)
      if (book.archived && JSON.stringify(next[scope]) !== JSON.stringify(book))
        throw Error('已归档的账本仅供查看')
      next.version = space.version + 1
      localStorage.setItem(storageKey(demo), JSON.stringify(next))
      latest.current = next
      setSpace(next)
      setProblem('')
      if (message) setToast({ message, undo: undo ? space : undefined, version: next.version })
      else setToast(undefined)
      return true
    } catch (err) {
      setProblem(err instanceof DOMException ? '浏览器存储失败，请检查剩余空间。' : (err as Error).message)
      return false
    }
  }
  useEffect(() => {
    function route() {
      const r = readRoute()
      setPage(r.page)
      setKey(r.scope)
      setPanel(r.newEntry && !latest.current?.[r.scope]?.archived ? { kind: 'new' } : null)
      setFilters({})
      setProblem('')
      setToast(undefined)
    }
    try {
      const trial = localStorage.getItem('swift:mode') !== 'local'
      const state = load(trial)
      setDemo(trial)
      setSpace(state)
      latest.current = state
      setClock(shanghai())
      setMonth(monthOf(trial ? exampleDate : shanghai()))
      setHidden(localStorage.getItem('swift:mask') === 'true')
      route()
    } catch {
      setFatal(true)
    }
    const timer = setInterval(() => setClock(shanghai()), 30000)
    window.addEventListener('popstate', route)
    return () => {
      clearInterval(timer)
      window.removeEventListener('popstate', route)
    }
  }, [])
  useEffect(() => {
    if (!toast) return
    const t = setTimeout(() => setToast(undefined), 5500)
    return () => clearTimeout(t)
  }, [toast])
  useEffect(() => {
    function keys(e: KeyboardEvent) {
      if (
        !panel &&
        !book?.archived &&
        page !== 'start' &&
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
  if (fatal)
    return (
      <p role="alert" className="p-10">
        无法读取本机账本。请检查站点存储权限，原数据未被覆盖。
      </p>
    )
  if (!book || !space)
    return (
      <div className="skeleton" aria-label="正在加载账本">
        <div />
        <div />
      </div>
    )
  const report = summary(book, month, today)
  const Current = pages[page]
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
        demo,
        book,
        today,
        now,
        month,
        report,
        page,
        filters,
        panel,
        open,
        close,
        go,
        update,
        notify,
        enter,
        reset: () => {
          for (const k of ['personal', 'pair']) sessionStorage.removeItem('swift:draft:' + demo + k)
          sessionStorage.removeItem('swift:question')
          localStorage.removeItem(storageKey(demo))
          enter(demo)
        },
        setMonth,
        money: (n, short) => (hidden ? '••••' : '¥' + fmt(n, short)),
        hidden,
        toggle: () => {
          setToast(undefined)
          setHidden(!hidden)
          localStorage.setItem('swift:mask', String(!hidden))
        },
      }}
    >
      {page === 'start' ? (
        <>
          {message}
          {content}
        </>
      ) : (
        <div className="shell">
          <Navigation />
          <main className="workspace">
            <Header />
            {!panel && message}
            {book.archived && <p className="notice">已归档 · 此共同本仅供查看</p>}
            <div className="layout">
              <div className="min-w-0">{content}</div>
              <Rail />
            </div>
          </main>
        </div>
      )}
      {panel && (
        <div className="dialogLayer">
          <PanelError.Provider value={message}>
            {hidden && panel.kind === 'new' ? (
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
          <span>{toast.message}</span>
          {toast.undo && toast.version === space.version && (
            <button
              onClick={() =>
                update((_, s) => {
                  Object.assign(s, toast.undo)
                }, '已撤销')
              }
            >
              撤销
            </button>
          )}
          <button className="icon" aria-label="关闭提示" onClick={() => setToast(undefined)}>
            <X />
          </button>
        </div>
      )}
    </Workspace.Provider>
  )
}
function Navigation() {
  const { page, go, open, demo, book, space } = useApp()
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
          <button className="localMode" onClick={() => go('start')}>
            {demo ? '演示模式' : '仅存本机'}
            <span>
              {demo ? '开始记账' : '切换'} <CaretRight size={13} />
            </span>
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
  const { month, setMonth, book, page, open, go, demo, report, hidden, toggle, space } = useApp()
  const alerts = (space.reminders && report.bills.length) || book.entries.some((e) => e.status === '待确认')
  return (
    <header className="topbar">
      <div className="flex items-center min-w-0 gap-1 md:gap-2">
        <button className="avatar icon" aria-label="进入设置" onClick={() => go('settings')}>
          {space.decorations ? <Cat /> : <GearSix size={25} />}
        </button>
        <button className="bookname" onClick={() => open({ kind: 'book' })}>
          <span className="truncate">{book.name}</span>
          <CaretDown size={18} weight="bold" />
        </button>
        <span className="privacy">
          {book.shared ? <Users size={15} /> : <LockSimple size={15} />}
          {book.shared ? '共同可见' : '仅自己可见'}
        </span>
        {demo && (
          <button className="demo" onClick={() => go('start')}>
            演示
          </button>
        )}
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
          <button className="monthValue" onClick={() => open({ kind: 'month' })}>
            <CalendarBlank size={19} />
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
  const { month, today, setMonth, close } = useApp()
  const [year, setYear] = useState(+month.slice(0, 4))
  function select(m: string) {
    setMonth(m)
    close()
  }
  return (
    <Modal title="选择月份">
      <div className="between">
        <button className="icon" aria-label="上一年" onClick={() => setYear(year - 1)}>
          <CaretLeft />
        </button>
        <h2>{year} 年</h2>
        <button className="icon" aria-label="下一年" onClick={() => setYear(year + 1)}>
          <CaretRight />
        </button>
      </div>
      <div className="grid grid-cols-3 gap-2 my-4">
        {Array.from({ length: 12 }, (_, i) => {
          const m = year + '-' + pad(i + 1)
          return (
            <button key={m} className={m === month ? 'primary' : 'soft'} onClick={() => select(m)}>
              {i + 1} 月
            </button>
          )
        })}
      </div>
      <button className="link mx-auto" onClick={() => select(monthOf(today))}>
        回到本月
      </button>
    </Modal>
  )
}
function PanelContent({ p }: { p: Panel }) {
  const { space, scope, open, go, demo } = useApp()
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
                    className="choice"
                    aria-pressed={scope === k}
                    onClick={() => go('home', { scope: k })}
                  >
                    {k === 'personal' ? <LockSimple /> : <Heart />}
                    {space[k]!.name}
                    <small>
                      {space[k]!.archived ? '只读归档' : k === 'pair' ? '共同可见' : '仅自己可见'}
                    </small>
                    {scope === k && <Check className="ml-auto" />}
                  </button>
                ),
            )}
            {!space.pair && (
              <button className="soft" onClick={() => open({ kind: 'createPair' })}>
                新建情侣本
              </button>
            )}
            <button className="link" onClick={() => go('start')}>
              {demo ? '离开演示，开始记账' : '查看演示账本'}
            </button>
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
    case 'settle':
      return <Settle />
    case 'import':
      return <Importer />
  }
}
