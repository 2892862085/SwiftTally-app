import { useMemo, useState } from 'react'
import Papa from 'papaparse'
import { headings, parse, preview } from '@/lib/csv'
import { cost, income, sum, type Item } from '@/lib/ledger'
import * as api from '@/lib/api'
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
    // 共同收入不涉及结算；历史缺失分摊时也留空，不生成 NaN 或虚构的实付。
    const split = (value?: number) => (e.kind === '收入' || value === undefined ? '' : value / 100)
    return shared
      ? [...first, e.category, e.title, split(e.paid), split(e.share)]
      : [...first, e.account, e.to || '', e.category, e.title, e.origin || '', '成功']
  })
  download(
    '爪爪记账-流水.csv',
    '\uFEFF' + Papa.unparse([header, ...values], { escapeFormulae: true, quotes: true }),
  )
}
export function Importer() {
  const { book, now, close, money, index, act } = useApp()
  const [file, setFile] = useState<ReturnType<typeof parse>>()
  const [columns, setColumns] = useState<number[]>([]),
    [error, setError] = useState('')
  const [changed, setChanged] = useState<number[]>([])
  const [confirm, setConfirm] = useState(false)
  // 远端导入：本地只负责读文件与列映射，预检/入账/撤回都由服务端负责
  const [remoteBatch, setRemoteBatch] = useState<api.ImportBatch | null>(null)
  const [busy, setBusy] = useState(false)
  const lastKey = 'swift:import:' + index.bookId
  const [lastBatch, setLastBatch] = useState<string>(() => localStorage.getItem(lastKey) || '')
  const list = useMemo(() => (file ? preview(book, file.rows, columns, now) : []), [file, columns, book, now])
  const selected = list.filter((r) => r.entry && r.select !== changed.includes(r.index)).map((r) => r.entry!)
  const duplicates = list.filter((r) => r.reason === '重复').length
  return (
    <Modal title="导入账单" wide>
      <div className="stack">
        <small>文件在浏览器里解析，预检与入账由服务端处理。</small>
        <a className="link" download href="/template.csv">
          下载 CSV 导入模板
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
            setRemoteBatch(null)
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
                      setRemoteBatch(null)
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
                    onChange={() => {
                      setRemoteBatch(null)
                      setChanged(
                        changed.includes(r.index)
                          ? changed.filter((i) => i !== r.index)
                          : [...changed, r.index],
                      )
                    }}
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
            <div className="stack">
              <button
                className="primary"
                disabled={busy || !selected.length}
                onClick={async () => {
                  setBusy(true)
                  setError('')
                  try {
                    const rows: api.ImportRow[] = []
                    for (const [i, e] of selected.entries()) {
                      rows.push({
                        row_no: i + 1,
                        occurred_at: e.time + ':00+08:00',
                        kind: e.kind === '收入' ? 'income' : e.kind === '转账' ? 'transfer' : 'expense',
                        amount_minor: e.amount,
                        account_name: e.account || undefined,
                        to_account_name: e.to || undefined,
                        category_name: e.category || undefined,
                        merchant: e.title,
                        external_id: e.id,
                      })
                    }
                    const firstAccount = selected.find((e) => e.account)?.account || ''
                    const b = await api.imports.preview(index.bookId, {
                      source: 'csv',
                      source_account_id: index.accountId[firstAccount] || '',
                      rows,
                    })
                    setRemoteBatch(b)
                  } catch (err) {
                    setError(api.isApiError(err) ? err.message : '预检失败')
                  } finally {
                    setBusy(false)
                  }
                }}
              >
                {busy ? '服务端预检中…' : '服务端预检（' + selected.length + ' 行）'}
              </button>
              {remoteBatch && (
                <>
                  <div className="notice">
                    批次 {remoteBatch.id.slice(-8)} · {remoteBatch.state} · 支出{' '}
                    {money(remoteBatch.expense_minor || 0)} · 收入 {money(remoteBatch.income_minor || 0)}
                  </div>
                  <div className="max-h-72 overflow-auto">
                    {(remoteBatch.rows || []).map((r) => (
                      <div key={r.row_no} className="py-1">
                        第 {r.row_no} 行 ·{' '}
                        {r.state === 'ready'
                          ? '可导入'
                          : r.state === 'duplicate'
                            ? '重复，忽略'
                            : '无效，忽略'}
                        {r.message ? ' · ' + r.message : ''}
                      </div>
                    ))}
                  </div>
                  <button
                    className="primary"
                    disabled={busy || !(remoteBatch.rows || []).some((r) => r.state === 'ready')}
                    onClick={async () => {
                      const actions = (remoteBatch.rows || []).map((r) => ({
                        row_no: r.row_no,
                        action: (r.state === 'ready' ? 'keep' : 'skip') as 'keep' | 'skip',
                      }))
                      const ok = await act(async () => {
                        await api.imports.commit(index.bookId, remoteBatch.id, actions, remoteBatch.version)
                        return undefined
                      }, '已导入')
                      if (ok) {
                        localStorage.setItem(lastKey, remoteBatch.id)
                        setLastBatch(remoteBatch.id)
                        close()
                      }
                    }}
                  >
                    提交入账（仅导入可入账行）
                  </button>
                </>
              )}
            </div>
          </>
        )}
        {lastBatch && (
          <button
            className="danger"
            onClick={async () => {
              if (!confirm) {
                setConfirm(true)
                return
              }
              const ok = await act(async () => {
                const cur = await api.imports.get(index.bookId, lastBatch)
                await api.imports.rollback(index.bookId, lastBatch, cur.version)
                return undefined
              }, '已撤回最近一批导入')
              if (ok) {
                localStorage.removeItem(lastKey)
                setLastBatch('')
                close()
              }
            }}
          >
            {confirm ? '确认撤回最近一批导入' : '撤回最近一批导入'}
          </button>
        )}
      </div>
    </Modal>
  )
}
