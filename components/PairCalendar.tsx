import { useMemo, useRef, useState } from 'react'
import {
  CalendarHeart,
  CalendarPlus,
  CheckCircle,
  GearSix,
  Gift,
  Heart,
  Plus,
  Trash,
} from '@phosphor-icons/react'
import { dailyTotals, dayLabel, monthOf, sum } from '@/lib/ledger'
import {
  calendarMonth,
  defaultPrefs,
  holidayNames,
  lunarLabel,
  occasionLabel,
  supportsLunar,
} from '@/lib/holidays'
import { netPaid, when, type CalendarPrefs, type PlannerRow } from '@/lib/planner'
import { useApp } from './context'
import { CalendarDays, DayAmounts } from './Calendar'
import { DateCard, DateEditor, type DateEdit } from './Dates'
import { Planning, RefreshBoard, useBoard } from './Planning'
import { Empty, EntryRow, Field, Form, Modal } from './UI'

export default function PairCalendar() {
  const { today, month, filters } = useApp()
  const [picked, pick] = useState(filters.day || today)
  const selected = picked.startsWith(month) ? picked : today.startsWith(month) ? today : month + '-01'
  return (
    <Planning view="calendar">
      <Month day={selected} select={pick} />
    </Planning>
  )
}
type DateRow = PlannerRow<'date'>
function Month({ day, select }: { day: string; select: (day: string) => void }) {
  const { report, month, setMonth, today, open, money, hidden, book, now, go } = useApp()
  const { items } = useBoard()
  const [settings, setSettings] = useState(false)
  const [edit, setEdit] = useState<DateEdit>()
  const detailHeading = useRef<HTMLDivElement>(null)
  const pref = items.find((item) => item.kind === 'calendar')
  const prefs = pref?.data ?? defaultPrefs
  const dates = useMemo(() => calendarMonth(month, prefs), [month, prefs])
  const byDay = useMemo(() => dailyTotals(report.rows), [report.rows])
  const plans = items.filter((item) => item.kind === 'date')
  const byDate = new Map<string, DateRow[]>()
  for (const item of plans) {
    const key = item.data.day
    byDate.set(key, [...(byDate.get(key) ?? []), item])
  }
  const active = dates[day]
  const selected = byDate.get(day) ?? []
  const rows = report.rows.filter((e) => e.time.startsWith(day))
  const totals = byDay.get(day)
  const agenda = Object.keys(dates).filter((d) => dates[d].occasions.length || byDate.has(d))
  const canWrite = !book.archived && !hidden
  const add = (date: string) => setEdit({ day: date, title: dates[date].occasions[0]?.title })
  function jump(d: string) {
    select(d)
    if (!d.startsWith(month)) setMonth(monthOf(d))
  }
  function viewDay(d: string) {
    select(d)
    // 手机只滚动到能看到日期、当日收支和新增入口的位置，不整屏跳离月历。
    requestAnimationFrame(() => detailHeading.current?.scrollIntoView({ block: 'nearest' }))
  }
  return (
    <div className="calendarLayout">
      <section className="card pairMonth stack">
        <div className="between">
          <button className="link" onClick={() => jump(today)}>
            <CalendarHeart size={20} weight="duotone" />
            回到今天
          </button>
          <div className="flex items-center">
            {!book.archived && (
              <button className="link" onClick={() => setSettings(true)}>
                <GearSix size={19} />
                节日与纪念日设置
              </button>
            )}
            <RefreshBoard />
          </div>
        </div>
        <div className="planMetrics">
          <div>
            <small>本月收入</small>
            <strong className="text-green">{money(report.earned, true)}</strong>
          </div>
          <div>
            <small>本月净支出</small>
            <strong>{money(report.spent, true)}</strong>
          </div>
          <div>
            <small>计划预算</small>
            <strong>
              {money(
                sum(plans, (p) => p.data.budget_minor),
                true,
              )}
            </strong>
          </div>
        </div>
        <CalendarDays
          month={month}
          selected={day}
          changeMonth={setMonth}
          select={viewDay}
          showMonths={() => open({ kind: 'month' })}
          detail={(d) => {
            const { occasions: special, lunarLabel: lunar } = dates[d]
            const p = byDate.get(d)
            // 生日正好赶上春节时两个都保留。更多同日纪念日在当天详情里完整列出。
            const second = special.slice(1).find((o) => o.years === undefined) ?? special[1]
            const label = special[0]?.title || p?.[0].data.title
            const shortLabel = label?.replace(/^(结婚|恋爱)纪念日$/, '$1日').replace(/^.{2,}生日$/, '生日')
            const lunarDay = lunar.endsWith('初一') ? lunar.slice(0, -2) : lunar.slice(-2)
            return (
              <>
                {p && (
                  <span className="planDot" aria-label={p.length + ' 个计划'} role="img">
                    {p.every((plan) => plan.data.done) ? (
                      <CheckCircle size={13} weight="fill" />
                    ) : (
                      <Heart size={12} weight="fill" />
                    )}
                  </span>
                )}
                <span
                  className={
                    'calendarLabel' +
                    (special[0]?.years !== undefined ? ' personalDate' : !label ? ' lunarDay' : '')
                  }
                  title={special.map(occasionLabel).join('、') || p?.[0].data.title || lunar}
                >
                  {shortLabel !== label ? (
                    <>
                      <span className="fullDateLabel">{label}</span>
                      <span className="shortDateLabel" aria-hidden="true">
                        {shortLabel}
                      </span>
                    </>
                  ) : (
                    label || lunarDay
                  )}
                </span>
                {second && (
                  <span className={'calendarLabel' + (second.years !== undefined ? ' personalDate' : '')}>
                    {second.title}
                  </span>
                )}
                <DayAmounts totals={byDay.get(d)} />
              </>
            )
          }}
        />
        <div className="calendarLegend">
          <span className="text-green">+ 收入</span>
          <span>支出 / 净退回</span>
          <span>
            <Heart weight="fill" size={14} />
            有计划
          </span>
          <span>
            <CheckCircle weight="fill" size={14} />
            已完成
          </span>
        </div>
        {!supportsLunar(month) && <small>此月份仅展示公历；农历节日支持 1901–2100 年。</small>}
      </section>
      <aside className="card stack calendarDetail" aria-label="当日详情">
        <div className="between selectedDay" ref={detailHeading}>
          <div>
            <h2>{dayLabel(day)}</h2>
            <small>
              {active.lunarLabel && '农历' + active.lunarLabel + ' · '}
              {when(day, today)}
            </small>
          </div>
          {canWrite && (
            <button className="soft" onClick={() => add(day)}>
              <CalendarPlus size={19} />
              新增计划
            </button>
          )}
        </div>
        {!!active.occasions.length && (
          <div className="occasionList">
            {active.occasions.map((o, i) => (
              <span key={i}>
                <Gift weight="duotone" size={18} />
                {occasionLabel(o)}
              </span>
            ))}
          </div>
        )}
        <div className="planMetrics">
          <div>
            <small>当日收入</small>
            <strong className="text-green">{money(totals?.earned ?? 0)}</strong>
          </div>
          <div>
            <small>{(totals?.spent ?? 0) < 0 ? '当日净退回' : '当日支出'}</small>
            <strong>{money(Math.abs(totals?.spent ?? 0))}</strong>
          </div>
        </div>
        {hidden && <small>显示金额后可新建计划与记账。</small>}
        {selected.map((p) => (
          <DateCard key={p.id} item={p} edit={setEdit} />
        ))}
        {day <= today && canWrite && (
          <div className="dateActionsRow">
            <button
              className="soft"
              onClick={() =>
                open({
                  kind: 'new',
                  draft: { kind: '收入', category: '其他收入', time: day + now.slice(10) },
                })
              }
            >
              记共同收入
            </button>
            <button
              className="soft"
              onClick={() => open({ kind: 'new', draft: { kind: '支出', time: day + now.slice(10) } })}
            >
              记共同支出
            </button>
          </div>
        )}
        {rows.length > 0 ? (
          <div>
            {rows.slice(0, 5).map((e) => (
              <EntryRow key={e.id} e={e} />
            ))}
            {rows.length > 5 && (
              <button className="link" onClick={() => go('entries', { day, month })}>
                查看当日全部 {rows.length} 笔
              </button>
            )}
          </div>
        ) : (
          !selected.length && (
            <small>{day > today ? '提前安排这一天，不会产生流水。' : '这天暂时没有共同流水。'}</small>
          )
        )}
      </aside>
      <section className="card stack monthAgenda">
        <div className="between">
          <h2>本月重要日子</h2>
          <small>
            {plans.length} 个计划 · 已花 {money(sum(plans, netPaid), true)}
          </small>
        </div>
        {!agenda.length && <Empty title="本月还没有节日或计划" />}
        {agenda.map((d) => {
          const titles = [
            ...dates[d].occasions.map(occasionLabel),
            ...(byDate.get(d) ?? []).map((p) => p.data.title),
          ]
          return (
            <div key={d} className="agendaDay">
              <button aria-pressed={d === day} onClick={() => viewDay(d)}>
                <span>{d.slice(5).replace('-', '/')}</span>
                <strong>{[...new Set(titles)].join('、')}</strong>
                <small>{when(d, today)}</small>
              </button>
              {canWrite && (
                <button className="icon" onClick={() => add(d)} aria-label={d + ' 新增计划'}>
                  <Plus size={19} />
                </button>
              )}
            </div>
          )
        })}
        <small>支出已扣除当天退款。计划只统计关联流水，并按计划日期归组，不会再计一次支出。</small>
      </section>
      {settings && <Preferences item={pref} initial={day} close={() => setSettings(false)} />}
      {edit && <DateEditor edit={edit} close={() => setEdit(undefined)} saved={(plan) => jump(plan.day)} />}
    </div>
  )
}

