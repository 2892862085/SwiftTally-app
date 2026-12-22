import { useState } from 'react'
import { Heart, Plus, Shuffle } from '@phosphor-icons/react'
import { cents, monthOf, sum } from '@/lib/ledger'
import { type PlannerRow, netPaid } from '@/lib/planner'
import { useApp } from './context'
import { Cat } from './Art'
import { DateCard, DateEditor, type DateEdit } from './Dates'
import { Planning, RefreshBoard, useBoard } from './Planning'
import { Empty, Field, Segment } from './UI'

export default function Wishes() {
  return (
    <Planning view="wishes">
      <WishPool />
    </Planning>
  )
}

function WishPool() {
  const { items } = useBoard()
  const { space, money, book, hidden, go } = useApp()
  const [edit, setEdit] = useState<DateEdit>()
  const [tab, setTab] = useState('待安排')
  const [cap, setCap] = useState('')
  const [pick, setPick] = useState('')
  const all = items.filter((item) => item.kind === 'date')
  const isMutual = (row: PlannerRow<'date'>) => !row.data.day && row.likes.length === 2
  const mutual = all.filter(isMutual)
  const done = all.filter((row) => row.data.done)
  const planned = all
    .filter((row) => row.data.day && !row.data.done)
    .sort((a, b) => a.data.day.localeCompare(b.data.day))
  const list =
    tab === '已完成'
      ? done
      : tab === '已安排'
        ? planned
        : tab === '都想去'
          ? mutual
          : all.filter((row) => !row.data.day)
  let limit = Infinity,
    invalid = false
  if (!hidden && cap) {
    try {
      limit = cents(cap, true)
    } catch {
      invalid = true
    }
  }
  const underLimit = (r: PlannerRow<'date'>) => r.data.budget_minor <= limit
  const choices = mutual.filter(underLimit)
  const picked = choices.some((row) => row.id === pick) ? pick : ''
  const waiting = tab === '待安排' || tab === '都想去'
  const rows = waiting
    ? list
        .filter(underLimit)
        .sort((a, b) => Number(b.id === picked) - Number(a.id === picked) || b.likes.length - a.likes.length)
    : list
  function suggest() {
    const options = choices.length > 1 ? choices.filter((row) => row.id !== pick) : choices
    if (!options.length) return
    setPick(options[Math.floor(Math.random() * options.length)].id)
    setTab('都想去')
  }
  return (
    <div className="stack">
      <section className="wishBanner">
        <div>
          <h2>下一次，一起去哪？</h2>
          <p>各自提心愿，两个人都点了想去，就可以定日子。</p>
          <div className="wishCounts">
            <span>
              都想去 <b>{mutual.length}</b>
            </span>
            <span>
              已安排 <b>{planned.length}</b>
            </span>
            <span>
              已完成 <b>{done.length}</b>
            </span>
          </div>
        </div>
        {space.decorations && (
          <div className="wishCats" aria-hidden="true">
            <Cat wink />
            <Heart weight="fill" />
            <Cat gray />
          </div>
        )}
      </section>
      <section className="card stack">
        <div className="between">
          <div className="planTitle">
            <h2>我们的心愿</h2>
            <RefreshBoard />
          </div>
          {!book.archived && (
            <button className="soft" disabled={hidden} onClick={() => setEdit({ wish: true })}>
              <Plus size={18} />
              新增心愿
            </button>
          )}
        </div>
        <Segment
          values={['待安排', '都想去', '已安排', '已完成']}
          current={tab}
          choose={(v) => {
            setTab(v)
            setPick('')
          }}
        />
        {hidden && <small>显示金额后可按预算筛选或编辑心愿。</small>}
        {waiting && !hidden && all.length > 0 && (
          <>
            <div className="wishFilter">
              <Field title="这次预算上限（元）">
                <input
                  inputMode="decimal"
                  placeholder="不限"
                  value={cap}
                  maxLength={13}
                  onChange={(e) => {
                    setCap(e.target.value)
                    setPick('')
                  }}
                />
              </Field>
              <button
                className="soft"
                disabled={invalid || !choices.length || (!!picked && choices.length === 1)}
                onClick={suggest}
              >
                <Shuffle size={19} />
                {picked ? (choices.length > 1 ? '换一个' : '已选中') : '随机选约会'}
              </button>
            </div>
            {invalid ? (
              <p className="error" role="alert">
                请填写非负金额，最多两位小数。
              </p>
            ) : (
              <small>从预算内、两人都想去的 {choices.length} 个心愿里挑选。</small>
            )}
          </>
        )}
        {!waiting && list.length > 0 && (
          <div className="between">
            <small>合计预算 {money(sum(list, (r) => r.data.budget_minor))}</small>
            <small>实际净支出 {money(sum(list, netPaid))}</small>
          </div>
        )}
        {rows.length ? (
          <div className="wishGrid">
            {rows.map((item) => (
              <div key={item.id} className={item.id === picked ? 'wishPick' : ''}>
                {picked === item.id && (
                  <b className="planTitle">
                    <Heart weight="fill" />
                    这次就去这里？
                  </b>
                )}
                <DateCard item={item} inPool edit={setEdit} />
              </div>
            ))}
          </div>
        ) : (
          <Empty
            title={
              waiting
                ? cap
                  ? '预算范围内没有匹配的心愿'
                  : tab === '都想去'
                    ? '两人都喜欢的心愿会出现在这里'
                    : '还没有待安排的心愿，写下第一个想法吧'
                : tab === '已完成'
                  ? '完成约会后，在这里重温回忆'
                  : '安排好日期的心愿会同步到情侣日历'
            }
          />
        )}
      </section>
      {edit && (
        <DateEditor
          edit={edit}
          close={() => setEdit(undefined)}
          saved={(d) => {
            if (d.day && !edit.item?.data.day) go('calendar', { day: d.day, month: monthOf(d.day) })
            else {
              setTab(d.done ? '已完成' : d.day ? '已安排' : '待安排')
              setCap('')
              setPick('')
            }
          }}
        />
      )}
    </div>
  )
}
