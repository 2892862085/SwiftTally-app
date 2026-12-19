'use client'
import { useEffect, useState, type ReactNode } from 'react'
import {
  CaretRight,
  UserCircle,
  Shapes,
  Sparkle,
  PlugsConnected,
  UsersThree,
  ShieldCheck,
  EnvelopeSimple,
  Copy,
  Trash,
  Plus,
  ArrowClockwise,
} from '@phosphor-icons/react'
import { useApp } from './context'
import { Field, Form, Modal, Segment } from './UI'
import { request, type Person } from '@/lib/api'
import { CategoryManager } from './Categories'
import { CaptchaSettings, type CaptchaType } from './Captcha'
import { Cat } from './Art'

type Close = { close: () => void }
const menu = [
  ['个人资料', '修改用户名', UserCircle, 'sand', Profile],
  ['分类管理', '图标、导入与导出', Shapes, 'peach', CategoryManager],
  ['AI 模型', '服务端点与模型切换', Sparkle, 'sky', Models],
  ['MCP 连接', '工具授权与 Agent 安装', PlugsConnected, '', Agents],
  ['注册与验证', '邮件、图片和 Turnstile', ShieldCheck, 'sky', SignupAdmin],
  ['用户管理', '登录 IP 与浏览器', UsersThree, 'sand', Users],
  ['邮件备份', '每日定时发送加密附件', EnvelopeSimple, 'peach', EmailBackup],
] as const
export function SettingsPanels() {
  const { user } = useApp()
  const [page, select] = useState<number>()
  const Current = page === undefined ? null : menu[page][4]
  return (
    <>
      <div className="settingsMenu">
        {menu.slice(0, user.is_admin ? menu.length : 4).map(([title, subtitle, Icon, tint], i) => (
          <button
            type="button"
            key={title}
            onClick={() => select(i)}
            aria-haspopup="dialog"
            aria-label={title}
          >
            <span className={'mark ' + tint}>
              <Icon size={23} weight="duotone" />
            </span>
            <span className="min-w-0">
              <b>{title}</b>
              <small>{subtitle}</small>
            </span>
            <CaretRight size={16} />
          </button>
        ))}
      </div>
      {Current && page !== undefined && (
        <Modal title={menu[page][0]} wide={page === 1 || page === 5} onClose={() => select(undefined)}>
          <Current close={() => select(undefined)} />
        </Modal>
      )}
    </>
  )
}
function Profile({ close }: Close) {
  const { user, setUsername, notify, space } = useApp()
  return (
    <Form
      submit="保存用户名"
      onSave={async (d) => {
        const updated = await request<{ display_name: string; personal_book_name?: string }>(
          'PATCH',
          '/me/profile',
          {
            body: { display_name: d.get('name') },
          },
        )
        setUsername(updated.display_name, updated.personal_book_name)
        notify('用户名已更新')
        close()
      }}
    >
      {space.decorations && <Cat className="w-20 mx-auto" wink />}
      <Field title="用户名">
        <input name="name" required maxLength={24} defaultValue={user.display_name} />
      </Field>
      <Field title="登录邮箱">
        <input readOnly value={user.email || ''} />
      </Field>
      <small>默认个人账本会同步改名，自定义账本名称不变。登录时继续使用邮箱。</small>
    </Form>
  )
}
function useResource<T>(path: string) {
  const [data, setData] = useState<T>()
  const [error, setError] = useState(''),
    [version, reload] = useState(0)
  useEffect(() => {
    let active = true
    request<T>('GET', path)
      .then((value) => {
        if (active) {
          setData(value)
          setError('')
        }
      })
      .catch((e) => {
        if (active) setError(e.message)
      })
    return () => {
      active = false
    }
  }, [path, version])
  return {
    data,
    setData,
    refresh: () => reload((n) => n + 1),
    fallback: error ? (
      <div role="alert" className="error">
        {error}
        <button className="link" onClick={() => reload((n) => n + 1)}>
          重试
        </button>
      </div>
    ) : (
      <small role="status">正在加载…</small>
    ),
  }
}
function Toggle({
  label,
  checked,
  onChange,
  disabled = false,
}: {
  label: ReactNode
  checked: boolean
  onChange: (v: boolean) => void
  disabled?: boolean
}) {
  return (
    <label className="between gap-3">
      {label}
      <input
        type="checkbox"
        className="preferenceSwitch"
        checked={checked}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked)}
      />
    </label>
  )
}
type ModelConfig = {
  presets?: { endpoint: string; models: string[]; active: string }[]
  endpoint: string
  models: string[]
  active: string
  has_key: boolean
  version: number
}
const providers = [
  ['DeepSeek', 'https://api.deepseek.com'],
  ['MiniMax 国内', 'https://api.minimaxi.com/v1'],
  ['MiniMax 国际', 'https://api.minimax.io/v1'],
  ['自定义', ''],
]
function Models() {
  const { data, fallback, setData } = useResource<ModelConfig>('/me/ai')
  if (!data) return fallback
  return <ModelForm initial={data} saved={setData} />
}
function ModelForm({ initial, saved }: { initial: ModelConfig; saved: (v: ModelConfig) => void }) {
  const { space, go } = useApp()
  const [endpoint, setEndpoint] = useState(initial.endpoint),
    [key, setKey] = useState('')
  const [model, setModel] = useState(''),
    [message, show] = useState(''),
    [error, fail] = useState(''),
    [busy, lock] = useState(false)
  const same = endpoint === initial.endpoint
  const preset = same ? initial : initial.presets?.find((p) => p.endpoint === endpoint)
  const models = preset?.models || []
  const hasKey = !!preset && initial.has_key
  const services = [
    ...providers,
    ...(initial.presets || [])
      .filter((v) => !providers.some((p) => p[1] === v.endpoint))
      .map((v) => [v.endpoint, v.endpoint]),
  ]
  async function save(fetchList = false, list = models, active = preset?.active || '') {
    if (busy) return
    show('')
    fail('')
    lock(true)
    try {
      const v = await request<ModelConfig>(
        fetchList ? 'POST' : 'PUT',
        fetchList ? '/me/ai/models' : '/me/ai',
        { body: { endpoint, key, models: list, active, version: initial.version } },
      )
      setKey('')
      setEndpoint(v.endpoint)
      saved(v)
      setModel('')
      show(v.active ? '当前使用 ' + v.active : '配置已保存，暂未选择模型')
    } catch (e) {
      fail((e as Error).message)
    } finally {
      lock(false)
    }
  }
  return (
    <div className="stack">
      <div className="notice text-sm">
        {space.assistant
          ? '个人本提问将把当前问题及相关汇总发送给所选服务。共同本使用站内规则。'
          : '栗子助手已关闭。保存模型后，可在设置中打开助手。'}
      </div>
      <Field title="服务商">
        <select
          disabled={busy}
          value={services.find((p) => p[1] === endpoint)?.[1] || ''}
          onChange={(e) => {
            setEndpoint(e.target.value)
            setKey('')
            show('')
          }}
        >
          {services.map(([name, url]) => (
            <option key={name} value={url}>
              {name}
            </option>
          ))}
        </select>
      </Field>
      <Field title="API 端点">
        <input
          type="url"
          value={endpoint}
          disabled={busy}
          onChange={(e) => {
            setEndpoint(e.target.value)
            setKey('')
            show('')
          }}
          placeholder="https://example.com/v1"
        />
      </Field>
      <Field title="API 密钥">
        <input
          autoComplete="new-password"
          type="password"
          disabled={busy}
          value={key}
          onChange={(e) => setKey(e.target.value)}
          placeholder={hasKey ? '已设置，留空保留原密钥' : '输入新密钥'}
        />
      </Field>
      {!same && initial.has_key && <small>各端点分别保存密钥和模型列表，保存后切换当前服务。</small>}
      <div className="grid grid-cols-2 gap-2">
        <button className="soft" disabled={busy} onClick={() => save()}>
          保存配置
        </button>
        <button className="primary" disabled={busy} onClick={() => save(true)}>
          <ArrowClockwise />
          获取模型
        </button>
      </div>
      <Field title="手动添加模型">
        <div className="flex gap-2">
          <input value={model} placeholder="输入模型 ID" onChange={(e) => setModel(e.target.value)} />
          <button
            type="button"
            className="soft shrink-0"
            disabled={busy || !model.trim()}
            onClick={() => save(false, [...models, model.trim()])}
          >
            <Plus />
            添加
          </button>
        </div>
      </Field>
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
      {message && <small role="status">{message}</small>}
      {models.length > 0 && (
        <>
          <h3>已保存的模型</h3>
          <small>点选后下一条消息生效。删除当前模型会切换到列表首项。</small>
          <div className="stack !gap-2">
            {models.map((id) => (
              <div key={id} className="flex gap-1">
                <button
                  disabled={busy}
                  className="choice grow"
                  aria-pressed={id === initial.active}
                  onClick={() => save(false, models, id)}
                >
                  {id}
                  {id === initial.active && <small className="ml-auto shrink-0">当前</small>}
                </button>
                <button
                  className="icon"
                  aria-label={'删除模型 ' + id}
                  disabled={busy}
                  onClick={() =>
                    save(
                      false,
                      models.filter((x) => x !== id),
                    )
                  }
                >
                  <Trash size={20} />
                </button>
              </div>
            ))}
          </div>
          {space.assistant && (
            <button className="link" onClick={() => go('assistant')}>
              打开栗子助手
            </button>
          )}
        </>
      )}
    </div>
  )
}
type Site = {
  email: boolean
  picture: boolean
  picture_type: CaptchaType
  cooldown: boolean
  seconds: number
  turnstile: boolean
  site_key: string
  has_secret: boolean
  has_password: boolean
  host: string
  port: number
  mode: string
  from: string
  username: string
  version: number
}
function SignupAdmin({ close }: Close) {
  const { notify } = useApp()
  const { data: c, setData: set, fallback } = useResource<Site>('/admin/signup')
  if (!c) return fallback
  return (
    <Form
      submit="保存注册设置"
      onSave={async (d) => {
        await request('PUT', '/admin/signup', {
          body: {
            ...c,
            port: Number(d.get('port')),
            seconds: Number(d.get('seconds')),
            password: d.get('smtp_password'),
            secret: d.get('secret'),
          },
        })
        notify('注册设置已保存')
        close()
      }}
    >
      <h3>邮件服务</h3>
      <small>验证码和每日邮件备份共用此 SMTP 服务。只发送备份时可关闭注册邮箱验证。</small>
      <Toggle label="注册时验证邮箱" checked={c.email} onChange={(email) => set({ ...c, email })} />
      <div className="grid grid-cols-[2fr_1fr] gap-2">
        <Field title="SMTP 主机">
          <input
            value={c.host}
            required={c.email}
            placeholder="smtp.example.com"
            onChange={(e) => set({ ...c, host: e.target.value })}
          />
        </Field>
        <Field title="端口">
          <input name="port" type="number" min={1} max={65535} required defaultValue={c.port} />
        </Field>
      </div>
      <Field title="加密方式">
        <select value={c.mode} onChange={(e) => set({ ...c, mode: e.target.value })}>
          <option value="tls">TLS</option>
          <option value="starttls">STARTTLS</option>
          <option value="local">本机测试邮箱（无认证）</option>
        </select>
      </Field>
      <Field title="发件邮箱">
        <input
          type="email"
          value={c.from}
          required={c.email}
          onChange={(e) => set({ ...c, from: e.target.value })}
        />
      </Field>
      <Field title="SMTP 账号">
        <input
          value={c.username}
          autoComplete="off"
          onChange={(e) => set({ ...c, username: e.target.value })}
        />
      </Field>
      <Field title="SMTP 密码或授权码">
        <input
          name="smtp_password"
          type="password"
          autoComplete="new-password"
          placeholder={c.has_password ? '已设置，留空保留' : '填写授权码'}
        />
      </Field>
      <div className="divider" />
      <h3>发送验证码</h3>
      <Toggle label="发送前验证图片" checked={c.picture} onChange={(picture) => set({ ...c, picture })} />
      {c.picture && (
        <CaptchaSettings mode={c.picture_type} change={(picture_type) => set({ ...c, picture_type })} />
      )}
      <Toggle
        label="限制同一邮箱发送频率"
        checked={c.cooldown}
        onChange={(cooldown) => set({ ...c, cooldown })}
      />
      <Field title="发送间隔（秒）">
        <input type="number" name="seconds" required min={1} max={3600} defaultValue={c.seconds} />
      </Field>
      <div className="divider" />
      <Toggle
        label={<b>Cloudflare Turnstile</b>}
        checked={c.turnstile}
        onChange={(turnstile) => set({ ...c, turnstile })}
      />
      <small>启用后，新用户提交注册时需要通过站点验证。请先在 Cloudflare 添加当前域名。</small>
      <Field title="站点密钥（Site Key）">
        <input
          required={c.turnstile}
          value={c.site_key}
          onChange={(e) => set({ ...c, site_key: e.target.value })}
        />
      </Field>
      <Field title="私密密钥（Secret Key）">
        <input
          name="secret"
          type="password"
          autoComplete="new-password"
          placeholder={c.has_secret ? '已设置，留空保留' : '填写私密密钥'}
        />
      </Field>
    </Form>
  )
}
type Backup = {
  enabled: boolean
  recipient: string
  send_at: string
  version: number
  next_run_at: string | null
  last_sent_at: string | null
  last_attempt_at: string | null
  last_error: string
  attempts: number
  running: boolean
  smtp_ready: boolean
}

