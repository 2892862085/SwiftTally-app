import { useState, useRef, useEffect } from 'react'
import { Backspace, CaretDown, Check, Heart, Info as InfoIcon } from '@phosphor-icons/react'
import {
  calculate,
  cents,
  id,
  isBack,
  monthOf,
  raw,
  reserve,
  split,
  transfer,
  type Entry,
  type Item,
  type Kind,
} from '@/lib/ledger'
import { draftKey, useApp } from './context'
import { CategoryIcon, categoryNames } from './CategoryIcon'
import { DateField } from './Calendar'
import { Cat } from './Art'
import { Field, Info, Modal, Segment } from './UI'
import * as api from '@/lib/api'
import { postItem, reviseItem } from '@/lib/remote'

export function EntryEditor({
  draft,
  edit,
  review = false,
}: {
  draft?: Partial<Item>
  edit?: Entry
  review?: boolean
}) {
  const { book, user, now, close, notify, open, setMonth, money, index, act } = useApp()
  const cacheKey = draftKey(user.id, index.bookId)
  const [cached] = useState(() =>
    !draft && !edit ? JSON.parse(sessionStorage.getItem(cacheKey) || 'null') : null,
  )
  const base = edit || draft || cached?.entry
  const [entry, setEntry] = useState<Item>(() => ({
    id: id(),
    kind: '支出',
    time: now,
    category: categoryNames(index.categories)[0] || '',
    account: book.accounts[0]?.name || '',
    title: '',
    source: '手记',
    amount: 0,
    ...base,
  }))
  const [text, setText] = useState<string>(cached?.text ?? (entry.amount ? raw(entry.amount) : ''))
  const [continuous, setContinuous] = useState(false),
    [more, setMore] = useState(!!base?.note || !!base?.tags || !!base?.claim || !!base?.goal)
  const [check, setCheck] = useState(book.shared && entry.kind === '支出' && review)
  const [expanded, setExpanded] = useState(false),
    [error, setError] = useState(''),
    [saved, setSaved] = useState('')
  const [payer, setPayer] = useState(
    !edit || entry.paid === entry.amount ? '我' : !entry.paid ? '对方' : '双方',
  )
  const [style, setStyle] = useState(edit && book.shared ? '指定金额' : '平摊')
  const [percent, setPercent] = useState('50'),
    [paid, setPaid] = useState(raw(entry.paid || 0))
  const [mine, setMine] = useState(raw(entry.share || 0)),
    [other, setOther] = useState(raw(entry.amount - (entry.share || 0)))
  const [use, setUse] = useState(entry.use ? raw(Math.abs(entry.use)) : ''),
    [claim, setClaim] = useState(entry.claim ? raw(entry.claim) : '')
  const input = useRef<HTMLInputElement>(null),
    lock = useRef(false)
  const kind = entry.kind,
    linked = !!entry.origin,
    moving = transfer(kind)
  const ordinary = kind === '支出' || kind === '收入'
  const splitCost = book.shared && kind === '支出'
  const categories = categoryNames(index.categories, kind === '收入')
  const [typing, setTyping] = useState(false)
  const categoryIcon = (name: string) =>
    index.categories.find((c) => c.kind === (kind === '收入' ? 'income' : 'expense') && c.name === name)?.icon
  const goal = book.goals.find((g) => g.id === entry.goal)
  const set = (part: Partial<Item>) => setEntry((e) => ({ ...e, ...part }))
  function changeKind(k: Kind) {
    set({
      kind: k,
      category: k === '收入' || k === '支出' ? categoryNames(index.categories, k === '收入')[0] || '' : '',
      to: transfer(k)
        ? book.accounts.find((a) => a.name !== entry.account && (k !== '还款' || a.kind === '信用卡'))?.name
        : undefined,
      goal: undefined,
    })
    setUse('')
    setClaim('')
    setExpanded(false)
    setTyping(false)
  }
  // 会话失效会立即卸载编辑器，不能等关闭弹窗才保存输入。
  useEffect(() => {
    if (edit || draft) return
    if (text || entry.title || entry.note) sessionStorage.setItem(cacheKey, JSON.stringify({ entry, text }))
    else sessionStorage.removeItem(cacheKey)
  }, [cacheKey, draft, edit, entry, text])

  function leave() {
    if (!edit && !draft && (text || entry.title || entry.note)) notify(book.name + ' · 草稿已暂存本页')
    close()
  }
  let amount = 0,
    paidMinor = 0,
    myShare = 0,
    issue = ''
  try {
    amount = calculate(text)
    if (splitCost) {
      paidMinor = payer === '我' ? amount : payer === '对方' ? 0 : cents(paid, true)
      if (paidMinor > amount) throw Error('实付超过总额')
      if (style === '平摊') myShare = split(amount, 1, 2, paidMinor > 0)
      else if (style === '按比例') myShare = split(amount, cents(percent, true), 10000, paidMinor > 0)
      else {
        myShare = cents(mine, true)
        if (myShare + cents(other, true) !== amount) throw Error('两人应担合计须等于总额')
      }
    }
  } catch (err) {
    issue = (err as Error).message
  }
  function key(v: string) {
    setError('')
    setSaved('')
    if (v === '删除') setText((t) => t.slice(0, -1))
    else if (v === '=') {
      if (!amount) setError(issue)
      else setText(raw(amount))
    } else setText((t) => (t + v).slice(0, 42))
    input.current?.focus({ preventScroll: true })
  }
  const intent = useRef<{ data: string; key: string } | null>(null)
  async function save() {
    if (lock.current) return
    setError('')
    if (ordinary && !entry.category.trim()) {
      setError('请选择或输入分类')
      return
    }
    if (!amount || (issue && check)) {
      setError(issue || '请输入金额')
      return
    }
    if ((book.shared || entry.planner) && entry.time > now) {
      setError(
        book.shared ? '请在实际收付后记账，未来的约会可以先加入日历计划' : '请在实际到账或付款后再记账',
      )
      return
    }
    if (splitCost && !index.partnerId) {
      setError('请先完成情侣配对，再记录需要分摊的支出')
      return
    }
    if (splitCost && !check) {
      setCheck(true)
      return
    }
    try {
      const row: Item = {
        ...entry,
        amount,
        title: entry.title.trim() || entry.category || kind,
        claim: kind === '支出' && claim ? cents(claim) : undefined,
        use: goal && use ? (isBack(entry) ? -1 : 1) * cents(use) : undefined,
        status: entry.time > now ? '待发生' : undefined,
      }
      if (splitCost) {
        row.paid = paidMinor
        row.share = myShare
      }
      const message = row.status
        ? row.status === '待发生'
          ? '已加入待办'
          : '已提交，等待对方确认'
        : edit
          ? '已保存更正'
          : row.title + ' ' + money(amount, true) + ' 已记入' + book.name
      lock.current = true
      const data = JSON.stringify(row)
      if (intent.current?.data !== data) intent.current = { data, key: api.newIdempotencyKey() }
      const requestKey = intent.current.key

      // 远端：财务计算与入账都在 Go 账务服务完成
      const ok = await act(async () => {
        if (edit) {
          const out = await reviseItem(index, edit.id, row, '用户更正', requestKey)
          return out.approval ? '已提交，等待对方确认' : '已保存更正'
        }
        const out = await postItem(index, row, {
          // 同一次保存意图重试时复用同一幂等键，避免重复扣款
          key: requestKey,
          goalAmount: row.use ? Math.abs(row.use) : undefined,
        })
        if (out.approval) return '已提交，等待对方确认'
        // 这笔是「记录实际缴费」：入账后把流水关联到本期账单，销掉对应待缴额
        if (row.bill && out.receipt?.id) {
          const occId = index.occurrenceId[row.bill]
          if (occId) {
            try {
              await api.planning.matchOccurrence(
                index.bookId,
                occId,
                { entry_id: out.receipt.id, amount_minor: row.amount },
                index.occurrenceVersion[row.bill] ?? 1,
              )
            } catch {
              // 入账已成功，关联失败时保留流水，之后可在账单详情里手动关联
            }
          }
        }
        if (out.receipt?.category_created) return message + '，已添加分类「' + row.category + '」'
        return message
      }, message)
      if (!ok) {
        lock.current = false
        return
      }
      if (!edit && !draft) sessionStorage.removeItem(cacheKey)
      if (!row.status && !row.planner) setMonth(monthOf(row.time))
      if (continuous && !book.shared && !linked && !edit) {
        intent.current = null
        setEntry({
          kind,
          id: id(),
          time: entry.time,
          account: entry.account,
          category: entry.category,
          title: '',
          to: entry.to,
          amount: 0,
        })
        setText('')
        setUse('')
        setClaim('')
        setSaved(message)
        setMore(false)
        setTimeout(() => {
          lock.current = false
        }, 350)
      } else {
        close()
      }
    } catch (err) {
      lock.current = false
      setError((err as Error).message)
    }
  }
  const err = error && (
    <p className="error" role="alert">
      {error}
    </p>
  )
  if (check)
    return (
      <Modal title="核对共同支出" onClose={() => setCheck(false)}>
        <div className="stack split">
          <div className="mx-auto chip">
            <Heart />
            {book.name} · 共同可见
          </div>
          <button className="text-center" onClick={() => setCheck(false)}>
            <strong className="text-4xl block mb-2 money">{money(amount)}</strong>
            <small>
              {entry.title || kind} / {entry.category} / {entry.time.replace('T', ' ')}
            </small>
          </button>
          <div className="divider" />
          <div className="between">
            <h3>谁付的钱</h3>
            <button className="link" onClick={() => setPayer('双方')}>
              两人都付了？
            </button>
          </div>
          <div className="grid grid-cols-2 gap-3">
            {['我', '对方'].map((name, i) => (
              <button
                className="choice"
                key={name}
                aria-pressed={payer === name}
                onClick={() => setPayer(name)}
              >
                <Cat gray={!!i} className="w-10" />
                {name}
                {payer === name && <Check className="ml-auto" />}
              </button>
            ))}
          </div>
          {payer === '双方' && (
            <div className="grid grid-cols-2 gap-3">
              <Field title="我实付">
                <input inputMode="decimal" value={paid} onChange={(e) => setPaid(e.target.value)} />
              </Field>
              <Field title="对方实付">
                <input readOnly value={money(amount - paidMinor)} />
              </Field>
            </div>
          )}
          <h3>怎么分</h3>
          <Segment values={['平摊', '按比例', '指定金额']} current={style} choose={setStyle} />
          {style === '按比例' && (
            <div className="grid grid-cols-2 gap-3">
              {[0, 1].map((i) => (
                <Field key={i} title={i ? '对方 (%)' : '我 (%)'}>
                  <input
                    type="number"
                    min="0"
                    max="100"
                    step="0.01"
                    value={i ? +(100 - Number(percent)).toFixed(2) : percent}
                    onChange={(e) =>
                      setPercent(i ? String(+(100 - Number(e.target.value)).toFixed(2)) : e.target.value)
                    }
                  />
                </Field>
              ))}
            </div>
          )}
          {style === '指定金额' && (
            <div className="grid grid-cols-2 gap-3">
              <Field title="我承担">
                <input value={mine} inputMode="decimal" onChange={(e) => setMine(e.target.value)} />
              </Field>
              <Field title="对方承担">
                <input value={other} inputMode="decimal" onChange={(e) => setOther(e.target.value)} />
              </Field>
              <button
                className="link col-span-2"
                onClick={() => {
                  try {
                    setOther(raw(Math.max(0, amount - cents(mine, true))))
                  } catch {
                    setError('请检查我的应担')
                  }
                }}
              >
                一键补给另一方
              </button>
            </div>
          )}
          {issue ? (
            <p className="error">{issue}</p>
          ) : (
            <div className="card">
              <Info label="我承担">{money(myShare)}</Info>
              <Info label="对方承担">{money(amount - myShare)}</Info>
              <div className="divider my-2" />
              <div className="between text-green font-bold">
                <span>记账后，我{paidMinor >= myShare ? '应收' : '应付'}</span>
                {money(Math.abs(paidMinor - myShare))}
              </div>
            </div>
          )}
          <details>
            <summary>
              <InfoIcon /> 对方可见分摊明细，个人账户保持私密。
            </summary>
            <p>共享日期、金额、分类、公开用途、双方实付与应担。私人备注仅自己可见。</p>
          </details>
          {err}
          <button className="primary" disabled={!!issue} onClick={save}>
            {edit ? '确认更正共同支出' : '确认记入情侣本'}
          </button>
        </div>
      </Modal>
    )
  return (
    <Modal
      title={edit ? '更正流水' : book.name}
      onClose={leave}
      action={
        !edit && !linked && !book.shared && !entry.planner ? (
          <button
            className={'link ' + (!continuous ? 'text-muted' : '')}
            onClick={() => setContinuous(!continuous)}
          >
            {continuous && <Check />}连续记
          </button>
        ) : (
          <small>{book.shared ? '共同可见' : kind}</small>
        )
      }
    >
      <div className="editor stack">
        {cached && !saved && <small>已恢复「{book.name}」未完成的草稿</small>}
        {!linked && !entry.bill && !entry.planner && !edit && book.shared ? (
          <Segment values={['支出', '收入']} current={kind} choose={(v) => changeKind(v as Kind)} />
        ) : !linked && !entry.bill && !entry.planner && !book.shared && !edit ? (
          <>
            <Segment
              values={['支出', '收入', '转账', '还款']}
              current={kind}
              choose={(v) => changeKind(v as Kind)}
            />
            <div className="flex gap-4">
              {(['借出', '借入'] as Kind[]).map((k) => (
                <button className={kind === k ? 'link' : 'minor'} key={k} onClick={() => changeKind(k)}>
                  {k}
                </button>
              ))}
              <button className="minor ml-auto" onClick={() => open({ kind: 'templates' })}>
                常用模板
              </button>
            </div>
          </>
        ) : (
          <div className="between">
            <b>
              {book.name} · {kind}
            </b>
            <small>{book.shared ? '共同可见' : '仅自己可见'}</small>
          </div>
        )}
        {book.shared && kind === '收入' && <small>共同收入双方可见，不计入垫付、分摊或个人账户。</small>}
        {entry.planner && <small>确认后将关联这笔真实流水，请核对金额与收付时间。</small>}
        <label className="amountInput">
          <span>金额</span>
          <b>¥</b>
          <input
            ref={input}
            aria-label="金额"
            placeholder="0.00"
            inputMode="none"
            value={text}
            maxLength={42}
            onChange={(e) => {
              setText(e.target.value)
              setError('')
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') save()
            }}
          />
        </label>
        {edit && (
          <small>
            原金额 {money(edit.amount)} · {edit.time.slice(0, 10)}，保存后保留历史版本。
          </small>
        )}
        {ordinary && (
          <>
            <div className="categories">
              {(expanded ? categories : categories.slice(0, 4)).map((c) => (
                <button
                  className={!expanded && c === categories[3] ? 'fourth' : ''}
                  key={c}
                  aria-pressed={entry.category === c}
                  onClick={() => {
                    set({ category: c })
                    setTyping(false)
                  }}
                >
                  <CategoryIcon value={categoryIcon(c)} />
                  <span className="truncate w-full">{c}</span>
                </button>
              ))}
              <button aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
                <span className="mark">
                  <CaretDown size={17} />
                </span>
                {expanded
                  ? '收起'
                  : !entry.category || categories.slice(0, 4).includes(entry.category)
                    ? '更多'
                    : entry.category}
              </button>
            </div>
            {expanded && (
              <div className="flex items-center gap-2">
                <CategoryIcon value={categoryIcon(entry.category)} />
                <input
                  aria-label="输入新分类"
                  maxLength={24}
                  placeholder="输入新分类，保存后可复用"
                  value={typing ? entry.category : ''}
                  onChange={(e) => {
                    setTyping(true)
                    set({ category: e.target.value })
                  }}
                  onBlur={() => {
                    if (typing) set({ category: entry.category.trim() })
                  }}
                />
              </div>
            )}
          </>
        )}
        <div className={book.shared ? '' : 'grid grid-cols-[2fr_3fr] gap-2'}>
          {!book.shared && (
            <select
              aria-label={moving ? '转出账户' : '账户'}
              value={entry.account}
              onChange={(e) => set({ account: e.target.value })}
            >
              {book.accounts.map((a) => (
                <option key={a.name}>{a.name}</option>
              ))}
            </select>
          )}
          <DateField
            label="发生时间"
            compact
            withTime
            max={book.shared || entry.planner ? now : undefined}
            value={entry.time}
            onChange={(time) => set({ time })}
          />
        </div>
        {moving && (
          <Field title="转入账户">
            <select value={entry.to || ''} onChange={(e) => set({ to: e.target.value })}>
              <option value="">请选择转入账户</option>
              {book.accounts
                .filter((a) => a.name !== entry.account)
                .map((a) => (
                  <option key={a.name}>{a.name}</option>
                ))}
            </select>
          </Field>
        )}
        <div className="flex gap-2">
          <input
            aria-label="用途"
            placeholder={book.shared ? '公开用途，如晚饭' : '商户或用途（选填）'}
            value={entry.title}
            onChange={(e) => set({ title: e.target.value })}
          />
          {(!book.shared || splitCost) && (
            <button aria-expanded={more} onClick={() => setMore(!more)} className="link shrink-0">
              {more ? '收起' : book.shared ? '关联目标' : '更多信息'}
              <CaretDown />
            </button>
          )}
        </div>
        {more && (
          <>
            {!book.shared && (
              <>
                <input
                  aria-label="备注"
                  placeholder="备注"
                  value={entry.note || ''}
                  onChange={(e) => set({ note: e.target.value })}
                />
                <div className="grid grid-cols-2 gap-2">
                  <input
                    placeholder="标签，逗号分隔"
                    aria-label="标签"
                    value={entry.tags || ''}
                    onChange={(e) => set({ tags: e.target.value })}
                  />
                  <input
                    placeholder="支付渠道"
                    aria-label="支付渠道"
                    value={entry.channel || ''}
                    onChange={(e) => set({ channel: e.target.value })}
                  />
                </div>
                {kind === '支出' && (
                  <input
                    inputMode="decimal"
                    aria-label="可报销金额"
                    placeholder="可报销金额（选填）"
                    value={claim}
                    onChange={(e) => setClaim(e.target.value)}
                  />
                )}
              </>
            )}
            {kind === '支出' && (
              <select
                value={entry.goal || ''}
                aria-label="关联目标"
                onChange={(e) => {
                  set({ goal: e.target.value })
                  setUse('')
                }}
              >
                <option value="">不关联目标</option>
                {book.goals
                  .filter((g) => g.state === '进行中')
                  .map((g) => (
                    <option key={g.id} value={g.id}>
                      {g.name}
                    </option>
                  ))}
              </select>
            )}
            {goal && !!goal.target && !book.shared && (
              <Field
                title={
                  isBack(entry)
                    ? '退款重存金额（可选）'
                    : '使用预留金额（当前账户已留 ' + money(reserve(book, goal, entry.account)) + '）'
                }
              >
                <input inputMode="decimal" value={use} onChange={(e) => setUse(e.target.value)} />
              </Field>
            )}
          </>
        )}
        <div className="keypad">
          {['7', '8', '9', '删除', '4', '5', '6', '+', '1', '2', '3', '-', '.', '0', '00', '='].map((k) => (
            <button key={k} aria-label={k} onClick={() => key(k)}>
              {k === '删除' ? <Backspace size={22} /> : k}
            </button>
          ))}
        </div>
        {saved && <p className="notice">{saved}</p>}
        {err}
        <button className="primary save" onClick={save}>
          {splitCost
            ? '核对共同支出'
            : entry.time > now
              ? '加入待办'
              : edit
                ? '保存更正'
                : book.shared
                  ? '保存共同收入'
                  : '保存' + kind}{' '}
          {amount > 0 && money(amount)}
        </button>
      </div>
    </Modal>
  )
}