function Preferences({
  item,
  initial,
  close,
}: {
  item?: PlannerRow<'calendar'>
  initial: string
  close: () => void
}) {
  const { save, busy } = useBoard()
  const [version] = useState(item?.version ?? 0)
  const [prefs, update] = useState<CalendarPrefs>(item?.data ?? defaultPrefs)
  const { anniversaries, hidden } = prefs
  function add(title: string) {
    update({ ...prefs, anniversaries: [...anniversaries, { title, day: initial, lunar: false }] })
  }
  return (
    <Modal title="节日与纪念日设置" onClose={close} wide>
      <Form
        disabled={busy}
        submit="保存日历设置"
        onSave={async () => {
          const data = {
            ...prefs,
            anniversaries: anniversaries.map((a) => ({ ...a, title: a.title.trim() })),
          }
          if (data.anniversaries.some((a) => !a.title || !a.day || (a.lunar && !supportsLunar(a.day))))
            throw Error('请补全名称与日期，农历支持 1901–2100 年')
          const keys = data.anniversaries.map((a) => JSON.stringify(a))
          if (new Set(keys).size !== keys.length) throw Error('同一纪念日只需添加一次')
          if (await save({ id: 'calendar', version }, data, '已更新双方的日历设置')) close()
        }}
      >
        <div>
          <h3>每年一起过的日子</h3>
          <small>录入第一次的公历日期，双方可见并能修改。生日可把名称改成具体昵称。</small>
        </div>
        {anniversaries.map((a, i) => {
          const set = (changes: Partial<typeof a>) =>
            update({
              ...prefs,
              anniversaries: anniversaries.map((other, j) => (i === j ? { ...other, ...changes } : other)),
            })
          return (
            <div className="anniversary" key={i}>
              <div className="between">
                <b>纪念日 {i + 1}</b>
                <button
                  type="button"
                  className="icon danger"
                  aria-label={'移除纪念日 ' + (i + 1)}
                  onClick={() => update({ ...prefs, anniversaries: anniversaries.filter((_, j) => j !== i) })}
                >
                  <Trash size={19} />
                </button>
              </div>
              <div className="planFields">
                <Field title="纪念日名称">
                  <input
                    required
                    maxLength={24}
                    value={a.title}
                    placeholder="例如，相遇的那天"
                    onChange={(e) => set({ title: e.target.value })}
                  />
                </Field>
                <Field title="首次日期（公历）">
                  <input
                    type="date"
                    required
                    min="1000-01-01"
                    max="9999-12-31"
                    value={a.day}
                    onChange={(e) => set({ day: e.target.value })}
                  />
                </Field>
              </div>
              <label className="planCheck">
                <input type="checkbox" checked={a.lunar} onChange={(e) => set({ lunar: e.target.checked })} />
                每年按农历过{a.lunar && a.day && supportsLunar(a.day) ? ' · ' + lunarLabel(a.day) : ''}
              </label>
            </div>
          )
        })}
        {anniversaries.length < 40 && (
          <div className="occasionPresets">
            {['结婚纪念日', '恋爱纪念日', '生日', '自定义'].map((s) => (
              <button type="button" className="soft" key={s} onClick={() => add(s === '自定义' ? '' : s)}>
                <Plus size={15} />
                {s}
              </button>
            ))}
          </div>
        )}
        {anniversaries.length > 0 && (
          <small>当年没有对应日期时取该月最后一天；没有对应闰月时用同名普通月。</small>
        )}
        <div className="divider" />
        <h3>在日历上显示的节日</h3>
        <div className="holidayOptions">
          {holidayNames.map((name) => (
            <label className="planCheck" key={name}>
              <input
                type="checkbox"
                checked={!hidden.includes(name)}
                onChange={(e) =>
                  update({
                    ...prefs,
                    hidden: e.target.checked ? hidden.filter((h) => h !== name) : [...hidden, name],
                  })
                }
              />
              {name}
            </label>
          ))}
        </div>
        <small>节日按公历和农历日期标注，不代表法定放假安排。关闭节日不会删除已有计划。</small>
      </Form>
    </Modal>
  )
}
