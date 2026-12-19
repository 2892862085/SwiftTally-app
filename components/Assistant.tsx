import { useState, useEffect } from 'react'
import { PaperPlaneRight } from '@phosphor-icons/react'
import * as api from '@/lib/api'
import { Cat } from './Art'
import { useApp } from './context'
import { fromApiTime } from '@/lib/remote'
const KIND_LABEL: Record<string, string> = {
  expense: '支出',
  income: '收入',
  transfer: '转账',
  repayment: '还款',
}
const MISSING_LABEL: Record<string, string> = {
  kind: '类型',
  amount_minor: '金额',
  occurred_at: '发生时间',
  category_id: '分类',
  account_id: '账户',
  from_account_id: '转出账户',
  to_account_id: '转入账户',
  splits: '分摊',
  note: '备注',
}
const canFillHere = (m: string) => m === 'category_id' || m === 'account_id'

export function Assistant() {
  const { book, space, index, money, hidden, act, filters } = useApp()
  const bookId = index.bookId
  const [q, setQ] = useState(filters.question || '')
  const [lines, setLines] = useState<{ who: 'me' | 'cat'; text: string }[]>([])
  const [drafts, setDrafts] = useState<api.AssistantDraft[]>([])
  const cats = index.categories.filter((c) => !c.archived)
  const [fill, setFill] = useState<Record<string, { category_id?: string; account_id?: string }>>({})
  const [busy, setBusy] = useState(false)

  async function refresh() {
    try {
      const p = await api.drafts.list(bookId, { limit: 50 })
      setDrafts((p.items || []).filter(api.draftOpen))
    } catch {
      // 草稿列表不可用时保留已有内容
    }
  }

  useEffect(() => {
    refresh()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bookId])

  async function ask(text: string) {
    const line = text.trim()
    if (!line || busy) return
    setQ('')
    setBusy(true)
    setLines((prev) => [...prev, { who: 'me', text: line }])
    try {
      const res = await api.assistant.send(bookId, { text: line })
      setLines((prev) => [...prev, { who: 'cat', text: res.text }])
      await refresh()
    } catch (e) {
      setLines((prev) => [
        ...prev,
        { who: 'cat', text: api.isApiError(e) ? '没听懂：' + e.message : '助手暂时没有回应' },
      ])
    } finally {
      setBusy(false)
    }
  }

  async function confirmOne(d: api.AssistantDraft) {
    if (!bookId) return
    const data: Record<string, unknown> = { ...(d.data || {}) }
    const f = fill[d.id] || {}
    const missing = d.missing || []
    const needUpdate = missing.length > 0
    if (needUpdate) {
      if (!missing.every(canFillHere)) {
        setLines((prev) => [
          ...prev,
          {
            who: 'cat',
            text:
              '这笔还缺「' +
              missing.map((m) => MISSING_LABEL[m] || m).join('、') +
              '」，请在流水页手工记，或点忽略。',
          },
        ])
        return
      }
      if (!data.category_id) data.category_id = f.category_id || cats.find((c) => c.kind === data.kind)?.id
      if (!data.account_id) data.account_id = f.account_id || index.accountId[book.accounts[0]?.name || '']
      if (!data.category_id || !data.account_id) {
        setLines((prev) => [...prev, { who: 'cat', text: '请先选好分类和账户，我再帮你入账。' }])
        return
      }
    }
    const ok = await act(async () => {
      let version = d.version
      if (needUpdate) {
        const updated = await api.drafts.update(bookId, d.id, data, version)
        version = updated.version
      }
      await api.drafts.confirm(bookId, d.id, version)
      return undefined
    }, '已入账 1 笔')
    if (ok) await refresh()
  }

  async function discard(d: api.AssistantDraft) {
    if (!bookId) return
    const ok = await act(() => api.drafts.remove(bookId, d.id, d.version), '已忽略这笔草稿')
    if (ok) await refresh()
  }

  const kindOf = (d: api.AssistantDraft) => String(d.data?.kind || 'expense')
  return (
    <section className="card stack">
      <div className="flex items-center gap-3">
        <Cat className="w-13" />
        <div>
          <h2>{space.assistant ? '问栗子' : '记账草稿'}</h2>
          <small>{book.name} · 仅自己可见 · 确认前不入账</small>
        </div>
      </div>
      <button className="link ml-auto" onClick={refresh}>
        刷新草稿
      </button>
      {!space.assistant && !drafts.length && (
        <small>暂时没有待确认的草稿。Agent 提交后，可在这里刷新查看。</small>
      )}
      {space.assistant && !lines.length && (
        <>
          <p>说一句就能起草账单，比如「午饭花了32元」。也可以问本月预算。</p>
          {['午饭花了32元', '本月支出多少'].map((t) => (
            <button className="choice" key={t} onClick={() => ask(t)} disabled={busy}>
              {t}
            </button>
          ))}
        </>
      )}
      {lines.map((l, i) => (
        <div
          key={i}
          className={l.who === 'me' ? 'notice' : 'p'}
          style={l.who === 'me' && hidden ? {} : undefined}
        >
          {l.who === 'me' && hidden ? '（已隐藏提问）' : l.text}
        </div>
      ))}
      {drafts.map((d) => {
        const amount = api.minor(d.data?.amount_minor as number | undefined)
        const missing = d.missing || []
        const kind = kindOf(d)
        const usable = cats.filter((c) => (kind === 'income' ? c.kind !== 'expense' : c.kind !== 'income'))
        const f = fill[d.id] || {}
        const cat =
          cats.find((c) => c.id === d.data?.category_id)?.name ||
          (d.data?.new_category as { name?: string } | undefined)?.name
        const account = book.accounts.find(
          (a) => index.accountId[a.name] && index.accountId[a.name] === d.data?.account_id,
        )?.name
        const splits = d.data?.splits as
          { member_id: string; share_minor: number; paid_minor: number }[] | undefined
        const me = splits?.find((m) => m.member_id === index.selfMemberId || m.member_id === index.selfId)
        const details = [
          d.origin === 'mcp' && 'MCP',
          cat,
          account,
          me && (me.paid_minor ? '我付款' : '对方付款'),
          me && '我承担 ' + money(api.minor(me.share_minor)),
        ]
          .filter(Boolean)
          .join(' · ')
        return (
          <div
            key={d.id}
            className="stack"
            style={{ borderTop: '1px solid var(--line, #eee)', paddingTop: 10 }}
          >
            <div className="between gap-3">
              <div className="grow">
                <b>
                  {api.draftOpen(d) && d.status === 'incomplete' ? '草稿待补齐' : '草稿待确认'} ·{' '}
                  {KIND_LABEL[kind] || kind} · {money(amount)}
                </b>
                <small className="block">
                  {d.data?.occurred_at ? fromApiTime(String(d.data.occurred_at)).slice(0, 16) : ''}
                  {d.data?.merchant || d.data?.note ? ' · ' + String(d.data?.merchant || d.data?.note) : ''}
                </small>
                {details && <small className="block">{details}</small>}
                {missing.length > 0 && (
                  <small className="block">缺：{missing.map((m) => MISSING_LABEL[m] || m).join('、')}</small>
                )}
              </div>
            </div>
            {missing.length > 0 && missing.every(canFillHere) && (
              <div className="flex gap-2">
                <select
                  aria-label="草稿账户"
                  value={f.account_id || ''}
                  onChange={(e) => setFill({ ...fill, [d.id]: { ...f, account_id: e.target.value } })}
                >
                  <option value="">选择账户</option>
                  {book.accounts.map((a) => (
                    <option key={a.name} value={index.accountId[a.name] || ''}>
                      {a.name}
                    </option>
                  ))}
                </select>
                <select
                  aria-label="草稿分类"
                  value={f.category_id || ''}
                  onChange={(e) => setFill({ ...fill, [d.id]: { ...f, category_id: e.target.value } })}
                >
                  <option value="">选择分类</option>
                  {usable.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
              </div>
            )}
            <div className="flex gap-2">
              <button
                className="primary"
                disabled={hidden || book.archived || !missing.every(canFillHere)}
                onClick={() => confirmOne(d)}
              >
                确认入账
              </button>
              <button className="link" onClick={() => discard(d)}>
                忽略
              </button>
            </div>
          </div>
        )
      })}
      {space.assistant && (
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            ask(q)
          }}
        >
          <input
            placeholder="问栗子，或说一句记账..."
            aria-label="对话输入"
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
          <button className="primary" aria-label="发送" disabled={busy}>
            <PaperPlaneRight size={19} />
          </button>
        </form>
      )}
    </section>
  )
}
