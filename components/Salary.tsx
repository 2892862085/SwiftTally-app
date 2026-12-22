import { useState, type ReactNode } from 'react'
import {
  ArrowCounterClockwise,
  CalendarCheck,
  Check,
  Clock,
  Coins,
  LockSimple,
  Plus,
  Receipt,
  Trash,
} from '@phosphor-icons/react'
import { days, monthOf, monthShift, sum } from '@/lib/ledger'
import { refOf, salaryFor, type PlannerRow } from '@/lib/planner'
import {
  calculateSalary,
  duration,
  parseSalary,
  payParts,
  salaryDraft,
  type PayPart,
  type PayResult,
  type SalaryDraft,
  type SalarySheet,
} from '@/lib/salary'
import { useApp } from './context'
import { LinkedEntry, Planning, RemoveItem, useBoard } from './Planning'
import { Field, Info, Segment } from './UI'

export default function Salary() {
  const { month } = useApp()
  // 切月或临时隐藏金额不丢失输入。只在本页内存保留，离开或退出登录即释放。
  const [drafts, setDrafts] = useState<Record<string, LocalDraft | undefined>>({})
  return (
    <Planning view="salary">
      <SalaryMonth
        draft={drafts[month]}
        remember={(value) => setDrafts((old) => ({ ...old, [month]: value }))}
      />
    </Planning>
  )
}

type LocalDraft = { version: number; fields: SalaryDraft }
type DraftProps = { draft?: LocalDraft; remember: (value?: LocalDraft) => void }

function SalaryMonth(props: DraftProps) {
  const { items } = useBoard()
  const { month } = useApp()
  const item = salaryFor(items, month)
  return (
    <Calculator
      key={item?.version ?? 0}
      {...props}
      item={item}
      previous={salaryFor(items, monthShift(month, -1))}
    />
  )
}

