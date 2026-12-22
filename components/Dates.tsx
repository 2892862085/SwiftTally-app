import { useState } from 'react'
import { CalendarPlus, CheckCircle, Heart, MapPin, PencilSimple, Plus } from '@phosphor-icons/react'
import { cents, id, monthOf, raw } from '@/lib/ledger'
import { netPaid, refOf, when, type DatePlan, type PlannerRow } from '@/lib/planner'
import { DateField } from './Calendar'
import { useApp } from './context'
import { LinkedEntry, RemoveItem, useBoard } from './Planning'
import { Bar, Field, Form, Modal } from './UI'

type Plan = PlannerRow<'date'>
export type DateEdit = {
  item?: Plan
  wish?: boolean
  day?: string
  title?: string
  finish?: boolean
}

export function DateEditor({
  edit,
  close,
  saved,
}: {
  edit: DateEdit
  close: () => void
  saved: (date: DatePlan) => void
}) {
  const { busy, save } = useBoard()
  const { today } = useApp()
  const { item, finish } = edit
  const old = item?.data
  const wish = old?.wish ?? edit.wish ?? false
  const [ref] = useState(() => (item ? refOf(item) : { id: 'date-' + id(), version: 0 }))
  const [day, setDay] = useState(edit.day ?? old?.day ?? '')
  const scheduling = wish && !!edit.day && !old?.day
  const title = finish
    ? '留下约会回忆'
    : scheduling
      ? '安排约会'
      : (item ? '编辑' : '新增') + (wish ? '心愿' : '计划')
  const dated = !wish || !!edit.day || !!old?.day
  return (
    <Modal title={title} onClose={close}>
      <Form
        disabled={busy}
        submit={finish ? '完成并保存' : scheduling ? '加入情侣日历' : wish ? '保存心愿' : '保存计划'}
        onSave={async (form) => {
          const get = (name: string) => String(form.get(name) ?? '').trim()
          const data: DatePlan = {
            title: get('title'),
            day,
            place: get('place'),
            budget_minor: cents(get('budget') || '0', true),
            note: get('note'),
            wish,
            done: !!(finish || old?.done),
            memory: get('memory'),
          }
          if (!data.title) throw Error('请填写名称')
          if (dated && !day) throw Error('请选择日期')
          if (data.done && day > today) throw Error('还没到约会日期，请稍后再标记完成')
          if (
            await save(
              ref,
              data,
              finish
                ? '已完成，回忆已保存'
                : scheduling
                  ? '已加入情侣日历'
                  : wish
                    ? '心愿已保存'
                    : '计划已保存',
            )
          ) {
            close()
            saved(data)
          }
        }}
      >
        <Field title={wish ? '心愿名称' : '计划名称'}>
          <input
            required
            readOnly={scheduling}
            name="title"
            maxLength={48}
            defaultValue={old?.title ?? edit.title}
            placeholder={wish ? '例如，一起看海上日出' : '例如，纪念日晚餐'}
          />
        </Field>
        {dated && (
          <DateField
            label="计划日期"
            value={day}
            onChange={setDay}
            max={old?.done || finish ? today : undefined}
          />
        )}
        <div className="planFields">
          <Field title="预算（元）">
            <input
              name="budget"
              readOnly={scheduling}
              inputMode="decimal"
              placeholder="0.00"
              maxLength={13}
              defaultValue={old ? raw(old.budget_minor) : ''}
            />
          </Field>
          <Field title="地点（选填）">
            <input
              name="place"
              readOnly={scheduling}
              maxLength={80}
              defaultValue={old?.place}
              placeholder={scheduling ? '未填写' : '例如，湖边步道'}
            />
          </Field>
        </div>
        <Field title="计划备注（双方可见）">
          <textarea
            name="note"
            readOnly={scheduling}
            rows={2}
            maxLength={300}
            defaultValue={old?.note}
            placeholder={scheduling ? '未填写' : '时间、订位或要带的东西'}
          />
        </Field>
        {(finish || old?.done || !!old?.memory) && (
          <Field title="共同回忆（选填）">
            <textarea
              name="memory"
              rows={3}
              maxLength={500}
              defaultValue={old?.memory}
              placeholder="记下这一天的小事"
            />
          </Field>
        )}
        <small>
          {scheduling
            ? '请选择约会日期。如需修改内容，请先编辑心愿，让对方重新表态。'
            : wish && !dated
              ? item
                ? '修改心愿后代表你想去，对方需要重新表态。'
                : '提出心愿即表示你想去，两人都想去后就能安排日期。'
              : '预算只用于比较，不会自动记账或占用月度预算。'}
        </small>
      </Form>
    </Modal>
  )
}

