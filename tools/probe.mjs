// 探针：把一个接口的真实响应形状打印出来，便于按后端现状写对接代码。
// 用法：node tools/probe.mjs <得到账本后的探测脚本名>
import { login, B } from './lib/client.mjs'

const head = (v) => JSON.stringify(v)?.slice(0, 900)

async function main() {
  const c = await login('probe_' + Date.now() + '@example.com')
  const me = await c.call('GET', '/api/v1/session')
  console.log('session:', head(me.data))

  const books = await c.call('GET', '/api/v1/books')
  let bookId = books.data?.items?.[0]?.id
  if (!bookId) {
    const made = await c.call('POST', '/api/v1/books', {
      name: '探针账本',
      kind: 'personal',
      currency: 'CNY',
      timezone: 'Asia/Shanghai',
    })
    console.log('create book:', made.status, head(made.data))
    bookId = made.data.id
  }
  console.log('bookId:', bookId)

  const path = B(bookId)
  const probes = [
    ['GET', path],
    ['GET', path + '/accounts'],
    ['GET', path + '/debts/summary'],
    ['GET', path + '/debts/dues'],
    ['GET', path + '/installments'],
    ['GET', path + '/loans'],
    ['GET', path + '/occurrences'],
    ['GET', path + '/plans'],
    ['GET', path + '/plans/automation'],
    ['GET', path + '/plans/runs'],
    ['GET', path + '/imports/x'],
    ['GET', path + '/drafts'],
    ['GET', path + '/assistant/messages'],
    ['GET', '/api/v1/notifications'],
    ['GET', '/api/v1/connections'],
    ['GET', '/api/v1/archives'],
    ['GET', path + '/approvals'],
    ['GET', path + '/reports/monthly-average'],
    ['GET', path + '/reports/summary'],
    ['GET', path + '/reports/cashflow'],
  ]
  for (const [m, p] of probes) {
    const r = await c.call(m, p)
    console.log(`\n--- ${m} ${p} => ${r.status}`)
    console.log(head(r.data))
  }
}

main().catch((e) => {
  console.error('PROBE FAILED', e)
  process.exit(1)
})