type SheetRow = PlannerRow<'salary'>
function Calculator({
  item,
  previous,
  draft,
  remember,
}: DraftProps & { item?: SheetRow; previous?: SheetRow }) {
  const { month, money, notify } = useApp()
  const { save, busy } = useBoard()
  const initial = salaryDraft(month, item?.data)
  const version = item?.version ?? 0
  const d = draft?.version === version ? draft.fields : initial
  const [message, setMessage] = useState('')
  const update = (next: Partial<SalaryDraft>) => {
    setMessage('')
    remember({ version, fields: { ...d, ...next } })
  }
  const allowance = d.mode === 'allowance'
  let sheet: SalarySheet | undefined
  let result: PayResult | undefined
  let error = ''
  try {
    sheet = parseSalary(month, d)
    result = calculateSalary(sheet)
  } catch (err) {
    error = (err as Error).message
  }
  const changed = !item || JSON.stringify(d) !== JSON.stringify(initial)
  const decimal = (
    field:
      | 'base'
      | 'commission'
      | 'rate'
      | 'attendance'
      | 'hourly'
      | 'tax'
      | 'living'
      | 'allowance'
      | 'insurance'
      | 'fund'
      | 'hours',
    title: string,
    placeholder = '0.00',
  ) => (
    <Field title={title}>
      <input
        inputMode="decimal"
        maxLength={13}
        placeholder={placeholder}
        value={d[field]}
        onChange={(e) => update({ [field]: e.target.value })}
      />
    </Field>
  )
  const toggle = (field: 'hasInsurance' | 'hasFund', label: string) => (
    <label className="between">
      {label}
      <input
        type="checkbox"
        className="preferenceSwitch"
        checked={d[field]}
        onChange={(e) => update({ [field]: e.target.checked })}
      />
    </label>
  )
  function usePrevious() {
    if (!previous) return
    const copy = salaryDraft(month, previous.data)
    // 工资结构可以沿用，但上月实际总工时不代表这个月。
    update({ ...copy, workDays: salaryDraft(month).workDays, hours: '' })
    notify('已带入上月参数，请核对本月业绩、件数和出勤')
  }
  return (
    <div className="payLayout">
      <form
        className="stack payForm"
        onSubmit={async (e) => {
          e.preventDefault()
          if (!sheet || !result || error) return
          if (!result.gross) {
            setMessage(allowance ? '请输入收到的生活费' : '请填写至少一项收入')
            return
          }
          if (
            await save({ id: 'salary-' + month, version }, sheet, '已保存 ' + month + ' 试算，不会自动记账')
          )
            remember()
        }}
      >
        <section className="card stack">
          <div className="between">
            <h2>{month.replace('-', ' 年 ')} 月</h2>
            {previous && !item && (
              <button className="link" type="button" onClick={usePrevious}>
                <ArrowCounterClockwise size={18} />
                沿用上月
              </button>
            )}
            {item && <RemoveItem item={item} name={month + ' 试算'} onRemoved={() => remember()} />}
          </div>
          <Segment
            values={['工资收入', '生活费收入']}
            current={allowance ? '生活费收入' : '工资收入'}
            choose={(v) => update({ mode: v === '工资收入' ? 'salary' : 'allowance' })}
          />
          {allowance ? (
            <>
              {decimal('allowance', '每月收到的生活费（元）')}
              <small>适用于按月收到生活费、没有固定工时的情况，不折算时薪。</small>
            </>
          ) : (
            <>
              <div className="between">
                <h3>计薪方式</h3>
                <small>可多选，金额单位为元</small>
              </div>
              <div className="payOptions">
                {(Object.keys(payParts) as PayPart[]).map((k) => (
                  <button
                    key={k}
                    type="button"
                    aria-pressed={d.enabled[k]}
                    onClick={() => update({ enabled: { ...d.enabled, [k]: !d.enabled[k] } })}
                  >
                    {d.enabled[k] && <Check weight="bold" size={15} />}
                    {payParts[k]}
                  </button>
                ))}
              </div>
              {!Object.values(d.enabled).some(Boolean) && <p className="notice">请至少选择一种计薪方式。</p>}
              {(d.enabled.base || d.enabled.attendance) && (
                <div className="planFields">
                  {d.enabled.base && decimal('base', '每月底薪')}
                  {d.enabled.attendance && decimal('attendance', '全勤奖')}
                </div>
              )}
              {d.enabled.commission && (
                <div className="payGroup">
                  <div className="between">
                    <b>提成</b>
                    <label className="flex gap-2 items-center">
                      <input
                        type="checkbox"
                        checked={d.percent}
                        onChange={(e) => update({ percent: e.target.checked, commission: '' })}
                      />
                      按业绩比例
                    </label>
                  </div>
                  <div className="planFields">
                    {decimal('commission', d.percent ? '月业绩' : '提成金额')}
                    {d.percent && decimal('rate', '提成比例（%）', '例如 3.5')}
                  </div>
                  {d.percent && result && <small>预计提成 {money(result.commission)}</small>}
                </div>
              )}
              {d.enabled.hourly && (
                <div className="planFields">
                  {decimal('hourly', '每小时工资')}
                  <div className="payCalc">
                    <small>按本月总工时计薪</small>
                    <b>{result ? money(result.hourly) : '—'}</b>
                  </div>
                </div>
              )}
              {d.enabled.pieces && (
                <div className="payGroup">
                  <div className="between">
                    <b>计件工资</b>
                    <small>小计 {result ? money(result.pieces) : '—'}</small>
                  </div>
                  {d.pieces.map((p, i) => (
                    <div className="payPiece" key={i}>
                      <Field title="件数">
                        <input
                          inputMode="numeric"
                          maxLength={8}
                          placeholder="0"
                          value={p.count}
                          onChange={(e) =>
                            update({
                              pieces: d.pieces.map((row, j) =>
                                i === j ? { ...row, count: e.target.value } : row,
                              ),
                            })
                          }
                        />
                      </Field>
                      <span>×</span>
                      <Field title="每件单价">
                        <input
                          inputMode="decimal"
                          maxLength={13}
                          placeholder="0.00"
                          value={p.price}
                          onChange={(e) =>
                            update({
                              pieces: d.pieces.map((row, j) =>
                                i === j ? { ...row, price: e.target.value } : row,
                              ),
                            })
                          }
                        />
                      </Field>
                      {d.pieces.length > 1 && (
                        <button
                          type="button"
                          className="icon danger"
                          aria-label={'移除第 ' + (i + 1) + ' 项计件'}
                          onClick={() => update({ pieces: d.pieces.filter((_, j) => j !== i) })}
                        >
                          <Trash />
                        </button>
                      )}
                    </div>
                  ))}
                  {d.pieces.length < 12 && (
                    <button
                      type="button"
                      className="link"
                      onClick={() => update({ pieces: [...d.pieces, { count: '', price: '' }] })}
                    >
                      <Plus />
                      新增单价
                    </button>
                  )}
                </div>
              )}
            </>
          )}
        </section>
        {!allowance && (
          <>
            <section className="card stack">
              <div className="between">
                <h2>上班时间</h2>
                <Clock size={24} className="text-green" weight="duotone" />
              </div>
              <div className="planFields">
                <Field title="几点上班">
                  <input type="time" value={d.start} onChange={(e) => update({ start: e.target.value })} />
                </Field>
                <Field title="几点下班">
                  <input type="time" value={d.end} onChange={(e) => update({ end: e.target.value })} />
                </Field>
                <Field title="每天休息（分钟）">
                  <input
                    inputMode="numeric"
                    maxLength={4}
                    value={d.rest}
                    onChange={(e) => update({ rest: e.target.value })}
                  />
                </Field>
                <Field title="本月出勤（天）">
                  <input
                    inputMode="numeric"
                    maxLength={2}
                    value={d.workDays}
                    onChange={(e) => update({ workDays: e.target.value })}
                  />
                </Field>
              </div>
              {result && (
                <div className="shiftStrip">
                  <CalendarCheck size={23} weight="duotone" />
                  <span>
                    {result.work.overnight ? '次日下班 · ' : ''}每天 {duration(result.work.minutes)}，本月{' '}
                    {duration(result.seconds / 60)}
                  </span>
                </div>
              )}
              <small>
                默认按本月周一至周五估算，请按实际休假、调休和加班修改。下班早于上班时按跨夜班计算。
              </small>
              {decimal('hours', '实际总工时（小时，可选）', '留空按每天工时 × 出勤天数')}
              <small>填写后按实际总工时算工时工资、时薪和每秒收入，最多 {days(month) * 24} 小时。</small>
            </section>
            <section className="card stack">
              <h2>五险一金与扣款</h2>
              <div className="planFields">
                <div className="payGroup">
                  {toggle('hasInsurance', '缴纳五险')}
                  {d.hasInsurance && decimal('insurance', '五险个人月缴合计')}
                </div>
                <div className="payGroup">
                  {toggle('hasFund', '缴纳公积金')}
                  {d.hasFund && decimal('fund', '公积金单边（月缴）')}
                </div>
              </div>
              {d.hasFund && sheet && (
                <p className="notice">
                  个人缴 {money(sheet.fund_minor ?? 0)}，按单位等额缴存，双边合计{' '}
                  {money((sheet.fund_minor ?? 0) * 2)}。只从工资中扣个人一份。
                </p>
              )}
              {decimal('tax', '个税及其他扣款（选填）')}
              <small>按工资单填写个人实际扣款，不含单位缴纳的五险，不自动推算税率。</small>
            </section>
          </>
        )}
        <section className="card stack">
          <h2>生活开销</h2>
          {decimal('living', '预计每月生活费支出（选填）')}
          <small>只用于估算还能攒下多少，不会重复扣除账本中的真实支出。</small>
          {result && result.gross > 0 && (
            <div className="planMetrics payPreview">
              <div>
                <small>预计到手</small>
                <strong>{money(result.net, true)}</strong>
              </div>
              {!allowance && (
                <div>
                  <small>每秒赚</small>
                  <strong>{speedLabel(result.perSecond)}</strong>
                </div>
              )}
              <div>
                <small>可用结余</small>
                <strong>{money(result.liquid, true)}</strong>
              </div>
            </div>
          )}
          {(error || message) && (
            <p role="alert" className="error">
              {error || message}
            </p>
          )}
          <button className="primary" disabled={busy || !!error || !changed}>
            {busy ? '正在保存…' : changed ? '保存本月试算' : '已保存本月试算'}
          </button>
          {item && changed && (
            <button
              type="button"
              className="link"
              onClick={() => {
                setMessage('')
                remember()
              }}
            >
              恢复已保存的参数
            </button>
          )}
        </section>
      </form>
      <aside className="stack payResults">
        <PayHero result={result} allowance={allowance} />
        {error && <p className="error">{error}</p>}
        {sheet && result && <PayBreakdown sheet={sheet} result={result} />}
        <SalaryPosting item={item} result={result} changed={changed} />
        <YearSummary />
      </aside>
    </div>
  )
}