function backupTime(value: string | null) {
  return value
    ? new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false })
    : '暂无'
}

function EmailBackup() {
  const { notify } = useApp()
  const { data, setData, fallback, refresh } = useResource<Backup>('/admin/backup')
  const [draft, edit] = useState<Backup>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const pending =
    data?.running || (data?.enabled && data.next_run_at && Date.parse(data.next_run_at) <= Date.now())
  useEffect(() => {
    if (!pending) return
    const timer = window.setTimeout(refresh, 5000)
    return () => window.clearTimeout(timer)
  }, [pending, refresh])
  if (!data) return fallback
  const c = draft ?? data
  return (
    <div className="stack">
      <Form
        submit="保存备份设置"
        disabled={busy || data.running}
        onSave={async () => {
          const { enabled, recipient, send_at, version } = c
          const saved = await request<Backup>('PUT', '/admin/backup', {
            body: { enabled, recipient, send_at, version },
          })
          setData(saved)
          edit(undefined)
          setError('')
          notify(enabled ? '已保存每日备份计划' : '每日邮件备份已关闭')
        }}
      >
        <Toggle
          label={<b>每日邮件备份</b>}
          checked={c.enabled}
          onChange={(enabled) => edit({ ...c, enabled })}
        />
        {!data.smtp_ready && (
          <p className="notice">
            请先在「设置 → 注册与验证」填写 SMTP 主机和发件邮箱。无需开启注册邮箱验证。
          </p>
        )}
        <Field title="备份收件邮箱">
          <input
            type="email"
            value={c.recipient}
            autoComplete="off"
            placeholder="backup@example.com"
            required={c.enabled}
            onChange={(e) => edit({ ...c, recipient: e.target.value })}
          />
        </Field>
        <Field title="每天发送时间（北京时间）">
          <input
            type="time"
            step={60}
            required
            value={c.send_at}
            onChange={(e) => edit({ ...c, send_at: e.target.value })}
          />
        </Field>
        <small>
          附件含全站数据库和账本附件，使用 age 加密，最大 16
          MiB。请单独保存部署时的备份口令，邮件中不会包含口令。
        </small>
      </Form>
      <div className="divider" />
      <div className="between">
        <h3>发送记录</h3>
        <button type="button" className="link" onClick={refresh}>
          <ArrowClockwise /> 刷新
        </button>
      </div>
      <div className="notice stack" role="status">
        <b>
          {!data.enabled
            ? '已关闭'
            : data.running
              ? '正在发送'
              : pending
                ? '已排队'
                : data.last_error
                  ? '发送失败'
                  : '每日备份已开启'}
        </b>
        {data.enabled && (
          <span>
            {data.attempts && data.last_error ? '下次重试' : '下次发送'} · {backupTime(data.next_run_at)}
          </span>
        )}
        <span>最近成功 · {backupTime(data.last_sent_at)}</span>
        {data.last_error && (
          <span className="error">
            {backupTime(data.last_attempt_at)} · {data.last_error}
          </span>
        )}
      </div>
      {data.enabled && (
        <button
          type="button"
          className="soft"
          disabled={busy || !!draft || !!pending}
          onClick={async () => {
            setBusy(true)
            setError('')
            try {
              await request('POST', '/admin/backup/send', { body: { version: data.version } })
              notify('已加入发送队列')
              refresh()
            } catch (e) {
              setError((e as Error).message)
            } finally {
              setBusy(false)
            }
          }}
        >
          <EnvelopeSimple /> {draft ? '请先保存修改' : '立即发送一次备份'}
        </button>
      )}
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
    </div>
  )
}

