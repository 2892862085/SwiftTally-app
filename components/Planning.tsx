import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowClockwise, CaretRight, Eye, Trash } from '@phosphor-icons/react'
import { isApiError, newIdempotencyKey } from '@/lib/api'
import { planner, type PlannerEntry, type PlannerRow, type PlannerView, type Ref } from '@/lib/planner'
import { monthOf } from '@/lib/ledger'
import { fromApiTime } from '@/lib/remote'
import { PanelError, useApp } from './context'
import { Modal } from './UI'

type Board = {
  items: PlannerRow[]
  busy: boolean
  refresh: () => void
  save: (ref: Ref, data: PlannerRow['data'], message?: string) => Promise<boolean>
  like: (row: PlannerRow<'date'>, liked: boolean) => Promise<boolean>
  remove: (row: PlannerRow) => Promise<boolean>
}
const BoardContext = createContext<Board | null>(null)
export const useBoard = () => useContext(BoardContext)!

const headings = { calendar: '情侣日历', wishes: '约会心愿池', salary: '薪资计算器', cooling: '消费冷静期' }
const partner = { calendar: 'wishes', wishes: 'calendar', salary: 'cooling', cooling: 'salary' } as const

export function Planning({ view, children }: { view: PlannerView; children: ReactNode }) {
  const { index, month, hidden, book, toggle, go } = useApp()
  const other = partner[view]
  return (
    <div className="planPage stack">
      <div className="between planHeading">
        <h1>{headings[view]}</h1>
        <button className="link" onClick={() => go(other)}>
          {headings[other]}
          <CaretRight />
        </button>
      </div>
      {hidden && !book.shared ? (
        <section className="card stack">
          <h2>金额已隐藏</h2>
          <p>显示金额后才能查看个人试算数据。</p>
          <button className="soft" onClick={toggle}>
            <Eye size={20} />
            显示并继续
          </button>
        </section>
      ) : (
        <BoardLoader key={index.bookId + ':' + month} view={view}>
          {children}
        </BoardLoader>
      )}
    </div>
  )
}