export function DateCard({
  item,
  edit,
  inPool = false,
}: {
  item: Plan
  edit: (v: DateEdit) => void
  inPool?: boolean
}) {
  const { user, book, money, hidden, today, now, go, open } = useApp()
  const { busy, save, like } = useBoard()
  const d = item.data,
    paid = netPaid(item),
    room = d.budget_minor - paid
  const mine = item.likes.includes(user.id),
    both = item.likes.length === 2
  const canWrite = !book.archived && !hidden
  const day = d.day
  return (
    <article className="dateCard stack">
      <div className="between">
        <div className="min-w-0">
          {inPool && (
            <small>
              {item.author_id === user.id ? '我的提议' : '对方的提议'}
              {day && ' · ' + day}
            </small>
          )}
          <h3>{d.title}</h3>
        </div>
        {canWrite && (
          <div className="flex shrink-0">
            <button className="icon text-green" onClick={() => edit({ item })} aria-label={'编辑' + d.title}>
              <PencilSimple size={20} />
            </button>
            <RemoveItem item={item} name={d.title} />
          </div>
        )}
      </div>
      {d.place && (
        <small className="planTitle">
          <MapPin size={17} />
          {d.place}
        </small>
      )}
      {d.note && <p>{d.note}</p>}
      <div className="between">
        <small>
          预算 <b>{money(d.budget_minor, true)}</b>
        </small>
        {day && (
          <small>
            已花 <b>{money(paid, true)}</b>
          </small>
        )}
      </div>
      {!!item.entries.length && (
        <>
          <Bar value={paid} total={d.budget_minor || paid} />
          <details>
            <summary className={room < 0 && !hidden ? 'danger' : ''}>
              {item.entries.length} 笔流水
              {!hidden && ' · ' + (room < 0 ? '超出 ' : '剩余 ') + money(Math.abs(room))}
            </summary>
            {item.entries.map((e) => (
              <LinkedEntry key={e.id} entry={e} />
            ))}
          </details>
        </>
      )}
      {d.done && (
        <div className="dateMemory">
          <b className="planTitle">
            <CheckCircle size={19} weight="fill" />
            已完成
          </b>
          {d.memory && <p>{d.memory}</p>}
        </div>
      )}
      {!day ? (
        <>
          <div className="between wishVote">
            <span className="planTitle">
              <Heart weight={mine ? 'fill' : 'regular'} />
              <Heart weight={item.likes.some((uid) => uid !== user.id) ? 'fill' : 'regular'} />
              {both ? '都想去' : mine ? '等对方表态' : item.likes.length ? '对方想去' : '还没表态'}
            </span>
            {!book.archived && (
              <button
                className="link"
                aria-pressed={mine}
                disabled={busy}
                onClick={() => void like(item, !mine)}
              >
                {mine ? '取消想去' : '我也想去'}
              </button>
            )}
          </div>
          {both && canWrite && (
            <button className="soft" onClick={() => edit({ item, day: today })}>
              <CalendarPlus size={20} />
              安排约会
            </button>
          )}
        </>
      ) : (
        <>
          {inPool && (
            <button className="link" onClick={() => go('calendar', { day, month: monthOf(day) })}>
              {d.done ? '在日历中查看' : when(day, today) + ' · 查看日历'}
            </button>
          )}
          {canWrite && (
            <div className="dateActionsRow">
              <button
                className="soft"
                onClick={() =>
                  open({
                    kind: 'new',
                    draft: {
                      kind: '支出',
                      title: d.title,
                      category: '娱乐',
                      time: day > today ? now : day + now.slice(10),
                      planner: refOf(item),
                    },
                  })
                }
              >
                <Plus size={16} />
                记支出
              </button>
              {d.done ? (
                <button
                  className="link"
                  disabled={busy}
                  onClick={() => void save(item, { ...d, done: false }, '已恢复为待完成')}
                >
                  重新打开
                </button>
              ) : day <= today ? (
                <button className="link" onClick={() => edit({ item, finish: true })}>
                  标记完成
                </button>
              ) : (
                <button className="link" onClick={() => edit({ item })}>
                  改期
                </button>
              )}
            </div>
          )}
        </>
      )}
    </article>
  )
}
