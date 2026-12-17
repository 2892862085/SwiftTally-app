import { useState } from 'react'
import { DownloadSimple, Funnel } from '@phosphor-icons/react'
import {
  active,
  cents,
  claimLeft,
  cost,
  days,
  fmt,
  id,
  income,
  invalidate,
  isBack,
  left,
  movement,
  pad,
  raw,
  saveEntry,
  sum,
  together,
  types,
  type Kind,
} from '@/lib/ledger'
import { useApp } from './context'
import { DaysList, Empty, EntryRow, Field, Form, Info, Modal, Segment } from './UI'
import { exportCsv } from './Csv'
export function Entries() {
  const { book, filters, open, report: r, month, money, hidden } = useApp()
  const [keyword, setKeyword] = useState(''),
    [cat, setCat] = useState(filters.category || ''),
    [account, setAccount] = useState(filters.account || ''),
    [kind, setKind] = useState(filters.type || '')
  const [min, setMin] = useState(''),
    [max, setMax] = useState(''),
    [source, setSource] = useState(''),
    [sort, setSort] = useState(false)
  const [view, setView] = useState('列表'),
    [day, setDay] = useState(filters.day || '')
  const [show, setShow] = useState(Boolean(cat || account || kind))
  const rows = r.rows.filter(
    (e) =>
      [e.title, e.category, e.tags, e.note, e.channel, e.id]
        .join(' ')
        .toLowerCase()
        .includes(keyword.trim().toLowerCase()) &&
      (!cat || e.category === cat) &&
      (!account || account === e.account || account === e.to) &&
      (!kind || e.kind === kind) &&
      (!min || e.amount >= Math.round(+min * 100)) &&
      (!max || e.amount <= Math.round(+max * 100)) &&
      (!source || (e.source || '手记') === source),
  )
  const visible = rows.filter((e) => !day.startsWith(month) || e.time.startsWith(day))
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
  const calendar = Array.from({ length: days(month) }, (_, i) => month + '-' + pad(i + 1))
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
      {view === '日历' && (
        <div className="calendar">
          {Array.from('一二三四五六日').map((d) => (
            <small key={d}>{d}</small>
          ))}
          {calendar.map((d, i) => {
            const entries = rows.filter((e) => e.time.startsWith(d)),
              v = sum(entries, cost),
              earned = sum(entries, income)
            const bill = r.bills.some((b) => b.due === d)
            return (
              <button
                key={d}
                style={!i ? { gridColumnStart: new Date(d).getUTCDay() || 7 } : {}}
                aria-pressed={day === d}
                onClick={() => setDay(day === d ? '' : d)}
              >
                {i + 1}
                {bill && <i />}
                <small>{hidden ? '' : v ? fmt(v, true) : earned ? '+' + fmt(earned, true) : ''}</small>
              </button>
            )
          })}
        </div>
      )}
      {day.startsWith(month) && (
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
            {[...visible]
              .sort((a, b) => b.amount - a.amount)
              .map((e) => (
                <EntryRow key={e.id} e={e} />
              ))}
          </div>
        ) : (
          <DaysList rows={visible} />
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
    </section>
  )
}
export function Detail({ id: entryId }: { id: string }) {
  const { book, now, open, close, money, update, hidden } = useApp()
  const e = book.entries.find((r) => r.id === entryId)!
  const [confirm, setConfirm] = useState(false)
  const remaining = left(book, e),
    shared = book.shared
  const linked = active(book).filter((x) => x.origin === e.id || e.origin === x.id)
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
  function approve(accept: boolean) {
    if (
      update(
        (b) => {
          const original = e.source?.startsWith('更正 ') ? e.source.slice(3) : undefined
          if (accept && original) saveEntry(b, { ...e, id: original, source: '手记', status: undefined })
          saveEntry(b, { ...e, status: accept && !original ? undefined : '已作废' })
        },
        accept ? '已确认入账' : '已取消',
        true,
      )
    )
      close()
  }
  const [refund, setRefund] = useState(false)
  if (refund)
    return (
      <Modal title="记录共同退款" onClose={() => setRefund(false)}>
        <Form
          submit="确认记录退款"
          onSave={(data) => {
            const amount = cents(String(data.get('amount')))
            const paid = data.get('receiver') === '我' ? amount : 0
            const time = String(data.get('date'))
            if (
              update(
                (b) =>
                  saveEntry(b, {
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
                  }),
                '已记录退款',
                true,
              )
            )
              close()
          }}
        >
          <small>
            原单 {e.title} · 最多可退 {money(remaining)}。应担按原单比例冲回，已确认的历史结算不变。
          </small>
          <Field title="退款金额">
            <input name="amount" inputMode="decimal" required defaultValue={raw(remaining)} />
          </Field>
          <Field title="实际收到退款的人">
            <select name="receiver" defaultValue={e.paid ? '我' : '阿遥'}>
              <option>我</option>
              <option>阿遥</option>
            </select>
          </Field>
          <Field title="到账时间">
            <input name="date" type="datetime-local" required defaultValue={now} min={e.time} max={now} />
          </Field>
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
          {shared ? (
            <>
              <Info label={isBack(e) ? '我收到退款' : '我实付'}>{money(e.paid!)}</Info>
              <Info label={isBack(e) ? '我的应担冲回' : '我承担'}>{money(e.share!)}</Info>
              <Info label="阿遥承担">{money(e.amount - e.share!)}</Info>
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
        {linked.map((x) => (
          <button key={x.id} className="link" onClick={() => open({ kind: 'detail', id: x.id })}>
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
                    onClick={() => {
                      if (update((b) => saveEntry(b, v), '已恢复第 ' + (i + 1) + ' 版', true)) close()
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
            <>
              {e.status === '待确认' && (
                <p className="notice">等待阿遥核对。本机仅模拟对方确认，不会向外发送。</p>
              )}
              <button
                className="primary"
                disabled={e.status === '待发生' && e.time > now}
                onClick={() => approve(true)}
              >
                {e.status === '待确认' ? '模拟阿遥确认' : '确认已发生'}
              </button>
              <button className="soft" onClick={() => approve(false)}>
                取消待办
              </button>
            </>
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
                    onClick={() => {
                      if (
                        update((b) => {
                          b.templates.push({
                            title: e.title,
                            category: e.category,
                            account: e.account,
                            to: e.to,
                            amount: e.amount,
                            kind: e.kind,
                            id: id(),
                            time: now,
                          })
                        }, '已加入常用模板')
                      )
                        close()
                    }}
                  >
                    存为模板
                  </button>
                )}
                {shared && (
                  <button
                    className="soft"
                    onClick={() => {
                      if (
                        update((b) => {
                          saveEntry(b, { ...e, disputed: !e.disputed })
                          invalidate(b)
                        }, '已更新异议状态')
                      )
                        close()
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
                      onClick={() => {
                        if (update((b) => saveEntry(b, { ...e, status: '已作废' }), '已作废', true)) close()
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
