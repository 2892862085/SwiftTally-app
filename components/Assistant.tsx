import { useState, useEffect } from 'react'
import { PaperPlaneRight } from '@phosphor-icons/react'
import { cents, id, saveEntry, shiftDay, sum, type Item } from '@/lib/ledger'
import { Cat } from './Art'
import { useApp } from './context'
import { Empty, More } from './UI'
export function Assistant() {
  const { book, space, go, open, report, money, now, today, update, hidden } = useApp()
  const [q, setQ] = useState(''),
    [prompt, setPrompt] = useState(''),
    [answer, setAnswer] = useState(''),
    [missing, setMissing] = useState('')
  const [drafts, setDrafts] = useState<Item[]>([]),
    [skip, setSkip] = useState<string[]>([])
  const [switchBook, setSwitchBook] = useState(false)
  function ask(text: string) {
    const line = text.trim()
    if (!line) return
    const phrase = missing && /^\d/.test(line) ? missing + ' ' + line : line
    setPrompt(phrase)
    setQ('')
    setMissing('')
    setDrafts([])
    setSkip([])
    setSwitchBook(false)
    if (/删除|删掉|撤销|清空/.test(phrase)) return setAnswer('请进入流水列表，逐笔核对后处理。')
    if (/预算|还够|还能花|花了多少|费钱|支出多少/.test(phrase))
      return setAnswer(
        '本月净支出 ' +
          money(report.spent) +
          (report.budget
            ? '，预算还剩 ' + money(report.remaining) + '，待缴预留 ' + money(report.reserved) + '。'
            : '，本月尚未设置预算。'),
      )
    if (/存够|存钱|目标/.test(phrase)) return setAnswer('请打开目标，选择具体目标和截止日期后试算。')
    if (!book.shared && /我们|两个人|平摊|AA|共同|情侣/.test(phrase)) {
      setSwitchBook(true)
      return setAnswer('这笔涉及两人，请先切换到情侣本核对。')
    }
    if (/转给|转了|结算/.test(phrase))
      return setAnswer('这是礼物、结算还是代付归还？请在对应账本手动选择类型。')
    const result: Item[] = []
    const day = /昨/.test(phrase) ? shiftDay(today, -1) : today
    const time = day + 'T' + (/晚/.test(phrase) ? '18:30' : now.slice(11))
    for (const part of phrase.replace(/(\d),(?=\d{3})/g, '$1').split(/[，,。；、\n]/)) {
      const match = part.match(/^(.*?)(\d+(?:\.\d+)?)(.*)$/)
      if (!match) continue
      try {
        const amount = cents(match[2])
        const title = (match[1] + match[3])
          .replace(/昨晚|昨天|今天|刚|今晚|两个人|我们|元|块钱?|花了|我付的?|平摊|AA/g, '')
          .trim()
        const salary = /工资|薪水|收入/.test(part),
          repay = /还.*信用卡/.test(part)
        const category = salary
          ? '工资'
          : repay
            ? ''
            : /饭|面|奶茶|夜宵|餐|吃|咖啡/.test(part)
              ? '餐饮'
              : /地铁|打车|公交/.test(part)
                ? '交通'
                : /房租|电费/.test(part)
                  ? '居住'
                  : '其他'
        const accounts = book.accounts.filter((a) => !repay || a.kind !== '信用卡')
        const account =
          accounts.find((a) => phrase.includes(a.name)) ||
          accounts.find((a) => phrase.includes(a.kind)) ||
          accounts[0]
        if (repay && !book.accounts.some((a) => a.kind === '信用卡'))
          return setAnswer('请先在账户管理中添加信用卡。')
        if (book.shared && (salary || repay)) return setAnswer('收入和信用卡还款请切换到个人本记录。')
        result.push({
          id: id(),
          amount,
          kind: salary ? '收入' : repay ? '还款' : '支出',
          category,
          title: title || category || '还款',
          account: account?.name || '',
          to: repay ? book.accounts.find((a) => a.kind === '信用卡')?.name : undefined,
          source: '栗子',
          time,
          status: time > now ? '待发生' : undefined,
        })
      } catch {
        return setAnswer('请检查金额，金额为正数且最多两位小数。')
      }
    }
    if (!result.length) {
      setMissing(phrase)
      return setAnswer('这一笔是多少元？')
    }
    if (book.shared && result.length > 1) return setAnswer('共同支出请逐笔核对实付和应担。')
    setDrafts(result)
    setAnswer('先核对日期、金额和账户，确认前不会入账。')
  }
  useEffect(() => {
    const initial = sessionStorage.getItem('swift:question')
    if (initial) {
      sessionStorage.removeItem('swift:question')
      ask(initial)
    }
  }, [])
  const selected = drafts.filter((d) => !skip.includes(d.id))
  if (!space.assistant)
    return <Empty title="栗子助手已关闭" action="使用常用模板" onClick={() => open({ kind: 'templates' })} />
  return (
    <section className="card stack">
      <div className="flex items-center gap-3">
        <Cat className="w-13" />
        <div>
          <h2>问栗子</h2>
          <small>{book.name} · 本地规则解析 · 仅自己可见</small>
        </div>
      </div>
      {!prompt ? (
        <>
          <p>说一句就能起草账单，也可以查这个月还剩多少预算。</p>
          {(book.shared
            ? ['我们吃饭 128，我付，AA', '本月支出多少']
            : ['刚吃了份面 26', '昨晚奶茶 16，夜宵 32', '这个月还能花多少？']
          ).map((t) => (
            <button className="choice" key={t} onClick={() => ask(t)}>
              {t}
            </button>
          ))}
        </>
      ) : (
        <>
          <div className="notice">{hidden ? '已隐藏提问' : prompt}</div>
          <p>{answer}</p>
          {switchBook ? (
            <button
              className="link"
              onClick={() => {
                if (space.pair) {
                  sessionStorage.setItem('swift:question', prompt)
                  go('assistant', { scope: 'pair' })
                } else go('together')
              }}
            >
              进入情侣本
            </button>
          ) : drafts.length ? (
            <>
              {drafts.map((d) => (
                <div key={d.id} className="between gap-3">
                  <input
                    type="checkbox"
                    aria-label="选择草稿"
                    checked={!skip.includes(d.id)}
                    onChange={() =>
                      setSkip(skip.includes(d.id) ? skip.filter((x) => x !== d.id) : [...skip, d.id])
                    }
                  />
                  <div className="grow">
                    <b>
                      {d.title} · {money(d.amount)}
                    </b>
                    <small className="block">
                      {d.time.replace('T', ' ')} · {d.kind} {d.category} · {d.account || '共同本'}
                      {d.to ? ' → ' + d.to : ''}
                    </small>
                  </div>
                  <button
                    className="link"
                    onClick={() => {
                      open({ kind: 'new', draft: d })
                      setDrafts(drafts.filter((x) => x.id !== d.id))
                    }}
                  >
                    编辑
                  </button>
                </div>
              ))}
              <button
                className="primary"
                disabled={hidden || !selected.length || book.archived}
                onClick={() => {
                  if (book.shared) {
                    open({ kind: 'new', draft: selected[0], review: true })
                    setDrafts([])
                    setAnswer('请核对共同支出。')
                    return
                  }
                  if (
                    update(
                      (b) => selected.forEach((d) => saveEntry(b, d)),
                      '已确认 ' + selected.length + ' 笔',
                      true,
                    )
                  ) {
                    setDrafts([])
                    setAnswer('已提交，可前往流水或待办核对。')
                  }
                }}
              >
                {book.shared ? '核对共同支出' : '确认所选 ' + money(sum(selected, (d) => d.amount))}
              </button>
            </>
          ) : (
            <More
              onClick={() =>
                go(
                  /存钱|目标|存够/.test(prompt) ? 'goals' : /预算|还能花/.test(prompt) ? 'budget' : 'entries',
                )
              }
            >
              查看依据
            </More>
          )}
        </>
      )}
      <form
        className="flex gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          ask(q)
        }}
      >
        <input
          placeholder="问栗子，或说一句记账..."
          aria-label="对话输入"
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
        <button className="primary" aria-label="发送">
          <PaperPlaneRight size={19} />
        </button>
      </form>
    </section>
  )
}
