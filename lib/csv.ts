import Papa from 'papaparse'
import { cents, id, saveEntry, shiftDay, types, type Book, type Item, type Kind } from './ledger'
export const headings = [
  '事件号',
  '发生时间',
  '类型',
  '金额元',
  '账户',
  '转入账户',
  '分类',
  '商户或用途',
  '原事件号',
  '状态',
]
export function parse(text: string) {
  const parsed = Papa.parse<string[]>(text.trim(), { skipEmptyLines: 'greedy' })
  if (parsed.errors.length) throw Error('文件格式有误，请使用通用 CSV')
  const index = Math.max(
    0,
    parsed.data.findIndex((line) => line.includes('发生时间') || line.includes('金额元')),
  )
  if (parsed.data.length < index + 2) throw Error('没有可读取的流水')
  return { headers: parsed.data[index], rows: parsed.data.slice(index + 1) }
}
export function preview(book: Book, rows: string[][], columns: number[], now: string) {
  const existing = new Map(book.entries.filter((e) => e.status !== '已作废').map((e) => [e.id, e]))
  const signature = (e: Item) => JSON.stringify([e.amount, e.kind, e.time, e.title])
  const matches = new Set(Array.from(existing.values(), signature))
  return rows.map((line, i) => {
    const values = columns.map((c) => line[c]?.trim() || '')
    const [key, date, kind, price, account, to, category, title, origin, status] = values
    const result = {
      index: i,
      label: title || '第 ' + (i + 2) + ' 行',
      entry: null as Item | null,
      reason: '',
      select: false,
    }
    try {
      if (status && !['成功', '已完成', '交易成功', '已记账'].includes(status))
        throw Error('跳过 · ' + status)
      if (!types.includes(kind as Kind)) throw Error('待核对类型')
      if (!account) throw Error('缺少账户')
      const amount = cents(price.replace(/[¥￥,\s]/g, ''))
      const local = date.replace(/\//g, '-').replace(' ', 'T')
      if (
        !/^\d{4}-\d\d-\d\dT\d\d:\d\d/.test(local) ||
        !Number.isFinite(Date.parse(local)) ||
        shiftDay(local, 0) !== local.slice(0, 10)
      )
        throw Error('待核对日期')
      const time = /[zZ]|[+-]\d\d:\d\d$/.test(local)
        ? new Date(Date.parse(local) + 28800000).toISOString().slice(0, 16)
        : local.slice(0, 16)
      const entry: Item = {
        id: key || id(),
        time,
        amount,
        kind: kind as Kind,
        account,
        to: to || undefined,
        category,
        title,
        origin: origin || undefined,
        source: 'CSV',
        status: time > now ? '待发生' : undefined,
      }
      const before = existing.get(key)
      if (before) {
        const same =
          before.time === time &&
          before.amount === amount &&
          before.kind === kind &&
          before.account === account &&
          (before.to || '') === to &&
          (before.origin || '') === origin &&
          before.category === category &&
          (before.title === title || (before.source === 'CSV' && before.note === title))
        throw Error(same ? '重复' : '事件号冲突')
      }
      const suspect = matches.has(signature(entry))
      matches.add(signature(entry))
      if (suspect || entry.status) {
        result.reason = suspect ? '疑似重复' : '待发生'
      } else result.select = true
      result.entry = entry
      existing.set(entry.id, entry)
    } catch (err) {
      result.reason = (err as Error).message
    }
    return result
  })
}
export function commit(b: Book, items: Item[], batch: string) {
  for (const e of [...items].sort((a, b) => Number(!!a.origin) - Number(!!b.origin))) {
    for (const name of [e.account, e.to])
      if (name && !b.accounts.some((a) => a.name === name))
        b.accounts.push({ name, opening: null, kind: name.includes('信用') ? '信用卡' : '其他' })
    if (b.entries.some((x) => x.id === e.id && x.status !== '已作废')) throw Error('事件号重复，请重新预览')
    saveEntry(b, { ...e, batch })
  }
}
export function rollback(b: Book, batch: string) {
  const targets = b.entries.filter((e) => e.batch === batch && e.status !== '已作废').reverse()
  let skipped = 0
  for (const e of targets) {
    if (
      e.history?.length ||
      e.goal ||
      e.bill ||
      b.entries.some((x) => x.origin === e.id && x.status !== '已作废')
    ) {
      skipped++
      continue
    }
    saveEntry(b, { ...e, status: '已作废' })
  }
  return skipped
}
