import { useState } from 'react'
import { CalendarBlank, CaretRight, CheckCircle, Circle } from '@phosphor-icons/react'
import { active, cents, dayLabel, free, id, raw, reserve, spentOn, sum, type Goal } from '@/lib/ledger'
import { payDates, sampleInput, simulate, type Forecast } from '@/lib/forecast'
import { useApp } from './context'
import { Add, Bar, Empty, EntryRow, Field, Form, Info, Modal, Segment } from './UI'
import { Cat } from './Art'
import { GoalCard } from './Home'
const modes = ['轻松', '按期', '提前']
export function Goals() {
  const { book, open } = useApp()
  const [tab, setTab] = useState('进行中')
  const list = book.goals.filter((g) => {
    const reached = g.target > 0 && reserve(book, g) >= g.target
    return (g.state === '归档' ? '已归档' : reached ? '已达成' : '进行中') === tab
  })
  return (
    <div className="stack">
      <div className="between">
        <h2>我的目标</h2>
        {!book.archived && <Add onClick={() => open({ kind: 'createGoal' })}>新建目标</Add>}
      </div>
      <Segment current={tab} values={['进行中', '已达成', '已归档']} choose={setTab} />
      {list.map((g) => (
        <div key={g.id}>
          {g.state !== '进行中' && <small>{g.state === '待确认' ? '等待阿遥确认' : g.state}</small>}
          <GoalCard goal={g} />
        </div>
      ))}
      {!list.length && (
        <div className="card">
          <Empty
            title={tab === '进行中' ? '为下一件想做的事定个目标' : '暂无' + tab + '目标'}
            action={!book.archived ? '新建目标' : undefined}
            onClick={() => open({ kind: 'createGoal' })}
          />
        </div>
      )}
    </div>
  )
}
export function GoalEditor() {
  const { book, close, today, update } = useApp()
  const [mode, setMode] = useState('我要攒钱')
  return (
    <Modal title="新建目标">
      <Form
        onSave={(d) => {
          const name = String(d.get('name')).trim(),
            target = d.has('target') ? cents(String(d.get('target'))) : 0,
            cap = d.has('cap') ? cents(String(d.get('cap'))) : 0
          if (!name) throw Error('请填写目标名称')
          const g: Goal = {
            name,
            target,
            cap,
            id: id(),
            start: String(d.get('start')),
            deadline: String(d.get('deadline')),
            events: [],
            state: book.shared ? '待确认' : '进行中',
            ratio: book.shared ? Number(d.get('ratio')) : undefined,
          }
          if (g.deadline && g.start > g.deadline) throw Error('截止日不能早于开始日期')
          if (update((b) => b.goals.push(g), book.shared ? '已加入共同确认清单' : '已创建目标', true)) close()
        }}
        submit={book.shared ? '请阿遥确认' : '创建目标'}
      >
        <Segment values={['我要攒钱', '控制开销', '先攒后花']} current={mode} choose={setMode} />
        <Field title="目标名称">
          <input name="name" placeholder="例如，换台新电脑" required maxLength={30} />
        </Field>
        {mode !== '控制开销' && (
          <Field title="目标金额">
            <input name="target" required inputMode="decimal" />
          </Field>
        )}
        {mode !== '我要攒钱' && (
          <Field title="专项限额">
            <input name="cap" required inputMode="decimal" />
          </Field>
        )}
        <div className="grid grid-cols-2 gap-3">
          <Field title="开始日期">
            <input type="date" name="start" required defaultValue={today} />
          </Field>
          <Field title="截止日（可选）">
            <input name="deadline" type="date" />
          </Field>
        </div>
        {book.shared && (
          <Field title="我承诺的出资比例 (%)">
            <input type="number" name="ratio" min="0" max="100" required defaultValue="50" />
          </Field>
        )}
      </Form>
    </Modal>
  )
}
function GoalBanner({ g }: { g: Goal }) {
  const { book, space, money } = useApp()
  const saved = reserve(book, g),
    total = g.target || g.cap,
    v = g.target ? saved : spentOn(book, g)
  return (
    <div className="goalBanner">
      <div className="between gap-2">
        <div>
          <h2>{g.name}</h2>
          <small>
            {g.target ? '目标' : '限额'} {money(total, true)}{' '}
            {g.deadline ? ' · ' + dayLabel(g.deadline) + ' 前' : ''}
          </small>
        </div>
        {space.decorations && <Cat className="w-19 shrink-0" />}
      </div>
      <Bar value={v} total={total} />
      <div className="between mt-3 text-sm font-bold">
        <span className="text-green">
          {g.target ? '已存' : '已花'} {money(v, true)}
        </span>
        <span>
          {g.target && total <= v ? '已达成' : (g.target ? '还差 ' : '可花 ') + money(total - v, true)}
        </span>
      </div>
    </div>
  )
}
export function GoalDetails({ id }: { id: string }) {
  const { book, open, update, money, close } = useApp()
  const g = book.goals.find((x) => x.id === id)!
  const saved = reserve(book, g),
    entries = active(book).filter((e) => e.goal === id)
  const change = (state: Goal['state']) => {
    if (
      update(
        (b) => {
          b.goals.find((x) => x.id === id)!.state = state
        },
        '目标已更新',
        true,
      )
    )
      close()
  }
  return (
    <Modal title="目标详情">
      <div className="stack">
        <GoalBanner g={g} />
        {g.cap > 0 && (
          <Info label="专项已花 / 限额">
            {money(spentOn(book, g))} / {money(g.cap)}
          </Info>
        )}
        {book.shared &&
          !!g.target &&
          [false, true].map((other) => (
            <Info key={String(other)} label={(other ? '阿遥' : '我') + '已留 / 承诺'}>
              {money(
                sum(
                  g.events.filter((e) => !!e.other === other),
                  (e) => e.amount,
                ),
              )}{' '}
              / {money(Math.round((g.target * (other ? 100 - g.ratio! : g.ratio!)) / 100))}
            </Info>
          ))}
        {g.plan && (
          <details open>
            <summary>
              已采纳{modes[g.plan.mode]}计划 {g.plan.saved !== saved ? '· 待重算' : ''}
            </summary>
            {g.plan.dates.map((d, i) => (
              <Info key={d} label={d}>
                {g.plan!.skipped.includes(d) ? '本期已跳过' : money(g.plan!.amounts[i])}
              </Info>
            ))}
          </details>
        )}
        {!book.archived &&
          (g.state === '待确认' ? (
            <button className="primary" onClick={() => change('进行中')}>
              模拟阿遥确认
            </button>
          ) : g.state === '归档' ? (
            <button className="soft" onClick={() => change('进行中')}>
              重新开启
            </button>
          ) : (
            <>
              {g.target > 0 && (
                <div className="grid grid-cols-2 gap-3">
                  <button
                    className="primary"
                    disabled={g.state === '暂停'}
                    onClick={() => open({ kind: 'reserve', id })}
                  >
                    存入
                  </button>
                  <button
                    className="soft"
                    disabled={saved <= 0}
                    onClick={() => open({ kind: 'reserve', id, take: true })}
                  >
                    取回
                  </button>
                </div>
              )}
              {g.state === '进行中' && (
                <button className="soft" onClick={() => open({ kind: 'new', draft: { goal: id } })}>
                  用这笔钱 · 记支出
                </button>
              )}
              {!!g.target && !book.shared && (
                <button className="link" onClick={() => open({ kind: 'forecast', id })}>
                  存钱试算 <CaretRight />
                </button>
              )}
              <div className="between">
                <button className="link" onClick={() => change(g.state === '暂停' ? '进行中' : '暂停')}>
                  {g.state === '暂停' ? '继续' : '暂停'}目标
                </button>
                <button className="minor" disabled={saved > 0} onClick={() => change('归档')}>
                  归档{saved > 0 ? '前需取回预留' : ''}
                </button>
              </div>
            </>
          ))}
        <h3>目标记录</h3>
        {g.events.map((e, i) => (
          <Info key={i} label={e.date + ' · ' + (e.account || (e.other ? '阿遥' : '我'))}>
            {e.amount > 0 ? '存入' : '取回'} {money(Math.abs(e.amount))}
          </Info>
        ))}
        {entries.map((e) => (
          <EntryRow e={e} key={e.id} />
        ))}
        {!g.events.length && !entries.length && <small>还没有目标记录</small>}
      </div>
    </Modal>
  )
}
export function ReserveEditor({ id, take }: { id: string; take?: boolean }) {
  const { book, update, close, today, money } = useApp()
  const g = book.goals.find((g) => g.id === id)!
  const [account, setAccount] = useState(
    book.accounts.find((a) => reserve(book, g, a.name) > 0)?.name || book.accounts[0]?.name || '',
  )
  const [val, setVal] = useState('')
  const available = book.shared
    ? sum(
        g.events.filter((e) => !e.other),
        (e) => e.amount,
      )
    : take
      ? reserve(book, g, account)
      : free(book, account)
  return (
    <Modal title={(take ? '取回' : '存入') + ' · ' + g.name}>
      <Form
        onSave={(d) => {
          const amount = cents(val)
          if (available === null || ((take || !book.shared) && amount > available))
            throw Error(
              available === null ? '请先补录账户余额' : '超过上限，最多 ' + money(Math.max(0, available)),
            )
          if (
            update(
              (b) => {
                b.goals
                  .find((g) => g.id === id)!
                  .events.push({ account, date: String(d.get('date')), amount: take ? -amount : amount })
              },
              take ? '已释放预留' : '已记录预留，账户余额不变',
              true,
            )
          )
            close()
        }}
        submit={take ? '确认取回' : '确认已存'}
      >
        {book.shared ? (
          <p className="notice">仅公布本人自报金额，不改动个人账户。</p>
        ) : (
          <Field title="资金账户">
            <select value={account} onChange={(e) => setAccount(e.target.value)}>
              {book.accounts.map((a) => (
                <option key={a.name}>{a.name}</option>
              ))}
            </select>
          </Field>
        )}
        <Field title="金额">
          <input inputMode="decimal" required value={val} onChange={(e) => setVal(e.target.value)} />
        </Field>
        {(take || !book.shared) && (
          <small>
            {take ? '可取回' : '账户自由余额'} {available === null ? '余额待补' : money(available)}
            {available !== null && +val > 0
              ? ' · 操作后剩余 ' + money(available - Math.round(+val * 100))
              : ''}
          </small>
        )}
        <Field title="日期">
          <input type="date" name="date" required defaultValue={today} max={today} />
        </Field>
      </Form>
    </Modal>
  )
}
const inputLabels: Record<keyof Forecast, string> = {
  cash: '发薪前自由余额',
  income: '每期收入',
  fixed: '固定必付',
  living: '日常计划',
  other: '其他目标',
  annual: '年费预留',
  extra: '首期一次性支出',
  floor: '最低保留额',
  loss: '首期收入减少',
}
export function Planner({ id }: { id: string }) {
  const { space, book, today, open, update, money, demo } = useApp()
  const g = book.goals.find((g) => g.id === id)!
  const sample = demo && id === 'computer'
  const [mode, setMode] = useState(g.plan?.mode ?? 1),
    [adjust, setAdjust] = useState(false)
  const [data, setData] = useState<Forecast | null>(sample ? sampleInput : null)
  const [payday, setPayday] = useState(space.payday),
    [deadline, setDeadline] = useState(g.deadline)
  const [adopted, setAdopted] = useState(false)
  const saved = reserve(book, g),
    gap = Math.max(0, g.target - saved)
  const dates = payDates(g.start > today ? g.start : today, deadline, payday)
  const plans =
    data && dates.length && gap ? modes.map((_, i) => simulate(data, dates, gap, i, payday)) : null
  const selected = plans?.[mode],
    first = selected?.rows[0]
  const back = () => open({ kind: 'goal', id })
  const available = sum(
    book.accounts.filter((a) => a.kind !== '信用卡'),
    (a) => free(book, a.name) ?? 0,
  )
  if (adjust)
    return (
      <Modal title="调整试算" onClose={() => setAdjust(false)}>
        <Form
          submit="重新试算"
          onSave={(d) => {
            const vals = { ...sampleInput }
            for (const k of Object.keys(vals) as (keyof Forecast)[]) vals[k] = cents(String(d.get(k)), true)
            setData(vals)
            setPayday(Number(d.get('day')))
            setDeadline(String(d.get('deadline')))
            setAdopted(false)
            setAdjust(false)
          }}
        >
          <p className="notice">只改变本次试算。请核对未来每期收支，假设每月发薪后支付当期账单。</p>
          <div className="grid grid-cols-2 gap-3">
            <Field title="每月发薪日">
              <input required type="number" min="1" max="31" name="day" defaultValue={payday} />
            </Field>
            <Field title="试算截止日">
              <input type="date" name="deadline" required min={today} defaultValue={deadline} />
            </Field>
            {(Object.keys(inputLabels) as (keyof Forecast)[]).map((k) => (
              <Field key={k} title={inputLabels[k]}>
                <input
                  name={k}
                  inputMode="decimal"
                  required
                  defaultValue={
                    data
                      ? raw(data[k])
                      : k === 'cash' && available > 0
                        ? raw(available)
                        : ['other', 'annual', 'extra', 'loss'].includes(k)
                          ? '0'
                          : ''
                  }
                />
              </Field>
            ))}
          </div>
        </Form>
      </Modal>
    )
  return (
    <Modal
      title="存钱试算"
      onClose={back}
      action={
        <button className="link" onClick={() => setAdjust(true)}>
          调整
        </button>
      }
    >
      <div className="stack planner">
        <GoalBanner g={{ ...g, deadline }} />
        <div className="between">
          <h2>每次发薪留多少？</h2>
          <small>还剩 {dates.length} 次</small>
        </div>
        {plans && first && selected && data ? (
          <>
            {plans.map((p, i) => (
              <button
                key={i}
                className="choice"
                aria-pressed={mode === i}
                onClick={() => {
                  setMode(i)
                  setAdopted(false)
                }}
              >
                {mode === i ? <CheckCircle size={22} weight="fill" /> : <Circle size={22} />}
                <b>{modes[i]}</b>
                <strong className="text-xl">{money(p.rows[0].amount, true)}</strong>
                <small className="ml-auto">
                  {p.reached ? dayLabel(p.reached) + '达成' : '到期差 ' + money(p.remaining, true)}
                </small>
              </button>
            ))}
            {first.low < data.floor ? (
              <p className="error">本期暂停存入，预计比保留额少 {money(data.floor - first.low, true)}。</p>
            ) : null}
            <details>
              <summary>
                为什么{first.amount ? '建议留 ' + money(first.amount, true) : '本期暂缓'}？<CaretRight />
              </summary>
              <small>
                {sample
                  ? '独立演示样本，近三期工资与日常支出取中位数，调整以手填值为准。'
                  : '按手动填写的每期金额估算。'}
              </small>
              {(Object.keys(inputLabels) as (keyof Forecast)[]).map((k) => (
                <Info key={k} label={inputLabels[k]}>
                  {money(data[k], true)}
                </Info>
              ))}
              <Info label="周期余量">{money(selected.surplus, true)}</Info>
              <Info label="首期上限">{money(selected.initialCap, true)}</Info>
              <div className="divider my-3" />
              <h3>发薪日 · 存入 / 最低余额</h3>
              {selected.rows.map((r) => (
                <Info key={r.date} label={r.date}>
                  {money(r.amount, true)} / {money(r.low, true)}
                </Info>
              ))}
            </details>
            <p>
              {dayLabel(first.until)} 预计余额最低，还剩 {money(first.low, true)}，比保留额
              {first.low >= data.floor ? '多' : '少'} {money(Math.abs(first.low - data.floor), true)}。
            </p>
            <small className="flex items-center gap-2">
              <CalendarBlank size={20} />
              每月 {payday} 日站内提醒，资金由自己安排。
            </small>
            {sample && <small>电脑目标使用独立现金样本，不含个人账本流水。</small>}
            <button
              className="primary"
              disabled={!first.amount || book.archived || g.state !== '进行中'}
              onClick={() => {
                if (adopted) return back()
                if (
                  update((b) => {
                    const goal = b.goals.find((x) => x.id === id)!
                    goal.plan = {
                      mode,
                      dates,
                      amounts: selected.rows.map((r) => r.amount),
                      saved,
                      skipped: [],
                    }
                  }, '已采纳提醒计划，已存金额不变')
                )
                  setAdopted(true)
              }}
            >
              {adopted ? '查看计划' : '采用' + modes[mode] + '计划'}
            </button>
          </>
        ) : (
          <>
            <p className="notice">
              {!gap
                ? '已达到目标'
                : !dates.length
                  ? '请补充或延长截止日，当前没有可存日期。'
                  : '每次需要 ' +
                    money(Math.ceil(gap / dates.length)) +
                    '。请先确认现金余额、预计收支和保留额，再比较三档方案。'}
            </p>
            {!!gap && (
              <button className="primary" onClick={() => setAdjust(true)}>
                补充试算依据
              </button>
            )}
          </>
        )}
      </div>
    </Modal>
  )
}
