import { useState } from 'react'
import { ArrowRight, CaretRight, Heart } from '@phosphor-icons/react'
import { active, cents, dayLabel, monthOf, raw, reserve, together, type Item } from '@/lib/ledger'
import { blank, emptyBook } from '@/lib/data'
import { useApp } from './context'
import { Empty, EntryRow, Field, Form, Info, Modal, More, Mark } from './UI'
import { Cat } from './Art'
import { download, exportCsv } from './Csv'
export function Start() {
  const { enter } = useApp()
  const [setup, setSetup] = useState(false)
  return (
    <main className="start">
      <section className="card stack">
        <Cat wink className="w-22" />
        <h1>爪爪记账</h1>
        <p>记录日常收支，和伴侣分账，为心愿存钱。</p>
        {setup ? (
          <Form
            submit="创建个人本"
            onSave={(d) => {
              const s = blank(String(d.get('book')).trim() || '我的账本')
              if (d.get('opening')) s.personal.accounts[0].opening = cents(String(d.get('opening')), true)
              if (d.get('budget'))
                s.personal.budgets[monthOf(new Date(Date.now() + 28800000).toISOString())] = {
                  total: cents(String(d.get('budget'))),
                  limits: {},
                }
              s.payday = Number(d.get('payday')) || 10
              enter(false, s)
            }}
          >
            <Field title="账本名称">
              <input name="book" defaultValue="我的账本" maxLength={20} />
            </Field>
            <Field title="日常钱包期初余额（选填）">
              <input name="opening" placeholder="余额待补" inputMode="decimal" />
            </Field>
            <Field title="月预算（选填）">
              <input name="budget" inputMode="decimal" />
            </Field>
            <Field title="每月发薪日（选填）">
              <input name="payday" type="number" min="1" max="31" placeholder="默认 10 日" />
            </Field>
          </Form>
        ) : (
          <button
            className="primary"
            onClick={() => (localStorage.getItem('swift:local:v1') ? enter(false) : setSetup(true))}
          >
            开始记账 <ArrowRight />
          </button>
        )}
        <button className="soft" onClick={() => enter(true)}>
          看看样例
        </button>
        <small>
          本机体验版，无需登录。数据仅存于当前浏览器，清理站点数据会丢失记录。样例以独立副本试用。
        </small>
      </section>
    </main>
  )
}
export function Settings() {
  const { space, book, open, go, hidden, toggle, update, demo, reset } = useApp()
  const [confirm, setConfirm] = useState(false)
  return (
    <div className="stack">
      <section className="card stack">
        <h2>设置</h2>
        <div className="notice">
          {demo ? '演示模式 · 独立样例副本' : '本机账本 · 数据仅保存在此浏览器'}
          <button className="link" onClick={() => go('start')}>
            {demo ? '开始记账' : '切换账本环境'} <ArrowRight />
          </button>
        </div>
        <div className="grid grid-cols-2 gap-2">
          {!book.shared && (
            <button className="soft" onClick={() => go('accounts')}>
              账户管理
            </button>
          )}
          <button className="soft" onClick={() => go('budget')}>
            月度预算
          </button>
          <button className="soft" onClick={() => go('together')}>
            情侣账本
          </button>
          <button className="soft" onClick={() => open({ kind: 'templates' })}>
            常用模板
          </button>
        </div>
        <label className="between">
          隐藏金额
          <input type="checkbox" checked={hidden} onChange={toggle} />
        </label>
        {(['decorations', 'reminders', 'assistant'] as const).map((key, i) => (
          <label className="between" key={key}>
            {['猫咪装饰', '站内提醒', '栗子助手（本地规则）'][i]}
            <input
              type="checkbox"
              checked={space[key]}
              onChange={() =>
                update((_, s) => {
                  s[key] = !s[key]
                })
              }
            />
          </label>
        ))}
        <details>
          <summary>AI 与外部连接</summary>
          <p>
            本机使用固定规则解析金额与分类，输入不会发往外部模型。当前未接入 MCP 服务，没有已授权的 Agent。
          </p>
        </details>
      </section>
      <section className="card stack">
        <h2>数据与隐私</h2>
        <small>
          数据保存在本浏览器内，同一浏览器用户可以查看。请勿录入敏感信息，定期导出备份。样例与本机账本分开保存。
        </small>
        {!book.shared && (
          <button className="soft" onClick={() => open({ kind: 'import' })}>
            导入 CSV
          </button>
        )}
        <button className="soft" disabled={hidden} onClick={() => exportCsv(active(book), book.shared)}>
          导出当前账本 CSV
        </button>
        {!book.shared && (
          <button
            className="soft"
            disabled={hidden}
            onClick={() =>
              download('个人账本.json', JSON.stringify({ format: 1, book }, null, 2), 'application/json')
            }
          >
            导出个人账本 JSON
          </button>
        )}
        {confirm ? (
          <div className="notice">
            此操作无法撤销。{demo ? '恢复演示账户的初始数据。' : '将清空此浏览器的个人本和关联情侣本。'}
            <div className="between">
              <button className="link" onClick={() => setConfirm(false)}>
                取消
              </button>
              <button className="danger" onClick={reset}>
                确认清空
              </button>
            </div>
          </div>
        ) : (
          <button className="danger" onClick={() => setConfirm(true)}>
            {demo ? '重置演示数据' : '清空本机账本'}
          </button>
        )}
      </section>
    </div>
  )
}
export function Templates() {
  const { book, open, money } = useApp()
  const list: Partial<Item>[] = [
    { title: '咖啡', amount: 1800, category: '餐饮' },
    { title: '地铁', amount: 400, category: '交通' },
    { title: '午饭', amount: 2600, category: '餐饮' },
    ...book.templates,
  ]
  return (
    <Modal title="常用模板">
      <div className="stack">
        {list.map((t, i) => (
          <button
            key={i}
            className="choice"
            disabled={book.archived}
            onClick={() => {
              const { id, time, ...draft } = t
              open({ kind: 'new', draft })
            }}
          >
            <Mark name={i === 0 ? '咖啡' : t.category || '餐饮'} />
            {t.title}
            <span className="ml-auto">{money(t.amount!)}</span>
            <CaretRight />
          </button>
        ))}
      </div>
    </Modal>
  )
}
export function Inbox() {
  const { book, open, report: r, money, space, go, update } = useApp()
  const pending = book.entries.filter((e) => e.status && e.status !== '已作废')
  const plans = book.goals.filter((g) => g.plan && g.state === '进行中' && g.plan.saved === reserve(book, g))
  const pendingGoals = book.goals.filter((g) => g.state === '待确认')
  return (
    <section className="card stack">
      <h2>消息中心</h2>
      <small>{book.name} · 待确认项目不计入收支</small>
      {pending.map((e) => (
        <button key={e.id} className="choice" onClick={() => open({ kind: 'detail', id: e.id })}>
          {e.status} · {e.title} {money(e.amount)}
          <CaretRight />
        </button>
      ))}
      {book.proposal && !book.archived && (
        <button
          className="soft"
          onClick={() =>
            update((b) => {
              b.budgets[b.proposal!.month] = b.proposal!.budget
              delete b.proposal
            }, '共同预算已生效')
          }
        >
          模拟确认预算 {money(book.proposal.budget.total)}
        </button>
      )}
      {pendingGoals.map((g) => (
        <button key={g.id} className="link" onClick={() => open({ kind: 'goal', id: g.id })}>
          核对共同目标 · {g.name}
        </button>
      ))}
      {space.reminders &&
        r.bills.map((b) => (
          <button key={b.id} className="choice" onClick={() => open({ kind: 'bill', bill: b })}>
            <Mark name={b.name} />
            {dayLabel(b.due)} · {b.name}
            <span className="ml-auto">{money(b.left)}</span>
          </button>
        ))}
      {space.reminders &&
        plans.map((g) => {
          const plan = g.plan!,
            i = plan.dates.findIndex((d, i) => !plan.skipped.includes(d) && plan.amounts[i] > 0)
          return i < 0 ? null : (
            <div className="notice" key={g.id}>
              {g.name} · {plan.dates[i]} 计划留 {money(plan.amounts[i])}
              <div className="between">
                <button className="link" onClick={() => open({ kind: 'reserve', id: g.id })}>
                  记录已存
                </button>
                <button
                  className="link"
                  onClick={() =>
                    update(
                      (b) => b.goals.find((x) => x.id === g.id)!.plan!.skipped.push(plan.dates[i]),
                      '本期已跳过',
                      true,
                    )
                  }
                >
                  本期跳过
                </button>
              </div>
            </div>
          )
        })}
      {!pending.length &&
        !pendingGoals.length &&
        !book.proposal &&
        (!space.reminders || (!r.bills.length && !plans.length)) && <Empty title="暂时没有待办" />}
      <More onClick={() => go('settings')}>提醒设置</More>
    </section>
  )
}
export function PairEditor() {
  const { update, go } = useApp()
  return (
    <Modal title="新建情侣本">
      <Form
        submit="建立本机双人样例"
        onSave={(d) => {
          const name = String(d.get('name')).trim()
          if (!name) throw Error('请先填写名称')
          if (
            update((_, s) => {
              if (s.pair) throw Error('已有情侣本')
              s.pair = emptyBook(name, true)
            })
          )
            go('home', { scope: 'pair' })
        }}
      >
        <Field title="账本名称">
          <input name="name" required defaultValue="两只猫" maxLength={20} />
        </Field>
        <p className="notice">
          本机用阿遥模拟另一位成员。仅共享正式流水、分摊和共同目标，不共享个人账户和备注。未接入在线邀请。
        </p>
      </Form>
    </Modal>
  )
}
export function Together() {
  const { book, space, go, open, money, update, report, today } = useApp()
  const [leaving, setLeaving] = useState(false)
  if (!space.pair)
    return (
      <section className="card">
        <Empty
          title="两个人的花费，分开记实付与应担"
          action="新建情侣本"
          onClick={() => open({ kind: 'createPair' })}
        />
      </section>
    )
  if (!book.shared)
    return (
      <section className="card stack">
        <Heart className="text-green" size={36} weight="duotone" />
        <h2>{space.pair.name}</h2>
        <p>共同流水、分摊明细与共同目标双方可见。个人账户和私人备注留在个人本。</p>
        <button className="primary" onClick={() => go('together', { scope: 'pair' })}>
          进入情侣账本 <ArrowRight />
        </button>
      </section>
    )
  const s = together(book),
    pending = book.settlements.find((x) => x.state === '提议' || x.state === '已转')
  const disputed = active(book).some((e) => e.disputed)
  return (
    <section className="card stack">
      <h2>共同收支与结算</h2>
      <div className="notice">
        <small>整本净额 · {s.net === 0 ? '已结清' : s.net > 0 ? '我应收' : '我应付'}</small>
        <h2 className="mt-1">{money(Math.abs(s.net))}</h2>
      </div>
      <div>
        <Info label="累计共同支出">{money(s.total)}</Info>
        <Info label="我垫付 / 应担">
          {money(s.paid)} / {money(s.share)}
        </Info>
        <Info label="阿遥垫付 / 应担">
          {money(s.total - s.paid)} / {money(s.total - s.share)}
        </Info>
        <Info label="已收结算净额">{money(s.settled)}</Info>
      </div>
      {disputed && <p className="error">有争议项，处理后再结算。</p>}
      {!book.archived && (
        <>
          <button
            className="primary"
            onClick={() =>
              open({
                kind: 'new',
                draft: { title: '晚饭', category: '餐饮', amount: 12800, time: today + 'T18:30' },
                review: true,
              })
            }
          >
            核对晚饭 · {money(12800, true)} 平摊
          </button>
          <button className="soft" disabled={!s.net || disputed} onClick={() => open({ kind: 'settle' })}>
            {pending ? '核对结算' : '发起结算'}
          </button>
        </>
      )}
      <More onClick={() => go('entries')}>全部共同流水</More>
      {report.rows.map((e) => (
        <EntryRow key={e.id} e={e} />
      ))}
      {book.settlements.map((r, i) => (
        <Info key={i} label={r.date + ' · ' + r.state}>
          {money(Math.abs(r.amount))}
        </Info>
      ))}
      {!book.archived &&
        (leaving ? (
          <div className="notice">
            退出将冻结共同流水、目标和待结款，未结净额 {money(s.net)} 不会清零。
            <div className="between">
              <button className="link" onClick={() => setLeaving(false)}>
                取消
              </button>
              <button
                className="danger"
                onClick={() =>
                  update((b) => {
                    b.archived = true
                  }, '已归档')
                }
              >
                确认退出
              </button>
            </div>
          </div>
        ) : (
          <button className="danger" onClick={() => setLeaving(true)}>
            退出并归档
          </button>
        ))}
    </section>
  )
}
export function Settle() {
  const { book, money, update, close, today } = useApp()
  const net = together(book).net,
    pending = book.settlements.find((x) => x.state === '提议' || x.state === '已转')
  return (
    <Modal title="结算核对">
      <Form
        onSave={(d) => {
          const amount = pending ? Math.abs(pending.amount) : cents(String(d.get('amount')))
          if (amount > Math.abs(net)) throw Error('超出当前待结金额')
          if (
            update(
              (b) => {
                if (!pending)
                  b.settlements.push({
                    date: today,
                    state: net > 0 ? '提议' : '已转',
                    amount: net > 0 ? amount : -amount,
                  })
                else
                  b.settlements.find((x) => x.state === pending.state)!.state =
                    pending.state === '提议' ? '已转' : '已结清'
              },
              pending?.state === '已转' ? '已确认结算' : '已更新，请再次打开核对',
            )
          )
            close()
        }}
        submit={
          !pending
            ? net > 0
              ? '发起结算'
              : '我已转账'
            : pending.state === '提议'
              ? '模拟阿遥已转'
              : net > 0
                ? '我已收到'
                : '模拟阿遥确认收到'
        }
      >
        <Info label={net > 0 ? '我应收' : '我应付'}>{money(Math.abs(net))}</Info>
        {pending ? (
          <Info label={pending.state}>{money(Math.abs(pending.amount))}</Info>
        ) : (
          <Field title="本次结算">
            <input name="amount" defaultValue={raw(Math.abs(net))} inputMode="decimal" required />
          </Field>
        )}
        <small>请在其他渠道完成转账。此处仅模拟确认，结算不计消费。</small>
        {pending && (
          <button
            type="button"
            className="danger"
            onClick={() => {
              if (
                update((b) => {
                  b.settlements.find((x) => x.state === pending.state)!.state = '已失效'
                }, '已取消')
              )
                close()
            }}
          >
            取消结算
          </button>
        )}
      </Form>
    </Modal>
  )
}
