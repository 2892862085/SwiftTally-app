'use client'

import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import {
  Acorn,
  Butterfly,
  CalendarHeart,
  CaretDown,
  CaretLeft,
  CaretRight,
  Clock,
  Coffee,
  Flower,
  Gift,
  Heart,
  IceCream,
  Leaf,
  Plant,
  Snowflake,
  Sparkle,
  Sun,
} from '@phosphor-icons/react'
import { days, fmt, monthOf, monthShift, pad, shiftDay } from '@/lib/ledger'
import { Cat } from './Art'
import { useApp } from './context'
import { Modal } from './UI'

const monthIcons = [
  Snowflake,
  Heart,
  Plant,
  Flower,
  Butterfly,
  Sun,
  IceCream,
  Leaf,
  Acorn,
  Coffee,
  Sparkle,
  Gift,
]

type Bounds = { min?: string; max?: string }

/** 同日收支分别占一行，退款只冲减支出；金额隐藏时 title 与辅助读屏也不得泄漏。 */
export function DayAmounts({ totals }: { totals?: { earned: number; spent: number } }) {
  const { hidden } = useApp()
  if (hidden || !totals || (!totals.earned && !totals.spent)) return <small />
  function line(value: number, earned: boolean) {
    if (!value) return null
    const caption = (earned ? '收入' : value < 0 ? '净退回' : '支出') + ' ¥' + fmt(Math.abs(value))
    const amount = Math.abs(value)
    const compact = (unit: number) => Number((amount / unit).toFixed(amount >= unit * 100 ? 0 : 1))
    const text =
      (earned ? '+' : value < 0 ? '退' : '') +
      (amount >= 1e10
        ? compact(1e10) + '亿'
        : amount >= 1e6
          ? compact(1e6) + '万'
          : fmt(amount, true).replaceAll(',', ''))
    return (
      <small
        className={earned ? 'dayIncome' : 'dayCost'}
        title={caption}
        aria-label={caption}
        data-dense={text.length >= 7}
      >
        {text}
      </small>
    )
  }
  return (
    <>
      {line(totals.earned, true)}
      {line(totals.spent, false)}
    </>
  )
}
function outside(value: string, { min, max }: Bounds) {
  return !!((min && value < min.slice(0, value.length)) || (max && value > max.slice(0, value.length)))
}

function CalendarHeader({
  children,
  step,
  prev,
  next,
  unit,
}: {
  children: ReactNode
  step: (by: number) => void
  prev: boolean
  next: boolean
  unit: '年' | '月'
}) {
  const { space } = useApp()
  return (
    <div className="paperHeader">
      {space.decorations && (
        <div className="calendarCat" aria-hidden="true">
          <Sparkle weight="fill" size={14} />
          <Cat wink />
          <Sparkle weight="fill" size={10} />
        </div>
      )}
      <button
        type="button"
        className="icon"
        aria-label={unit === '年' ? '上一年' : '上个月'}
        disabled={!prev}
        onClick={() => step(-1)}
      >
        <CaretLeft weight="bold" />
      </button>
      <div aria-live="polite">{children}</div>
      <button
        type="button"
        className="icon"
        aria-label={unit === '年' ? '下一年' : '下个月'}
        disabled={!next}
        onClick={() => step(1)}
      >
        <CaretRight weight="bold" />
      </button>
    </div>
  )
}

export function MonthGrid({
  value,
  onChange,
  ...bounds
}: Bounds & {
  value: string
  onChange: (month: string) => void
}) {
  const { today } = useApp()
  const [year, setYear] = useState(+value.slice(0, 4))
  const current = monthOf(today)
  return (
    <>
      <section className="paperCalendar">
        <CalendarHeader
          unit="年"
          step={(by) => setYear(year + by)}
          prev={year > 1000 && !outside(String(year - 1), bounds)}
          next={year < 9999 && !outside(String(year + 1), bounds)}
        >
          {year} 年
        </CalendarHeader>
        <div className="monthGrid">
          {monthIcons.map((Icon, i) => {
            const m = year + '-' + pad(i + 1)
            return (
              <button
                type="button"
                key={m}
                disabled={outside(m, bounds)}
                aria-current={m === current ? 'date' : undefined}
                aria-pressed={m === value}
                onClick={() => onChange(m)}
              >
                <Icon size={24} weight="duotone" aria-hidden="true" />
                {i + 1} 月
              </button>
            )
          })}
        </div>
      </section>
      <button
        type="button"
        className="quickDate mx-auto mt-3"
        disabled={outside(current, bounds)}
        onClick={() => onChange(current)}
      >
        <CalendarHeart size={20} weight="duotone" />
        回到本月
      </button>
    </>
  )
}