function speedLabel(speed: number) {
  return (
    '¥' + speed.toFixed(speed > 0 && speed < 0.0001 ? Math.min(10, 1 - Math.floor(Math.log10(speed))) : 5)
  )
}

function PayHero({ result, allowance }: { result?: PayResult; allowance: boolean }) {
  const { money } = useApp()
  const speed = result?.perSecond
  return (
    <section className="payHero" aria-live="polite">
      <div className="between">
        <span>预计每月到手</span>
        <LockSimple size={21} weight="duotone" />
      </div>
      <strong className="money" data-testid="net-pay">
        {result ? money(result.net) : '—'}
      </strong>
      {allowance ? (
        <div className="payRates">扣除生活开销后 {result ? money(result.liquid) : '—'}</div>
      ) : (
        <div className="payRates">
          <span>
            每秒赚<b data-testid="per-second">{speed === undefined ? '—' : speedLabel(speed)}</b>
          </span>
          <span>
            到手时薪<b>{result ? money(result.hourlyNet) : '—'}</b>
          </span>
          <span>
            每个工作日<b>{result ? money(result.daily) : '—'}</b>
          </span>
        </div>
      )}
    </section>
  )
}

function YearSummary() {
  const { month, money, setMonth } = useApp()
  const { items } = useBoard()
  const year = month.slice(0, 4)
  const rows = items
    .filter((row): row is SheetRow => row.kind === 'salary' && row.id.startsWith('salary-' + year + '-'))
    .map((row) => ({ month: row.id.slice(7), ...calculateSalary(row.data) }))
    .sort((a, b) => a.month.localeCompare(b.month))
  if (!rows.length) return null
  return (
    <section className="card stack payYear">
      <div className="between">
        <h3>{year} 年试算汇总</h3>
        <small>已存 {rows.length} 个月</small>
      </div>
      <div>
        <Info label="预计到手合计">{money(sum(rows, (r) => r.net))}</Info>
        <Info label="可用现金结余">{money(sum(rows, (r) => r.liquid))}</Info>
        <Info label="双边公积金 · 受限">{money(sum(rows, (r) => r.restricted))}</Info>
      </div>
      <div className="payOptions">
        {rows.map((row) => (
          <button
            type="button"
            key={row.month}
            aria-pressed={row.month === month}
            onClick={() => {
              setMonth(row.month)
              window.scrollTo({ top: 0 })
            }}
          >
            {Number(row.month.slice(5))} 月
          </button>
        ))}
      </div>
      <small>仅累加已保存的月份，包含生活费收入，不代表实际到账或公积金余额。</small>
    </section>
  )
}

