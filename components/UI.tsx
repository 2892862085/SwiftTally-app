import { useContext, useRef, useEffect, useState, type ReactNode, type FormEvent } from 'react'
import {
  ArrowRight,
  ArrowsLeftRight,
  Bank,
  BookOpen,
  Bus,
  CaretRight,
  Coffee,
  CreditCard,
  ForkKnife,
  GameController,
  Gift,
  House,
  Lightning,
  Money,
  Package,
  PawPrint,
  ShoppingBag,
  ShoppingCart,
  Stethoscope,
  Train,
  Wallet,
  WifiHigh as Wifi,
  X,
  AirplaneTilt,
  ArrowUUpLeft,
  Plus,
  CalendarBlank,
} from '@phosphor-icons/react'
import { cost, dayLabel, fmt, incoming, sum, income, transfer, type Entry } from '@/lib/ledger'
import { CategoryIcon } from './CategoryIcon'
import { PanelError, useApp } from './context'

export function Mark({ name }: { name: string }) {
  const map: Record<string, [typeof House, string?]> = {
    电费: [Lightning, 'apricot'],
    宽带: [Wifi, 'sky'],
    咖啡: [Coffee, 'sand'],
    居住: [House, 'sand'],
    交通: [Bus, 'sky'],
    地铁: [Train, 'sky'],
    工资: [Bank],
    收入: [Money],
    日用: [ShoppingCart, 'sky'],
    购物: [ShoppingBag, 'peach'],
    医疗: [Stethoscope],
    宠物: [PawPrint, 'sand'],
    娱乐: [GameController, 'sky'],
    人情: [Gift, 'peach'],
    学习: [BookOpen],
    旅行: [AirplaneTilt, 'sky'],
    转账: [ArrowsLeftRight, 'sky'],
    还款: [CreditCard, 'sand'],
    信用卡: [CreditCard, 'sand'],
    储蓄卡: [Bank, 'sky'],
    退款: [ArrowUUpLeft],
    餐饮: [ForkKnife],
    钱包: [Wallet],
    账单: [CalendarBlank],
  }
  const [Icon, tint] = map[name] || [Package]
  return (
    <span className={'mark ' + (tint || '')}>
      <Icon weight="regular" size={23} />
    </span>
  )
}
export function Modal({
  title,
  children,
  action,
  wide = false,
  compact = false,
  onClose,
}: {
  title: string
  children: ReactNode
  action?: ReactNode
  wide?: boolean
  compact?: boolean
  onClose?: () => void
}) {
  const { close } = useApp()
  const error = useContext(PanelError)
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const node = ref.current!
    node.showModal()
    node.querySelector<HTMLInputElement>('.amountInput input')?.focus({ preventScroll: true })
    return () => node.close()
  }, [])
  const dismiss = onClose || close
  return (
    <dialog
      ref={ref}
      className={wide ? 'wide' : compact ? 'compact' : ''}
      aria-label={title}
      onCancel={(e) => {
        e.stopPropagation()
        e.preventDefault()
        dismiss()
      }}
      onClick={(e) => {
        if (e.target === ref.current) dismiss()
      }}
    >
      <div className="sheet">
        <div className="sheethead">
          <button type="button" className="icon" onClick={dismiss} aria-label="关闭">
            <X size={22} />
          </button>
          <h2>{title}</h2>
          <div className="flex justify-end">{action}</div>
        </div>
        {!compact && error}
        {children}
      </div>
    </dialog>
  )
}
export function Form({
  onSave,
  children,
  submit = '保存',
  disabled = false,
}: {
  onSave: (data: FormData) => void | Promise<void>
  children: ReactNode
  submit?: string
  disabled?: boolean
}) {
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    setError('')
    setBusy(true)
    try {
      await onSave(new FormData(e.currentTarget))
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form onSubmit={save} className="stack">
      {children}
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
      <button className="primary w-full" disabled={disabled || busy}>
        {busy ? '正在保存…' : submit}
      </button>
    </form>
  )
}
export function Field({ title, children }: { title: string; children: ReactNode }) {
  return (
    <label className="field">
      <span>{title}</span>
      {children}
    </label>
  )
}
export function Info({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="between gap-3 py-1.5">
      <span className="text-muted">{label}</span>
      <strong className="text-right">{children}</strong>
    </div>
  )
}
export function Bar({ value, total }: { value: number; total: number }) {
  const { hidden } = useApp()
  return (
    <div className="bar" aria-hidden="true">
      <div
        style={{ width: hidden || !total ? 0 : Math.max(0, Math.min(100, (100 * value) / total)) + '%' }}
      />
    </div>
  )
}
export function More({ children, onClick }: { children: ReactNode; onClick: () => void }) {
  return (
    <button className="link" onClick={onClick}>
      {children}
      <CaretRight size={15} weight="bold" />
    </button>
  )
}
export function Empty({ title, action, onClick }: { title: string; action?: string; onClick?: () => void }) {
  return (
    <div className="py-7 text-muted flex flex-col items-center gap-3 text-center">
      <PawPrint size={29} weight="duotone" />
      <span>{title}</span>
      {action && (
        <button className="soft" onClick={onClick}>
          {action}
          <ArrowRight />
        </button>
      )}
    </div>
  )
}
export function Add({ onClick, children }: { onClick: () => void; children: ReactNode }) {
  return (
    <button onClick={onClick} className="link">
      <Plus size={18} />
      {children}
    </button>
  )
}
export function Segment({
  values,
  current,
  choose,
}: {
  values: string[]
  current: string
  choose: (v: string) => void
}) {
  return (
    <div className="segment">
      {values.map((v) => (
        <button type="button" key={v} aria-pressed={v === current} onClick={() => choose(v)}>
          {v}
        </button>
      ))}
    </div>
  )
}
export function EntryRow({ e }: { e: Entry }) {
  const { book, open, hidden, index } = useApp()
  const category = index.categories.find(
    (c) => c.name === e.category && c.kind === (e.kind === '收入' ? 'income' : 'expense'),
  )
  const isIn = incoming(e.kind),
    neutral = transfer(e.kind)
  const press = useRef<ReturnType<typeof setTimeout> | undefined>(undefined),
    start = useRef(0),
    handled = useRef(false)
  const copy = () => {
    handled.current = true
    open({
      kind: 'new',
      draft: {
        title: e.title,
        amount: e.amount,
        kind: e.kind,
        category: e.category,
        account: e.account,
        to: e.to,
      },
    })
  }
  const detail = () => open({ kind: 'detail', id: e.id })
  const caption = book.shared
    ? e.kind === '收入'
      ? '共同收入'
      : e.kind === '退款'
        ? e.paid === undefined
          ? '共同退款'
          : e.paid
            ? '我收到退款'
            : '对方收到退款'
        : e.paid === e.amount
          ? '我付'
          : !e.paid
            ? '对方付'
            : '共同付款'
    : e.account + (e.to ? ' → ' + e.to : '')
  return (
    <button
      className="entry"
      onClick={() => {
        if (!handled.current) detail()
        handled.current = false
      }}
      onPointerDown={(ev) => {
        handled.current = false
        start.current = ev.clientX
        if (!e.origin && !book.archived) press.current = setTimeout(copy, 650)
      }}
      onPointerUp={(ev) => {
        clearTimeout(press.current)
        if (start.current - ev.clientX > 60) {
          handled.current = true
          detail()
        }
      }}
      onPointerMove={(e) => {
        if (Math.abs(start.current - e.clientX) > 10) clearTimeout(press.current)
      }}
      onPointerCancel={() => clearTimeout(press.current)}
      onPointerLeave={() => clearTimeout(press.current)}
    >
      {category && ['支出', '收入'].includes(e.kind) ? (
        <CategoryIcon value={category.icon} />
      ) : (
        <Mark name={e.kind} />
      )}
      <span className="entrytext">
        <span className="min-w-0">
          <strong className="block truncate">
            {e.title || e.category || e.kind}
            {e.disputed && ' · 有异议'}
          </strong>
          <small className="block truncate">
            {e.time.slice(11, 16)}　{e.category || e.kind} · {caption}
          </small>
        </span>
        <b className={'money ' + (isIn ? 'text-green' : neutral ? 'text-muted' : '')}>
          {hidden ? '••••' : (neutral ? '' : isIn ? '+' : '−') + fmt(e.amount)}
        </b>
      </span>
    </button>
  )
}
export function DaysList({
  rows,
  home = false,
  start = 0,
  limit = rows.length,
}: {
  rows: Entry[]
  home?: boolean
  start?: number
  limit?: number
}) {
  const { today, month, money, open, book, go } = useApp()
  const grouped = new Map<string, Entry[]>()
  if (home && today.startsWith(month)) grouped.set(today, [])
  for (const e of rows) {
    const key = e.time.slice(0, 10)
    if (!grouped.has(key)) grouped.set(key, [])
    grouped.get(key)!.push(e)
  }
  let offset = 0
  return (
    <div>
      {Array.from(grouped, ([date, entries]) => {
        // 同一天可跨页，日期标题始终使用整天的筛选合计。
        const page = entries.slice(Math.max(0, start - offset), Math.max(0, start + limit - offset))
        offset += entries.length
        if (entries.length && !page.length) return null
        const earned = sum(entries, income),
          spent = sum(entries, cost)
        return (
          <section className="dayGroup" key={date}>
            <div className="between dayhead">
              <div className="flex items-baseline gap-3">
                {date === today ? (
                  <>
                    <h2>今天</h2>
                    <small>{dayLabel(date)}</small>
                  </>
                ) : (
                  <h3>{dayLabel(date)}</h3>
                )}
              </div>
              <small className="font-medium text-right">
                {earned !== 0 && '收入 ' + money(earned) + '　'}
                {(spent !== 0 || date === today) &&
                  (spent < 0 ? '净退回 ' : '支出 ') + money(Math.abs(spent))}
              </small>
            </div>
            {entries.length ? (
              page.map((e) => <EntryRow key={e.id} e={e} />)
            ) : (
              <Empty
                title="这天还没有记录"
                action={!book.archived ? '记第一笔' : undefined}
                onClick={() => open({ kind: 'new' })}
              />
            )}
          </section>
        )
      })}
      {home && (
        <button className="link mx-auto mt-2" onClick={() => go('entries')}>
          查看全部流水 <ArrowRight size={16} />
        </button>
      )}
    </div>
  )
}