export function CalendarDays({
  month,
  changeMonth,
  showMonths,
  selected,
  select,
  detail,
  ...bounds
}: Bounds & {
  month: string
  changeMonth: (month: string) => void
  showMonths: () => void
  selected: string
  select: (day: string) => void
  detail?: (day: string) => ReactNode
}) {
  const { today, space } = useApp()
  const grid = useRef<HTMLDivElement>(null)
  const first = month + '-01'
  const start = new Date(first).getUTCDay() || 7
  const [cursor, setCursor] = useState('')
  const pending = useRef('')
  const tabDay = [cursor, selected, today, bounds.min?.slice(0, 10), first].find(
    (d) => d?.startsWith(month) && !outside(d, bounds),
  )
  useLayoutEffect(() => {
    if (pending.current) {
      grid.current?.querySelector<HTMLButtonElement>('[data-date="' + pending.current + '"]')?.focus()
      pending.current = ''
    }
  }, [month, cursor])
  const step = (by: number) => changeMonth(monthShift(month, by))
  return (
    <section className={'paperCalendar' + (detail ? ' ledgerCalendar' : '')} data-cat={space.decorations}>
      <CalendarHeader
        unit="月"
        step={step}
        prev={month > '1000-01' && !outside(monthShift(month, -1), bounds)}
        next={month < '9999-12' && !outside(monthShift(month, 1), bounds)}
      >
        <button type="button" onClick={showMonths}>
          {month.slice(0, 4)} 年 {Number(month.slice(5))} 月 <CaretDown size={16} weight="bold" />
        </button>
      </CalendarHeader>
      <div ref={grid} className="calendarDays">
        {Array.from('一二三四五六日').map((d) => (
          <small key={d}>{d}</small>
        ))}
        {Array.from({ length: days(month) }, (_, i) => {
          const date = month + '-' + pad(i + 1)
          return (
            <button
              key={date}
              type="button"
              data-date={date}
              tabIndex={date === tabDay ? 0 : -1}
              style={!i ? { gridColumnStart: start } : undefined}
              disabled={outside(date, bounds)}
              aria-pressed={date === selected}
              aria-current={date === today ? 'date' : undefined}
              onFocus={() => setCursor(date)}
              onKeyDown={(e) => {
                const shifts: Record<string, number> = {
                  ArrowLeft: -1,
                  ArrowRight: 1,
                  ArrowUp: -7,
                  ArrowDown: 7,
                }
                if (!shifts[e.key]) return
                e.preventDefault()
                const next = shiftDay(date, shifts[e.key])
                if (next.length !== 10 || next < '1000-01-01' || outside(next, bounds)) return
                pending.current = next
                setCursor(next)
                if (monthOf(next) !== month) changeMonth(monthOf(next))
              }}
              onClick={() => select(date)}
            >
              <span className="dayNumber">
                <span className="sr-only">
                  {date.slice(0, 4)}年{Number(month.slice(5))}月
                </span>
                {i + 1}
                <span className="sr-only">日</span>
              </span>
              {detail?.(date)}
            </button>
          )
        })}
      </div>
    </section>
  )
}

type DateProps = Bounds & {
  label: string
  name?: string
  defaultValue?: string
  value?: string
  onChange?: (value: string) => void
  withTime?: boolean
  compact?: boolean
  clearable?: boolean
}

