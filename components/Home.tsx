import { useState } from 'react'
import {
  ArrowRight,
  CalendarBlank,
  CalendarHeart,
  Calculator,
  CaretRight,
  CheckCircle,
  Eye,
  EyeSlash,
  Heart,
  HourglassMedium,
  Sparkle,
  Target,
  PawPrint,
  Lightning,
} from '@phosphor-icons/react'
import { dayLabel, monthOf, reserve, spentOn, together, days, type Goal } from '@/lib/ledger'
import { useApp } from './context'
import { Bar, DaysList, Empty, Mark, More } from './UI'
import { Cat } from './Art'

export function Hero() {
  const { book, space, report: r, hidden, money, toggle, go, month, today, open } = useApp()
  const { net } = together(book),
    totals = together(book, r.rows)
  const current = month === monthOf(today),
    past = month < monthOf(today)
  const value = book.shared ? r.spent : r.budget ? r.remaining : r.spent
  return (
    <section className="hero">
      <div className="flex items-center gap-1">
        <span>
          {book.shared
            ? '本月共同支出'
            : r.budget
              ? r.remaining < 0
                ? '本月预算超出'
                : '本月预算剩余'
              : '本月净支出'}
        </span>
        <button className="icon" onClick={toggle} aria-label={hidden ? '显示金额' : '隐藏金额'}>
          {hidden ? <EyeSlash size={21} /> : <Eye size={21} />}
        </button>
      </div>
      <button
        className={'heroNumber money ' + (Math.abs(value) >= 1e7 ? 'large' : '')}
        onClick={() => go(book.shared ? 'together' : 'budget')}
      >
        {money(r.budget && !book.shared ? Math.abs(value) : value)}
      </button>
      {space.decorations && (
        <div className="mascot">
          <Cat wink />
          <Sparkle className="star1" weight="fill" />
          <Sparkle className="star2" weight="fill" />
          <Sparkle className="star3" />
          <PawPrint className="paw1" weight="fill" />
          <PawPrint className="paw2" weight="fill" />
        </div>
      )}
      {book.shared ? (
        <div className="between herofig">
          <span>我承担 {money(totals.share)}</span>
          <span>对方承担 {money(totals.total - totals.share)}</span>
        </div>
      ) : r.budget ? (
        <button onClick={() => go('budget')} className="w-full block">
          <Bar value={r.spent} total={r.budget.total} />
          <div className="between herofig">
            <span>已用 {money(r.spent)}</span>
            <span>总额 {money(r.budget.total, true)}</span>
          </div>
        </button>
      ) : (
        <div className="herofig">本月收入 {money(r.earned)}</div>
      )}
      <button
        className="heroLink between w-full"
        onClick={() => (book.shared ? go('together') : r.budget ? go('budget') : open({ kind: 'budget' }))}
      >
        <span>
          {book.shared
            ? '整本' + (net === 0 ? '已结清' : net > 0 ? '我应收 ' + money(net) : '我应付 ' + money(-net))
            : !r.budget
              ? '设本月预算'
              : current
                ? r.remaining < r.reserved
                  ? '每天可安排 ' + money(0) + '，缺口 ' + money(r.reserved - r.remaining)
                  : '预留待缴后，每天可安排 ' + money(r.daily)
                : past
                  ? '实际日均支出 ' + money(Math.round(r.spent / days(month)))
                  : '待缴合计 ' + money(r.reserved)}
        </span>
        <CaretRight weight="bold" size={17} />
      </button>
    </section>
  )
}
export function BillCard({ compact = false }: { compact?: boolean }) {
  const { report: r, book, go, money, open, today } = useApp()
  if (compact && (!r.bills.length || book.shared)) return null
  if (compact)
    return (
      <button className="mobileBill" onClick={() => go('budget')}>
        <span className="between">
          <span className="flex items-center gap-2">
            <CalendarBlank size={22} />
            本月还有 {r.bills.length} 笔待缴
          </span>
          <CaretRight />
        </span>
        <span className="block text-sm mt-3">
          {r.bills
            .slice(0, 2)
            .map((x) => x.name)
            .join('和')}
          {r.bills.length > 2 ? '等' : ''}合计 {money(r.reserved, true)}
          {r.budget ? '，已帮你预留。' : ''}
        </span>
      </button>
    )
  if (book.shared)
    return (
      <div className="card stack">
        <h2 className="flex gap-2 items-center">
          <Heart className="text-green" size={22} />
          共同账本
        </h2>
        <p>双方共享收支、分摊、日历和心愿。个人账户、薪资试算与想买清单仅自己可见。</p>
        <button className="soft" onClick={() => go('together')}>
          查看往来与结算 <ArrowRight />
        </button>
      </div>
    )
  return (
    <section className="card billcard">
      <div className="between">
        <h2 className="flex items-center gap-2">
          <CalendarBlank size={23} className="text-green" />
          本月待缴{r.bills.length > 0 && <span className="count">{r.bills.length}</span>}
        </h2>
        <button className="icon" aria-label="查看账单日历" onClick={() => go('budget')}>
          <CaretRight size={18} />
        </button>
      </div>
      {r.bills.length ? (
        <>
          {r.bills.slice(0, 3).map((b) => (
            <button key={b.id} className="entry" onClick={() => open({ kind: 'bill', bill: b })}>
              <Mark name={['电费', '宽带'].includes(b.name) ? b.name : '账单'} />
              <span className="entrytext">
                <span>
                  <strong className="block">{b.name}</strong>
                  <small>
                    {dayLabel(b.due)}
                    {b.due < today ? ' · 逾期' : ' 到期'}
                  </small>
                </span>
                <b className="money">{money(b.left, true)}</b>
              </span>
            </button>
          ))}
          <div className="reserved">
            <CheckCircle size={18} weight="fill" />
            {r.budget ? '预算已预留' : '待缴合计'} <b>{money(r.reserved, true)}</b>
          </div>
        </>
      ) : (
        <Empty title="本月没有待缴账单" action="添加固定账单" onClick={() => open({ kind: 'rule' })} />
      )}
    </section>
  )
}
export function GoalCard({ goal: g }: { goal: Goal }) {
  const { book, money, open } = useApp()
  const n = g.target ? reserve(book, g) : spentOn(book, g),
    total = g.target || g.cap
  return (
    <section className="card goalcard">
      <button className="w-full" onClick={() => open({ kind: 'goal', id: g.id })}>
        <div className="flex items-center gap-3">
          <div className="grow text-left">
            <h3>{g.name}</h3>
            <small>{g.deadline ? dayLabel(g.deadline) + ' 前' : '不限期'}</small>
          </div>
          <Target size={48} weight="duotone" className="text-green" />
        </div>
        <div className="between mb-2 mt-4 text-sm">
          <span>
            {g.target ? '已存' : '已花'} <b className="text-green">{money(n, true)}</b>
          </span>
          <span className="text-muted">
            {g.target ? '目标' : '限额'} {money(total, true)}
          </span>
        </div>
        <Bar value={n} total={total} />
      </button>
      <button
        className="soft mt-5 w-full"
        onClick={() => open({ kind: g.target && !book.shared ? 'forecast' : 'goal', id: g.id })}
      >
        <Calculator size={19} />
        {g.target && !book.shared ? '存钱试算' : '查看目标'}
      </button>
    </section>
  )
}
export function Rail() {
  const { book, go, page, open, report: r, money } = useApp()
  const goal = book.goals.find((g) => g.state === '进行中')
  return (
    <aside className="rail">
      {page !== 'budget' && page !== 'together' && <BillCard />}
      {page !== 'goals' && (
        <section className="card railgoal">
          <div className="between">
            <h2 className="flex items-center gap-2">
              <Target size={23} className="text-green" />
              存钱目标
            </h2>
            <button className="icon" aria-label="查看全部目标" onClick={() => go('goals')}>
              <CaretRight size={18} />
            </button>
          </div>
          {goal ? (
            <GoalCard goal={goal} />
          ) : (
            <Empty
              title="给下一个心愿留点钱"
              action={!book.archived ? '新建目标' : undefined}
              onClick={() => open({ kind: 'createGoal' })}
            />
          )}
        </section>
      )}
      {page !== 'insights' && !book.shared && (
        <section className="card">
          <div className="between">
            <h2>本月收支</h2>
            <More onClick={() => go('insights')}>分析</More>
          </div>
          <div className="grid grid-cols-2 mt-3">
            <div>
              <small>收入</small>
              <strong className="block mt-1 text-green">{money(r.earned)}</strong>
            </div>
            <div>
              <small>结余</small>
              <strong className="block mt-1">{money(r.earned - r.spent)}</strong>
            </div>
          </div>
        </section>
      )}
    </aside>
  )
}
export function Home() {
  const { space, report, go, open, month, today } = useApp()
  const [q, setQ] = useState('')
  function ask() {
    go('assistant', { question: q.trim() })
  }
  const rows = report.rows.filter((r, i, a) => i < 4 || r.time.slice(0, 10) === a[3]?.time.slice(0, 10))
  return (
    <div className="home">
      <Hero />
      <PlanShortcuts />
      {space.assistant ? (
        <form
          className="ask"
          onSubmit={(e) => {
            e.preventDefault()
            ask()
          }}
        >
          <Sparkle size={24} weight="duotone" />
          <input
            placeholder="问栗子，或说一句记账..."
            aria-label="问栗子"
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
          <button className="icon" aria-label="打开栗子助手">
            <CaretRight size={18} weight="bold" />
          </button>
        </form>
      ) : (
        <button className="ask" onClick={() => open({ kind: 'templates' })}>
          <Lightning size={22} />
          常用模板
          <CaretRight className="ml-auto" />
        </button>
      )}
      <section className="recent">
        <DaysList rows={rows} home limit={8} />
        {!rows.length && !today.startsWith(month) && <Empty title="本月还没有流水" />}
      </section>
      <BillCard compact />
    </div>
  )
}

export function PlanShortcuts({ pair }: { pair?: boolean }) {
  const { book, go } = useApp()
  const shared = pair ?? book.shared
  return (
    <div className="planShortcuts">
      <button onClick={() => go(shared ? 'calendar' : 'salary')}>
        <span className="mark">
          {shared ? <CalendarHeart size={24} weight="duotone" /> : <Calculator size={24} weight="duotone" />}
        </span>
        <span>
          <strong>{shared ? '情侣日历' : '薪资计算器'}</strong>
          <small>{shared ? '每日收支与纪念日' : '算到手和每秒收入'}</small>
        </span>
        <CaretRight size={16} />
      </button>
      <button onClick={() => go(shared ? 'wishes' : 'cooling')}>
        <span className="mark peach">
          {shared ? <Heart size={24} weight="duotone" /> : <HourglassMedium size={24} weight="duotone" />}
        </span>
        <span>
          <strong>{shared ? '约会心愿池' : '消费冷静期'}</strong>
          <small>{shared ? '一起选下次约会' : '想买的先放一放'}</small>
        </span>
        <CaretRight size={16} />
      </button>
    </div>
  )
}
