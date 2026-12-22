import { useState } from 'react'
import {
  ArrowRight,
  Clock,
  HourglassMedium,
  PencilSimple,
  Plus,
  ShoppingBagOpen,
} from '@phosphor-icons/react'
import { cents, id, raw, shiftDay, sum } from '@/lib/ledger'
import { coolingState, gapDays, refOf, salaryFor, netPaid, type PlannerRow } from '@/lib/planner'
import { calculateSalary, laborCost, type PayResult } from '@/lib/salary'
import { CategoryIcon, categoryNames } from './CategoryIcon'
import { DateField } from './Calendar'
import { useApp } from './context'
import { Empty, Field, Form, Modal, Segment } from './UI'
import { LinkedEntry, Planning, RefreshBoard, RemoveItem, useBoard } from './Planning'

type Purchase = PlannerRow<'cool'>
export default function Cooling() {
  return (
    <Planning view="cooling">
      <DecisionList />
    </Planning>
  )
}

function DecisionList() {
  const { items } = useBoard()
  const { today, month, report, go, money } = useApp()
  const salary = salaryFor(items, month)
  const pay = salary && calculateSalary(salary.data)
  const [editing, setEditing] = useState<Purchase | 'new'>()
  const [tab, setTab] = useState('待考虑')
  const all = items.filter((row) => row.kind === 'cool')
  const waiting = all
    .filter((r) => !r.data.dismissed && !r.entries.length)
    .sort((a, b) => a.data.until.localeCompare(b.data.until))
  const ready = waiting.filter((r) => r.data.until <= today)
  const passed = all.filter((r) => coolingState(r, today) === '已放弃')
  const bought = all.filter((r) => r.entries.length)
  const rows = tab === '待考虑' ? waiting : tab === '待决定' ? ready : tab === '已买' ? bought : passed
  const price = sum(waiting, (r) => r.data.amount_minor)
  const avoided = sum(passed, (r) => r.data.amount_minor)
  const afterBills = report.budget ? report.remaining - report.reserved : undefined
  const costTime = laborCost(price, pay)
  return (
    <div className="decisionLayout">
      <section className="card stack decisions">
        <div className="between">
          <div className="planTitle">
            <h2>想买清单</h2>
            <RefreshBoard />
          </div>
          <button className="soft" onClick={() => setEditing('new')}>
            <Plus size={18} />
            添加想买
          </button>
        </div>
        <Segment values={['待考虑', '待决定', '已买', '已放弃']} current={tab} choose={setTab} />
        <small>清单跨月保留，按今天判断是否到期。切换月份可以比较不同月份的工资与预算。</small>
        {rows.map((item) => (
          <Decision
            key={item.id}
            item={item}
            pay={pay}
            available={afterBills}
            edit={() => setEditing(item)}
          />
        ))}
        {!rows.length && (
          <Empty
            title={
              tab === '待考虑'
                ? '先放进清单，过几天再做决定'
                : tab === '待决定'
                  ? '暂时没有到期的物品'
                  : tab === '已买'
                    ? '确认购买并记账后，这里会显示实际支出'
                    : '放弃购买的物品会留在这里'
            }
          />
        )}
      </section>
      <aside className="stack coolingAside">
        <section className="card stack coolingSummary">
          <h2 className="planTitle">
            <HourglassMedium weight="duotone" size={24} />
            如果都买下
          </h2>
          <strong className="money">{money(price)}</strong>
          <div className="between">
            <span>待考虑 {waiting.length} 件</span>
            <span>已到期 {ready.length} 件</span>
          </div>
          <div className="divider" />
          {costTime ? (
            <p>
              按 {month} 到手时薪 {money(pay!.hourlyNet)}，相当于工作 <b>{costTime}</b>。
            </p>
          ) : (
            <button className="link" onClick={() => go('salary')}>
              保存当月工资后换算工时
              <ArrowRight />
            </button>
          )}
          {afterBills !== undefined ? (
            <p>
              扣除待缴后，{month} 预算{afterBills - price < 0 ? '还差' : '还剩'}{' '}
              <b>{money(Math.abs(afterBills - price))}</b>。
            </p>
          ) : (
            <button className="link" onClick={() => go('budget')}>
              设置月度预算，比较购买影响
              <ArrowRight />
            </button>
          )}
        </section>
        <section className="card stack">
          <h3>我的决定</h3>
          <div className="between">
            <small>已买 {bought.length} 件 · 净支出</small>
            <b>{money(sum(bought, netPaid))}</b>
          </div>
          <div className="between">
            <small>已放弃 {passed.length} 件 · 原标价</small>
            <b>{money(avoided)}</b>
          </div>
          <small>放弃只是取消购买意向，不会当作存款或新增收入。已买金额会随更正和退款更新。</small>
        </section>
      </aside>
      {editing && (
        <DecisionEditor
          item={editing === 'new' ? undefined : editing}
          close={() => setEditing(undefined)}
          saved={() => setTab('待考虑')}
          pay={pay}
        />
      )}
    </div>
  )
}