function PayBreakdown({ sheet: s, result: r }: { sheet: SalarySheet; result: PayResult }) {
  const { money } = useApp()
  const line = (label: ReactNode, value: number) => <Info label={label}>{money(value)}</Info>
  return (
    <section className="card stack payBreakdown">
      {s.mode === 'salary' && (
        <div>
          <h3 className="planTitle">
            <Receipt size={22} weight="duotone" />
            工资明细
          </h3>
          {s.base_minor !== undefined && line('底薪', s.base_minor)}
          {s.commission && line('提成', r.commission)}
          {s.attendance_minor !== undefined && line('全勤奖', s.attendance_minor)}
          {s.hourly_minor !== undefined && line('工时工资', r.hourly)}
          {!!s.pieces?.length && line('计件合计', r.pieces)}
          <div className="divider" />
          {line('应发合计', r.gross)}
          {s.insurance_minor !== undefined && line('五险个人扣款', -s.insurance_minor)}
          {s.fund_minor !== undefined && line('个人公积金', -s.fund_minor)}
          {!!s.tax_minor && line('个税及其他', -s.tax_minor)}
          <small>每秒收入 = 到手 ÷ {r.seconds.toLocaleString('zh-CN')} 工作秒，不含公积金。</small>
        </div>
      )}
      <div>
        <h3 className="planTitle">
          <Coins size={22} weight="duotone" />
          本月能攒多少
        </h3>
        {line('预计生活支出', s.living_minor)}
        {line(r.liquid < 0 ? '可用现金缺口' : '可用现金结余', Math.abs(r.liquid))}
        {s.fund_minor !== undefined && (
          <div className="lockedFund">
            <Info
              label={
                <span className="planTitle">
                  <LockSimple weight="fill" />
                  双边公积金
                </span>
              }
            >
              {money(r.restricted)}
            </Info>
            <small>受限储蓄，不计入可用余额和收入流水。</small>
          </div>
        )}
        <div className="divider" />
        {line(r.totalSaved < 0 ? '预计净减少' : '预计净积累', Math.abs(r.totalSaved))}
        {r.liquid < 0 && <small className="danger">现金结余为负，不能用公积金抵扣生活开销。</small>}
      </div>
    </section>
  )
}

function SalaryPosting({ item, changed, result }: { item?: SheetRow; changed: boolean; result?: PayResult }) {
  const { month, open, today, now } = useApp()
  const future = month > monthOf(today)
  return (
    <section className="card stack">
      <h3>实际到账</h3>
      {item?.entries.length ? (
        <>
          <small>已关联收入。修改试算不改动原流水。</small>
          <LinkedEntry entry={item.entries[0]} />
        </>
      ) : (
        <>
          <small>
            {future
              ? '未来月份可先保存试算，到账后再记。'
              : '保存试算不会入账。实际到账后，核对金额、时间和收款账户再保存。'}
          </small>
          <button
            type="button"
            className="soft"
            disabled={changed || !result?.net || future}
            onClick={() => {
              if (!item || !result) return
              const allowance = item.data.mode === 'allowance'
              open({
                kind: 'new',
                draft: {
                  kind: '收入',
                  category: allowance ? '其他收入' : '工资',
                  amount: result.net,
                  title: month + (allowance ? ' 生活费' : ' 工资'),
                  time: now,
                  planner: refOf(item),
                },
              })
            }}
          >
            按到手金额记收入
          </button>
        </>
      )}
    </section>
  )
}