export function DateField({
  name,
  label,
  value,
  defaultValue = '',
  onChange,
  compact,
  ...options
}: DateProps) {
  const { today } = useApp()
  const [local, setLocal] = useState(defaultValue)
  const [open, setOpen] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const current = value ?? local
  const day = current.slice(0, 10)
  const caption =
    compact && day === today
      ? '今天'
      : compact && day === shiftDay(today, -1)
        ? '昨天'
        : compact && day.slice(0, 4) === today.slice(0, 4)
          ? day.slice(5).replace('-', '/')
          : day.replaceAll('-', '/')
  function close() {
    setOpen(false)
    requestAnimationFrame(() => trigger.current?.focus({ preventScroll: true }))
  }
  return (
    <div className={compact ? 'min-w-0' : 'field'}>
      {!compact && <span>{label}</span>}
      {name && <input type="hidden" name={name} value={current} />}
      <button
        type="button"
        ref={trigger}
        className="dateTrigger"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={label}
        aria-description={current.replace('T', ' ') || '未选择'}
        onClick={() => setOpen(true)}
      >
        <CalendarHeart size={22} weight="duotone" />
        {current ? (
          <span>
            {caption}
            {options.withTime && (
              <>
                {' '}
                <b>{current.slice(11, 16)}</b>
              </>
            )}
          </span>
        ) : (
          <span className="text-muted">选择日期</span>
        )}
        <CaretDown weight="bold" size={16} />
      </button>
      {open &&
        createPortal(
          <DatePicker
            {...options}
            label={label}
            value={current}
            close={close}
            choose={(v) => {
              setLocal(v)
              onChange?.(v)
              close()
            }}
          />,
          document.body,
        )}
    </div>
  )
}

function DatePicker({
  value,
  label,
  withTime,
  clearable,
  choose,
  close,
  min,
  max,
}: DateProps & {
  value: string
  choose: (value: string) => void
  close: () => void
}) {
  const { today, now } = useApp()
  function clamp(v: string) {
    return min && v < min ? min : max && v > max ? max : v
  }
  const [draft, setDraft] = useState(() => clamp(value || (withTime ? now : today)))
  const [month, setMonth] = useState(monthOf(draft))
  const [months, setMonths] = useState(false)
  const day = draft.slice(0, 10)
  const dayInView = monthOf(day) === month
  const yesterday = shiftDay(today, -1)
  function pick(d: string) {
    if (!withTime) return choose(d)
    setMonth(monthOf(d))
    setDraft(clamp(d + draft.slice(10)))
  }
  function timePart(hour: boolean) {
    const prefix = hour ? day + 'T' : draft.slice(0, 14)
    const start = hour ? 11 : 14
    return (
      <select
        aria-label={hour ? '小时' : '分钟'}
        disabled={!dayInView}
        value={draft.slice(start, start + 2)}
        onChange={(e) => setDraft(clamp(prefix + e.target.value + (hour ? draft.slice(13) : '')))}
      >
        {Array.from({ length: hour ? 24 : 60 }, (_, i) => (
          <option key={i} disabled={outside(prefix + pad(i), { min, max })}>
            {pad(i)}
          </option>
        ))}
      </select>
    )
  }
  return (
    <Modal title={months ? '选择月份' : label} compact onClose={months ? () => setMonths(false) : close}>
      {months ? (
        <MonthGrid
          value={month}
          min={min}
          max={max}
          onChange={(m) => {
            setMonth(m)
            setMonths(false)
          }}
        />
      ) : (
        <>
          <CalendarDays
            month={month}
            changeMonth={setMonth}
            showMonths={() => setMonths(true)}
            selected={day}
            select={pick}
            min={min}
            max={max}
          />
          <div className="dateActions">
            <button
              type="button"
              className="quickDate"
              disabled={outside(yesterday, { min, max })}
              onClick={() => pick(yesterday)}
            >
              昨天
            </button>
            <button
              type="button"
              className="quickDate"
              disabled={outside(today, { min, max })}
              onClick={() => pick(today)}
            >
              今天
            </button>
            {withTime && (
              <button
                type="button"
                className="quickDate"
                disabled={outside(now, { min, max })}
                onClick={() => {
                  setDraft(now)
                  setMonth(monthOf(now))
                }}
              >
                <Clock weight="duotone" size={18} />
                此刻
              </button>
            )}
            {clearable && (
              <button type="button" className="link ml-auto" onClick={() => choose('')}>
                清除日期
              </button>
            )}
          </div>
          {withTime && (
            <>
              <div className="clockRow">
                <span aria-live="polite">{dayInView ? day.replaceAll('-', '/') : '请先选择日期'}</span>
                {timePart(true)}
                <b>:</b>
                {timePart(false)}
              </div>
              <button
                type="button"
                disabled={!dayInView || outside(draft, { min, max })}
                className="primary w-full"
                onClick={() => choose(draft)}
              >
                确定
              </button>
            </>
          )}
        </>
      )}
    </Modal>
  )
}