function Decision({
  item,
  pay,
  available,
  edit,
}: {
  item: Purchase
  pay?: PayResult
  available?: number
  edit: () => void
}) {
  const { save, busy } = useBoard()
  const { open, today, index, money, month } = useApp()
  const d = item.data
  const state = coolingState(item, today)
  const waiting = state === '冷静中' || state === '待决定'
  const labor = laborCost(d.amount_minor, pay)
  const [skip, setSkip] = useState(false)
  const category = index.categories.find((c) => c.kind === 'expense' && c.name === d.category)
  return (
    <article className="stack decision">
      <div className="between">
        <div className="flex gap-3 items-center min-w-0">
          <CategoryIcon value={category?.icon} />
          <div className="min-w-0">
            <h3>{d.title}</h3>
            <small>
              {d.category} · {money(d.amount_minor)}
            </small>
          </div>
        </div>
        <div className="flex shrink-0">
          {waiting && (
            <button className="icon text-green" onClick={edit} aria-label={'编辑' + d.title}>
              <PencilSimple size={19} />
            </button>
          )}
          <RemoveItem item={item} name={d.title} />
        </div>
      </div>
      {d.reason && <p>{d.reason}</p>}
      {labor && (
        <b className="planTitle text-green">
          <Clock size={20} weight="duotone" />
          相当于工作 {labor}
        </b>
      )}
      {waiting && (
        <>
          <div className="between">
            <small>{d.until} 再决定</small>
            <b className="text-green">
              {state === '待决定' ? '已到期' : '还需 ' + gapDays(d.until, today) + ' 天'}
            </b>
          </div>
          {available !== undefined && (
            <small className={d.amount_minor > available ? 'danger' : ''}>
              只买这件，{month} 预留待缴后预算{d.amount_minor > available ? '还差' : '还剩'}{' '}
              {money(Math.abs(available - d.amount_minor))}
            </small>
          )}
          {skip ? (
            <div className="between notice">
              <span>决定不买了？</span>
              <button className="link" onClick={() => setSkip(false)}>
                再想想
              </button>
              <button
                className="danger"
                disabled={busy}
                onClick={async () => {
                  if (await save(item, { ...d, dismissed: true }, '已放弃购买，不计为收入')) setSkip(false)
                }}
              >
                确认放弃
              </button>
            </div>
          ) : (
            <div className="dateActionsRow">
              {state === '待决定' ? (
                <button
                  className="soft"
                  onClick={() =>
                    open({
                      kind: 'new',
                      draft: {
                        kind: '支出',
                        category: d.category,
                        title: d.title,
                        amount: d.amount_minor,
                        planner: refOf(item),
                      },
                    })
                  }
                >
                  <ShoppingBagOpen size={19} />
                  购买并记账
                </button>
              ) : (
                <button className="soft" onClick={edit}>
                  调整冷静期
                </button>
              )}
              <button
                className="link"
                disabled={busy}
                onClick={() =>
                  void save(
                    item,
                    { ...d, until: shiftDay(d.until > today ? d.until : today, 3) },
                    '已延长 3 天',
                  )
                }
              >
                再等 3 天
              </button>
              <button className="minor" onClick={() => setSkip(true)}>
                放弃
              </button>
            </div>
          )}
        </>
      )}
      {state === '已买' && (
        <>
          <small>实际净支出 {money(netPaid(item))}</small>
          <LinkedEntry entry={item.entries[0]} />
        </>
      )}
      {state === '已放弃' && (
        <button
          className="soft"
          disabled={busy}
          onClick={() =>
            void save(
              item,
              { ...d, dismissed: false, until: shiftDay(today, 3) },
              '已重新加入待考虑，3 天后再决定',
            )
          }
        >
          重新考虑 3 天
        </button>
      )}
    </article>
  )
}

