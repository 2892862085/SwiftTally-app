import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { seed, blank } from '../lib/data'
import { active, saveEntry, summary } from '../lib/ledger'
import { commit, headings, parse, preview, rollback } from '../lib/csv'
const { headers, rows } = parse(readFileSync('public/sample.csv', 'utf-8'))
const mapping = headings.map((h) => headers.indexOf(h))
test('知识库样例文件重导与部分撤回', () => {
  const now = '2026-12-17T19:30'
  const existing = preview(seed().personal, rows, mapping, now)
  assert.equal(existing.filter((x) => x.reason === '重复').length, 10)
  const b = blank().personal
  const checked = preview(b, rows, mapping, now)
    .filter((x) => x.select)
    .map((x) => x.entry!)
  commit(b, checked, 'a')
  assert.equal(active(b).length, 10)
  assert.equal(summary(b, '2026-12', now.slice(0, 10)).spent, 334160)
  saveEntry(b, { ...b.entries.find((x) => x.id === 'P10')!, amount: 2800 })
  assert.equal(rollback(b, 'a'), 1)
  assert.equal(active(b)[0].id, 'P10')
})
