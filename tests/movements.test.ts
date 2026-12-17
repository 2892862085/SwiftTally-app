import { test } from 'node:test'
import assert from 'node:assert/strict'
import { seed, exampleDate } from '../lib/data'
import {
  active,
  balance,
  free,
  left,
  saveEntry,
  cost,
  spentOn,
  summary,
  sum,
  reserve,
  type Item,
} from '../lib/ledger'
test('借出和回款仅改变账户与往来余额', () => {
  const b = seed().personal
  const e: Item = { ...b.entries[9], id: 'loan', amount: 50000, kind: '借出' }
  saveEntry(b, e)
  saveEntry(b, { ...e, id: 'return', kind: '收回', origin: 'loan', amount: 20000 })
  assert.equal(left(b, e), 30000)
  assert.equal(balance(b, '日常钱包'), 25600)
  assert.equal(summary(b, '2026-12', exampleDate).spent, 334160)
})
test('待结提议在发生退款后失效', () => {
  const b = seed().pair!
  b.settlements.push({ date: exampleDate, amount: 3400, state: '提议' })
  saveEntry(b, { ...b.entries[2], id: 'C06', amount: 1000, paid: 1000 })
  assert.equal(b.settlements[0].state, '已失效')
})
test('目标消费和退款不重复算消费，重存单独选择', () => {
  const b = seed().personal,
    g = b.goals[0]
  const row = { ...b.entries[1], id: 'ticket', goal: g.id, amount: 120000, use: 100000 }
  saveEntry(b, row)
  assert.equal(reserve(b, g), 80000)
  saveEntry(b, { ...row, id: 'back', kind: '退款', amount: 20000, origin: 'ticket', use: -20000 })
  assert.equal(reserve(b, g), 100000)
  assert.equal(spentOn(b, g), 100000)
  assert.equal(sum(active(b), cost), 434160)
  assert.equal(free(b, '工资卡'), 470240)
})