// 只在规划页读取数据。投票、调整预算等不写财务流水，使用规划项自身版本防止覆盖对方的修改。
function BoardLoader({ view, children }: { view: PlannerView; children: ReactNode }) {
  const {
    index: { bookId, bookSeq },
    month,
    notify,
    book,
    syncCurrent,
  } = useApp()
  const [items, setItems] = useState<PlannerRow[]>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [conflict, setConflict] = useState(false)
  const [generation, reload] = useState(0)
  const lock = useRef(false)
  const active = useRef<AbortController | null>(null)
  const mounted = useRef(true)
  const last = useRef<{ intent: string; key: string } | null>(null)

  const refresh = useCallback(
    async (discard = false) => {
      active.current?.abort()
      const ctl = new AbortController()
      active.current = ctl
      try {
        const res = await planner.get(bookId, month, view, ctl.signal)
        if (!ctl.signal.aborted) {
          setItems(res.items)
          setError('')
          if (discard) {
            setConflict(false)
            reload((n) => n + 1)
          }
        }
      } catch (err) {
        if (!ctl.signal.aborted) setError(isApiError(err) ? err.message : '读取规划失败')
      }
    },
    [bookId, month, view],
  )

  useEffect(() => {
    mounted.current = true
    if (!conflict) void refresh()
    const sync = () => {
      if (!conflict && !document.hidden && !document.querySelector('dialog[open]') && !lock.current)
        void refresh()
    }
    // 私人试算在手动保存前可以持续输入，不用后台快照替换未保存的表单。
    const timer = book.shared ? setInterval(sync, 30000) : undefined
    if (book.shared) document.addEventListener('visibilitychange', sync)
    return () => {
      mounted.current = false
      active.current?.abort()
      clearInterval(timer)
      document.removeEventListener('visibilitychange', sync)
    }
  }, [refresh, bookSeq, book.shared, conflict])

  useEffect(() => {
    if (error) document.querySelector('dialog[open] .planError')?.scrollIntoView({ block: 'nearest' })
  }, [error])

  async function change(ref: Ref, data: PlannerRow['data'] | boolean | null, message: string) {
    if (lock.current || book.archived || conflict) return false
    lock.current = true
    setBusy(true)
    setError('')
    const intent = JSON.stringify([ref.id, ref.version, data])
    if (last.current?.intent !== intent) last.current = { intent, key: newIdempotencyKey() }
    const key = last.current.key
    try {
      if (data === null) await planner.remove(bookId, ref, key)
      else if (typeof data === 'boolean') await planner.like(bookId, ref, data, key)
      else await planner.save(bookId, ref, data, key)
      last.current = null
      if (mounted.current) {
        await refresh()
        notify(message)
      }
      return mounted.current
    } catch (err) {
      if (mounted.current) {
        if (isApiError(err) && err.code === 'VERSION_CONFLICT') setConflict(true)
        setError(isApiError(err) ? err.message : '操作失败，请稍后重试')
      }
      return false
    } finally {
      lock.current = false
      if (mounted.current) setBusy(false)
    }
  }

  async function readLatest() {
    await refresh(conflict)
    if (view === 'calendar' || view === 'cooling') {
      try {
        await syncCurrent()
      } catch {
        if (mounted.current) setError('账本同步失败，收支数据可能已过期')
      }
    }
  }
  const message = error && (
    <button type="button" className="error planError w-full" role="alert" onClick={readLatest}>
      {error} · {conflict ? '放弃本次修改，读取最新内容' : '重新读取'}
    </button>
  )
  if (!items)
    return (
      message || (
        <div className="planSkeleton" role="status">
          正在读取{headings[view]}…
        </div>
      )
    )
  return (
    <BoardContext.Provider
      value={{
        items,
        busy: busy || conflict,
        refresh: readLatest,
        save: (ref, data, message = '已保存') => change(ref, data, message),
        remove: (row) => change(row, null, '已删除，已记流水不受影响'),
        like: (row, liked) => change(row, liked, liked ? '已标记想去' : '已取消想去'),
      }}
    >
      {message}
      <PanelError.Provider key={generation} value={message}>
        {children}
      </PanelError.Provider>
    </BoardContext.Provider>
  )
}

export function RefreshBoard() {
  const { busy, refresh } = useBoard()
  return (
    <button
      type="button"
      className="icon"
      aria-label="刷新规划"
      title="刷新规划"
      disabled={busy}
      onClick={refresh}
    >
      <ArrowClockwise size={20} />
    </button>
  )
}

export function RemoveItem({
  item,
  name,
  onRemoved,
}: {
  item: PlannerRow
  name: string
  onRemoved?: () => void
}) {
  const [confirm, setConfirm] = useState(false)
  const { busy, remove } = useBoard()
  return (
    <>
      <button
        type="button"
        className="icon danger"
        aria-label={'删除' + name}
        onClick={() => setConfirm(true)}
      >
        <Trash size={19} />
      </button>
      {confirm && (
        <Modal title="确认删除" onClose={() => setConfirm(false)}>
          <div className="stack">
            <p>
              确定删除「{name}」？{item.entries.length > 0 && '已关联的流水仍会保留。'}此操作不可撤销。
            </p>
            <div className="grid grid-cols-2 gap-3">
              <button type="button" className="soft" onClick={() => setConfirm(false)}>
                取消
              </button>
              <button
                type="button"
                className="danger"
                disabled={busy}
                onClick={async () => {
                  if (await remove(item)) {
                    setConfirm(false)
                    onRemoved?.()
                  }
                }}
              >
                确认删除
              </button>
            </div>
          </div>
        </Modal>
      )}
    </>
  )
}

export function LinkedEntry({ entry }: { entry: PlannerEntry }) {
  const { money, open, setMonth } = useApp()
  const time = fromApiTime(entry.occurred_at)
  return (
    <button
      type="button"
      className="link justify-between w-full"
      onClick={() => {
        setMonth(monthOf(time))
        open({ kind: 'detail', id: entry.id })
      }}
    >
      <span>
        {time.slice(0, 10)} · {money(entry.amount_minor)}
        {entry.net_minor !== entry.amount_minor && '（已冲减）'}
      </span>
      <CaretRight />
    </button>
  )
}
