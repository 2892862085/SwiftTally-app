import { test } from 'node:test'
import assert from 'node:assert/strict'
import { seed, exampleDate } from '../lib/data'
import {
  balance,
  summary,
  calculate,
  saveEntry,
  split,
  together,
  anchor,
  free,
  reserve,
  active,
} from '../lib/ledger'
import { payDates, sampleInput, simulate } from '../lib/forecast'
test('P01–P10 每笔余额与预算', () => {
  const b = seed().personal
  const expected = [
    [1060000, 0, 0],
    [800000, 0, 0],
    [767140, 0, 0],
    [755140, 0, 0],
    [695140, 60000, 0],
    [695140, 60000, -29900],
    [695140, 60000, -24900],
    [670240, 60000, 0],
    [670240, 58200, 0],
    [670240, 55600, 0],
  ]
  b.entries.forEach((e, i) =>
    assert.deepEqual(
      ['工资卡', '日常钱包', '信用卡'].map((a) => balance(b, a, e.time)),
      expected[i],
    ),
  )
  const s = summary(b, '2026-12', exampleDate)
  assert.deepEqual(
    [s.spent, s.earned, s.remaining, s.reserved, s.daily],
    [334160, 820000, 145840, 42000, 6922],
  )
  const row = b.entries[9]
  saveEntry(b, { ...row, amount: 2800 })
  assert.equal(balance(b, row.account), 55400)
  saveEntry(b, row)
  assert.equal(balance(b, row.account), 55600)
  assert.equal(b.entries[9].history?.length, 2)
  assert.equal(free(b, '工资卡'), 490240)
  assert.equal(reserve(b, b.goals[0]), 180000)
})
test('分、算式与月末', () => {
  for (const s of ['', '0', '-1', '0.011', '1+', '10-20']) assert.throws(() => calculate(s))
  assert.equal(calculate('0.1+0.2'), 30)
  assert.equal(anchor('2027-02', 31), '2027-02-28')
  assert.equal(anchor('2027-03', 31), '2027-03-31')
})
test('退款上限、跨月、重复提交', () => {
  const b = seed().personal,
    r = { ...b.entries[6], id: 'new', amount: 15000, time: '2027-01-01T12:20' }
  saveEntry(b, r)
  saveEntry(b, r)
  assert.throws(() => saveEntry(b, { ...r, id: 'again' }))
  assert.equal(summary(b, '2027-01', exampleDate).spent, -15000)
  assert.equal(active(b).length, 11)
})
test('分摊尾差、双人退款和结算', () => {
  assert.equal(split(10001), 5001)
  assert.equal(split(10001, 1, 2, false), 5000)
  const b = seed().pair!
  assert.equal(together(b).net, 3400)
  b.settlements.push({ date: exampleDate, state: '已结清', amount: 3400 })
  assert.equal(together(b).net, 0)
  saveEntry(b, { ...b.entries[2], id: 'C06', paid: 1000, amount: 1000 })
  assert.equal(together(b).net, -500)
})
test('三档试算、压力测试、整分分配', () => {
  const dates = payDates(exampleDate, '2027-06-30', 10)
  const plans = [0, 1, 2].map((mode) => simulate(sampleInput, dates, 420000, mode))
  assert.deepEqual(
    plans.map((s) => s.rows[0].low),
    [235000, 210000, 190000],
  )
  assert.deepEqual(
    plans.map((s) => s.reached),
    ['', '2027-06-10', '2027-05-10'],
  )
  assert.equal(simulate({ ...sampleInput, extra: 185000 }, dates, 420000, 1).initialCap, 40000)
  assert.equal(simulate({ ...sampleInput, loss: 120000 }, dates, 420000, 1).rows[0].low, 160000)
  assert.deepEqual(
    simulate(sampleInput, dates, 100000, 1).rows.map((r) => r.amount),
    [16667, 16667, 16667, 16667, 16666, 16666],
  )
})
