import { useMemo, useState } from 'react'
import Papa from 'papaparse'
import { commit, headings, parse, preview, rollback } from '@/lib/csv'
import { byTime, cost, id, income, monthOf, sum, type Item } from '@/lib/ledger'
import { useApp } from './context'
import { Modal } from './UI'

export function download(name: string, body: string, type = 'text/csv') {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([body], { type }))
  link.download = name
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
export function exportCsv(rows: Item[], shared: boolean) {
  const header = shared
    ? ['事件号', '发生时间', '类型', '金额元', '分类', '公开用途', '我实付', '我应担']
    : headings
  const values = rows.map((e) => {
    const first = [e.id, e.time + ':00+08:00', e.kind, (e.amount / 100).toFixed(2)]
    return shared
      ? [...first, e.category, e.title, e.paid! / 100, e.share! / 100]
      : [...first, e.account, e.to || '', e.category, e.title, e.origin || '', '成功']
  })
  download(
    '爪爪记账-流水.csv',
    '\uFEFF' + Papa.unparse([header, ...values], { escapeFormulae: true, quotes: true }),
  )
}
export function Importer() {
  const { book, now, update, close, setMonth, money } = useApp()
  const [file, setFile] = useState<ReturnType<typeof parse>>()
  const [columns, setColumns] = useState<number[]>([]),
    [error, setError] = useState('')
  const [changed, setChanged] = useState<number[]>([])
  const [confirm, setConfirm] = useState(false)
  const batch = book.entries.findLast((e) => e.batch && e.status !== '已作废')?.batch
  const list = useMemo(() => (file ? preview(book, file.rows, columns, now) : []), [file, columns, book, now])
  const selected = list.filter((r) => r.entry && r.select !== changed.includes(r.index)).map((r) => r.entry!)
  const duplicates = list.filter((r) => r.reason === '重复').length
  return (
    <Modal title="导入账单" wide>
      <div className="stack">
        <small>CSV 仅在本机解析。新账户余额待补，提交前请核对各列。</small>
        <a className="link" download href="/sample.csv">
          下载 10 笔样例 CSV
        </a>
        <input
          type="file"
          aria-label="选择 CSV"
          accept=".csv,text/csv"
          onChange={async (e) => {
            const value = e.target.files?.[0]
            if (!value) return
            setFile(undefined)
            setError('')
            setChanged([])
            try {
              const buffer = await value.arrayBuffer()
              let text = ''
              try {
                text = new TextDecoder('utf-8', { fatal: true }).decode(buffer)
              } catch {
                text = new TextDecoder('gb18030').decode(buffer)
              }
              const data = parse(text)
              setColumns(headings.map((h) => data.headers.indexOf(h)))
              setFile(data)
            } catch (err) {
              setError((err as Error).message)
            }
          }}
        />
        {error && <p className="error">{error}</p>}
        {file && (
          <>
            <details>
              <summary>调整字段映射</summary>
              {headings.map((h, i) => (
                <label key={h} className="grid grid-cols-2 my-2 items-center">
                  {h}
                  <select
                    value={columns[i]}
                    onChange={(e) => {
                      setColumns(columns.map((v, j) => (j === i ? Number(e.target.value) : v)))
                      setChanged([])
                    }}
                  >
                    <option value="-1">跳过</option>
                    {file.headers.map((v, j) => (
                      <option key={j} value={j}>
                        {v}
                      </option>
                    ))}
                  </select>
                </label>
              ))}
            </details>
            <div className="notice">
              共 {list.length} 条 · {duplicates} 条重复 · {selected.length} 条新增
              <p>
                收入 {money(sum(selected, income))}　净支出 {money(sum(selected, cost))}
              </p>
            </div>
            <div className="max-h-72 overflow-auto">
              {list.map((r) => (
                <label key={r.index} className="flex items-center gap-2 py-2">
                  <input
                    type="checkbox"
                    disabled={!r.entry}
                    checked={!!r.entry && r.select !== changed.includes(r.index)}
                    onChange={() =>
                      setChanged(
                        changed.includes(r.index)
                          ? changed.filter((i) => i !== r.index)
                          : [...changed, r.index],
                      )
                    }
                  />
                  <span className="grow">
                    {r.label}
                    <small className="block">
                      {r.entry && r.entry.time.replace('T', ' ') + ' · ' + r.entry.account} {r.reason}
                    </small>
                  </span>
                  {r.entry && money(r.entry.amount)}
                </label>
              ))}
            </div>
            <button
              className="primary"
              disabled={!selected.length}
              onClick={() => {
                if (update((b) => commit(b, selected, id()), '已导入 ' + selected.length + ' 条流水', true)) {
                  setMonth(monthOf([...selected].sort(byTime)[0].time))
                  close()
                }
              }}
            >
              导入所选 {selected.length} 条
            </button>
          </>
        )}
        {batch && (
          <button
            className="danger"
            onClick={() => {
              if (!confirm) {
                setConfirm(true)
                return
              }
              const skipped = rollback(structuredClone(book), batch)
              if (
                update(
                  (b) => {
                    rollback(b, batch)
                  },
                  '已撤回可回退的流水，保留 ' + skipped + ' 笔已编辑或关联的记录',
                  true,
                )
              )
                close()
            }}
          >
            {confirm ? '确认撤回未编辑且无关联的记录' : '撤回最近一批导入'}
          </button>
        )}
      </div>
    </Modal>
  )
}