function DecisionEditor({
  item,
  close,
  saved,
  pay,
}: {
  item?: Purchase
  close: () => void
  saved: () => void
  pay?: PayResult
}) {
  const { save, busy } = useBoard()
  const { today, index } = useApp()
  const old = item?.data
  const [ref] = useState(() => (item ? refOf(item) : { id: 'cool-' + id(), version: 0 }))
  const [price, setPrice] = useState(old ? raw(old.amount_minor) : '')
  const [until, setUntil] = useState(old?.until ?? shiftDay(today, 3))
  const cats = categoryNames(index.categories)
  const options = [...new Set([...cats, '购物', ...(old ? [old.category] : [])])]
  let labor: string | null = null
  if (/^\d{1,10}(\.\d{1,2})?$/.test(price)) labor = laborCost(cents(price, true), pay)
  return (
    <Modal title={old ? '编辑想买清单' : '添加想买'} onClose={close}>
      <Form
        submit="保存到清单"
        disabled={busy}
        onSave={async (data) => {
          const title = String(data.get('title')).trim()
          if (!title) throw Error('请填写物品名称')
          const category = String(data.get('category') ?? '')
          if (!category) throw Error('请选择支出分类')
          if (
            await save(
              ref,
              {
                title,
                category,
                amount_minor: cents(price),
                until,
                reason: String(data.get('reason')).trim(),
                dismissed: false,
              },
              '已保存到想买清单，尚未记账',
            )
          ) {
            saved()
            close()
          }
        }}
      >
        <Field title="物品名称">
          <input
            name="title"
            required
            maxLength={48}
            defaultValue={old?.title}
            placeholder="例如，降噪耳机"
          />
        </Field>
        <div className="planFields">
          <Field title="预计价格（元）">
            <input
              inputMode="decimal"
              required
              maxLength={13}
              value={price}
              onChange={(e) => setPrice(e.target.value)}
              placeholder="0.00"
            />
          </Field>
          <Field title="支出分类">
            <select name="category" defaultValue={old?.category ?? '购物'}>
              {options.map((s) => (
                <option key={s}>{s}</option>
              ))}
            </select>
          </Field>
        </div>
        {labor && <p className="notice">按所选月份的到手时薪，需要工作 {labor}。</p>}
        <DateField label="决定日期" value={until} onChange={setUntil} min={today} />
        <div className="payOptions">
          {[0, 1, 3, 7, 30].map((n) => (
            <button
              key={n}
              type="button"
              aria-pressed={until === shiftDay(today, n)}
              onClick={() => setUntil(shiftDay(today, n))}
            >
              {n ? n + ' 天' : '今天'}
            </button>
          ))}
        </div>
        <Field title="想买的理由（选填）">
          <textarea name="reason" maxLength={300} rows={2} defaultValue={old?.reason} />
        </Field>
        <small>到期后可再等、放弃，或核对实际价格后购买记账。不会自动扣款。</small>
      </Form>
    </Modal>
  )
}
