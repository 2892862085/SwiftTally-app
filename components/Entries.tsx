import { useEffect, useMemo, useRef, useState } from 'react'
import { DownloadSimple, Funnel } from '@phosphor-icons/react'
import {
  cents,
  claimLeft,
  cost,
  dailyTotals,
  id,
  income,
  isBack,
  left,
  movement,
  raw,
  sum,
  together,
  types,
  type Kind,
  type Entry,
} from '@/lib/ledger'
import { CalendarDays, DateField, DayAmounts } from './Calendar'
import { useApp } from './context'
import { DaysList, Empty, EntryRow, Field, Form, Info, Modal, Segment } from './UI'
import { exportCsv } from './Csv'
import * as api from '@/lib/api'
import { postItem, restoreItem, voidItem, readHistory } from '@/lib/remote'
export function Entries() {
  const { book, filters, open, report: r, month, setMonth, money, hidden, go } = useApp()
  const [keyword, setKeyword] = useState(''),
    [cat, setCat] = useState(filters.category || ''),
    [account, setAccount] = useState(filters.account || ''),
    [kind, setKind] = useState(filters.type || '')
  const [min, setMin] = useState(''),
    [max, setMax] = useState(''),
    [source, setSource] = useState(''),
    [sort, setSort] = useState(false)
  const [view, setView] = useState('列表'),
    [selectedDay, setDay] = useState(filters.day || '')
  const day = selectedDay.startsWith(month) ? selectedDay : ''
  const [show, setShow] = useState(Boolean(cat || account || kind))
  const search = keyword.trim().toLowerCase()
  const rows = useMemo(
    () =>
      r.rows.filter(
        (e) =>
          (!search ||
            [e.title, e.category, e.tags, e.note, e.channel, e.id]
              .join(' ')
              .toLowerCase()
              .includes(search)) &&
          (!cat || e.category === cat) &&
          (!account || account === e.account || account === e.to) &&
          (!kind || e.kind === kind) &&
          (!min || e.amount >= Math.round(+min * 100)) &&
          (!max || e.amount <= Math.round(+max * 100)) &&
          (!source || (e.source || '手记') === source),
      ),
    [r.rows, search, cat, account, kind, min, max, source],
  )
  const visible = useMemo(() => (day ? rows.filter((e) => e.time.startsWith(day)) : rows), [rows, day])
  const ordered = useMemo(
    () => (sort ? [...visible].sort((a, b) => b.amount - a.amount) : visible),
    [sort, visible],
  )
  const pageSize = 100
  const [page, setPage] = useState(0)
  useEffect(() => setPage(0), [month, day, search, cat, account, kind, min, max, source, sort])
  const pages = Math.ceil(visible.length / pageSize)
  const current = Math.max(0, Math.min(page, pages - 1))
  const start = current * pageSize
  const byDay = useMemo(() => dailyTotals(view === '日历' ? rows : []), [rows, view])
  function clear() {
    setKeyword('')
    setCat('')
    setAccount('')
    setKind('')
    setMin('')
    setMax('')
    setSource('')
    setDay('')
    setSort(false)
  }
  return (
    <section className="card stack">
      <div className="between">
        <h2>流水明细</h2>
        <div className="flex gap-2">
          {!book.shared && (
            <button className="link" onClick={() => open({ kind: 'import' })}>
              导入
            </button>
          )}
          <button
            className="link"
            disabled={!visible.length || hidden}
            onClick={() => exportCsv(visible, book.shared)}
          >
            <DownloadSimple />
            导出
          </button>
        </div>
      </div>
      <div className="flex gap-2">
        <input
          aria-label="搜索流水"
          placeholder="搜索商户、分类、备注或标签"
          value={keyword}
          onChange={(e) => setKeyword(e.target.value)}
        />
        <button className="soft shrink-0" aria-expanded={show} onClick={() => setShow(!show)}>
          <Funnel />
          筛选
        </button>
      </div>
      {show && (
        <div className="grid grid-cols-2 gap-3">
          {[
            [kind, setKind, '全部类型', types],
            [cat, setCat, '全部分类', Array.from(new Set(r.rows.map((e) => e.category).filter(Boolean)))],
            [source, setSource, '全部来源', Array.from(new Set(r.rows.map((e) => e.source || '手记')))],
            [account, setAccount, '全部账户', book.accounts.map((a) => a.name)],
          ]
            .slice(0, book.shared ? 3 : 4)
            .map(([value, setter, title, options]) => (
              <select
                key={String(title)}
                aria-label={String(title)}
                value={String(value)}
                onChange={(e) => (setter as (v: string) => void)(e.target.value)}
              >
                <option value="">{String(title)}</option>
                {(options as string[]).map((o) => (
                  <option key={o}>{o}</option>
                ))}
              </select>
            ))}
          <input
            type="number"
            min="0"
            placeholder="最低金额"
            aria-label="最低金额"
            value={min}
            onChange={(e) => setMin(e.target.value)}
          />
          <input
            type="number"
            min="0"
            placeholder="最高金额"
            aria-label="最高金额"
            value={max}
            onChange={(e) => setMax(e.target.value)}
          />
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={sort} onChange={() => setSort(!sort)} />
            按金额降序
          </label>
          <button className="link" onClick={clear}>
            清除条件
          </button>
        </div>
      )}
      <Segment values={['列表', '日历']} current={view} choose={setView} />
      {book.shared && (
        <button className="link" onClick={() => go('calendar', { day })}>
          打开情侣日历 · 节日与计划
        </button>
      )}
      {view === '日历' && (
        <CalendarDays
          month={month}
          changeMonth={setMonth}
          showMonths={() => open({ kind: 'month' })}
          selected={day}
          select={(d) => setDay(day === d ? '' : d)}
          detail={(d) => {
            const bill = r.bills.some((b) => b.due === d)
            return (
              <>
                {bill && <i className="dueDot" aria-label="待缴账单" role="img" />}
                <DayAmounts totals={byDay.get(d)} />
              </>
            )
          }}
        />
      )}
      {day && (
        <button className="link" onClick={() => setDay('')}>
          {day} · 查看整月
        </button>
      )}
      {r.bills
        .filter((b) => b.due === day)
        .map((b) => (
          <button key={b.key} className="soft" onClick={() => open({ kind: 'bill', bill: b })}>
            {b.name} 待缴 {money(b.left)}
          </button>
        ))}
      <small>
        共 {visible.length} 笔　净支出 {money(sum(visible, cost))}　收入 {money(sum(visible, income))}
      </small>
      {visible.length ? (
        sort ? (
          <div>
            {ordered.slice(start, start + pageSize).map((e) => (
              <EntryRow key={e.id} e={e} />
            ))}
          </div>
        ) : (
          <DaysList rows={visible} start={start} limit={pageSize} />
        )
      ) : (
        <Empty
          title={day ? '这天还没有记录' : '没有符合条件的流水'}
          action={r.rows.length ? '清除条件' : '记第一笔'}
          onClick={() =>
            r.rows.length ? clear() : open({ kind: 'new', draft: day ? { time: day + 'T12:00' } : undefined })
          }
        />
      )}
      {pages > 1 && (
        <div className="between">
          <button
            className="soft"
            disabled={!current}
            onClick={() => {
              setPage(current - 1)
              window.scrollTo(0, 0)
            }}
          >
            上一页
          </button>
          <small>
            第 {current + 1} / {pages} 页
          </small>
          <button
            className="soft"
            disabled={current + 1 >= pages}
            onClick={() => {
              setPage(current + 1)
              window.scrollTo(0, 0)
            }}
          >
            下一页
          </button>
        </div>
      )}
    </section>
  )
}
export function Detail({ id: entryId }: { id: string }) {
  const { book, now, open, close, money, hidden, index, act, setMonth } = useApp()
  const [related, setRelated] = useState<Entry[] | null>()
  useEffect(() => {
    const controller = new AbortController()
    readHistory(index, entryId, controller.signal)
      .then((rows) => {
        if (!controller.signal.aborted) setRelated(rows.filter((e) => !e.status && e.id !== entryId))
      })
      .catch(() => {
        if (!controller.signal.aborted) setRelated(null)
      })
    return () => controller.abort()
  }, [index, entryId])
  const found = book.entries.find((r) => r.id === entryId)
  const [confirm, setConfirm] = useState(false)
  const [refund, setRefund] = useState(false)
  const refundIntent = useRef<{ payload: string; key: string } | null>(null)
  // 流水可能刚被作废或移到别的账本，此时本地已查不到，提示后关闭而不是崩溃
  if (!found) {
    return (
      <Modal title="流水详情">
        <p className="notice">这笔流水已不在当前账本，可能已作废或被移除。</p>
        <button className="primary" onClick={close}>
          关闭
        </button>
      </Modal>
    )
  }
  const e = found
  const linked = related ?? book.entries.filter((x) => !x.status && (x.origin === e.id || e.origin === x.id))
  const remaining = left({ ...book, entries: linked }, e),
    shared = book.shared
  function back(kind: Kind) {
    open({
      kind: 'new',
      draft: {
        kind,
        origin: e.id,
        title: e.title + kind,
        category: e.category,
        account: e.account,
        goal: e.goal,
        amount: kind === '报销回款' ? claimLeft(book, e) : remaining,
      },
    })
  }
  if (refund)
    return (
      <Modal title="记录共同退款" onClose={() => setRefund(false)}>
        <Form
          submit="确认记录退款"
          onSave={async (data) => {
            const amount = cents(String(data.get('amount')))
            const paid = data.get('receiver') === '我' ? amount : 0
            const time = String(data.get('date'))
            const payload = JSON.stringify([e.id, amount, paid, time, index.entryVersion[e.id]])
            if (refundIntent.current?.payload !== payload)
              refundIntent.current = { payload, key: api.newIdempotencyKey() }
            const { key } = refundIntent.current

            const ok = await act(
              () =>
                postItem(
                  index,
                  {
                    id: id(),
                    kind: '退款',
                    amount,
                    account: '',
                    category: e.category,
                    title: e.title + '退款',
                    origin: e.id,
                    time,
                    paid,
                    source: '手记',
                  },
                  { key },
                ),
              '已记录退款',
            )
            if (ok) close()
          }}
        >
          <small>
            原单 {e.title} · 最多可退 {money(remaining)}。应担按原单比例冲回，已确认的历史结算不变。
          </small>
          <Field title="退款金额">
            <input name="amount" inputMode="decimal" required defaultValue={raw(remaining)} />
          </Field>
          <Field title="实际收到退款的人">
            <select name="receiver" defaultValue={e.paid ? '我' : '对方'}>
              <option>我</option>
              <option>对方</option>
            </select>
          </Field>
          <DateField label="到账时间" withTime name="date" defaultValue={now} min={e.time} max={now} />
        </Form>
      </Modal>
    )
  return (
    <Modal title="流水详情">
      <div className="stack">
        <div className="text-center">
          <h2>{e.title}</h2>
          <strong className="text-3xl block my-2">{money(e.amount)}</strong>
          <small>
            {e.kind} · {e.time.replace('T', ' ')} · {e.status || '已记账'}
          </small>
        </div>
        <div className="card">
          <Info label="账本">{book.name}</Info>
          {e.category && <Info label="分类">{e.category}</Info>}
          {shared && e.kind === '收入' ? (
            <Info label="共同收入">{money(e.amount)} · 不参与分摊</Info>
          ) : shared && (e.paid === undefined || e.share === undefined) ? (
            <small>这笔历史流水未记录分摊明细。</small>
          ) : shared ? (
            <>
              <Info label={isBack(e) ? '我收到退款' : '我实付'}>{money(e.paid!)}</Info>
              <Info label={isBack(e) ? '我的应担冲回' : '我承担'}>{money(e.share!)}</Info>
              <Info label={isBack(e) ? '对方的应担冲回' : '对方承担'}>{money(e.amount - e.share!)}</Info>
              <Info label={together(book).net >= 0 ? '整本应收' : '整本应付'}>
                {money(Math.abs(together(book).net))}
              </Info>
            </>
          ) : (
            <>
              <Info label={e.account}>{money(movement(e, e.account))}</Info>
              {e.to && <Info label={e.to}>{money(e.amount)}</Info>}
              {e.channel && <Info label="支付渠道">{e.channel}</Info>}
              {e.tags && <Info label="标签">{e.tags}</Info>}
              {e.note && <Info label="备注">{e.note}</Info>}
            </>
          )}
          <Info label={e.status ? '预计净支出变动' : '净支出变动'}>{money(cost(e))}</Info>
          {e.goal && <Info label="目标">{book.goals.find((g) => g.id === e.goal)?.name}</Info>}
          {e.kind === '支出' && <Info label="剩余可退">{money(remaining)}</Info>}
          {!!e.claim && <Info label="报销待收">{money(claimLeft(book, e))}</Info>}
          {['借出', '借入'].includes(e.kind) && (
            <Info label={e.kind === '借出' ? '尚未收回' : '尚未归还'}>{money(remaining)}</Info>
          )}
          <small className="block mt-2 break-all">
            流水编号 {e.id} · {e.source || '手记'}
          </small>
        </div>
        {related === null && <small>跨月关联流水暂时无法读取</small>}
        {linked.map((x) => (
          <button
            key={x.id}
            className="link"
            onClick={() => {
              setMonth(x.time.slice(0, 7))
              open({ kind: 'detail', id: x.id })
            }}
          >
            关联 · {x.title} {money(x.amount)}
          </button>
        ))}
        {!!e.history?.length && (
          <details>
            <summary>历史版本（{e.history.length}）</summary>
            {e.history.map((v, i) => (
              <div key={i}>
                <Info label={v.time.replace('T', ' ')}>
                  {v.title} {money(v.amount)}
                </Info>
                {!shared && !v.status && (
                  <button
                    className="link"
                    onClick={async () => {
                      const revision = Number((v as { version?: number }).version ?? i + 1)
                      if (
                        await act(
                          () => restoreItem(index, e.id, revision, '恢复历史版本'),
                          '已恢复第 ' + (i + 1) + ' 版',
                        )
                      )
                        close()
                    }}
                  >
                    恢复第 {i + 1} 版
                  </button>
                )}
              </div>
            ))}
          </details>
        )}
        {!book.archived &&
          !hidden &&
          (e.status ? (
            <p className="notice">{e.status === '已作废' ? '这笔流水已作废。' : '请在消息中心处理待办。'}</p>
          ) : (
            <>
              <div className="grid grid-cols-2 gap-2">
                {!isBack(e) || !shared ? (
                  <button className="soft" onClick={() => open({ kind: 'new', edit: e })}>
                    {shared ? '提出更正' : '更正'}
                  </button>
                ) : null}
                {!e.origin && (
                  <button
                    className="soft"
                    onClick={() =>
                      open({
                        kind: 'new',
                        draft: {
                          title: e.title,
                          category: e.category,
                          account: e.account,
                          to: e.to,
                          amount: e.amount,
                          kind: e.kind,
                        },
                      })
                    }
                  >
                    复制一笔
                  </button>
                )}
                {e.kind === '支出' && remaining > 0 && (
                  <button
                    className="soft"
                    onClick={() => {
                      if (shared) setRefund(true)
                      else back('退款')
                    }}
                  >
                    退款
                  </button>
                )}
                {claimLeft(book, e) > 0 && (
                  <button className="soft" onClick={() => back('报销回款')}>
                    报销回款
                  </button>
                )}
                {['借出', '借入'].includes(e.kind) && remaining > 0 && (
                  <button className="soft" onClick={() => back(e.kind === '借出' ? '收回' : '归还')}>
                    记录还款
                  </button>
                )}
                {!shared && !e.origin && (
                  <button
                    className="soft"
                    onClick={async () => {
                      const categoryId = index.categoryId[e.category]
                      if (!categoryId) return
                      const ok = await act(
                        () =>
                          api.entries.createTemplate(index.bookId, {
                            name: e.title || e.category || '模板',
                            kind: e.kind === '收入' ? 'income' : 'expense',
                            category_id: categoryId,
                            account_id: e.account ? index.accountId[e.account] : undefined,
                            amount_minor: e.amount || undefined,
                          }),
                        '已加入常用模板',
                      )
                      if (ok) close()
                    }}
                  >
                    存为模板
                  </button>
                )}
                {shared && (
                  <button
                    className="soft"
                    onClick={async () => {
                      const version = index.entryVersion[e.id] ?? 1
                      const ok = await act(
                        () =>
                          e.disputed
                            ? api.shared.resolveDispute(index.bookId, e.id, version)
                            : api.shared.raiseDispute(index.bookId, e.id, '对金额或分摊有异议', version),
                        e.disputed ? '已解除异议' : '已标记异议',
                      )
                      if (ok) close()
                    }}
                  >
                    {e.disputed ? '解除异议' : '标记异议'}
                  </button>
                )}
              </div>
              {!shared &&
                (confirm ? (
                  <div className="notice">
                    作废后将冲回余额、预算和目标的相关变动。
                    <button
                      className="danger block"
                      onClick={async () => {
                        if (await act(() => voidItem(index, e.id, '用户作废'), '已作废')) close()
                      }}
                    >
                      确认作废
                    </button>
                  </div>
                ) : (
                  <button className="danger" onClick={() => setConfirm(true)}>
                    作废流水
                  </button>
                ))}
            </>
          ))}
      </div>
    </Modal>
  )
}