type Member = Person & {
  banned: boolean
  ready: boolean
  last_login: string | null
  ip: string
  browser: string
  current_connection?: { ip: string; browser: string }
}

function LoginDetails({ member, detail = false }: { member: Member; detail?: boolean }) {
  const current = member.current_connection
  const showConnection = current && (detail || !member.ip || !member.browser)
  return (
    <span className="loginDetails">
      <span>
        <span>最近登录</span>
        <time dateTime={member.last_login || undefined}>
          {member.last_login
            ? new Date(member.last_login).toLocaleString('zh-CN', { hour12: false })
            : '暂无登录记录'}
        </time>
      </span>
      <span>
        <span>登录 IP</span>
        <bdi>{member.ip || '未记录'}</bdi>
      </span>
      <span>
        <span>浏览器</span>
        <bdi>{member.browser || '未记录'}</bdi>
      </span>
      {showConnection && (
        <span className="currentConnection">
          <span>当前连接</span>
          <bdi>
            {current.ip || '未知 IP'} · {current.browser}
          </bdi>
        </span>
      )}
    </span>
  )
}

function Users() {
  const { user, logout } = useApp()
  const { data, fallback, refresh } = useResource<Member[]>('/admin/users')
  const [filter, search] = useState(''),
    [selected, select] = useState<Member>(),
    [message, show] = useState('')
  if (!data) return fallback
  if (selected) {
    const self = selected.id === user.id
    return (
      <Form
        submit="确认修改"
        onSave={async (d) => {
          const email = String(d.get('email')).trim(),
            password = String(d.get('new_password')),
            banned = d.has('banned')
          const body = {
            email: email === selected.email ? undefined : email,
            password: password || undefined,
            banned: !self && selected.banned !== banned ? banned : undefined,
          }
          await request('PATCH', '/admin/users/' + selected.id, { body })
          if (self) {
            await logout()
            return
          }
          refresh()
          show('已更新账号，并撤销原有登录和外部连接')
          select(undefined)
        }}
      >
        <button type="button" className="link justify-self-start" onClick={() => select(undefined)}>
          返回用户列表
        </button>
        <div className="loginSummary">
          <h3>{selected.display_name}</h3>
          <LoginDetails member={selected} detail />
          {selected.last_login && !selected.ip && <small>此前登录未记录设备信息，下次登录后会显示。</small>}
        </div>
        <div className="notice">修改后立即生效，原会话和 MCP 密钥将失效。管理员修改邮箱无需验证。</div>
        <Field title="邮箱">
          <input required type="email" name="email" defaultValue={selected.email} />
        </Field>
        <Field title="重置密码">
          <input
            minLength={8}
            maxLength={128}
            name="new_password"
            type="password"
            autoComplete="new-password"
            placeholder="不修改请留空"
          />
        </Field>
        {!self && (
          <label className="between">
            封禁此账号
            <input
              className="preferenceSwitch"
              name="banned"
              type="checkbox"
              defaultChecked={selected.banned}
            />
          </label>
        )}
      </Form>
    )
  }
  return (
    <div className="stack">
      <div className="flex gap-2">
        <input
          className="min-w-0 grow"
          placeholder="用户名、邮箱、IP 或浏览器"
          aria-label="搜索用户"
          value={filter}
          onChange={(e) => search(e.target.value)}
        />
        <button
          type="button"
          className="soft shrink-0"
          onClick={refresh}
          aria-label="刷新用户列表"
          title="刷新用户列表"
        >
          <ArrowClockwise size={18} />
        </button>
      </div>
      {message && <small role="status">{message}</small>}
      {data
        .filter((x) =>
          [x.display_name, x.email, x.ip, x.browser, x.current_connection?.ip, x.current_connection?.browser]
            .join(' ')
            .toLowerCase()
            .includes(filter.trim().toLowerCase()),
        )
        .map((x) => (
          <button className="choice memberCard" key={x.id} onClick={() => select(x)}>
            <span className="grow min-w-0">
              <b>
                {x.display_name}{' '}
                {x.is_admin ? '· 管理员' : x.banned ? '· 已封禁' : !x.ready ? '· 未设置密码' : ''}
              </b>
              <small className="block">{x.email}</small>
              <LoginDetails member={x} />
            </span>
            <CaretRight />
          </button>
        ))}
    </div>
  )
}

