import { SettingsPanels } from './SettingsPanels'
import { PlanShortcuts } from './Home'
import { useEffect, useState } from 'react'
import { ArrowRight, CaretRight, Heart } from '@phosphor-icons/react'
import { active, cents, dayLabel, raw, together, type Item } from '@/lib/ledger'
import { useApp } from './context'
import { Empty, EntryRow, Field, Form, Info, Modal, More, Mark } from './UI'
import { download, exportCsv } from './Csv'
import * as api from '@/lib/api'
import { readHistory } from '@/lib/remote'
export function Settings() {
  const { space, book, open, go, hidden, toggle, user, logout, setPreference, index, notify } = useApp()
  const [exporting, setExporting] = useState(false)
  async function exportBook(format: 'csv' | 'json') {
    setExporting(true)
    try {
      const full = { ...book, entries: await readHistory(index) }
      if (format === 'csv') exportCsv(active(full), book.shared)
      else download('个人账本.json', JSON.stringify({ format: 1, book: full }, null, 2), 'application/json')
    } catch {
      notify('导出失败，请重试')
    } finally {
      setExporting(false)
    }
  }
  return (
    <div className="stack">
      <section className="card stack">
        <h2>设置</h2>
        <div className="notice">
          <b>
            {user.display_name}
            {user.is_admin ? ' · 管理员' : ''}
          </b>
          <small className="block">当前账号 · {user.email}</small>
        </div>
        <SettingsPanels />
        <PlanShortcuts />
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
          <input type="checkbox" className="preferenceSwitch" checked={hidden} onChange={toggle} />
        </label>
        {(['decorations', 'reminders', 'assistant'] as const).map((key, i) => (
          <label className="between" key={key}>
            {['猫咪装饰', '站内提醒', '栗子助手'][i]}
            <input
              type="checkbox"
              className="preferenceSwitch"
              checked={space[key]}
              onChange={() => setPreference(key)}
            />
          </label>
        ))}
        <button className="soft" onClick={logout}>
          退出登录
        </button>
      </section>
      <section className="card stack">
        <h2>数据与隐私</h2>
        <small>账本数据保存在服务端。导出的文件包含个人财务信息，请妥善保管。</small>
        {!book.shared && (
          <button className="soft" onClick={() => open({ kind: 'import' })}>
            导入 CSV
          </button>
        )}
        <button className="soft" disabled={hidden || exporting} onClick={() => exportBook('csv')}>
          {exporting ? '正在导出…' : '导出当前账本 CSV'}
        </button>
        {!book.shared && (
          <button className="soft" disabled={hidden || exporting} onClick={() => exportBook('json')}>
            导出个人账本 JSON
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
  const { book, open, report: r, money, space, go, index, act, refreshBooks } = useApp()
  const [approvals, setApprovals] = useState<(api.Approval & { bookId: string; bookName?: string })[]>([])
  const [notices, setNotices] = useState<api.Notice[]>([])
  async function load() {
    try {
      const bs = await api.books.list({ limit: 100 })
      const out: (api.Approval & { bookId: string; bookName?: string })[] = []
      for (const b of bs.items || []) {
        try {
          const ap = await api.books.listApprovals(b.id, { status: 'pending', limit: 50 })
          for (const x of ap.items || [])
            if (x.status === 'pending') out.push({ ...x, bookId: b.id, bookName: b.name })
        } catch {
          // 某个账本的审批不可见时跳过
        }
      }
      setApprovals(out)
    } catch {
      // 网络失败时保留已有审批
    }
    try {
      const n = await api.sync.notices({ unread: true, limit: 20 })
      setNotices(n.items || [])
    } catch {
      // 通知不可用时忽略
    }
  }
  useEffect(() => {
    load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [index.bookId])

  const kindName: Record<string, string> = { pairing: '配对确认', grant: '授权申请', plan: '存钱计划' }
  const pending = book.entries.filter((e) => e.status && e.status !== '已作废')
  const pendingGoals = book.goals.filter((g) => g.state === '待确认')
  return (
    <section className="card stack">
      <h2>消息中心</h2>
      <small>{book.name} · 待确认项目不计入收支</small>
      {approvals.map((a) => (
        <div key={a.id} className="notice stack">
          <b>
            {kindName[a.kind] || a.kind} · {a.bookName}
          </b>
          <p>{a.summary}</p>
          <div className="flex gap-2">
            <button
              className="primary"
              onClick={async () => {
                const ok = await act(
                  () => api.books.decideApproval(a.bookId, a.id, 'approve', a.version),
                  '已同意',
                )
                if (ok) {
                  await load()
                  await refreshBooks()
                }
              }}
            >
              同意
            </button>
            <button
              className="link"
              onClick={async () => {
                const ok = await act(
                  () => api.books.decideApproval(a.bookId, a.id, 'reject', a.version, '暂不接受'),
                  '已拒绝',
                )
                if (ok) await load()
              }}
            >
              拒绝
            </button>
          </div>
        </div>
      ))}
      {pending.map((e) => (
        <button key={e.id} className="choice" onClick={() => open({ kind: 'detail', id: e.id })}>
          {e.status} · {e.title} {money(e.amount)}
          <CaretRight />
        </button>
      ))}
      {pendingGoals.map((g) => (
        <button key={g.id} className="link" onClick={() => open({ kind: 'goal', id: g.id })}>
          核对共同目标 · {g.name}
        </button>
      ))}
      {notices.map((n) => (
        <button
          key={n.id}
          className="choice"
          onClick={async () => {
            if (n.read) return
            const ok = await act(() => api.sync.readNotice(n.id), undefined)
            if (ok) await load()
          }}
        >
          {n.title}
          <span className="ml-auto">{n.read ? '' : '未读'}</span>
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
      {!approvals.length &&
        !notices.length &&
        !pending.length &&
        !pendingGoals.length &&
        (!space.reminders || !r.bills.length) && <Empty title="暂时没有待办" />}
      <More onClick={() => go('settings')}>提醒设置</More>
    </section>
  )
}

export function PairEditor() {
  const { go, act, refreshBooks } = useApp()
  const [invite, setInvite] = useState<{ name: string; code?: string } | null>(null)
  return (
    <Modal title={invite ? '邀请另一半' : '新建情侣本'}>
      {invite ? (
        <div className="stack">
          <p>把下面的邀请码发给对方，让对方在「情侣账本」页选择「用邀请码加入」。</p>
          <div className="notice">
            <small>一次性邀请码</small>
            <h2 className="mt-1" data-testid="invite-code">
              {invite.code || '（服务端未返回邀请码）'}
            </h2>
          </div>
          <small>对方接受后，需要你在消息中心确认配对，双方才会真正成为成员。</small>
          <button
            className="primary"
            onClick={async () => {
              await refreshBooks()
              go('home', { scope: 'pair' })
            }}
          >
            我已配对，刷新账本
          </button>
        </div>
      ) : (
        <Form
          submit="创建并生成邀请码"
          onSave={async (d) => {
            const name = String(d.get('name')).trim()
            if (!name) throw Error('请先填写名称')

            // 远端：建共同本（服务端归为 pair）→ 生成一次性邀请码
            let code: string | undefined
            const ok = await act(async () => {
              const created = await api.books.create({
                name,
                kind: 'pair',
                currency: 'CNY',
                timezone: 'Asia/Shanghai',
              })
              const bookId = (created as api.Book).id
              const inv = await api.books.invitePartner(bookId)
              code = inv.code
              return undefined
            }, '情侣本已创建')
            if (ok) setInvite({ name, code })
          }}
        >
          <Field title="账本名称">
            <input name="name" required defaultValue="两只猫" maxLength={20} />
          </Field>
          <p className="notice">
            双方共享情侣本的收支、分摊、目标、日历与约会心愿。个人账户、薪资试算和想买清单不共享。
          </p>
        </Form>
      )}
    </Modal>
  )
}

/** 用一次性邀请码加入对方的共同本。 */
export function JoinPair() {
  const { act, close, go } = useApp()
  const [inviteCode, setInviteCode] = useState('')
  const [preview, setPreview] = useState<{ book_name: string; inviter_name: string } | null>(null)
  return (
    <Modal title="用邀请码加入">
      <Form
        submit={preview ? '确认加入' : '核对邀请码'}
        onSave={async (d) => {
          const code = preview ? inviteCode : String(d.get('code')).trim()
          if (!code) throw Error('请填写邀请码')
          if (!preview) {
            try {
              const pv = await api.books.previewInvite({ code })
              setInviteCode(code)
              setPreview(pv)
            } catch (e) {
              throw Error(api.isApiError(e) ? e.message : '邀请码无效')
            }
            return
          }
          const ok = await act(() => api.books.acceptInvite({ code }), '已接受邀请，等待对方确认配对')
          if (ok) {
            close()
            go('inbox')
          }
        }}
      >
        {preview ? (
          <>
            <Info label="账本">{preview.book_name}</Info>
            <Info label="邀请人">{preview.inviter_name}</Info>
            <small>对方确认配对后，双方可查看情侣本的收支、分摊、目标、日历与约会心愿。</small>
          </>
        ) : (
          <Field title="邀请码">
            <input name="code" required autoComplete="off" placeholder="粘贴对方发来的一次性邀请码" />
          </Field>
        )}
      </Form>
    </Modal>
  )
}
export function Together() {
  const { book, space, go, open, money, report, index, act, refreshBooks } = useApp()
  const [leaving, setLeaving] = useState(false)
  if (!space.pair)
    return (
      <section className="card stack">
        <Empty
          title="一起记收支、安排纪念日，也能分别记实付与应担"
          action="新建情侣本"
          onClick={() => open({ kind: 'createPair' })}
        />
        <button className="soft" onClick={() => open({ kind: 'joinPair' })}>
          用邀请码加入对方的情侣本
        </button>
      </section>
    )
  if (!book.shared)
    return (
      <section className="card stack">
        <Heart className="text-green" size={36} weight="duotone" />
        <h2>{space.pair.name}</h2>
        <p>双方共享收支、分摊、目标、日历与约会心愿。个人账户、薪资试算和想买清单留在个人本。</p>
        <PlanShortcuts pair />
        <button className="primary" onClick={() => go('together', { scope: 'pair' })}>
          进入情侣账本 <ArrowRight />
        </button>
      </section>
    )
  const s = together(book),
    pending = book.settlements.find((x) => x.state === '提议' || x.state === '已转')
  const disputed = book.sharedTotals?.disputed ?? active(book).some((e) => e.disputed)
  return (
    <div className="stack">
      <PlanShortcuts pair />
      <section className="card stack">
        <h2>共同收支与结算</h2>
        <div className="notice">
          <small>整本净额 · {s.net === 0 ? '已结清' : s.net > 0 ? '我应收' : '我应付'}</small>
          <h2 className="mt-1">{money(Math.abs(s.net))}</h2>
        </div>
        <div>
          <Info label="本月共同收入">{money(report.earned)}</Info>
          <Info label="累计共同支出">{money(s.total)}</Info>
          <Info label="我垫付 / 应担">
            {money(s.paid)} / {money(s.share)}
          </Info>
          <Info label="对方垫付 / 应担">
            {money(s.total - s.paid)} / {money(s.total - s.share)}
          </Info>
          <Info label="已收结算净额">{money(s.settled)}</Info>
        </div>
        {disputed && <p className="error">有争议项，处理后再结算。</p>}
        {!book.archived && (
          <>
            <button className="primary" onClick={() => open({ kind: 'new' })}>
              记一笔共同支出
            </button>
            <button
              className="soft"
              onClick={() => open({ kind: 'new', draft: { kind: '收入', category: '其他收入' } })}
            >
              记一笔共同收入
            </button>
            <button className="soft" disabled={!s.net || disputed} onClick={() => open({ kind: 'settle' })}>
              {pending ? '核对结算' : '发起结算'}
            </button>
          </>
        )}
        <More onClick={() => go('entries')}>全部共同流水</More>
        {report.rows.slice(0, 20).map((e) => (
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
              退出将冻结共同流水、目标、日历、心愿和待结款，未结净额 {money(s.net)} 不会清零。
              <div className="between">
                <button className="link" onClick={() => setLeaving(false)}>
                  取消
                </button>
                <button
                  className="danger"
                  onClick={async () => {
                    const ok = await act(
                      () => api.books.leave(index.bookId, index.bookVersion),
                      '已退出并归档',
                    )
                    if (ok) await refreshBooks()
                  }}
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
    </div>
  )
}
export function Settle() {
  const { book, money, close, index, act } = useApp()
  const net = together(book).net,
    pending = book.settlements.find((x) => x.state === '提议' || x.state === '已转')
  // 远端结算的状态机：收款方发起 → 付款方标记已转 → 收款方确认到账。
  // pending.amount < 0 表示我方是付款方。
  const submitLabel = !pending
    ? net > 0
      ? '发起结算'
      : '等待对方发起'
    : pending.state === '提议'
      ? pending.amount < 0
        ? '我已转账'
        : '等待对方转账'
      : pending.amount > 0
        ? '我已收到'
        : '等待对方确认收到'
  const waitingForPeer = !pending
    ? net <= 0
    : pending.state === '提议'
      ? pending.amount > 0
      : pending.amount < 0
  return (
    <Modal title="结算核对">
      <Form
        onSave={async (d) => {
          const amount = pending ? Math.abs(pending.amount) : cents(String(d.get('amount')))
          if (amount <= 0) throw Error('金额必须大于 0')
          if (amount > Math.abs(net)) throw Error('超出当前待结金额')

          if (!pending) {
            if (net <= 0) throw Error('结算由收款方发起，请等对方发起')
            if (!index.partnerMemberId || !index.selfMemberId) throw Error('成员信息尚未同步，请刷新后再试')
            const ok = await act(
              () =>
                api.shared.proposeSettlement(index.bookId, {
                  amount_minor: amount,
                  basis_seq: index.basisSeq ?? 0,
                  from_member_id: index.partnerMemberId,
                  to_member_id: index.selfMemberId,
                }),
              '已发起结算，等待对方转账',
            )
            if (ok) close()
            return
          }
          const sid = pending.id!
          const ver = pending.version ?? 1
          if (pending.state === '提议') {
            if (pending.amount > 0) throw Error('等待对方转账')
            const ok = await act(
              () => api.shared.markSent(index.bookId, sid, ver),
              '已标记转出，等待对方确认到账',
            )
            if (ok) close()
            return
          }
          if (pending.amount < 0) throw Error('等待对方确认到账')
          const ok = await act(() => api.shared.confirm(index.bookId, sid, ver), '已确认到账')
          if (ok) close()
        }}
        submit={submitLabel}
        disabled={waitingForPeer}
      >
        <Info label={net > 0 ? '我应收' : '我应付'}>{money(Math.abs(net))}</Info>
        {pending ? (
          <Info label={pending.state}>{money(Math.abs(pending.amount))}</Info>
        ) : (
          <Field title="本次结算">
            <input name="amount" defaultValue={raw(Math.abs(net))} inputMode="decimal" required />
          </Field>
        )}
        <small>
          {waitingForPeer
            ? '正在等待对方操作，完成确认前不会改变净额。'
            : '请在其他渠道完成转账。此处只确认结算状态，不计消费。'}
        </small>
        {pending && (
          <button
            type="button"
            className="danger"
            onClick={async () => {
              const ok = await act(
                () => api.shared.reject(index.bookId, pending.id!, '发起方取消', pending.version ?? 1),
                '已取消',
              )
              if (ok) close()
            }}
          >
            取消结算
          </button>
        )}
      </Form>
    </Modal>
  )
}