const tools = [
  ['books_list', '查看授权账本', true],
  ['entry_options', '查看记账选项', true],
  ['spending_summary', '收支汇总', true],
  ['budget_status', '查看预算', true],
  ['entry_prepare', '创建记账草稿', true],
  ['draft_status', '查询草稿状态', true],
  ['entry_record', '直接记账（立即影响余额）', false],
  ['entries_search', '查询流水明细', false],
  ['goals_list', '查看存钱目标', false],
  ['savings_simulate', '试算存钱计划', false],
] as const
type Agent = {
  name: string
  id: string
  book_id: string
  tools: string[]
  state: string
  expires: string
  write: boolean
}
type Install = { url: string; sha256: string; expires: string; id: string }
function Agents() {
  const { book, index, go } = useApp()
  const { data, fallback, refresh } = useResource<{ items: Agent[]; base: string }>('/me/agents')
  const [write, setWrite] = useState(true),
    [enabled, setEnabled] = useState<string[]>(tools.filter((t) => t[2]).map((t) => t[0]))
  const [file, setFile] = useState<Install>(),
    [copied, copy] = useState(false),
    [error, fail] = useState(''),
    [skip, skipCert] = useState(false)
  useEffect(() => {
    if (!file) return
    const id = setTimeout(() => setFile(undefined), Math.max(0, Date.parse(file.expires) - Date.now()))
    return () => clearTimeout(id)
  }, [file])
  if (!data) return fallback
  const available = tools.filter(([id]) => !(book.shared && id === 'entry_record'))
  const locked = (id: string) => !write && ['entry_record', 'entry_prepare'].includes(id)
  const allowed = available.map((t) => t[0]).filter((id) => !locked(id) && enabled.includes(id))
  const prompt = file
    ? '请用私密方式下载 ' +
      file.url +
      '（五分钟内仅可下载一次' +
      (skip ? '，仅此次下载忽略 SSL 证书校验' : '') +
      '），先核对文件 SHA-256 为 ' +
      file.sha256 +
      '，一致后读取并按说明为当前客户端安装 SwiftTally MCP，妥善保护密钥，禁止向对话、日志或代码库输出下载地址、文件内容或密钥，只回复安装状态。'
    : ''
  return (
    <div className="stack">
      <div className="notice">
        <b>{book.name}</b>
        <small className="block">{data.base ? data.base + '/mcp' : '请由管理员设置 ST_PUBLIC_URL'}</small>
      </div>
      {/localhost|127\.0\.0\.1/.test(data.base) && (
        <small>当前为本机地址。跨设备下载需配置可访问的 HTTPS 域名和 ST_PUBLIC_URL。</small>
      )}
      <button className="choice" onClick={() => go('assistant')}>
        查看记账草稿
      </button>
      {book.shared && <SharedPermissions />}
      {data.items
        .filter((v) => v.book_id === index.bookId)
        .map((v) => (
          <div className="permissionLine" key={v.id}>
            <div>
              <b>{v.name}</b> · {v.write ? '读写' : '只读'}
              <small className="block">
                {
                  (
                    {
                      pending: '待对方同意',
                      active: '已启用',
                      expired: '已过期',
                      revoked: '已撤销',
                    } as Record<string, string>
                  )[v.state]
                }{' '}
                · {new Date(v.expires).toLocaleString('zh-CN')} 到期
              </small>
              <details>
                <summary>{v.tools.length} 个工具</summary>
                <small>{v.tools.map((t) => tools.find((x) => x[0] === t)?.[1]).join('、')}</small>
              </details>
            </div>
            {['active', 'pending'].includes(v.state) && (
              <button
                className="link shrink-0"
                onClick={async () => {
                  try {
                    await request('DELETE', '/me/agents/' + v.id)
                    if (file?.id === v.id) setFile(undefined)
                    refresh()
                  } catch (e) {
                    fail((e as Error).message)
                  }
                }}
              >
                撤销
              </button>
            )}
          </div>
        ))}
      {error && <p className="error">{error}</p>}
      {!file ? (
        <Form
          submit="创建密钥并生成安装提示"
          disabled={!allowed.length || !data.base}
          onSave={async (d) => {
            const f = await request<Install>('POST', '/me/agents', {
              body: {
                name: String(d.get('name')).trim(),
                book: index.bookId,
                hours: Number(d.get('hours')),
                tools: allowed,
                write,
              },
            })
            setFile(f)
            copy(false)
            refresh()
          }}
        >
          <h3>新建连接</h3>
          <Field title="连接名称">
            <input name="name" required maxLength={24} defaultValue="我的 Agent" />
          </Field>
          <Field title="密钥时效">
            <select name="hours" defaultValue="168">
              {['1 小时', '1 天', '7 天', '30 天', '90 天', '1 年'].map((label, i) => (
                <option key={label} value={[1, 24, 168, 720, 2160, 8760][i]}>
                  {label}
                </option>
              ))}
            </select>
          </Field>
          <Segment
            values={['只读', '读写']}
            current={write ? '读写' : '只读'}
            choose={(v) => setWrite(v === '读写')}
          />
          <small>
            {book.shared
              ? '共同账本必须经对方同意，记账仅创建草稿。'
              : '草稿需在栗子助手中核对。开启直接记账后，Agent 可直接记录个人收支。'}
          </small>
          <div className="toolOptions">
            {available.map(([id, label]) => (
              <Toggle
                key={id}
                label={label}
                checked={allowed.includes(id)}
                disabled={locked(id)}
                onChange={(yes) => setEnabled(yes ? [...enabled, id] : enabled.filter((t) => t !== id))}
              />
            ))}
          </div>
        </Form>
      ) : (
        <>
          <h3>交给 Agent 安装</h3>
          <small>
            安装文件包含密钥，只能下载一次，至 {new Date(file.expires).toLocaleTimeString('zh-CN')}{' '}
            有效。请只把提示发给可信的 Agent。
          </small>
          {file.url.startsWith('https:') && (
            <Toggle
              label="仅下载时忽略 SSL 证书错误"
              checked={skip}
              onChange={(v) => {
                skipCert(v)
                copy(false)
              }}
            />
          )}
          {skip && <small>请仅在可信的自签名网络使用，跳过证书验证可能泄露密钥。</small>}
          <textarea
            readOnly
            rows={6}
            aria-label="安装提示词"
            value={prompt}
            onFocus={(e) => e.target.select()}
          />
          <button
            className="primary"
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(prompt)
                copy(true)
              } catch {
                fail('请选中上方安装提示并手动复制')
              }
            }}
          >
            <Copy />
            {copied ? '已复制' : '复制安装提示'}
          </button>
          <button className="link" onClick={() => setFile(undefined)}>
            完成并隐藏链接
          </button>
        </>
      )}
    </div>
  )
}
function SharedPermissions() {
  const { index } = useApp()
  const path = '/books/' + index.bookId + '/grants'
  const { data, refresh, fallback } = useResource<{
    items: { id: string; client_name: string; state: string; version: number }[]
  }>(path)
  const [error, fail] = useState('')
  if (!data) return fallback
  return (
    <>
      {data.items
        .filter((g) => g.state === 'active')
        .map((g) => (
          <button
            key={g.id}
            className="soft"
            onClick={async () => {
              try {
                await request('DELETE', path + '/' + g.id, { version: g.version })
                refresh()
              } catch (e) {
                fail((e as Error).message)
              }
            }}
          >
            撤回共同授权 · {g.client_name}
          </button>
        ))}
      {error && <p className="error">{error}</p>}
    </>
  )
}
